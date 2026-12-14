// Package assistant runs the in-app assistant: it sends a prompt to the chosen
// provider, runs the tools the model asks for through the engine's own API,
// forwards the answer as it arrives, keeps the owner's key in the operating
// system's protected store, and counts requests against a daily limit. ADR-0027
// records the decisions.
package assistant

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/credentials"
	"locafy.dev/desktop/internal/settings"
)

// Settings keys. They live in the settings table, never the secret.
const (
	keyProvider   = "assistant.provider"
	keyModel      = "assistant.model"
	keyBaseURL    = "assistant.base_url"
	keyDailyLimit = "assistant.daily_limit"
)

// EventDelta carries one piece of a streamed answer. EventTool carries one
// action the assistant takes, so the panel can show it. EventApproval carries
// one terminal command waiting for the owner's answer.
const (
	EventDelta    = "assistant:delta"
	EventTool     = "assistant:tool"
	EventApproval = "assistant:approval"
)

// ErrNoKey means no key is stored for the chosen provider.
var ErrNoKey = errors.New("no key is stored for this provider")

// ErrNoModel means the settings name no model.
var ErrNoModel = errors.New("choose a model for the assistant")

// ErrNothingRunning means there is no answer to stop.
var ErrNothingRunning = errors.New("no answer is running")

// Settings is what the assistant needs to run. It never carries the key: only
// whether one is stored, so the window cannot read the secret.
type Settings struct {
	Provider   string
	Model      string
	BaseURL    string
	DailyLimit int
	KeyStored  bool
	UsedToday  int
}

// LimitError reports that today's requests are used up.
type LimitError struct {
	Limit int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("the assistant has used its %d requests for today; it starts again after local midnight", e.Limit)
}

// Answer is one completed reply.
type Answer struct {
	Text     string
	Provider string
	Model    string
	// Tools names the actions the assistant took, in order.
	Tools []string
	// Stopped reports that the owner stopped this answer, so the text is
	// partial and the request is not counted.
	Stopped bool
	// Suggestions are short follow-ups the panel offers as buttons. They are
	// built from what the turn did, not by the model, so they add no request.
	Suggestions []string
}

// Service owns the assistant's settings, key, usage count and provider calls.
type Service struct {
	database *sql.DB
	store    credentials.Store
	emit     func(name string, data any)
	client   *http.Client
	endpoint func(provider, baseURL string) string
	// tools is the surface offered to the model: the same tools the MCP server
	// and the CLI use. Writes are on by default.
	tools ToolRunner
	// approvals gates terminal commands: nothing runs until the owner agrees
	// in the panel. nil means no command may run.
	approvals *approvals
	// cancel stops the answer that is running, if any.
	mu     sync.Mutex
	cancel context.CancelFunc
	// chatMu keeps two calls from making the first chat twice, which would
	// leave an empty chat next to the real one.
	chatMu sync.Mutex
}

// NewService returns an assistant backed by database and the protected store.
func NewService(database *sql.DB, store credentials.Store, emit func(name string, data any)) *Service {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &Service{
		database: database,
		store:    store,
		emit:     emit,
		client:   &http.Client{Timeout: 5 * time.Minute},
		endpoint: resolveEndpoint,
		approvals: newApprovals(emit),
	}
}

// Stop cancels the answer that is running. The provider request and its stream
// close, so a slow or expensive request does not keep billing.
func (s *Service) Stop() error {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel == nil {
		return ErrNothingRunning
	}
	cancel()
	return nil
}

// SetTools gives the assistant a tool surface. Without one it answers in text
// only, which is how the tests run a stub model.
func (s *Service) SetTools(tools ToolRunner) {
	s.tools = tools
	// A terminal command runs only with the owner's agreement in the panel,
	// so the gate rides with the tool surface: an unwired surface leaves the
	// gate empty and every command is refused.
	if engine, ok := tools.(*EngineTools); ok && engine != nil && engine.Maintenance != nil {
		engine.Maintenance.approvals = s.approvals
	}
}

// Providers lists the choices the settings screen offers.
func (s *Service) Providers() []Provider {
	return Providers()
}

// Settings reports the stored choices and today's count. A missing setting
// falls back to the first provider and no limit, so a fresh machine opens the
// panel instead of an error.
func (s *Service) Settings() (Settings, error) {
	current := Settings{Provider: ProviderAnthropic, DailyLimit: 0}

	if value, err := settings.String(s.database, keyProvider); err == nil && value != "" {
		current.Provider = value
	} else if err != nil && !errors.Is(err, settings.ErrNotFound) {
		return Settings{}, err
	}
	if value, err := settings.String(s.database, keyModel); err == nil {
		current.Model = value
	} else if err != nil && !errors.Is(err, settings.ErrNotFound) {
		return Settings{}, err
	}
	if value, err := settings.String(s.database, keyBaseURL); err == nil {
		current.BaseURL = value
	} else if err != nil && !errors.Is(err, settings.ErrNotFound) {
		return Settings{}, err
	}
	if value, err := settings.Number(s.database, keyDailyLimit); err == nil {
		current.DailyLimit = int(value)
	} else if err != nil && !errors.Is(err, settings.ErrNotFound) {
		return Settings{}, err
	}

	stored, err := s.KeyStored(current.Provider)
	if err != nil {
		return Settings{}, err
	}
	current.KeyStored = stored

	used, err := s.usedToday()
	if err != nil {
		return Settings{}, err
	}
	current.UsedToday = used

	return current, nil
}

// SaveSettings validates and stores the choices. The key is not part of them.
func (s *Service) SaveSettings(next Settings) (Settings, error) {
	provider := strings.TrimSpace(next.Provider)
	if !KnownProvider(provider) {
		return Settings{}, fmt.Errorf("unknown assistant provider %q", provider)
	}
	model := strings.TrimSpace(next.Model)
	if model == "" {
		return Settings{}, ErrNoModel
	}

	baseURL := strings.TrimSpace(next.BaseURL)
	if baseURL != "" {
		parsed, err := url.Parse(baseURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Settings{}, errors.New("the base URL must be an http or https address")
		}
	}
	if provider == ProviderCompatible && baseURL == "" {
		return Settings{}, errors.New("an OpenAI-compatible endpoint needs its base URL")
	}

	if next.DailyLimit < 0 {
		return Settings{}, errors.New("the daily limit cannot be negative")
	}

	for _, entry := range []struct {
		key   string
		value string
	}{
		{keyProvider, provider},
		{keyModel, model},
		{keyBaseURL, baseURL},
	} {
		if err := settings.SetString(s.database, entry.key, entry.value); err != nil {
			return Settings{}, fmt.Errorf("save the assistant settings: %w", err)
		}
	}
	if err := settings.SetNumber(s.database, keyDailyLimit, float64(next.DailyLimit)); err != nil {
		return Settings{}, fmt.Errorf("save the daily limit: %w", err)
	}

	return s.Settings()
}

// KeyStored reports whether a key exists for provider. The key itself is never
// returned to a caller outside this package.
func (s *Service) KeyStored(provider string) (bool, error) {
	if !KnownProvider(provider) {
		return false, fmt.Errorf("unknown assistant provider %q", provider)
	}
	_, err := s.store.Get(credentials.AssistantKey(provider))
	if errors.Is(err, credentials.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// SaveKey stores provider's key in the protected store, replacing an older one.
func (s *Service) SaveKey(provider string, key string) error {
	if !KnownProvider(provider) {
		return fmt.Errorf("unknown assistant provider %q", provider)
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return errors.New("paste a key before saving")
	}
	return s.store.Set(credentials.AssistantKey(provider), trimmed)
}

// RemoveKey deletes provider's stored key.
func (s *Service) RemoveKey(provider string) error {
	if !KnownProvider(provider) {
		return fmt.Errorf("unknown assistant provider %q", provider)
	}
	return s.store.Delete(credentials.AssistantKey(provider))
}

// Ask sends one prompt and forwards the answer as it arrives, then returns the
// whole reply. Each increment is emitted as EventDelta.
func (s *Service) Ask(prompt string) (Answer, error) {
	text := strings.TrimSpace(prompt)
	if text == "" {
		return Answer{}, errors.New("type a message first")
	}

	current, err := s.Settings()
	if err != nil {
		return Answer{}, err
	}
	if strings.TrimSpace(current.Model) == "" {
		return Answer{}, ErrNoModel
	}

	key, err := s.store.Get(credentials.AssistantKey(current.Provider))
	if errors.Is(err, credentials.ErrNotFound) {
		return Answer{}, fmt.Errorf("%w: add a %s key in Settings", ErrNoKey, current.Provider)
	}
	if err != nil {
		return Answer{}, err
	}

	if current.DailyLimit > 0 && current.UsedToday >= current.DailyLimit {
		return Answer{}, &LimitError{Limit: current.DailyLimit}
	}

	offered := []Tool(nil)
	if s.tools != nil {
		offered = s.tools.List()
	}

	// The question joins the current chat before it is sent, so a restart shows
	// what was asked even when the provider never answers.
	chatID, err := s.ensureChat()
	if err != nil {
		return Answer{}, err
	}
	question, err := s.record(chatID, "user", text, nil, nil, true)
	if err != nil {
		return Answer{}, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()

	reply, used, err := s.converse(ctx, current, key, historyFor(s.past(chatID), text), offered)
	if ctx.Err() != nil {
		// A stopped answer keeps the text that arrived and is not counted: the
		// owner asked for it to end, not for a result. It is saved as partial,
		// so it shows again but never joins the context.
		_, _ = s.record(chatID, "assistant", reply, used, nil, false)
		return Answer{Text: reply, Provider: current.Provider, Model: current.Model, Tools: used, Stopped: true}, nil
	}
	if err != nil {
		// A question that never got an answer is dropped: it would otherwise sit
		// in the saved chat with nothing under it.
		s.forget(question)
		return Answer{}, err
	}
	if err := s.countRequest(); err != nil {
		return Answer{}, err
	}

	// The follow-ups follow this answer, so they come from the model that wrote
	// it. A failure here leaves the answer alone and shows no button.
	suggestions := s.suggestions(ctx, current, key, text, reply)
	if _, err := s.record(chatID, "assistant", reply, used, suggestions, true); err != nil {
		return Answer{}, err
	}

	return Answer{
		Text:        reply,
		Provider:    current.Provider,
		Model:       current.Model,
		Tools:       used,
		Suggestions: suggestions,
	}, nil
}

// resolveEndpoint turns the operator's base URL into the address to call. An
// empty base URL uses the provider's own endpoint.
func resolveEndpoint(provider, baseURL string) string {
	base := strings.TrimSuffix(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return DefaultEndpoint(provider)
	}

	switch provider {
	case ProviderAnthropic:
		if strings.HasSuffix(base, "/messages") {
			return base
		}
		return base + "/messages"
	case ProviderOpenAI, ProviderCompatible:
		if strings.HasSuffix(base, "/chat/completions") {
			return base
		}
		return base + "/chat/completions"
	}
	return base
}

// today is the local date the limit is counted against, so the limit resets at
// the operator's midnight rather than UTC's.
func today() string {
	return time.Now().Format("2006-01-02")
}

func (s *Service) usedToday() (int, error) {
	var count int
	err := s.database.QueryRow(`SELECT requests FROM assistant_usage WHERE day = ?`, today()).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the assistant usage: %w", err)
	}
	return count, nil
}

func (s *Service) countRequest() error {
	_, err := s.database.Exec(`
		INSERT INTO assistant_usage (day, requests) VALUES (?, 1)
		ON CONFLICT(day) DO UPDATE SET requests = requests + 1`, today())
	if err != nil {
		return fmt.Errorf("record the assistant request: %w", err)
	}
	return nil
}
