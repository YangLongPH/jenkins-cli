package job

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/avivsinai/jenkins-cli/internal/config"
	"github.com/avivsinai/jenkins-cli/internal/jenkins"
	"github.com/avivsinai/jenkins-cli/internal/secret"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  map[string]string
	Body   string
}

// newRecordingClient serves crumbs, answers GET .../api/json with the body
// given for that path (404 when absent), and records every other request.
func newRecordingClient(t *testing.T, existing map[string]string) (*jenkins.Client, *[]recordedRequest) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("KEYRING_BACKEND", "file")
	t.Setenv("KEYRING_FILE_DIR", tmp+"/secrets")
	t.Setenv("JK_ALLOW_INSECURE_STORE", "1")
	t.Setenv("JK_KEYRING_PASSPHRASE", "test-pass")
	t.Setenv("KEYRING_FILE_PASSWORD", "test-pass")

	store, err := secret.Open(secret.WithAllowFileFallback(true))
	require.NoError(t, err)
	require.NoError(t, store.Set(secret.TokenKey("test"), "token"))

	var reqs []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/crumbIssuer/api/json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"crumb":"c","crumbRequestField":"Jenkins-Crumb"}`))
			return
		}
		if r.Method == http.MethodGet && len(r.URL.Path) > len("/api/json") && r.URL.Path[len(r.URL.Path)-len("/api/json"):] == "/api/json" {
			body, ok := existing[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return
		}
		body, _ := io.ReadAll(r.Body)
		query := map[string]string{}
		for k := range r.URL.Query() {
			query[k] = r.URL.Query().Get(k)
		}
		reqs = append(reqs, recordedRequest{Method: r.Method, Path: r.URL.Path, Query: query, Body: string(body)})
	}))
	t.Cleanup(srv.Close)

	cfg := &config.Config{}
	cfg.SetContext("test", &config.Context{URL: srv.URL, Username: "alice", AllowInsecureStore: true})
	client, err := jenkins.NewClient(context.Background(), cfg, "test", jenkins.WithSkipCapabilityProbe(), jenkins.WithDisableWarn(true))
	require.NoError(t, err)
	return client, &reqs
}

func TestCreateFoldersWithParentsSkipsExisting(t *testing.T) {
	client, reqs := newRecordingClient(t, map[string]string{"/job/VIKKIS/api/json": `{}`})

	created, err := createFolders(context.Background(), client, "VIKKIS/DEV/api", true)
	require.NoError(t, err)
	require.Equal(t, []string{"VIKKIS/DEV", "VIKKIS/DEV/api"}, created)

	require.Len(t, *reqs, 2)
	require.Equal(t, "/job/VIKKIS/createItem", (*reqs)[0].Path)
	require.Equal(t, map[string]string{"name": "DEV", "mode": folderMode}, (*reqs)[0].Query)
	require.Equal(t, "/job/VIKKIS/job/DEV/createItem", (*reqs)[1].Path)
	require.Equal(t, "api", (*reqs)[1].Query["name"])
}

func TestCreateFoldersWithoutParentsCreatesOnlyLeaf(t *testing.T) {
	client, reqs := newRecordingClient(t, nil)

	created, err := createFolders(context.Background(), client, "VIKKIS", false)
	require.NoError(t, err)
	require.Equal(t, []string{"VIKKIS"}, created)
	require.Len(t, *reqs, 1)
	require.Equal(t, "/createItem", (*reqs)[0].Path)
}

func TestCopyJobReleasesBuildHoldKeepingEnabledState(t *testing.T) {
	const target = "/job/VIKKIS/job/DEV/job/order/api/json"
	client, reqs := newRecordingClient(t, map[string]string{target: `{"buildable":false,"disabled":false}`})

	require.NoError(t, copyJob(context.Background(), client, "TEMPLATES/svc", "VIKKIS/DEV/order"))

	require.Len(t, *reqs, 3)
	require.Equal(t, "/job/VIKKIS/job/DEV/createItem", (*reqs)[0].Path)
	require.Equal(t, map[string]string{"name": "order", "mode": "copy", "from": "/TEMPLATES/svc"}, (*reqs)[0].Query)
	require.Equal(t, "/job/VIKKIS/job/DEV/job/order/disable", (*reqs)[1].Path)
	require.Equal(t, "/job/VIKKIS/job/DEV/job/order/enable", (*reqs)[2].Path)
}

func TestCopyJobKeepsDisabledSourceDisabled(t *testing.T) {
	const target = "/job/VIKKIS/job/DEV/job/order/api/json"
	client, reqs := newRecordingClient(t, map[string]string{target: `{"buildable":false,"disabled":true}`})

	require.NoError(t, copyJob(context.Background(), client, "TEMPLATES/svc", "VIKKIS/DEV/order"))

	require.Len(t, *reqs, 2)
	require.Equal(t, "/job/VIKKIS/job/DEV/job/order/disable", (*reqs)[1].Path)
}

func TestCopyJobLeavesFolderCopyAlone(t *testing.T) {
	client, reqs := newRecordingClient(t, map[string]string{"/job/VIKKIS/job/UAT/api/json": `{"_class":"com.cloudbees.hudson.plugins.folder.Folder"}`})

	require.NoError(t, copyJob(context.Background(), client, "VIKKIS/DEV", "VIKKIS/UAT"))
	require.Len(t, *reqs, 1)
}

func TestSplitJobPath(t *testing.T) {
	folder, name := splitJobPath("a/b/c")
	require.Equal(t, "a/b", folder)
	require.Equal(t, "c", name)
	folder, name = splitJobPath("c")
	require.Equal(t, "", folder)
	require.Equal(t, "c", name)
}
