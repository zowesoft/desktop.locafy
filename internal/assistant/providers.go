package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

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

// buildRequest turns one prompt into the provider's own request. The answer is
// streamed, so every request asks for an event stream.
func buildRequest(provider, endpoint, model, key, prompt string) (*http.Request, error) {
	var (
		body   string
		header = http.Header{}
		target = endpoint
	)

	switch provider {
	case ProviderAnthropic:
		payload, err := json.Marshal(map[string]any{
			"model":      model,
			"max_tokens": 2048,
			"stream":     true,
			"messages":   []map[string]string{{"role": "user", "content": prompt}},
		})
		if err != nil {
			return nil, err
		}
		body = string(payload)
		header.Set("x-api-key", key)
		header.Set("anthropic-version", "2023-06-01")
	case ProviderOpenAI, ProviderCompatible:
		payload, err := json.Marshal(map[string]any{
			"model":    model,
			"stream":   true,
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		})
		if err != nil {
			return nil, err
		}
		body = string(payload)
		header.Set("Authorization", "Bearer "+key)
	case ProviderGoogle:
		payload, err := json.Marshal(map[string]any{
			"contents": []map[string]any{{"parts": []map[string]string{{"text": prompt}}}},
		})
		if err != nil {
			return nil, err
		}
		body = string(payload)
		parsed, err := url.Parse(endpoint)
		if err != nil {
			return nil, fmt.Errorf("the base URL is not valid: %w", err)
		}
		parsed.Path = strings.TrimSuffix(parsed.Path, "/") + "/models/" + url.PathEscape(model) + ":streamGenerateContent"
		query := parsed.Query()
		query.Set("alt", "sse")
		query.Set("key", key)
		parsed.RawQuery = query.Encode()
		target = parsed.String()
		header.Set("x-goog-api-key", key)
	default:
		return nil, fmt.Errorf("unsupported provider %q", provider)
	}

	header.Set("Content-Type", "application/json")
	header.Set("Accept", "text/event-stream")

	request, err := http.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header = header
	return request, nil
}

// chunk reads one server-sent event payload and returns the text it carries. A
// payload that carries no text is legal: providers send keep-alives and tool
// frames on the same stream.
func chunk(provider, payload string) (string, error) {
	if strings.TrimSpace(payload) == "" || payload == "[DONE]" {
		return "", nil
	}

	var frame map[string]any
	if err := json.Unmarshal([]byte(payload), &frame); err != nil {
		// A provider may send an unlabelled keep-alive; it is not a failure.
		return "", nil
	}
	if message := providerError(frame); message != "" {
		return "", errors.New(message)
	}

	switch provider {
	case ProviderAnthropic:
		if frame["type"] == "content_block_delta" {
			if delta, ok := frame["delta"].(map[string]any); ok {
				if text, ok := delta["text"].(string); ok {
					return text, nil
				}
			}
		}
	case ProviderOpenAI, ProviderCompatible:
		choices, _ := frame["choices"].([]any)
		if len(choices) > 0 {
			choice, _ := choices[0].(map[string]any)
			if delta, ok := choice["delta"].(map[string]any); ok {
				if text, ok := delta["content"].(string); ok {
					return text, nil
				}
			}
		}
	case ProviderGoogle:
		candidates, _ := frame["candidates"].([]any)
		if len(candidates) > 0 {
			candidate, _ := candidates[0].(map[string]any)
			if content, ok := candidate["content"].(map[string]any); ok {
				parts, _ := content["parts"].([]any)
				var text strings.Builder
				for _, part := range parts {
					if entry, ok := part.(map[string]any); ok {
						if value, ok := entry["text"].(string); ok {
							text.WriteString(value)
						}
					}
				}
				return text.String(), nil
			}
		}
	}
	return "", nil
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
