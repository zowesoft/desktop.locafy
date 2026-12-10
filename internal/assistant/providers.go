package assistant

// The providers the assistant can talk to. Each is a client of the same
// streaming text interface; ADR-0027 records the choice.
const (
	ProviderAnthropic  = "anthropic"
	ProviderOpenAI     = "openai"
	ProviderGoogle     = "google"
	ProviderCompatible = "openai-compatible"
)

// Provider is one choice in the assistant settings. Models are suggestions the
// operator may replace: Locafy never assumes a name it has not been given.
type Provider struct {
	ID           string
	Label        string
	Models       []string
	NeedsBaseURL bool
	// KeyHint tells the operator where a key comes from.
	KeyHint string
}

// Providers lists the supported providers in the order the settings offer them.
func Providers() []Provider {
	return []Provider{
		{
			ID:      ProviderAnthropic,
			Label:   "Anthropic",
			Models:  []string{"claude-sonnet-4-5", "claude-opus-4-1", "claude-haiku-4-5"},
			KeyHint: "console.anthropic.com",
		},
		{
			ID:      ProviderOpenAI,
			Label:   "OpenAI",
			Models:  []string{"gpt-5", "gpt-5-mini", "gpt-4.1"},
			KeyHint: "platform.openai.com",
		},
		{
			ID:      ProviderGoogle,
			Label:   "Google",
			Models:  []string{"gemini-2.5-pro", "gemini-2.5-flash"},
			KeyHint: "aistudio.google.com",
		},
		{
			ID:           ProviderCompatible,
			Label:        "OpenAI-compatible",
			NeedsBaseURL: true,
			KeyHint:      "your endpoint's own documentation",
		},
	}
}

// KnownProvider reports whether id names a provider this build supports.
func KnownProvider(id string) bool {
	for _, provider := range Providers() {
		if provider.ID == id {
			return true
		}
	}
	return false
}

// DefaultEndpoint is the address a provider is called at when the operator has
// not set a base URL.
func DefaultEndpoint(provider string) string {
	switch provider {
	case ProviderAnthropic:
		return "https://api.anthropic.com/v1/messages"
	case ProviderOpenAI:
		return "https://api.openai.com/v1/chat/completions"
	case ProviderGoogle:
		return "https://generativelanguage.googleapis.com/v1beta"
	}
	return ""
}

// providerError reads the error shape the four providers share closely enough
// to report it without guessing.
func providerError(frame map[string]any) string {
	raw, ok := frame["error"]
	if !ok {
		return ""
	}
	switch value := raw.(type) {
	case map[string]any:
		if message, ok := value["message"].(string); ok && message != "" {
			return message
		}
	case string:
		if value != "" {
			return value
		}
	}
	return "the provider refused the request"
}
