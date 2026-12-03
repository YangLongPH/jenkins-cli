package api

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func TestBuildRequestFieldsAndXMLBody(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader("  <project/>"))

	req, err := buildRequest(cmd, apiOptions{Input: "-", Fields: []string{"name=svc", "mode=copy"}})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"name": "svc", "mode": "copy"}, req.query)
	require.Equal(t, "application/xml; charset=utf-8", req.headers["Content-Type"])
	require.Equal(t, "  <project/>", string(req.body))
}

func TestBuildRequestHeaderOverridesContentType(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(`{"a":1}`))

	req, err := buildRequest(cmd, apiOptions{Input: "-", Headers: []string{"Content-Type: text/plain"}})
	require.NoError(t, err)
	require.Equal(t, "text/plain", req.headers["Content-Type"])
}

func TestBuildRequestRejectsBadField(t *testing.T) {
	_, err := buildRequest(&cobra.Command{}, apiOptions{Fields: []string{"novalue"}})
	require.ErrorContains(t, err, "expected key=value")
}
