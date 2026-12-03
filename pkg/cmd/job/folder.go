package job

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/jenkins-cli/internal/jenkins"
	"github.com/avivsinai/jenkins-cli/pkg/cmd/shared"
	"github.com/avivsinai/jenkins-cli/pkg/cmdutil"
)

const folderMode = "com.cloudbees.hudson.plugins.folder.Folder"

type jobMkdirResult struct {
	Path    string   `json:"path" yaml:"path"`
	URL     string   `json:"url,omitempty" yaml:"url,omitempty"`
	Created []string `json:"created" yaml:"created"`
}

type jobCopyResult struct {
	From string `json:"from" yaml:"from"`
	Path string `json:"path" yaml:"path"`
	URL  string `json:"url,omitempty" yaml:"url,omitempty"`
}

func newJobMkdirCmd(f *cmdutil.Factory) *cobra.Command {
	var parents bool

	cmd := &cobra.Command{
		Use:   "mkdir <folderPath>",
		Short: "Create a Jenkins folder",
		Long: "Create a Jenkins folder (requires the CloudBees Folders plugin).\n\n" +
			"With --parents, missing parent folders are created too and an existing\n" +
			"folder is not an error, like `mkdir -p`.",
		Example: "  jk job mkdir platform\n" +
			"  jk job mkdir -p platform/services/dev",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := shared.ValidateOutputFlags(cmd); err != nil {
				return err
			}

			folderPath := strings.Trim(strings.TrimSpace(args[0]), "/")
			if folderPath == "" {
				return errors.New("folder path is required")
			}

			client, err := shared.JenkinsClient(cmd, f)
			if err != nil {
				return err
			}

			created, err := createFolders(cmd.Context(), client, folderPath, parents)
			if err != nil {
				return err
			}

			result := jobMkdirResult{Path: folderPath, URL: jobURL(client, folderPath), Created: created}
			return shared.PrintOutput(cmd, result, func() error {
				if len(created) == 0 {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Folder %s already exists\n", folderPath)
					return nil
				}
				for _, p := range created {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created folder %s\n", p)
				}
				return nil
			})
		},
	}

	cmd.Flags().BoolVarP(&parents, "parents", "p", false, "Create missing parent folders; no error if the folder exists")
	return cmd
}

func newJobCopyCmd(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "copy <sourceJobPath> <targetJobPath>",
		Short: "Copy a job to a new job",
		Long: "Copy a job (any type) to a new job, across folders if needed.\n\n" +
			"The target's parent folder must already exist (see `jk job mkdir -p`).\n" +
			"Jenkins holds builds of an API copy until its config is saved; jk\n" +
			"releases that hold by disabling and re-enabling the copy, keeping the\n" +
			"source job's enabled/disabled state.",
		Example: "  jk job copy platform/services/auth-relay platform/services/auth-relay-v2\n" +
			"  jk job copy TEMPLATES/java-service VIKKIS/DEV/order-service",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := shared.ValidateOutputFlags(cmd); err != nil {
				return err
			}

			from := strings.Trim(strings.TrimSpace(args[0]), "/")
			target := strings.Trim(strings.TrimSpace(args[1]), "/")
			if from == "" || target == "" {
				return errors.New("source and target job paths are required")
			}

			client, err := shared.JenkinsClient(cmd, f)
			if err != nil {
				return err
			}

			if err := copyJob(cmd.Context(), client, from, target); err != nil {
				return err
			}

			result := jobCopyResult{From: from, Path: target, URL: jobURL(client, target)}
			return shared.PrintOutput(cmd, result, func() error {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Copied %s to %s\n", from, target)
				if result.URL != "" {
					_, _ = fmt.Fprintf(cmd.OutOrStdout(), "URL: %s\n", result.URL)
				}
				return nil
			})
		},
	}

	return cmd
}

// createFolders creates folderPath, and with parents also every missing
// ancestor. It returns the paths it actually created, outermost first.
func createFolders(ctx context.Context, client *jenkins.Client, folderPath string, parents bool) ([]string, error) {
	segments := strings.Split(folderPath, "/")
	targets := []string{folderPath}
	if parents {
		targets = targets[:0]
		for i := range segments {
			targets = append(targets, strings.Join(segments[:i+1], "/"))
		}
	}

	var created []string
	for _, path := range targets {
		if parents {
			exists, err := itemExists(ctx, client, path)
			if err != nil {
				return created, err
			}
			if exists {
				continue
			}
		}
		parent, name := splitJobPath(path)
		if err := createItem(ctx, client, parent, map[string]string{"name": name, "mode": folderMode}); err != nil {
			return created, fmt.Errorf("create folder %s: %w", path, err)
		}
		created = append(created, path)
	}
	return created, nil
}

type buildableState struct {
	Buildable *bool `json:"buildable"`
	Disabled  *bool `json:"disabled"`
}

// copyJob uses createItem mode=copy. Jenkins marks API copies "hold off build
// until save", and a config.xml POST does not clear it; disable/enable does,
// so the copy is toggled back to the source's own enabled state.
func copyJob(ctx context.Context, client *jenkins.Client, from, target string) error {
	parent, name := splitJobPath(target)
	if err := createItem(ctx, client, parent, map[string]string{"name": name, "mode": "copy", "from": "/" + from}); err != nil {
		return fmt.Errorf("copy %s to %s: %w", from, target, err)
	}

	var state buildableState
	if _, err := client.Do(
		client.NewRequest().
			SetContext(ctx).
			SetQueryParam("tree", "buildable,disabled"),
		http.MethodGet,
		fmt.Sprintf("/%s/api/json", jenkins.EncodeJobPath(target)),
		&state,
	); err != nil {
		return createFollowupFailure(target, "check copied job state", err)
	}
	// Folders have no buildable state; jobs that are already buildable need nothing.
	if state.Buildable == nil || *state.Buildable || state.Disabled == nil {
		return nil
	}

	steps := []string{"disable", "enable"}
	if *state.Disabled {
		steps = []string{"disable"}
	}
	for _, step := range steps {
		resp, err := client.DoRaw(
			client.NewRequest().SetContext(ctx),
			http.MethodPost,
			fmt.Sprintf("/%s/%s", jenkins.EncodeJobPath(target), step),
			nil,
		)
		if err == nil && resp.StatusCode() >= 400 {
			err = responseStatusError(step, resp.Status(), resp.String())
		}
		if err != nil {
			return createFollowupFailure(target, "release copied job for builds", err)
		}
	}
	return nil
}

func createItem(ctx context.Context, client *jenkins.Client, folder string, params map[string]string) error {
	resp, err := client.DoRaw(
		client.NewRequest().
			SetContext(ctx).
			SetHeader("Content-Type", "application/x-www-form-urlencoded").
			SetQueryParams(params),
		http.MethodPost,
		createItemPath(folder),
		nil,
	)
	if err != nil {
		return err
	}
	if resp.StatusCode() >= 400 {
		return responseStatusError("createItem", resp.Status(), resp.String())
	}
	return nil
}

func itemExists(ctx context.Context, client *jenkins.Client, path string) (bool, error) {
	resp, err := client.DoRaw(
		client.NewRequest().
			SetContext(ctx).
			SetQueryParam("tree", "_class"),
		http.MethodGet,
		fmt.Sprintf("/%s/api/json", jenkins.EncodeJobPath(path)),
		nil,
	)
	if err != nil {
		return false, fmt.Errorf("check %s: %w", path, err)
	}
	switch {
	case resp.StatusCode() == http.StatusNotFound:
		return false, nil
	case resp.StatusCode() >= 400:
		return false, responseStatusError(fmt.Sprintf("check %s", path), resp.Status(), resp.String())
	}
	return true, nil
}

func splitJobPath(path string) (folder, name string) {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[:i], path[i+1:]
	}
	return "", path
}
