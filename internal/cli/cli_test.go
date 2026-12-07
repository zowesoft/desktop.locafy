package cli

import (
	"bytes"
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
	}
	for _, testCase := range cases {
		t.Run(strings.Join(testCase.args, " "), func(t *testing.T) {
			var seenMethod, seenPath string
			client := engine(t, func(w http.ResponseWriter, r *http.Request) {
				seenMethod, seenPath = r.Method, r.URL.Path
				w.Header().Set("Content-Type", "application/json")
				// Collection routes answer with an array; the others with an
				// object, so the human renderer sees the shape it expects.
				if r.URL.Path == "/v1/projects" || strings.HasSuffix(r.URL.Path, "/applications") || strings.HasSuffix(r.URL.Path, "/services") {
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
