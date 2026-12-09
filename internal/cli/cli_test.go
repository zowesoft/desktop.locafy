package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// engine stands in for the API: it checks the token and records the route the
// command line produced.
func engine(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"the request carried no valid bearer token"}}`))
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return &Client{BaseURL: server.URL, Token: "test-token", HTTP: server.Client()}
}

func TestRoutesReachTheApiTheyName(t *testing.T) {
	cases := []struct {
		args   []string
		method string
		path   string
	}{
		{[]string{"status"}, http.MethodGet, "/v1/health"},
		{[]string{"projects"}, http.MethodGet, "/v1/projects"},
		{[]string{"project", "p1"}, http.MethodGet, "/v1/projects/p1"},
		{[]string{"project", "start", "p1"}, http.MethodPost, "/v1/projects/p1/start"},
		{[]string{"project", "stop", "p1"}, http.MethodPost, "/v1/projects/p1/stop"},
		{[]string{"apps", "p1"}, http.MethodGet, "/v1/projects/p1/applications"},
		{[]string{"services", "p1"}, http.MethodGet, "/v1/projects/p1/services"},
		{[]string{"app", "start", "a1"}, http.MethodPost, "/v1/applications/a1/start"},
		{[]string{"app", "stop", "a1"}, http.MethodPost, "/v1/applications/a1/stop"},
		{[]string{"service", "start", "s1"}, http.MethodPost, "/v1/services/s1/start"},
		{[]string{"service", "stop", "s1"}, http.MethodPost, "/v1/services/s1/stop"},
		{[]string{"project", "restart", "p1"}, http.MethodPost, "/v1/projects/p1/restart"},
		{[]string{"app", "restart", "a1"}, http.MethodPost, "/v1/applications/a1/restart"},
		{[]string{"service", "restart", "s1"}, http.MethodPost, "/v1/services/s1/restart"},
		{[]string{"logs", "p1"}, http.MethodGet, "/v1/projects/p1/logs"},
		{[]string{"logs", "p1", "--app", "a1", "--lines", "5"}, http.MethodGet, "/v1/projects/p1/logs"},
		{[]string{"project", "create", "Demo"}, http.MethodPost, "/v1/projects"},
		{[]string{"project", "import", "/tmp/site"}, http.MethodPost, "/v1/projects"},
		{[]string{"app", "add", "p1", "--dir", "web"}, http.MethodPost, "/v1/projects/p1/applications"},
		{[]string{"domains", "p1"}, http.MethodGet, "/v1/projects/p1/domains"},
		{[]string{"domain", "add", "p1", "a1", "api.demo.test"}, http.MethodPost, "/v1/projects/p1/domains"},
		{[]string{"domain", "rm", "api.demo.test"}, http.MethodDelete, "/v1/domains/api.demo.test"},
		{[]string{"scaffold"}, http.MethodGet, "/v1/scaffolds/recipes"},
		{[]string{"scaffold", "status", "j1"}, http.MethodGet, "/v1/scaffolds/j1"},
		{[]string{"scaffold", "cancel", "j1"}, http.MethodPost, "/v1/scaffolds/j1/cancel"},
		{[]string{"scaffold", "discard", "j1"}, http.MethodPost, "/v1/scaffolds/j1/discard"},
		{[]string{"scaffold", "laravel", "--name", "Demo"}, http.MethodPost, "/v1/scaffolds"},
		{[]string{"scaffold", "django", "--dir", "demo-app"}, http.MethodPost, "/v1/scaffolds"},
		{[]string{"scaffold", "p1", "laravel", "--dir", "web"}, http.MethodPost, "/v1/projects/p1/scaffolds"},
	}
	for _, testCase := range cases {
		t.Run(strings.Join(testCase.args, " "), func(t *testing.T) {
			var seenMethod, seenPath string
			client := engine(t, func(w http.ResponseWriter, r *http.Request) {
				seenMethod, seenPath = r.Method, r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				// Collection reads answer with an array; the others with an
				// object, so the human renderer sees the shape it expects.
				if r.Method == http.MethodGet && (r.URL.Path == "/v1/projects" || r.URL.Path == "/v1/scaffolds/recipes" || strings.HasSuffix(r.URL.Path, "/applications") || strings.HasSuffix(r.URL.Path, "/services") || strings.HasSuffix(r.URL.Path, "/domains")) {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				_, _ = w.Write([]byte(`{}`))
			})
			var out, errOut bytes.Buffer
			if code := RunWithClient(client, testCase.args, &out, &errOut); code != ExitOK {
				t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
			}
			if seenMethod != testCase.method || seenPath != testCase.path {
				t.Fatalf("called %s %s, want %s %s", seenMethod, seenPath, testCase.method, testCase.path)
			}
		})
	}
}

// The write verbs carry their input in the body, with the field names the API
// documents, so a script and the window create the same record.
func TestWriteVerbsSendTheirJSONBodies(t *testing.T) {
	cases := []struct {
		args   []string
		fields map[string]string
	}{
		{[]string{"project", "create", "Demo"}, map[string]string{"name": "Demo"}},
		{[]string{"project", "create", "Demo", "--path", "/tmp/demo", "--kind", "linked"}, map[string]string{"name": "Demo", "path": "/tmp/demo", "kind": "linked"}},
		{[]string{"project", "import", "/tmp/site"}, map[string]string{"path": "/tmp/site", "kind": "linked"}},
		{[]string{"app", "add", "p1", "--name", "Web", "--dir", "web", "--command", "npm run dev"},
			map[string]string{"name": "Web", "directory": "web", "startCommand": "npm run dev"}},
		{[]string{"domain", "add", "p1", "a1", "api.demo.test"},
			map[string]string{"applicationId": "a1", "hostname": "api.demo.test"}},
	}
	for _, testCase := range cases {
		t.Run(strings.Join(testCase.args, " "), func(t *testing.T) {
			var seen map[string]any
			client := engine(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("content type = %q, want application/json", r.Header.Get("Content-Type"))
				}
				if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
					t.Errorf("decode body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			})
			var out, errOut bytes.Buffer
			if code := RunWithClient(client, testCase.args, &out, &errOut); code != ExitOK {
				t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
			}
			for field, want := range testCase.fields {
				if got, _ := seen[field].(string); got != want {
					t.Fatalf("body[%q] = %q, want %q (body = %v)", field, got, want, seen)
				}
			}
		})
	}
}

// A scaffold run carries the recipe, the folder and every option and tool the
// operator named; the repeatable flags must not overwrite each other.
func TestScaffoldSendsItsRecipeFolderAndOptions(t *testing.T) {
	var seen map[string]any
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&seen); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"id":"j1","status":"running"}`))
	})
	var out, errOut bytes.Buffer
	args := []string{"scaffold", "p1", "laravel", "--dir", "web",
		"--option", "starterKit=react", "--option", "database=sqlite", "--tool", "node=/usr/bin/node"}
	if code := RunWithClient(client, args, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if seen["recipe"] != "laravel" || seen["directory"] != "web" {
		t.Fatalf("body = %v, want the recipe and the folder", seen)
	}
	options, _ := seen["options"].(map[string]any)
	if options["starterKit"] != "react" || options["database"] != "sqlite" {
		t.Fatalf("options = %v, want both choices", options)
	}
	tools, _ := seen["tools"].(map[string]any)
	if tools["node"] != "/usr/bin/node" {
		t.Fatalf("tools = %v, want the named path", tools)
	}

	seen = nil
	if code := RunWithClient(client, []string{"scaffold", "laravel", "--name", "Demo"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if seen["name"] != "Demo" || seen["recipe"] != "laravel" {
		t.Fatalf("body = %v, want the name and the recipe", seen)
	}

	// `scaffold <recipe> --dir <path>` names the folder as the destination and
	// the project after the folder.
	seen = nil
	if code := RunWithClient(client, []string{"scaffold", "django", "--dir", "/tmp/work/my-app"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if seen["path"] != "/tmp/work/my-app" || seen["name"] != "my-app" || seen["recipe"] != "django" {
		t.Fatalf("body = %v, want the path, the folder's name and the recipe", seen)
	}
}

func TestStatusNamesTheProxy(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","api":"v1","startedAt":"2026-12-09T10:00:00Z",
			"proxy":{"running":true,"httpAddress":"127.0.0.1:80","httpsAddress":"127.0.0.1:443","routes":2,"error":""}}`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"status"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	for _, want := range []string{"127.0.0.1:80", "127.0.0.1:443", "2 route(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}

	client = engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","api":"v1","startedAt":"2026-12-09T10:00:00Z",
			"proxy":{"running":false,"error":"no local port could be bound"}}`))
	})
	out.Reset()
	if code := RunWithClient(client, []string{"status"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "proxy stopped") || !strings.Contains(out.String(), "no local port could be bound") {
		t.Fatalf("output = %q, want the stopped proxy and its reason", out.String())
	}
}

// --json is the documented interface, so the proxy object must arrive in the
// same shape the API sends, not reformatted into the human lines.
func TestStatusJsonKeepsTheProxyObject(t *testing.T) {
	body := `{"status":"ok","api":"v1","startedAt":"2026-12-09T10:00:00Z","proxy":{"running":true,"httpAddress":"127.0.0.1:80","httpsAddress":"127.0.0.1:443","routes":2,"error":""}}`
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"status", "--json"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != body {
		t.Fatalf("output = %q, want the engine's body unchanged", out.String())
	}
}

// Cancelling answers with the job in its new state; discarding answers 204 and
// prints nothing, like the other removals.
func TestScaffoldCancelAndDiscardRender(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/discard") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"id":"j1","recipeId":"django","status":"cancelled"}`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"scaffold", "cancel", "j1"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "j1") || !strings.Contains(out.String(), "cancelled") {
		t.Fatalf("output = %q, want the job's id and its new state", out.String())
	}

	out.Reset()
	if code := RunWithClient(client, []string{"scaffold", "discard", "j1"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Fatalf("output = %q, want nothing for a removal", out.String())
	}
}

func TestScaffoldListsRecipesAndShowsAJob(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/recipes") {
			_, _ = w.Write([]byte(`[{"id":"laravel","label":"Laravel","language":"PHP"}]`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"j1","recipeId":"laravel","status":"failed","targetPath":"/tmp/demo/web",
			"error":"a required tool is not installed: Composer","lines":["composer create-project"]}`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"scaffold"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "laravel") || !strings.Contains(out.String(), "Laravel") {
		t.Fatalf("output = %q, want the recipe and its label", out.String())
	}

	out.Reset()
	if code := RunWithClient(client, []string{"scaffold", "status", "j1"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	for _, want := range []string{"j1", "failed", "/tmp/demo/web", "not installed", "composer create-project"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}
}

func TestDomainsPrintOneLinePerHostname(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"d1","hostname":"api.demo.test","applicationName":"Web","port":3000}]`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"domains", "p1"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	for _, want := range []string{"api.demo.test", "Web", ":3000"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}
}

func TestLogsPrintsTheCapturedLines(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("application") != "a1" || r.URL.Query().Get("lines") != "2" {
			t.Errorf("query = %q, want the application and the line count", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"projectId":"p1","entries":[
			{"time":"2026-12-09T10:00:00.000Z","source":"web","level":"info","line":"listening on 3000"},
			{"time":"2026-12-09T10:00:01.000Z","source":"web","level":"error","line":"boom"}]}`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"logs", "p1", "--app", "a1", "--lines", "2"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if got := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; got != 2 {
		t.Fatalf("printed %d lines, want one per entry: %q", got, out.String())
	}
	for _, want := range []string{"listening on 3000", "boom", "web", "error"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output = %q, want %q", out.String(), want)
		}
	}
}

func TestAnUnknownOptionIsAUsageError(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the engine was called for a usage error")
	})
	cases := [][]string{
		{"logs", "p1", "--apps", "a1"},
		{"logs", "p1", "--app"},
		{"app", "add", "p1"},
		{"project", "import"},
		{"domain", "add", "p1", "a1"},
		{"domain", "rm"},
		{"domain", "frobnicate", "p1"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		if code := RunWithClient(client, args, &out, &errOut); code != ExitUsage {
			t.Fatalf("%v: exit = %d, want %d", args, code, ExitUsage)
		}
		if !strings.Contains(errOut.String(), "locafy - client") {
			t.Fatalf("%v: stderr = %q, want the usage text", args, errOut.String())
		}
	}
}

// A project lifecycle verb answers with a report, not a project, so the report
// is what prints. Rendering it as a project record left a line of blanks before.
func TestAProjectLifecyclePrintsTheReport(t *testing.T) {
	body := `{"projectID":"p1","stopped":["web"]}`
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"project", "stop", "p1"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != body {
		t.Fatalf("output = %q, want the report body", out.String())
	}
}

func TestProjectsPrintsOneLinePerProject(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"p1","name":"Demo","status":"stopped","lifecycleState":"stopped"},{"id":"p2","name":"Site","status":"running","lifecycleState":"running"}]`))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"projects"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if got := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; got != 2 {
		t.Fatalf("printed %d lines, want one per project: %q", got, out.String())
	}
	if !strings.Contains(out.String(), "Demo") || !strings.Contains(out.String(), "running") {
		t.Fatalf("output = %q, want the names and states", out.String())
	}
}

func TestJsonPrintsTheEnginesAnswerUnchanged(t *testing.T) {
	body := `{"projectID":"p1","started":["web"],"failed":[]}`
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"project", "start", "p1", "--json"}, &out, &errOut); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != body {
		t.Fatalf("output = %q, want the body unchanged", out.String())
	}
}

func TestARefusalAndAUsageErrorHaveTheirOwnExitCodes(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"refused","message":"a project start or stop is already in progress"}}`))
	})
	var out, errOut bytes.Buffer
	code := RunWithClient(client, []string{"project", "start", "p1"}, &out, &errOut)
	if code != ExitRefused {
		t.Fatalf("exit = %d, want %d for a refusal", code, ExitRefused)
	}
	if !strings.Contains(errOut.String(), "already in progress") || !strings.Contains(errOut.String(), "refused") {
		t.Fatalf("stderr = %q, want the engine's message and code", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := RunWithClient(client, []string{"project"}, &out, &errOut); code != ExitUsage {
		t.Fatalf("exit = %d, want %d for a usage error", code, ExitUsage)
	}
	if !strings.Contains(errOut.String(), "locafy - client") {
		t.Fatalf("stderr = %q, want the usage text", errOut.String())
	}

	out.Reset()
	errOut.Reset()
	if code := RunWithClient(client, []string{"frobnicate"}, &out, &errOut); code != ExitUsage {
		t.Fatalf("exit = %d, want %d for an unknown command", code, ExitUsage)
	}
}

func TestAnUnauthorisedAnswerIsARefusal(t *testing.T) {
	client := engine(t, func(w http.ResponseWriter, r *http.Request) {})
	client.Token = "stale"
	var out, errOut bytes.Buffer
	if code := RunWithClient(client, []string{"status"}, &out, &errOut); code != ExitRefused {
		t.Fatalf("exit = %d, want %d", code, ExitRefused)
	}
	if !strings.Contains(errOut.String(), "unauthorized") {
		t.Fatalf("stderr = %q, want the token refusal", errOut.String())
	}
}
