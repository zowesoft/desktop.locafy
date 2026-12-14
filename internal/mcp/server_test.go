package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// engine stands in for the running API: it checks the token and the actor
// header, and records the last request it answered.
func engine(t *testing.T, handler http.HandlerFunc) (*Client, *string, *string) {
	t.Helper()
	seenPath := new(string)
	seenActor := new(string)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"the request carried no valid bearer token"}}`))
			return
		}
		*seenPath = r.URL.RequestURI()
		*seenActor = r.Header.Get(ActorHeader)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return &Client{BaseURL: server.URL, Token: "test-token", HTTP: server.Client()}, seenPath, seenActor
}

// session feeds newline-delimited requests to a server and returns the answered
// lines, keyed by the request id.
func session(t *testing.T, allowWrites bool, client *Client, messages ...string) map[string]map[string]any {
	t.Helper()
	var out bytes.Buffer
	input := strings.NewReader(strings.Join(messages, "\n") + "\n")
	if err := ServeWithClient(allowWrites, input, &out, func() (*Client, error) { return client, nil }); err != nil {
		t.Fatalf("serve: %v", err)
	}
	answers := map[string]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var answer map[string]any
		if err := json.Unmarshal([]byte(line), &answer); err != nil {
			t.Fatalf("answer %q is not JSON: %v", line, err)
		}
		if id, ok := answer["id"].(string); ok {
			answers[id] = answer
		}
	}
	return answers
}

func initializeRequest() string {
	return `{"jsonrpc":"2.0","id":"1","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
}

func TestInitializeAndNotifications(t *testing.T) {
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {})
	// The initialized notification has no id, so the server must answer only
	// the initialize request.
	answers := session(t, false, client, initializeRequest(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if len(answers) != 1 {
		t.Fatalf("answers = %v, want one for initialize", answers)
	}
	result, _ := answers["1"]["result"].(map[string]any)
	if result["protocolVersion"] != Version {
		t.Fatalf("protocolVersion = %v, want %s", result["protocolVersion"], Version)
	}
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "locafy" {
		t.Fatalf("serverInfo = %v, want locafy", info)
	}
}

// A read-only server must not even offer a tool that changes something, and a
// call to one must fail with the reason rather than a protocol error.
func TestWritesAreHiddenWithoutTheFlag(t *testing.T) {
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	answers := session(t, false, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"locafy_stop_project","arguments":{"project":"Demo"}}}`)

	listed, _ := answers["2"]["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, entry := range listed {
		names[entry.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"locafy_status", "locafy_list_projects", "locafy_read_logs", "locafy_scaffold_status"} {
		if !names[want] {
			t.Fatalf("tools = %v, want the read tool %s", names, want)
		}
	}
	if names["locafy_stop_project"] || names["locafy_scaffold"] {
		t.Fatalf("tools = %v, want the write tools hidden", names)
	}

	result, _ := answers["3"]["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatalf("call = %v, want an isError result", answers["3"])
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "--allow-writes") {
		t.Fatalf("text = %q, want the missing flag explained", text)
	}
}

// Every call names this server as the actor, so the engine's activity entry
// reads mcp and not cli.
// The delete tools name the rule the model must know before it calls them.
func TestDeleteToolsStateTheirSafetyRule(t *testing.T) {
	descriptions := map[string]string{}
	for _, definition := range Definitions(true) {
		descriptions[definition.Name] = definition.Description
	}

	project := descriptions["locafy_delete_project"]
	if !strings.Contains(project, "linked project keeps its folder") {
		t.Fatalf("locafy_delete_project = %q, want the linked rule", project)
	}
	if !strings.Contains(project, "deleteFiles") {
		t.Fatalf("locafy_delete_project = %q, want the option named", project)
	}
	application := descriptions["locafy_delete_application"]
	if !strings.Contains(application, "files always stay") {
		t.Fatalf("locafy_delete_application = %q, want the files rule", application)
	}
}

// The newer tools must reach the routes the engine serves, or the model can ask
// for something it cannot do.
func TestTheNewToolsCallTheirRoutes(t *testing.T) {
	paths := []string{}
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	answers := session(t, true, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_start_service","arguments":{"service":"svc1"}}}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"locafy_remove_domain","arguments":{"hostname":"demo.test"}}}`,
		`{"jsonrpc":"2.0","id":"4","method":"tools/call","params":{"name":"locafy_list_activity","arguments":{"limit":5}}}`,
	)

	want := []string{"POST /v1/services/svc1/start", "DELETE /v1/domains/demo.test", "GET /v1/activity"}
	if strings.Join(paths, " | ") != strings.Join(want, " | ") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	for _, id := range []string{"2", "3", "4"} {
		result, _ := answers[id]["result"].(map[string]any)
		if result["isError"] == true {
			t.Fatalf("call %s = %v, want no error", id, answers[id])
		}
	}
}

func TestDeleteToolsCallTheirRoutes(t *testing.T) {
	paths := []string{}
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v1/projects" {
			_, _ = w.Write([]byte(`[{"id":"p1","name":"Demo"}]`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	})
	session(t, true, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_delete_project","arguments":{"project":"Demo","deleteFiles":true}}}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"locafy_delete_application","arguments":{"application":"a1"}}}`,
	)

	want := []string{
		"GET /v1/projects",
		"DELETE /v1/projects/p1?deleteFiles=true",
		"DELETE /v1/applications/a1",
	}
	if strings.Join(paths, " | ") != strings.Join(want, " | ") {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestReadsNameTheMCPActorAndForwardTheAnswer(t *testing.T) {
	client, path, actor := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","api":"v1","proxy":{"running":true,"routes":2}}`))
	})
	answers := session(t, false, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_status","arguments":{}}}`)

	if *path != "/v1/health" {
		t.Fatalf("path = %q, want /v1/health", *path)
	}
	if *actor != "mcp" {
		t.Fatalf("actor header = %q, want mcp", *actor)
	}
	text := answers["2"]["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"routes":2`) {
		t.Fatalf("text = %q, want the engine's answer unchanged", text)
	}
}

// A model passes a project name, so the server resolves it before it acts.
func TestWritesResolveTheProjectAndPost(t *testing.T) {
	var seenBody map[string]any
	client, path, actor := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`[{"id":"p1","name":"Demo"}]`))
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&seenBody)
		_, _ = w.Write([]byte(`{"started":["web"],"failed":[]}`))
	})
	answers := session(t, true, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_start_project","arguments":{"project":"demo"}}}`)

	if *path != "/v1/projects/p1/start" {
		t.Fatalf("path = %q, want the resolved project's start route", *path)
	}
	if *actor != "mcp" {
		t.Fatalf("actor header = %q, want mcp", *actor)
	}
	if seenBody != nil {
		t.Fatalf("body = %v, want no body on a start", seenBody)
	}
	result := answers["2"]["result"].(map[string]any)
	if result["isError"] != false {
		t.Fatalf("call = %v, want a successful result", result)
	}

	// A write that carries input sends it with the API's field names.
	answers = session(t, true, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_add_application","arguments":{"project":"p1","name":"Web","directory":"web","startCommand":"npm run dev"}}}`)
	if *path != "/v1/projects/p1/applications" {
		t.Fatalf("path = %q, want the applications route", *path)
	}
	if seenBody["name"] != "Web" || seenBody["directory"] != "web" || seenBody["startCommand"] != "npm run dev" {
		t.Fatalf("body = %v, want the application's own fields", seenBody)
	}
	if answers["2"]["result"].(map[string]any)["isError"] != false {
		t.Fatalf("call = %v, want success", answers["2"])
	}
}

func TestAnUnknownProjectAndAnUnknownToolAreResults(t *testing.T) {
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"p1","name":"Demo"}]`))
	})
	answers := session(t, true, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"tools/call","params":{"name":"locafy_start_project","arguments":{"project":"Nope"}}}`,
		`{"jsonrpc":"2.0","id":"3","method":"tools/call","params":{"name":"locafy_do_everything","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":"4","method":"no/such/method"}`)

	for _, id := range []string{"2", "3"} {
		result, _ := answers[id]["result"].(map[string]any)
		if result["isError"] != true {
			t.Fatalf("answer %s = %v, want an isError result", id, answers[id])
		}
	}
	if answers["4"]["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("answer = %v, want method not found", answers["4"])
	}
}

func TestResourcesReadTheEngine(t *testing.T) {
	client, path, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"p1","name":"Demo"}]`))
	})
	answers := session(t, false, client,
		initializeRequest(),
		`{"jsonrpc":"2.0","id":"2","method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":"3","method":"resources/read","params":{"uri":"locafy://projects"}}`)

	listed, _ := answers["2"]["result"].(map[string]any)["resources"].([]any)
	if len(listed) != 2 {
		t.Fatalf("resources = %v, want status and projects", listed)
	}
	if *path != "/v1/projects" {
		t.Fatalf("path = %q, want the project list", *path)
	}
	contents, _ := answers["3"]["result"].(map[string]any)["contents"].([]any)
	text := contents[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"name":"Demo"`) {
		t.Fatalf("text = %q, want the project list", text)
	}
}

// A malformed line is answered with a parse error and the session continues.
func TestAMalformedLineDoesNotEndTheSession(t *testing.T) {
	client, _, _ := engine(t, func(w http.ResponseWriter, r *http.Request) {})
	answers := session(t, false, client, `not json`, `{"jsonrpc":"2.0","id":"2","method":"ping"}`)
	if len(answers) != 1 {
		t.Fatalf("answers = %v, want the ping answer", answers)
	}
	if _, ok := answers["2"]["result"]; !ok {
		t.Fatalf("answer = %v, want an empty result", answers["2"])
	}
}
