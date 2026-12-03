package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/jenkins-cli/pkg/cmd/shared"
	"github.com/avivsinai/jenkins-cli/pkg/cmdutil"
)

type apiOptions struct {
	Method  string
	Input   string
	Fields  []string
	Headers []string
}

func NewCmdAPI(f *cmdutil.Factory) *cobra.Command {
	opts := apiOptions{}

	cmd := &cobra.Command{
		Use:   "api <path>",
		Short: "Make an authenticated Jenkins HTTP request",
		Long: "Make an authenticated HTTP request to the Jenkins controller of the\n" +
			"active context and print the raw response body.\n\n" +
			"Like `gh api`: the path is relative to the controller URL, CSRF crumbs\n" +
			"are added automatically, and the method defaults to GET, or POST when\n" +
			"--input or --field is given. --field values are sent as query parameters.\n" +
			"A body from --input is sent as application/xml (UTF-8) when it starts with '<',\n" +
			"otherwise as application/json; override with --header.\n\n" +
			"Use it for endpoints jk has no dedicated command for.",
		Example: "  jk api /whoAmI/api/json\n" +
			"  jk api '/job/platform/api/json?tree=jobs[name]'\n" +
			"  jk api -X POST /job/platform/job/old-job/doDelete\n" +
			"  jk api /job/platform/createItem -F name=svc --input svc.config.xml",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := strings.TrimSpace(args[0])
			if !strings.HasPrefix(path, "/") {
				path = "/" + path
			}

			req, err := buildRequest(cmd, opts)
			if err != nil {
				return err
			}

			client, err := shared.JenkinsClient(cmd, f)
			if err != nil {
				return err
			}

			method := strings.ToUpper(opts.Method)
			if method == "" {
				method = http.MethodGet
				if opts.Input != "" || len(opts.Fields) > 0 {
					method = http.MethodPost
				}
			}

			r := client.NewRequest().SetContext(cmd.Context())
			for k, v := range req.headers {
				r.SetHeader(k, v)
			}
			for k, v := range req.query {
				r.SetQueryParam(k, v)
			}
			if req.body != nil {
				r.SetBody(req.body)
			}

			resp, err := client.DoRaw(r, method, path, nil)
			if err != nil {
				return err
			}

			_, _ = cmd.OutOrStdout().Write(resp.Body())
			if resp.StatusCode() >= 400 {
				return shared.NewExitError(1, fmt.Sprintf("%s %s: %s", method, path, resp.Status()))
			}
			return nil
		},
	}

	cmd.Flags().StringVarP(&opts.Method, "method", "X", "", "HTTP method (default GET, or POST with --input/--field)")
	cmd.Flags().StringVar(&opts.Input, "input", "", "File to send as the request body (use - for stdin)")
	cmd.Flags().StringArrayVarP(&opts.Fields, "field", "F", nil, "Add a key=value query parameter (repeatable)")
	cmd.Flags().StringArrayVarP(&opts.Headers, "header", "H", nil, "Add a 'Key: value' request header (repeatable)")

	return cmd
}

type apiRequest struct {
	headers map[string]string
	query   map[string]string
	body    []byte
}

func buildRequest(cmd *cobra.Command, opts apiOptions) (*apiRequest, error) {
	req := &apiRequest{headers: map[string]string{}, query: map[string]string{}}

	for _, field := range opts.Fields {
		key, value, ok := strings.Cut(field, "=")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("invalid --field %q, expected key=value", field)
		}
		req.query[strings.TrimSpace(key)] = value
	}

	if opts.Input != "" {
		var (
			data []byte
			err  error
		)
		if opts.Input == "-" {
			data, err = io.ReadAll(cmd.InOrStdin())
		} else {
			data, err = os.ReadFile(opts.Input)
		}
		if err != nil {
			return nil, fmt.Errorf("read --input: %w", err)
		}
		req.body = data
		if strings.HasPrefix(strings.TrimSpace(string(data)), "<") {
			req.headers["Content-Type"] = "application/xml; charset=utf-8"
		} else {
			req.headers["Content-Type"] = "application/json"
		}
	}

	for _, header := range opts.Headers {
		key, value, ok := strings.Cut(header, ":")
		if !ok || strings.TrimSpace(key) == "" {
			return nil, errors.New("invalid --header, expected 'Key: value'")
		}
		req.headers[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}

	return req, nil
}
