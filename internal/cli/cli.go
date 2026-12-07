// Package cli is the behaviour behind the locafy command: a thin, JSON-first
// client of the engine's local API (ADR-0022). It never starts the engine; a
// missing discovery file is reported as "the engine is not running".
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"time"

	"locafy.dev/desktop/internal/api"
)

// Exit codes are part of the contract a script reads. They never change meaning
// within a major version of the CLI.
const (
	ExitOK         = 0
	ExitFailure    = 1
	ExitUsage      = 2
	ExitNotRunning = 3
	ExitRefused    = 4
)

// Client talks to one engine: the endpoint the discovery file published.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

// Dial reads the engine's discovery file and returns a client for it.
func Dial() (*Client, error) {
	published, err := api.ReadDiscovery()
	if err != nil {
		return nil, err
	}
	return &Client{
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", published.Port),
		Token:   published.Token,
		HTTP:    &http.Client{Timeout: 10 * time.Second},
	}, nil
}

// call performs one request and returns the status and body. A transport error
// is returned as-is so the caller can explain it.
func (c *Client) call(method string, path string) (int, []byte, error) {
	request, err := http.NewRequest(method, c.BaseURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Accept", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, body, nil
}

// Run dials the running engine and executes one command line.
func Run(args []string, out io.Writer, errOut io.Writer) int {
	// A command that needs no engine answers before the discovery file is
	// read, so `locafy version` works while Locafy is closed.
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(out, "locafy %s\n", api.Version)
		return ExitOK
	}

	client, err := Dial()
	if err != nil {
		fmt.Fprintf(errOut, "locafy: %v\n", err)
		return ExitNotRunning
	}
	return RunWithClient(client, args, out, errOut)
}

// RunWithClient executes one command line against a known engine. It is the
// seam a test uses; usage lives here rather than in the command's main so it
// can be exercised without a process.
func RunWithClient(client *Client, args []string, out io.Writer, errOut io.Writer) int {
	jsonOutput := false
	// --json is a flag, not a positional, so it may appear anywhere.
	kept := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--json" || arg == "-json" {
			jsonOutput = true
			continue
		}
		kept = append(kept, arg)
	}
	args = kept

	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage(out)
		return ExitOK
	}

	switch args[0] {
	case "version":
		fmt.Fprintf(out, "locafy %s\n", api.Version)
		return ExitOK
	}

	method, path, err := route(args)
	if err != nil {
		fmt.Fprintf(errOut, "locafy: %v\n", err)
		usage(errOut)
		return ExitUsage
	}

	status, body, err := client.call(method, path)
	if err != nil {
		// A port nothing is listening on is a stale discovery file, which is
		// the ordinary case after the engine was force-quit. It is reported as
		// "not running" rather than as a transport failure, because that is
		// what an operator can act on.
		if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(err.Error(), "connectex") || strings.Contains(err.Error(), "connection refused") {
			fmt.Fprintf(errOut, "locafy: the engine is not running (its discovery file names %s, but nothing is listening there)\n", client.BaseURL)
			return ExitNotRunning
		}
		fmt.Fprintf(errOut, "locafy: the engine did not answer: %v\n", err)
		return ExitNotRunning
	}
	if status < 200 || status >= 300 {
		fmt.Fprintf(errOut, "locafy: %s\n", errorMessage(status, body))
		return ExitRefused
	}
	if status == http.StatusNoContent || len(strings.TrimSpace(string(body))) == 0 {
		return ExitOK
	}

	if jsonOutput {
		fmt.Fprintln(out, strings.TrimSpace(string(body)))
		return ExitOK
	}
	if err := printHuman(args, body, out); err != nil {
		// The engine answered; only the rendering failed, so the request
		// itself succeeded.
		fmt.Fprintf(errOut, "locafy: %v\n", err)
		return ExitFailure
	}
	return ExitOK
}

// route maps the command line onto one API request.
func route(args []string) (string, string, error) {
	switch args[0] {
	case "status":
		return http.MethodGet, "/v1/health", nil
	case "projects":
		return http.MethodGet, "/v1/projects", nil
	case "project":
		if len(args) == 2 {
			return http.MethodGet, "/v1/projects/" + args[1], nil
		}
		if len(args) == 3 {
			switch args[1] {
			case "start":
				return http.MethodPost, "/v1/projects/" + args[2] + "/start", nil
			case "stop":
				return http.MethodPost, "/v1/projects/" + args[2] + "/stop", nil
			}
		}
		return "", "", fmt.Errorf("project needs an id, or start/stop and an id")
	case "apps":
		if len(args) != 2 {
			return "", "", fmt.Errorf("apps needs a project id")
		}
		return http.MethodGet, "/v1/projects/" + args[1] + "/applications", nil
	case "services":
		if len(args) != 2 {
			return "", "", fmt.Errorf("services needs a project id")
		}
		return http.MethodGet, "/v1/projects/" + args[1] + "/services", nil
	case "app", "service":
		if len(args) != 3 {
			return "", "", fmt.Errorf("%s needs start or stop and an id", args[0])
		}
		if args[1] != "start" && args[1] != "stop" {
			return "", "", fmt.Errorf("%s needs start or stop, not %q", args[0], args[1])
		}
		collection := "applications"
		if args[0] == "service" {
			collection = "services"
		}
		return http.MethodPost, "/v1/" + collection + "/" + args[2] + "/" + args[1], nil
	}
	return "", "", fmt.Errorf("unknown command %q", args[0])
}

// errorMessage turns the API's error body into one line. A shape this CLI does
// not recognise still yields something useful: the status and the raw body.
func errorMessage(status int, body []byte) string {
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err == nil && payload.Error.Message != "" {
		return fmt.Sprintf("%s (%s)", payload.Error.Message, payload.Error.Code)
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return fmt.Sprintf("the engine answered %d", status)
	}
	return fmt.Sprintf("the engine answered %d: %s", status, text)
}

// printHuman renders a response for a person reading a terminal. The JSON form
// is what a script uses, so this stays deliberately plain.
func printHuman(args []string, body []byte, out io.Writer) error {
	switch args[0] {
	case "status":
		var health struct {
			Status    string `json:"status"`
			API       string `json:"api"`
			StartedAt string `json:"startedAt"`
		}
		if err := json.Unmarshal(body, &health); err != nil {
			return err
		}
		fmt.Fprintf(out, "engine %s, api %s, started %s\n", health.Status, health.API, health.StartedAt)
		return nil
	case "projects":
		var list []struct {
			ID             string `json:"id"`
			Name           string `json:"name"`
			Status         string `json:"status"`
			LifecycleState string `json:"lifecycleState"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "no projects")
			return nil
		}
		for _, project := range list {
			state := project.LifecycleState
			if state == "" {
				state = project.Status
			}
			fmt.Fprintf(out, "%-36s  %-20s  %s\n", project.ID, project.Name, state)
		}
		return nil
	case "project":
		var project struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			RootPath string `json:"rootPath"`
			Status   string `json:"status"`
		}
		if err := json.Unmarshal(body, &project); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s  %s  %s\n%s\n", project.ID, project.Name, project.Status, project.RootPath)
		return nil
	case "apps", "services":
		var list []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Port   *int   `json:"port"`
			Error  string `json:"error"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintf(out, "no %s\n", args[0])
			return nil
		}
		for _, entry := range list {
			port := ""
			if entry.Port != nil {
				port = fmt.Sprintf(":%d", *entry.Port)
			}
			line := fmt.Sprintf("%-36s  %-24s  %s%s", entry.ID, entry.Name, entry.Status, port)
			if entry.Error != "" {
				line += "  " + entry.Error
			}
			fmt.Fprintln(out, line)
		}
		return nil
	default:
		// Lifecycle verbs return a record or a report; the JSON body is the
		// readable form for them.
		fmt.Fprintln(out, strings.TrimSpace(string(body)))
		return nil
	}
}

func usage(out io.Writer) {
	fmt.Fprint(out, `locafy - client for the Locafy engine's local API

Usage:
  locafy status                     engine health
  locafy projects                   every project
  locafy project <id>               one project
  locafy project start <id>         start a project (services, then applications)
  locafy project stop <id>          stop a project
  locafy apps <projectId>           applications in a project
  locafy app start <id>             start one application
  locafy app stop <id>              stop one application
  locafy services <projectId>       services in a project
  locafy service start <id>         start one service
  locafy service stop <id>          stop one service
  locafy version                    the API version this client speaks

Options:
  --json                            print the engine's JSON response unchanged

Exit codes:
  0 success   1 rendering or transport detail   2 usage
  3 the engine is not running   4 the engine refused the request

The engine must already be running: the client reads the port and token it
publishes and never starts it.
`)
}
