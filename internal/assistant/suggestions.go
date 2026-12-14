package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxSuggestions keeps the row of buttons short.
const maxSuggestions = 3

// suggestionTimeout bounds the extra request, so a slow provider never delays
// the answer the owner has already read.
const suggestionTimeout = 20 * time.Second

// suggestionPrompt asks for the follow-ups in a shape this file can read.
const suggestionPrompt = `You write follow-up questions for the Locafy desktop assistant.
The owner asked:
%s

The assistant answered:
%s

Write three short questions the owner could ask next, based on that answer.
Each question must be under 8 words and must be about this machine or this engine.
Do not repeat the owner's question.
Answer with a JSON array of three strings and nothing else.`

// suggestions asks the provider for follow-ups that fit the answer. Any failure
// gives no buttons rather than a failed answer: the answer itself has arrived.
func (s *Service) suggestions(ctx context.Context, current Settings, key, question, answer string) []string {
	if strings.TrimSpace(answer) == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, suggestionTimeout)
	defer cancel()

	reply, err := s.suggestionText(ctx, current, key, fmt.Sprintf(suggestionPrompt, question, answer))
	if err != nil {
		return nil
	}
	return parseSuggestions(reply)
}

// suggestionText sends one short request and returns the model's reply.
func (s *Service) suggestionText(ctx context.Context, current Settings, key, prompt string) (string, error) {
	endpoint := s.endpoint(current.Provider, current.BaseURL)

	var (
		body    map[string]any
		headers map[string]string
	)
	switch current.Provider {
	case ProviderAnthropic:
		body = map[string]any{
			"model":      current.Model,
			"max_tokens": 400,
			"messages":   []any{map[string]any{"role": "user", "content": prompt}},
		}
		headers = map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}
	case ProviderGoogle:
		body = map[string]any{
			"contents": []any{map[string]any{
				"role":  "user",
				"parts": []any{map[string]any{"text": prompt}},
			}},
		}
		parsed, err := url.Parse(endpoint)
		if err != nil {
			return "", err
		}
		parsed.Path = strings.TrimSuffix(parsed.Path, "/") + "/models/" + url.PathEscape(current.Model) + ":generateContent"
		endpoint = parsed.String()
		headers = map[string]string{"x-goog-api-key": key}
	default:
		body = map[string]any{
			"model":      current.Model,
			"max_tokens": 400,
			"messages":   []any{map[string]any{"role": "user", "content": prompt}},
		}
		headers = map[string]string{"Authorization": "Bearer " + key}
	}

	encoded, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	for name, value := range headers {
		request.Header.Set(name, value)
	}

	response, err := s.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", fmt.Errorf("the provider answered %d", response.StatusCode)
	}

	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		return "", err
	}
	switch current.Provider {
	case ProviderAnthropic:
		blocks, _ := frame["content"].([]any)
		var text strings.Builder
		for _, raw := range blocks {
			block, _ := raw.(map[string]any)
			if piece, ok := block["text"].(string); ok {
				text.WriteString(piece)
			}
		}
		return text.String(), nil
	case ProviderGoogle:
		candidates, _ := frame["candidates"].([]any)
		if len(candidates) == 0 {
			return "", errors.New("no candidates")
		}
		candidate, _ := candidates[0].(map[string]any)
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		var text strings.Builder
		for _, raw := range parts {
			part, _ := raw.(map[string]any)
			if piece, ok := part["text"].(string); ok {
				text.WriteString(piece)
			}
		}
		return text.String(), nil
	}

	choices, _ := frame["choices"].([]any)
	if len(choices) == 0 {
		return "", errors.New("no choices")
	}
	choice, _ := choices[0].(map[string]any)
	message, _ := choice["message"].(map[string]any)
	text, _ := message["content"].(string)
	return text, nil
}

// parseSuggestions reads the questions out of the model's reply. It accepts a
// JSON array, which is what the prompt asks for, and falls back to the lines
// that read as questions when a model adds its own words.
func parseSuggestions(reply string) []string {
	text := strings.TrimSpace(reply)
	if text == "" {
		return nil
	}

	var list []string
	if start := strings.Index(text, "["); start >= 0 {
		if end := strings.LastIndex(text, "]"); end > start {
			if err := json.Unmarshal([]byte(text[start:end+1]), &list); err != nil {
				list = nil
			}
		}
	}
	if len(list) == 0 {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			line = strings.TrimLeft(line, "-*+• ")
			line = strings.Trim(line, `"'`)
			line = strings.TrimSpace(line)
			if strings.HasSuffix(line, "?") {
				list = append(list, line)
			}
		}
	}

	seen := map[string]bool{}
	kept := make([]string, 0, maxSuggestions)
	for _, suggestion := range list {
		suggestion = strings.Join(strings.Fields(suggestion), " ")
		if suggestion == "" || len([]rune(suggestion)) > 80 || seen[suggestion] {
			continue
		}
		seen[suggestion] = true
		kept = append(kept, suggestion)
		if len(kept) == maxSuggestions {
			break
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
