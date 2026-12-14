package assistant

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"locafy.dev/desktop/internal/credentials"
	"locafy.dev/desktop/internal/db"
)

// memoryStore stands in for the operating system's protected store.
type memoryStore map[string]string

func (m memoryStore) Set(name string, secret string) error {
	m[name] = secret
	return nil
}

func (m memoryStore) Get(name string) (string, error) {
	if value, ok := m[name]; ok {
		return value, nil
	}
	return "", credentials.ErrNotFound
}

func (m memoryStore) Delete(name string) error {
	delete(m, name)
	return nil
}

func openDatabase(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return database
}

func newAssistant(t *testing.T, endpoint string) (*Service, memoryStore, *[]string) {
	t.Helper()
	database := openDatabase(t)
	store := memoryStore{}
	emitted := []string{}
	service := NewService(database, store, func(_ string, data any) {
		if delta, ok := data.(map[string]string); ok {
			emitted = append(emitted, delta["text"])
		}
	})
	service.endpoint = func(string, string) string { return endpoint }
	if _, err := service.SaveSettings(Settings{Provider: ProviderAnthropic, Model: "test-model"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderAnthropic, "sk-ant-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}
	return service, store, &emitted
}

func TestAnthropicStreamsItsAnswer(t *testing.T) {
	var seenAuth, seenVersion, seenModel string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		// Only the answer is streamed; the follow-up request that comes after
		// it is a plain call and is not what this test checks.
		if strings.Contains(string(body), `"stream":true`) {
			seenAuth = r.Header.Get("x-api-key")
			seenVersion = r.Header.Get("anthropic-version")
			seenModel = string(body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"Hel\"}}\n\n")
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"lo\"}}\n\n")
	}))
	defer server.Close()

	service, _, emitted := newAssistant(t, server.URL+"/messages")
	answer, err := service.Ask("hi")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if answer.Text != "Hello" {
		t.Fatalf("answer = %q, want the streamed text joined", answer.Text)
	}
	if seenAuth != "sk-ant-test" || seenVersion == "" {
		t.Fatalf("headers = %q %q, want the key and the API version", seenAuth, seenVersion)
	}
	if !strings.Contains(seenModel, "test-model") || !strings.Contains(seenModel, `"stream":true`) {
		t.Fatalf("body = %q, want the model and a streaming request", seenModel)
	}
	if strings.Join(*emitted, "|") != "Hel|lo" {
		t.Fatalf("deltas = %q, want each piece as it arrived", *emitted)
	}
}

func TestOpenAISendsTheBearerKey(t *testing.T) {
	var seenAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Done\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/chat/completions")
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("hi")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if answer.Text != "Done" {
		t.Fatalf("answer = %q, want the streamed text", answer.Text)
	}
	if seenAuth != "Bearer sk-test" {
		t.Fatalf("authorization = %q, want the bearer key", seenAuth)
	}
}

func TestCompatibleEndpointUsesTheBaseURL(t *testing.T) {
	var seenPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"local\"}}]}\n\n")
	}))
	defer server.Close()

	database := openDatabase(t)
	service := NewService(database, memoryStore{}, nil)
	service.endpoint = resolveEndpoint
	if _, err := service.SaveSettings(Settings{
		Provider: ProviderCompatible,
		Model:    "llama-test",
		BaseURL:  server.URL + "/v1",
	}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderCompatible, "local-key"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("hi")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if answer.Text != "local" {
		t.Fatalf("answer = %q", answer.Text)
	}
	if seenPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want the operator's base URL plus the chat path", seenPath)
	}
}

func TestGoogleUsesItsStreamPathAndKey(t *testing.T) {
	var seenPath, seenQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The answer streams; the follow-up request that follows it does not.
		if r.URL.Query().Get("alt") == "sse" {
			seenPath = r.URL.Path
			seenQuery = r.URL.RawQuery
		}
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Gem\"},{\"text\":\"ini\"}]}}]}\n\n")
	}))
	defer server.Close()

	database := openDatabase(t)
	service := NewService(database, memoryStore{}, nil)
	service.endpoint = func(provider, baseURL string) string { return server.URL + "/v1beta" }
	if _, err := service.SaveSettings(Settings{Provider: ProviderGoogle, Model: "gemini-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderGoogle, "google-key"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("hi")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if answer.Text != "Gemini" {
		t.Fatalf("answer = %q, want the streamed parts joined", answer.Text)
	}
	if !strings.HasSuffix(seenPath, "/models/gemini-test:streamGenerateContent") {
		t.Fatalf("path = %q, want the model's stream action", seenPath)
	}
	if !strings.Contains(seenQuery, "alt=sse") || !strings.Contains(seenQuery, "key=google-key") {
		t.Fatalf("query = %q, want the event stream and the key", seenQuery)
	}
}

func TestTheDailyLimitRefusesTheNextRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"ok\"}}\n\n")
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/messages")
	current, err := service.SaveSettings(Settings{Provider: ProviderAnthropic, Model: "test-model", DailyLimit: 1})
	if err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if current.DailyLimit != 1 {
		t.Fatalf("limit = %d, want 1", current.DailyLimit)
	}

	if _, err := service.Ask("first"); err != nil {
		t.Fatalf("first ask: %v", err)
	}

	_, err = service.Ask("second")
	var limit *LimitError
	if !errors.As(err, &limit) {
		t.Fatalf("second ask = %v, want the daily-limit refusal", err)
	}
	if limit.Limit != 1 || !strings.Contains(err.Error(), "1 requests") {
		t.Fatalf("refusal = %v, want it to name the limit", err)
	}

	after, err := service.Settings()
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	if after.UsedToday != 1 {
		t.Fatalf("used today = %d, want the completed request counted once", after.UsedToday)
	}

	// A limit of zero means no limit at all.
	if _, err := service.SaveSettings(Settings{Provider: ProviderAnthropic, Model: "test-model"}); err != nil {
		t.Fatalf("clear the limit: %v", err)
	}
	if _, err := service.Ask("again"); err != nil {
		t.Fatalf("ask with no limit: %v", err)
	}
}

func TestSettingsAreValidated(t *testing.T) {
	database := openDatabase(t)
	service := NewService(database, memoryStore{}, nil)

	for _, testCase := range []struct {
		name     string
		settings Settings
	}{
		{"unknown provider", Settings{Provider: "someone", Model: "m"}},
		{"no model", Settings{Provider: ProviderAnthropic, Model: "  "}},
		{"compatible without a base URL", Settings{Provider: ProviderCompatible, Model: "m"}},
		{"a base URL that is not a URL", Settings{Provider: ProviderAnthropic, Model: "m", BaseURL: "not a url"}},
		{"a negative limit", Settings{Provider: ProviderAnthropic, Model: "m", DailyLimit: -1}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := service.SaveSettings(testCase.settings); err == nil {
				t.Fatalf("SaveSettings(%+v) = nil, want a refusal", testCase.settings)
			}
		})
	}

	if _, err := service.SaveSettings(Settings{Provider: ProviderAnthropic, Model: "m", DailyLimit: 40}); err != nil {
		t.Fatalf("a valid setting was refused: %v", err)
	}
}

func TestTheKeyIsStoredButNeverReported(t *testing.T) {
	database := openDatabase(t)
	store := memoryStore{}
	service := NewService(database, store, nil)
	if _, err := service.SaveSettings(Settings{Provider: ProviderAnthropic, Model: "m"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	stored, err := service.KeyStored(ProviderAnthropic)
	if err != nil || stored {
		t.Fatalf("KeyStored = %v %v, want nothing stored yet", stored, err)
	}
	if _, err := service.Ask("hi"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("ask without a key = %v, want ErrNoKey", err)
	}

	if err := service.SaveKey(ProviderAnthropic, "  sk-ant-secret  "); err != nil {
		t.Fatalf("save key: %v", err)
	}
	if store[credentials.AssistantKey(ProviderAnthropic)] != "sk-ant-secret" {
		t.Fatal("the key was not stored trimmed in the protected store")
	}
	current, err := service.Settings()
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	if !current.KeyStored {
		t.Fatalf("settings = %+v, want the stored key reported as present", current)
	}

	if err := service.RemoveKey(ProviderAnthropic); err != nil {
		t.Fatalf("remove key: %v", err)
	}
	if current, _ := service.Settings(); current.KeyStored {
		t.Fatal("settings still claims a key after its removal")
	}
}

func TestAProviderErrorIsReportedWithItsOwnWords(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "data: {\"error\":{\"message\":\"invalid x-api-key\"}}\n\n")
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/messages")
	_, err := service.Ask("hi")
	if err == nil || !strings.Contains(err.Error(), "invalid x-api-key") {
		t.Fatalf("ask = %v, want the provider's own message", err)
	}
}

func TestAnHTTPRefusalCarriesTheStatusAndBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/messages")
	_, err := service.Ask("hi")
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("ask = %v, want the status and the provider's body", err)
	}
}

func TestFollowUpsComeFromTheProvidersOwnAnswer(t *testing.T) {
	var askedForSuggestions string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"There are 4 projects, all stopped.\"}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		askedForSuggestions = string(body)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"[\"Which project is running?\",\"Show the logs for Etugora.\",\"Start a project?\"]"}}]}`)
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/chat/completions")
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("list the projects")
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if got := strings.Join(answer.Suggestions, " | "); got != "Which project is running? | Show the logs for Etugora. | Start a project?" {
		t.Fatalf("suggestions = %q, want the three the provider gave", got)
	}
	// The extra request carries the answer, so the suggestions fit it.
	if !strings.Contains(askedForSuggestions, "There are 4 projects, all stopped.") {
		t.Fatalf("suggestion request = %q, want it to carry the answer", askedForSuggestions)
	}
}

func TestAFailedSuggestionLeavesTheAnswerAlone(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Done\"}}]}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL+"/chat/completions")
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	answer, err := service.Ask("hi")
	if err != nil {
		t.Fatalf("ask: %v, want the answer even when the follow-ups fail", err)
	}
	if answer.Text != "Done" || len(answer.Suggestions) != 0 {
		t.Fatalf("answer = %q %q, want the text and no buttons", answer.Text, answer.Suggestions)
	}
}

func TestParseSuggestionsKeepsShortUniqueQuestions(t *testing.T) {
	got := parseSuggestions("Here you go:\n[" + strings.Join([]string{
		`"What is running?"`,
		`"What is running?"`,
		`"Restart the API?"`,
	}, ",") + "]")
	if strings.Join(got, " | ") != "What is running? | Restart the API?" {
		t.Fatalf("suggestions = %q, want the questions once each", got)
	}

	plain := parseSuggestions("Sure:\n- Is the proxy up?\n* Anything else?\nnot a question")
	if strings.Join(plain, " | ") != "Is the proxy up? | Anything else?" {
		t.Fatalf("suggestions from lines = %q, want the questions only", plain)
	}

	if got := parseSuggestions("no questions here"); got != nil {
		t.Fatalf("suggestions = %q, want none", got)
	}
}

func TestTheNextQuestionCarriesTheChatSoFar(t *testing.T) {
	var (
		mu       sync.Mutex
		streamed [][]byte
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"[]"}}]}`)
			return
		}
		mu.Lock()
		streamed = append(streamed, body)
		count := len(streamed)
		mu.Unlock()

		answer := "I found four projects."
		if count > 1 {
			answer = "Etugora is the linked one."
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", answer)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL)
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	if _, err := service.Ask("how many projects are there?"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	if _, err := service.Ask("which one is linked?"); err != nil {
		t.Fatalf("ask: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(streamed) != 2 {
		t.Fatalf("streamed requests = %d, want two questions", len(streamed))
	}
	second := string(streamed[1])
	for _, want := range []string{"how many projects are there?", "I found four projects.", "which one is linked?"} {
		if !strings.Contains(second, want) {
			t.Fatalf("second request = %q, want it to carry %q", second, want)
		}
	}
}

func TestHistoryIsBoundedByCountAndSize(t *testing.T) {
	past := []Turn{}
	for index := 0; index < 20; index++ {
		past = append(past, Turn{Question: fmt.Sprintf("q%d", index), Answer: "a"})
	}
	turns := historyFor(past, "now")
	if len(turns) != maxHistoryTurns+1 {
		t.Fatalf("turns = %d, want %d plus the new question", len(turns), maxHistoryTurns)
	}
	if turns[0].Question != "q10" || turns[len(turns)-1].Question != "now" {
		t.Fatalf("turns = %q, want the newest past then the question", turns)
	}

	// One answer larger than the size cap is dropped, so a token cannot swallow
	// the whole budget.
	huge := []Turn{{Question: "old", Answer: strings.Repeat("x", maxHistoryChars+1)}, {Question: "new", Answer: "y"}}
	if got := historyFor(huge, "now"); len(got) != 2 || got[0].Question != "new" {
		t.Fatalf("turns = %q, want the oversized turn dropped", got)
	}
}

// askServer answers every streamed question with a fixed text and records the
// body of the last one.
func askServer(t *testing.T, answer string, seen *string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"[]"}}]}`)
			return
		}
		*seen = string(body)
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", answer)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTheChatIsSavedAndUsedByANewService(t *testing.T) {
	seen := ""
	server := askServer(t, "There are four projects.", &seen)
	database := openDatabase(t)
	store := memoryStore{}

	setup := func(service *Service) {
		service.endpoint = func(string, string) string { return server.URL }
		if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
			t.Fatalf("save settings: %v", err)
		}
		if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
			t.Fatalf("save key: %v", err)
		}
	}

	first := NewService(database, store, nil)
	setup(first)
	if _, err := first.Ask("how many projects are there?"); err != nil {
		t.Fatalf("ask: %v", err)
	}

	// A second service on the same database is what a restart gives.
	second := NewService(database, store, nil)
	setup(second)
	history, err := second.History()
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 2 || history[0].Role != "user" || history[1].Role != "assistant" {
		t.Fatalf("history = %+v, want the question and the answer", history)
	}
	if history[0].Text != "how many projects are there?" || history[1].Text != "There are four projects." {
		t.Fatalf("history text = %q %q", history[0].Text, history[1].Text)
	}
	if history[1].Stopped {
		t.Fatal("the saved answer is marked stopped")
	}

	if _, err := second.Ask("and which one is linked?"); err != nil {
		t.Fatalf("second ask: %v", err)
	}
	if !strings.Contains(seen, "how many projects are there?") || !strings.Contains(seen, "There are four projects.") {
		t.Fatalf("request = %q, want the saved chat in it", seen)
	}
}

func TestTheSavedChatIsCapped(t *testing.T) {
	service := NewService(openDatabase(t), memoryStore{}, nil)
	chatID, err := service.ensureChat()
	if err != nil {
		t.Fatalf("ensure chat: %v", err)
	}

	// More messages than the cap allows.
	for index := 0; index < maxSavedMessages+25; index++ {
		role := "user"
		if index%2 == 1 {
			role = "assistant"
		}
		if _, err := service.record(chatID, role, fmt.Sprintf("message %d", index), nil, nil, true); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	history, err := service.History()
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != maxSavedMessages {
		t.Fatalf("saved messages = %d, want %d", len(history), maxSavedMessages)
	}
	// The newest messages stay and the oldest go.
	if last := history[len(history)-1]; last.Text != fmt.Sprintf("message %d", maxSavedMessages+24) {
		t.Fatalf("newest message = %q, want the last one written", last.Text)
	}
	if first := history[0]; first.Text == "message 0" {
		t.Fatal("the oldest message survived the cap")
	}

	var count int
	if err := service.database.QueryRow(`SELECT COUNT(*) FROM assistant_messages`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != maxSavedMessages {
		t.Fatalf("rows = %d, want %d", count, maxSavedMessages)
	}
}

func TestANewChatKeepsTheOldOneInThePicker(t *testing.T) {
	seen := ""
	server := askServer(t, "Done.", &seen)
	service := NewService(openDatabase(t), memoryStore{}, nil)
	service.endpoint = func(string, string) string { return server.URL }
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	if _, err := service.Ask("an old question?"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	chats, err := service.Chats()
	if err != nil {
		t.Fatalf("chats: %v", err)
	}
	if len(chats) != 1 || !chats[0].Active {
		t.Fatalf("chats = %+v, want the one active chat", chats)
	}
	if chats[0].Title != "an old question?" {
		t.Fatalf("title = %q, want the first question", chats[0].Title)
	}
	old := chats[0].ID

	started, err := service.NewChat()
	if err != nil {
		t.Fatalf("new chat: %v", err)
	}
	if !started.Active || started.ID == old {
		t.Fatalf("new chat = %+v, want a different active chat", started)
	}

	history, err := service.History()
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("history = %+v, want the new chat empty", history)
	}

	// Going back to the earlier chat shows its question and answer again, and
	// its context is sent with the next question.
	reopened, err := service.OpenChat(old)
	if err != nil {
		t.Fatalf("open chat: %v", err)
	}
	if len(reopened) != 2 || reopened[0].Text != "an old question?" {
		t.Fatalf("reopened = %+v, want the saved exchange", reopened)
	}

	seen = ""
	if _, err := service.Ask("a follow-up?"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	if !strings.Contains(seen, "an old question?") || strings.Contains(seen, "a new question?") {
		t.Fatalf("request = %q, want the reopened chat's context", seen)
	}

	chats, err = service.Chats()
	if err != nil {
		t.Fatalf("chats: %v", err)
	}
	if len(chats) != 2 {
		t.Fatalf("chats = %+v, want both chats in the list", chats)
	}
}

func TestEveryProviderGetsTheSystemPrompt(t *testing.T) {
	cases := []struct {
		provider string
		path     string
		key      string
		want     string
	}{
		{ProviderAnthropic, "/messages", "sk-ant-test", `"system":"You are the Locafy assistant`},
		{ProviderOpenAI, "/chat/completions", "sk-test", `"role":"system"`},
		{ProviderGoogle, "/v1beta", "google-key", `"systemInstruction"`},
	}
	for _, test := range cases {
		t.Run(test.provider, func(t *testing.T) {
			body := ""
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				// The suggestion request that follows carries no system prompt.
				if strings.Contains(string(raw), "You are the Locafy assistant") {
					body = string(raw)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
			}))
			defer server.Close()

			service := NewService(openDatabase(t), memoryStore{}, nil)
			service.endpoint = func(string, string) string { return server.URL + test.path }
			if _, err := service.SaveSettings(Settings{Provider: test.provider, Model: "test-model"}); err != nil {
				t.Fatalf("save settings: %v", err)
			}
			if err := service.SaveKey(test.provider, test.key); err != nil {
				t.Fatalf("save key: %v", err)
			}
			// The answer itself is not what this test reads.
			_, _ = service.Ask("hi")

			if body == "" {
				t.Fatal("the provider got no request")
			}
			for _, want := range []string{
				"read only",
				"cannot be undone",
				"locafy_delete_project",
				"locafy_read_logs",
			} {
				if !strings.Contains(body, want) {
					t.Fatalf("request = %q, want the system prompt to name %q", body, want)
				}
			}
			if !strings.Contains(body, test.want) {
				t.Fatalf("request = %q, want %q", body, test.want)
			}
		})
	}
}

func TestAQuestionWithoutAnAnswerIsDroppedAndNotSent(t *testing.T) {
	calls, seen := 0, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"stream":true`)) {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"[]"}}]}`)
			return
		}
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"no credit"}}`)
			return
		}
		seen = string(body)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Done\"}}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	service, _, _ := newAssistant(t, server.URL)
	if _, err := service.SaveSettings(Settings{Provider: ProviderOpenAI, Model: "gpt-test"}); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	if err := service.SaveKey(ProviderOpenAI, "sk-test"); err != nil {
		t.Fatalf("save key: %v", err)
	}

	if _, err := service.Ask("this one fails"); err == nil {
		t.Fatal("ask = nil, want the provider's refusal")
	}
	history, err := service.History()
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 0 {
		t.Fatalf("history = %+v, want the unanswered question dropped", history)
	}

	if _, err := service.Ask("this one works"); err != nil {
		t.Fatalf("ask: %v", err)
	}
	if strings.Contains(seen, "this one fails") {
		t.Fatalf("request = %q, want no failed question in the context", seen)
	}
	history, err = service.History()
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 2 || history[0].Text != "this one works" {
		t.Fatalf("history = %+v, want only the finished exchange", history)
	}
	chats, err := service.Chats()
	if err != nil {
		t.Fatalf("chats: %v", err)
	}
	if len(chats) != 1 || chats[0].Title != "this one works" {
		t.Fatalf("chats = %+v, want the title of the answered question", chats)
	}
}

func TestTheNewChatButtonDoesNotPileUpEmptyChats(t *testing.T) {
	service := NewService(openDatabase(t), memoryStore{}, nil)
	if _, err := service.Chats(); err != nil {
		t.Fatalf("chats: %v", err)
	}

	for attempt := 0; attempt < 3; attempt++ {
		if _, err := service.NewChat(); err != nil {
			t.Fatalf("new chat: %v", err)
		}
	}

	chats, err := service.Chats()
	if err != nil {
		t.Fatalf("chats: %v", err)
	}
	if len(chats) != 1 {
		t.Fatalf("chats = %+v, want one empty chat", chats)
	}
}
