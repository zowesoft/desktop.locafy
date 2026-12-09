// Package cli is the behaviour behind the locafy command: a thin, JSON-first
// client of the engine's local API (ADR-0022). It never starts the engine; a
// missing discovery file is reported as "the engine is not running".
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"locafy.dev/desktop/internal/api"
	"locafy.dev/desktop/internal/mcp"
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
		// A scaffold start probes the tools first, which can take several
		// seconds on a cold PATH; the install itself runs after the call
		// returns, so this is not the length of an install.
		HTTP: &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// call performs one request and returns the status and body. A body that is not
// nil is sent as JSON, so a write verb carries its input the same way the API
// documents it. A transport error is returned as-is so the caller can explain
// it.
func (c *Client) call(method string, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Accept", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, answer, nil
}

// Run dials the running engine and executes one command line.
func Run(args []string, out io.Writer, errOut io.Writer) int {
	// A command that needs no engine answers before the discovery file is
	// read, so `locafy version` works while Locafy is closed.
	if len(args) == 1 && args[0] == "version" {
		fmt.Fprintf(out, "locafy %s\n", api.Version)
		return ExitOK
	}

	// The MCP server owns stdout for the whole session, so it is started before
	// the discovery file is read and before any human rendering happens.
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(args[1:], out, errOut)
	}

	client, err := Dial()
	if err != nil {
		fmt.Fprintf(errOut, "locafy: %v\n", err)
		return ExitNotRunning
	}
	return RunWithClient(client, args, out, errOut)
}

// runMCP starts the stdio server. Its messages go to out unchanged; every
// problem is reported on the error stream, because a log line on stdout would
// corrupt the protocol.
func runMCP(args []string, out io.Writer, errOut io.Writer) int {
	allowWrites := false
	for _, arg := range args {
		switch arg {
		case "--allow-writes":
			allowWrites = true
		case "--json":
			// The stream is JSON already; accepted so a wrapper can pass it.
		default:
			fmt.Fprintf(errOut, "locafy: mcp does not take %q\n", arg)
			return ExitUsage
		}
	}
	if err := mcp.Serve(allowWrites, os.Stdin, out); err != nil {
		fmt.Fprintf(errOut, "locafy mcp: %v\n", err)
		return ExitFailure
	}
	return ExitOK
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

	request, err := route(args)
	if err != nil {
		fmt.Fprintf(errOut, "locafy: %v\n", err)
		usage(errOut)
		return ExitUsage
	}

	status, body, err := client.call(request.method, request.path, request.body)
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

// request is one API call: where to send it and what to carry.
type request struct {
	method string
	path   string
	body   any
}

// options separates the positional arguments from the --name value pairs a
// command accepts. An unknown flag is a usage error, so a misspelt option is
// reported rather than ignored.
func options(args []string, names ...string) ([]string, map[string]string, error) {
	known := make(map[string]bool, len(names))
	for _, name := range names {
		known[name] = true
	}
	values := map[string]string{}
	positional := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "--") {
			positional = append(positional, arg)
			continue
		}
		key := strings.TrimPrefix(arg, "--")
		if !known[key] {
			return nil, nil, fmt.Errorf("unknown option --%s", key)
		}
		if index+1 >= len(args) {
			return nil, nil, fmt.Errorf("--%s needs a value", key)
		}
		index++
		values[key] = args[index]
	}
	return positional, values, nil
}

// route maps the command line onto one API request.
func route(args []string) (request, error) {
	fail := func(format string, values ...any) (request, error) {
		return request{}, fmt.Errorf(format, values...)
	}

	switch args[0] {
	case "status":
		return request{http.MethodGet, "/v1/health", nil}, nil
	case "projects":
		return request{http.MethodGet, "/v1/projects", nil}, nil
	case "project":
		if len(args) >= 2 && (args[1] == "create" || args[1] == "import") {
			positional, values, err := options(args[2:], "path", "kind")
			if err != nil {
				return request{}, err
			}
			if args[1] == "import" {
				if len(positional) != 1 {
					return fail("project import needs one folder")
				}
				body := map[string]any{"path": positional[0], "kind": "linked"}
				return request{http.MethodPost, "/v1/projects", body}, nil
			}
			if len(positional) != 1 {
				return fail("project create needs a name")
			}
			body := map[string]any{"name": positional[0]}
			if path, ok := values["path"]; ok {
				body["path"] = path
			}
			if kind, ok := values["kind"]; ok {
				body["kind"] = kind
			}
			return request{http.MethodPost, "/v1/projects", body}, nil
		}
		if len(args) == 2 {
			return request{http.MethodGet, "/v1/projects/" + args[1], nil}, nil
		}
		if len(args) == 3 {
			switch args[1] {
			case "start", "stop", "restart":
				return request{http.MethodPost, "/v1/projects/" + args[2] + "/" + args[1], nil}, nil
			}
		}
		return fail("project needs an id, create/import, or start/stop/restart and an id")
	case "logs":
		positional, values, err := options(args[1:], "app", "lines")
		if err != nil {
			return request{}, err
		}
		if len(positional) != 1 {
			return fail("logs needs a project id")
		}
		query := url.Values{}
		if app, ok := values["app"]; ok {
			query.Set("application", app)
		}
		if lines, ok := values["lines"]; ok {
			query.Set("lines", lines)
		}
		path := "/v1/projects/" + positional[0] + "/logs"
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		return request{http.MethodGet, path, nil}, nil
	case "apps":
		if len(args) != 2 {
			return fail("apps needs a project id")
		}
		return request{http.MethodGet, "/v1/projects/" + args[1] + "/applications", nil}, nil
	case "services":
		if len(args) != 2 {
			return fail("services needs a project id")
		}
		return request{http.MethodGet, "/v1/projects/" + args[1] + "/services", nil}, nil
	case "domains":
		if len(args) != 2 {
			return fail("domains needs a project id")
		}
		return request{http.MethodGet, "/v1/projects/" + args[1] + "/domains", nil}, nil
	case "scaffold":
		return scaffoldRoute(args)
	case "domain":
		switch {
		case len(args) == 5 && args[1] == "add":
			body := map[string]any{"applicationId": args[3], "hostname": args[4]}
			return request{http.MethodPost, "/v1/projects/" + args[2] + "/domains", body}, nil
		case len(args) == 3 && args[1] == "rm":
			return request{http.MethodDelete, "/v1/domains/" + url.PathEscape(args[2]), nil}, nil
		}
		return fail("domain needs add, a project id, an application id and a hostname, or rm and a hostname")
	case "app":
		if len(args) >= 2 && args[1] == "add" {
			positional, values, err := options(args[2:], "name", "dir", "command", "language")
			if err != nil {
				return request{}, err
			}
			if len(positional) != 1 {
				return fail("app add needs a project id")
			}
			directory, ok := values["dir"]
			if !ok || directory == "" {
				return fail("app add needs --dir")
			}
			body := map[string]any{"directory": directory}
			for flag, field := range map[string]string{
				"name": "name", "command": "startCommand", "language": "language",
			} {
				if value, ok := values[flag]; ok {
					body[field] = value
				}
			}
			return request{http.MethodPost, "/v1/projects/" + positional[0] + "/applications", body}, nil
		}
		return lifecycle(args, "applications")
	case "service":
		return lifecycle(args, "services")
	}
	return fail("unknown command %q", args[0])
}

// scaffoldRoute maps the scaffold command's flags onto one request. Options and
// tools repeat, so they are collected rather than overwritten.
func scaffoldRoute(args []string) (request, error) {
	positional := make([]string, 0, 2)
	values := map[string]string{}
	options := map[string]string{}
	tools := map[string]string{}

	for index := 1; index < len(args); index++ {
		arg := args[index]
		if !strings.HasPrefix(arg, "--") {
			positional = append(positional, arg)
			continue
		}
		key := strings.TrimPrefix(arg, "--")
		if index+1 >= len(args) {
			return request{}, fmt.Errorf("--%s needs a value", key)
		}
		index++
		value := args[index]
		switch key {
		case "dir", "name":
			values[key] = value
		case "option", "tool":
			name, choice, ok := strings.Cut(value, "=")
			if !ok || name == "" {
				return request{}, fmt.Errorf("--%s needs name=value, not %q", key, value)
			}
			if key == "option" {
				options[name] = choice
			} else {
				tools[name] = choice
			}
		default:
			return request{}, fmt.Errorf("unknown option --%s", key)
		}
	}

	switch {
	case len(positional) == 0:
		return request{http.MethodGet, "/v1/scaffolds/recipes", nil}, nil
	case len(positional) == 2 && positional[0] == "status":
		return request{http.MethodGet, "/v1/scaffolds/" + url.PathEscape(positional[1]), nil}, nil
	case len(positional) == 2 && (positional[0] == "cancel" || positional[0] == "discard"):
		return request{http.MethodPost, "/v1/scaffolds/" + url.PathEscape(positional[1]) + "/" + positional[0], nil}, nil
	case len(positional) == 1:
		// `scaffold <recipe> --dir <path>` puts a new project at that folder;
		// --name puts it in the workspace under that name.
		if values["dir"] != "" && values["name"] == "" {
			values["name"] = filepath.Base(filepath.Clean(values["dir"]))
		}
		if values["name"] == "" {
			return request{}, fmt.Errorf("scaffold needs a project id and a recipe, or --dir for a new project")
		}
		body := map[string]any{"recipe": positional[0], "name": values["name"]}
		if values["dir"] != "" {
			body["path"] = values["dir"]
		}
		if len(options) > 0 {
			body["options"] = options
		}
		if len(tools) > 0 {
			body["tools"] = tools
		}
		return request{http.MethodPost, "/v1/scaffolds", body}, nil
	case len(positional) == 2:
		if values["dir"] == "" {
			return request{}, fmt.Errorf("scaffold needs --dir for the folder the framework is written into")
		}
		body := map[string]any{"recipe": positional[1], "directory": values["dir"]}
		if len(options) > 0 {
			body["options"] = options
		}
		if len(tools) > 0 {
			body["tools"] = tools
		}
		return request{http.MethodPost, "/v1/projects/" + positional[0] + "/scaffolds", body}, nil
	}
	return request{}, fmt.Errorf("scaffold takes a recipe, a project id and a recipe, or status and a job id")
}

// lifecycle maps `<noun> start|stop|restart <id>` onto its route.
func lifecycle(args []string, collection string) (request, error) {
	if len(args) != 3 {
		return request{}, fmt.Errorf("%s needs start, stop or restart and an id", args[0])
	}
	switch args[1] {
	case "start", "stop", "restart":
		return request{http.MethodPost, "/v1/" + collection + "/" + args[2] + "/" + args[1], nil}, nil
	}
	return request{}, fmt.Errorf("%s needs start, stop or restart, not %q", args[0], args[1])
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
			Proxy     *struct {
				Running      bool   `json:"running"`
				HTTPAddress  string `json:"httpAddress"`
				HTTPSAddress string `json:"httpsAddress"`
				Routes       int    `json:"routes"`
				Error        string `json:"error"`
			} `json:"proxy"`
		}
		if err := json.Unmarshal(body, &health); err != nil {
			return err
		}
		fmt.Fprintf(out, "engine %s, api %s, started %s\n", health.Status, health.API, health.StartedAt)
		switch proxy := health.Proxy; {
		case proxy == nil:
			return nil
		case !proxy.Running:
			fmt.Fprintln(out, "proxy stopped")
			if proxy.Error != "" {
				fmt.Fprintf(out, "  %s\n", proxy.Error)
			}
		default:
			addresses := proxy.HTTPAddress
			if proxy.HTTPSAddress != "" {
				addresses += " and " + proxy.HTTPSAddress
			}
			fmt.Fprintf(out, "proxy running on %s, %d route(s)\n", addresses, proxy.Routes)
			if proxy.Error != "" {
				fmt.Fprintf(out, "  %s\n", proxy.Error)
			}
		}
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
		// Only `project <id>` answers with a project; start, stop and restart
		// answer with a report, which the default rendering prints.
		if len(args) != 2 {
			fmt.Fprintln(out, strings.TrimSpace(string(body)))
			return nil
		}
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
	case "scaffold":
		// No argument lists the recipes; `scaffold status <id>` reads one run;
		// a start prints the job body, like the other write verbs.
		if len(args) == 1 {
			var list []struct {
				ID        string `json:"id"`
				Label     string `json:"label"`
				Language  string `json:"language"`
				Framework string `json:"framework"`
			}
			if err := json.Unmarshal(body, &list); err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Fprintln(out, "no recipes")
				return nil
			}
			for _, recipe := range list {
				fmt.Fprintf(out, "%-14s  %-24s  %s\n", recipe.ID, recipe.Label, recipe.Language)
			}
			return nil
		}
		if len(args) == 3 && args[1] == "cancel" {
			var job struct {
				ID       string `json:"id"`
				RecipeID string `json:"recipeId"`
				Status   string `json:"status"`
			}
			if err := json.Unmarshal(body, &job); err != nil {
				return err
			}
			fmt.Fprintf(out, "%s  %s  %s\n", job.ID, job.RecipeID, job.Status)
			return nil
		}
		if len(args) == 3 && args[1] == "status" {
			var job struct {
				ID         string   `json:"id"`
				RecipeID   string   `json:"recipeId"`
				TargetPath string   `json:"targetPath"`
				Status     string   `json:"status"`
				Error      string   `json:"error"`
				Lines      []string `json:"lines"`
			}
			if err := json.Unmarshal(body, &job); err != nil {
				return err
			}
			fmt.Fprintf(out, "%s  %s  %s\n%s\n", job.ID, job.RecipeID, job.Status, job.TargetPath)
			if job.Error != "" {
				fmt.Fprintf(out, "error: %s\n", job.Error)
			}
			for _, line := range job.Lines {
				fmt.Fprintln(out, line)
			}
			return nil
		}
		fmt.Fprintln(out, strings.TrimSpace(string(body)))
		return nil
	case "domains":
		var list []struct {
			ID              string `json:"id"`
			Hostname        string `json:"hostname"`
			ApplicationName string `json:"applicationName"`
			Port            *int   `json:"port"`
		}
		if err := json.Unmarshal(body, &list); err != nil {
			return err
		}
		if len(list) == 0 {
			fmt.Fprintln(out, "no domains")
			return nil
		}
		for _, domain := range list {
			port := ""
			if domain.Port != nil {
				port = fmt.Sprintf(":%d", *domain.Port)
			}
			fmt.Fprintf(out, "%-40s  %-24s  %s%s\n", domain.Hostname, domain.ApplicationName, domain.ID, port)
		}
		return nil
	case "logs":
		var view struct {
			Entries []struct {
				Time   string `json:"time"`
				Source string `json:"source"`
				Level  string `json:"level"`
				Line   string `json:"line"`
			} `json:"entries"`
		}
		if err := json.Unmarshal(body, &view); err != nil {
			return err
		}
		if len(view.Entries) == 0 {
			fmt.Fprintln(out, "no output")
			return nil
		}
		for _, entry := range view.Entries {
			fmt.Fprintf(out, "%s  %-10s  %-5s  %s\n", entry.Time, entry.Source, entry.Level, entry.Line)
		}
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
  locafy project create <name>      create a managed project
            [--path <dir>] [--kind managed|linked]
  locafy project import <dir>       import an existing folder as a linked project
  locafy project start <id>         start a project (services, then applications)
  locafy project stop <id>          stop a project
  locafy project restart <id>       stop and start it again
  locafy apps <projectId>           applications in a project
  locafy app add <projectId> --dir <dir> [--name <name>] [--command <cmd>]
                                    record an application
  locafy app start|stop|restart <id>
  locafy services <projectId>       services in a project
  locafy service start|stop|restart <id>
  locafy domains <projectId>        local hostnames of a project
  locafy domain add <projectId> <applicationId> <hostname>
  locafy domain rm <hostname>       release a hostname
  locafy scaffold                   the framework recipes
  locafy scaffold <projectId> <recipe> --dir <dir>
                                    scaffold an application into a project
                                    [--option key=value] [--tool name=path]
  locafy scaffold <recipe> --dir <path>
                                    scaffold a new project at that folder
  locafy scaffold <recipe> --name <name>
                                    scaffold a new managed project
  locafy scaffold status <jobId>    one scaffold run and its output
  locafy scaffold cancel <jobId>    stop a running scaffold
  locafy scaffold discard <jobId>   remove a failed scaffold's own folder
  locafy mcp [--allow-writes]       MCP server on stdio, read-only by default
  locafy logs <projectId> [--app <id>] [--lines <n>]
                                    recent output of a project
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
