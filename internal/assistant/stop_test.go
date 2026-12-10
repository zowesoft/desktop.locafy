package assistant

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestStopEndsTheAnswerAtOnce checks that Stop closes the provider request and
// keeps the text that arrived, without counting the request against the limit.
func TestStopEndsTheAnswerAtOnce(t *testing.T) {
	arrived := make(chan struct{}, 1)
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Half an\"}}]}\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// The answer stalls here until the owner stops it.
		<-r.Context().Done()
		close(closed)
	}))
	defer server.Close()

	service := NewService(openDatabase(t), memoryStore{}, func(name string, data any) {
		if piece, ok := data.(map[string]string); ok && piece["text"] != "" {
			select {
			case arrived <- struct{}{}:
			default:
			}
		}
	})
	service.endpoint = func(string, string) string { return server.URL + "/chat/completions" }
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "test-model"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answers := make(chan Answer, 1)
	failures := make(chan error, 1)
	go func() {
		answer, err := service.Ask("tell me a long story")
		if err != nil {
			failures <- err
			return
		}
		answers <- answer
	}()

	<-arrived
	if err := service.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the provider request was not cancelled")
	}

	answer := <-answers
	if !answer.Stopped {
		t.Fatalf("answer = %+v, want it marked stopped", answer)
	}
	if !strings.HasPrefix(answer.Text, "Half an") {
		t.Fatalf("text = %q, want the part that arrived", answer.Text)
	}
	used, err := service.usedToday()
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if used != 0 {
		t.Fatalf("used today = %d, want a stopped answer not counted", used)
	}
}

// TestStopWithNothingRunningSaysSo keeps a stray click from looking like a
// successful stop.
func TestStopWithNothingRunningSaysSo(t *testing.T) {
	service := NewService(openDatabase(t), memoryStore{}, nil)
	if err := service.Stop(); err == nil {
		t.Fatal("stop with nothing running returned no error")
	}
}
