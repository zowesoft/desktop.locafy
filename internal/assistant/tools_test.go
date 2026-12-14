package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"locafy.dev/desktop/internal/mcp"
)

// stubTools stands in for the engine's tool surface: it records what the model
// asked for and answers with a fixed result.
type stubTools struct {
	calls   []string
	args    []map[string]any
	answers map[string]string
}

func (s *stubTools) List() []Tool {
	return []Tool{{
		Name:        "locafy_create_project",
		Description: "Create a project",
		Write:       true,
		Schema:      map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
	}}
}

func (s *stubTools) Call(_ context.Context, name string, args map[string]any) (string, error) {
	s.calls = append(s.calls, name)
	s.args = append(s.args, args)
	return s.answers[name], nil
}

// TestTheAssistantRunsTheToolsTheModelAsksFor drives one round trip: the model
// asks for a write tool, the assistant runs it, and the model then answers in
// text from the tool's result.
func TestTheAssistantRunsTheToolsTheModelAsksFor(t *testing.T) {
	var (
		requests   int
		offered    bool
		toolResult string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools    []map[string]any `json:"tools"`
			Messages []map[string]any `json:"messages"`
			Stream   bool             `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		// Only the answer's rounds are counted; the follow-up request is not
		// one of them.
		if body.Stream {
			requests++
		}
		if len(body.Tools) == 1 {
			function, _ := body.Tools[0]["function"].(map[string]any)
			offered = function["name"] == "locafy_create_project"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if requests == 1 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"locafy_create_project\",\"arguments\":\"{\\\"name\\\":\"}}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"Notes\\\"}\"}}]}}]}\n\n")
			return
		}
		last := body.Messages[len(body.Messages)-1]
		if last["role"] == "tool" {
			toolResult, _ = last["content"].(string)
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Created Notes.\"}}]}\n\n")
	}))
	defer server.Close()

	database := openDatabase(t)
	tools := &stubTools{answers: map[string]string{"locafy_create_project": `{"id":"p1","name":"Notes"}`}}
	events := []struct {
		name string
		data map[string]any
	}{}
	service := NewService(database, memoryStore{}, func(name string, data any) {
		if payload, ok := data.(map[string]any); ok {
			events = append(events, struct {
				name string
				data map[string]any
			}{name: name, data: payload})
		}
	})
	service.endpoint = func(string, string) string { return server.URL + "/chat/completions" }
	service.SetTools(tools)
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "test-model"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("Create a project called Notes")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if requests != 2 {
		t.Fatalf("requests = %d, want the tool round trip then the answer", requests)
	}
	if !offered {
		t.Fatal("the request did not offer the tool surface to the model")
	}
	if len(tools.calls) != 1 || tools.calls[0] != "locafy_create_project" {
		t.Fatalf("calls = %v, want the one tool the model asked for", tools.calls)
	}
	if name, _ := tools.args[0]["name"].(string); name != "Notes" {
		t.Fatalf("tool arguments = %v, want the streamed name", tools.args[0])
	}
	if toolResult != `{"id":"p1","name":"Notes"}` {
		t.Fatalf("tool result sent back = %q, want the engine's answer", toolResult)
	}
	if answer.Text != "Created Notes." || len(answer.Tools) != 1 || answer.Tools[0] != "locafy_create_project" {
		t.Fatalf("answer = %+v, want the final text and the action it took", answer)
	}

	sawTool := false
	for _, event := range events {
		if event.name == EventTool && event.data["name"] == "locafy_create_project" && event.data["write"] == true {
			sawTool = true
		}
	}
	if !sawTool {
		t.Fatalf("events = %+v, want the action announced as a write", events)
	}
}

// TestTheAssistantActsWithTheEngineToolsAsAssistant checks the attribution: the
// same tool surface, called by the assistant, names `assistant` on the request,
// so the engine records the activity under that actor.
func TestTheAssistantActsWithTheEngineToolsAsAssistant(t *testing.T) {
	var (
		actor string
		path  string
	)
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor = r.Header.Get(mcp.ActorHeader)
		path = r.Method + " " + r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"id":"p1","name":"Notes"}]`)
	}))
	defer engine.Close()

	tools := &EngineTools{Dial: func() (*mcp.Client, error) {
		return &mcp.Client{BaseURL: engine.URL, Token: "token", Actor: "assistant", HTTP: engine.Client()}, nil
	}}
	answer, err := tools.Call(context.Background(), "locafy_list_projects", map[string]any{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(answer, "Notes") {
		t.Fatalf("answer = %q, want the engine's JSON", answer)
	}
	if actor != "assistant" {
		t.Fatalf("actor = %q, want `assistant` on the engine request", actor)
	}
	if path != "GET /v1/projects" {
		t.Fatalf("request = %q, want the projects list", path)
	}
}
