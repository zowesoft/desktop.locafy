package assistant

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// maxToolRounds bounds one answer: a model that keeps asking for tools stops
// after this many rounds instead of looping forever.
const maxToolRounds = 6

// systemPrompt tells the model what it is and groups its tools by job, so it
// picks a tool from the group it needs instead of reading every description. It
// also says plainly which actions change the machine.
const systemPrompt = `You are the Locafy assistant for this machine. Answer in short, plain sentences.

Your tools, by job:
- Look (read only, change nothing): locafy_status, locafy_list_projects, locafy_get_project, locafy_list_applications, locafy_list_services, locafy_list_domains, locafy_read_logs, locafy_list_activity, locafy_list_recipes, locafy_scaffold_status.
- Make (change this machine): locafy_create_project, locafy_import_project, locafy_add_application, locafy_scaffold, locafy_assign_domain.
- Run (change this machine): locafy_start_project, locafy_stop_project, locafy_restart_project, locafy_start_application, locafy_stop_application, locafy_restart_application, locafy_start_service, locafy_stop_service, locafy_restart_service, locafy_cancel_scaffold.
- Remove (change this machine, and cannot be undone): locafy_delete_project, locafy_delete_application, locafy_remove_domain, locafy_discard_scaffold.
- Machine (this app only, never leaves it): locafy_find_port_owner (who holds a port), locafy_clean_project_folders (sweep build folders from a stopped project; list first, delete only after the owner agrees), locafy_run_terminal_command (run one shell command and return its output; curl --resolve proves proxy routing without editing hosts; the exact command is shown to the owner first and runs only after the owner agrees, so a refusal means nothing ran).

Read with the Look tools before you say what is true, and do not guess counts or states.
Before a Remove tool, say exactly what will go and wait for the owner to agree.
A linked project keeps its folder: deleting it removes only the Locafy record.
When a port is taken, find its owner with locafy_find_port_owner first. Then start with that port argument: locafy_start_project or locafy_start_application with port set to a free port. A project port is only for a project with one runnable application; more than one runnable application cannot share one port, so use locafy_start_application for each one instead. Locafy rewrites the start command to the new port and starts it. Never delete and re-add an application just to change its port, and never stop a process Locafy did not start.
Say which actions you took.`

// converse asks the chosen provider, runs the tools it asks for, and asks again
// until it answers in text. Every piece of text is emitted as it arrives and
// every tool call is announced, so the panel can show what was done.
func (s *Service) converse(ctx context.Context, current Settings, key string, turns []Turn, tools []Tool) (string, []string, error) {
	switch current.Provider {
	case ProviderAnthropic:
		return s.converseAnthropic(ctx, current, key, turns, tools)
	case ProviderGoogle:
		return s.converseGoogle(ctx, current, key, turns, tools)
	}
	return s.converseOpenAI(ctx, current, key, turns, tools)
}

// toolWrites maps a tool name to whether it changes something.
func toolWrites(tools []Tool) map[string]bool {
	writes := make(map[string]bool, len(tools))
	for _, tool := range tools {
		writes[tool.Name] = tool.Write
	}
	return writes
}

// runTool runs one call and answers with the text the model reads back. A
// refusal is returned as an error object rather than aborting the answer: the
// model can explain the failure from the engine's own message.
func (s *Service) runTool(ctx context.Context, name string, arguments map[string]any, writes map[string]bool, used *[]string) string {
	*used = append(*used, name)
	write := writes[name]
	if s.emit != nil {
		s.emit(EventTool, map[string]any{"name": name, "write": write})
	}
	if s.tools == nil {
		return `{"error":"this build offers no tools"}`
	}
	answer, err := s.tools.Call(ctx, name, arguments)
	if err != nil {
		message, _ := json.Marshal(map[string]string{"error": err.Error()})
		if s.emit != nil {
			s.emit(EventTool, map[string]any{"name": name, "write": write, "error": err.Error()})
		}
		return string(message)
	}
	return answer
}

// streamSSE reads a provider's event stream and hands every payload to handle.
func (s *Service) streamSSE(request *http.Request, handle func(payload string) error) error {
	response, err := s.client.Do(request)
	if err != nil {
		return fmt.Errorf("the provider could not be reached: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		message := strings.TrimSpace(string(detail))
		if message == "" {
			message = http.StatusText(response.StatusCode)
		}
		return fmt.Errorf("the provider answered %d: %s", response.StatusCode, message)
	}

	reader := bufio.NewReader(response.Body)
	for {
		line, readErr := reader.ReadString('\n')
		if readErr != nil && readErr != io.EOF {
			return fmt.Errorf("the answer stopped early: %w", readErr)
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
			if payload == "[DONE]" {
				return nil
			}
			if payload != "" {
				if err := handle(payload); err != nil {
					return err
				}
			}
		}
		if readErr == io.EOF {
			return nil
		}
	}
}

func (s *Service) emitText(piece string, text *strings.Builder) {
	if piece == "" {
		return
	}
	text.WriteString(piece)
	if s.emit != nil {
		s.emit(EventDelta, map[string]string{"text": piece})
	}
}

// openAIToolCall is one call assembled from a streamed answer.
type openAIToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

func (s *Service) converseOpenAI(ctx context.Context, current Settings, key string, turns []Turn, tools []Tool) (string, []string, error) {
	endpoint := s.endpoint(current.Provider, current.BaseURL)
	messages := make([]map[string]any, 0, len(turns)*2+1)
	messages = append(messages, map[string]any{"role": "system", "content": systemPrompt})
	for _, turn := range turns {
		messages = append(messages, map[string]any{"role": "user", "content": turn.Question})
		if turn.Answer != "" {
			messages = append(messages, map[string]any{"role": "assistant", "content": turn.Answer})
		}
	}
	writes := toolWrites(tools)
	var text strings.Builder
	used := []string{}

	for round := 0; round < maxToolRounds; round++ {
		if err := ctx.Err(); err != nil {
			return text.String(), used, err
		}
		body := map[string]any{"model": current.Model, "stream": true, "messages": messages}
		if len(tools) > 0 {
			declarations := make([]map[string]any, 0, len(tools))
			for _, tool := range tools {
				declarations = append(declarations, map[string]any{
					"type": "function",
					"function": map[string]any{
						"name": tool.Name, "description": tool.Description, "parameters": tool.Schema,
					},
				})
			}
			body["tools"] = declarations
			body["tool_choice"] = "auto"
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return text.String(), used, err
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
		if err != nil {
			return text.String(), used, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "text/event-stream")
		request.Header.Set("Authorization", "Bearer "+key)

		var (
			calls     []*openAIToolCall
			roundText strings.Builder
		)
		err = s.streamSSE(request, func(payload string) error {
			var frame map[string]any
			if json.Unmarshal([]byte(payload), &frame) != nil {
				return nil
			}
			if message := providerError(frame); message != "" {
				return errors.New(message)
			}
			choices, _ := frame["choices"].([]any)
			if len(choices) == 0 {
				return nil
			}
			choice, _ := choices[0].(map[string]any)
			delta, _ := choice["delta"].(map[string]any)
			if content, ok := delta["content"].(string); ok {
				roundText.WriteString(content)
				s.emitText(content, &text)
			}
			rawCalls, _ := delta["tool_calls"].([]any)
			for _, raw := range rawCalls {
				entry, _ := raw.(map[string]any)
				index := len(calls) - 1
				if value, ok := entry["index"].(float64); ok {
					index = int(value)
				}
				if index < 0 {
					continue
				}
				for len(calls) <= index {
					calls = append(calls, &openAIToolCall{})
				}
				call := calls[index]
				if id, ok := entry["id"].(string); ok && id != "" {
					call.ID = id
				}
				if function, ok := entry["function"].(map[string]any); ok {
					if name, ok := function["name"].(string); ok {
						call.Name += name
					}
					if arguments, ok := function["arguments"].(string); ok {
						call.Arguments.WriteString(arguments)
					}
				}
			}
			return nil
		})
		if err != nil {
			return text.String(), used, err
		}

		pending := make([]*openAIToolCall, 0, len(calls))
		for _, call := range calls {
			if call.Name != "" {
				pending = append(pending, call)
			}
		}
		if len(pending) == 0 {
			break
		}

		assistantCalls := make([]map[string]any, 0, len(pending))
		for _, call := range pending {
			assistantCalls = append(assistantCalls, map[string]any{
				"id": call.ID, "type": "function",
				"function": map[string]any{"name": call.Name, "arguments": call.Arguments.String()},
			})
		}
		messages = append(messages, map[string]any{
			"role": "assistant", "content": roundText.String(), "tool_calls": assistantCalls,
		})
		for _, call := range pending {
			var arguments map[string]any
			if err := json.Unmarshal([]byte(call.Arguments.String()), &arguments); err != nil || arguments == nil {
				arguments = map[string]any{}
			}
			result := s.runTool(ctx, call.Name, arguments, writes, &used)
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": call.ID, "content": result})
		}
	}

	if strings.TrimSpace(text.String()) == "" {
		return "", used, errors.New("the provider returned an empty answer")
	}
	return text.String(), used, nil
}

// anthropicToolUse is one tool block assembled from a streamed answer.
type anthropicToolUse struct {
	ID    string
	Name  string
	Input strings.Builder
}

func (s *Service) converseAnthropic(ctx context.Context, current Settings, key string, turns []Turn, tools []Tool) (string, []string, error) {
	endpoint := s.endpoint(current.Provider, current.BaseURL)
	messages := make([]any, 0, len(turns)*2)
	for _, turn := range turns {
		messages = append(messages, map[string]any{"role": "user", "content": turn.Question})
		if turn.Answer != "" {
			messages = append(messages, map[string]any{"role": "assistant", "content": turn.Answer})
		}
	}
	writes := toolWrites(tools)
	var text strings.Builder
	used := []string{}

	for round := 0; round < maxToolRounds; round++ {
		if err := ctx.Err(); err != nil {
			return text.String(), used, err
		}
		body := map[string]any{
			"model": current.Model, "max_tokens": 2048, "stream": true, "messages": messages,
			"system": systemPrompt,
		}
		if len(tools) > 0 {
			declarations := make([]map[string]any, 0, len(tools))
			for _, tool := range tools {
				declarations = append(declarations, map[string]any{
					"name": tool.Name, "description": tool.Description, "input_schema": tool.Schema,
				})
			}
			body["tools"] = declarations
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return text.String(), used, err
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
		if err != nil {
			return text.String(), used, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "text/event-stream")
		request.Header.Set("x-api-key", key)
		request.Header.Set("anthropic-version", "2023-06-01")

		var (
			calls     []*anthropicToolUse
			roundText strings.Builder
		)
		err = s.streamSSE(request, func(payload string) error {
			var frame map[string]any
			if json.Unmarshal([]byte(payload), &frame) != nil {
				return nil
			}
			if message := providerError(frame); message != "" {
				return errors.New(message)
			}
			switch frame["type"] {
			case "content_block_start":
				block, _ := frame["content_block"].(map[string]any)
				if block["type"] == "tool_use" {
					call := &anthropicToolUse{}
					call.ID, _ = block["id"].(string)
					call.Name, _ = block["name"].(string)
					calls = append(calls, call)
				}
			case "content_block_delta":
				delta, _ := frame["delta"].(map[string]any)
				if piece, ok := delta["text"].(string); ok {
					roundText.WriteString(piece)
					s.emitText(piece, &text)
				}
				if partial, ok := delta["partial_json"].(string); ok && len(calls) > 0 {
					calls[len(calls)-1].Input.WriteString(partial)
				}
			}
			return nil
		})
		if err != nil {
			return text.String(), used, err
		}
		if len(calls) == 0 {
			break
		}

		content := []any{}
		if roundText.Len() > 0 {
			content = append(content, map[string]any{"type": "text", "text": roundText.String()})
		}
		for _, call := range calls {
			input := map[string]any{}
			if encoded := call.Input.String(); strings.TrimSpace(encoded) != "" {
				_ = json.Unmarshal([]byte(encoded), &input)
			}
			content = append(content, map[string]any{
				"type": "tool_use", "id": call.ID, "name": call.Name, "input": input,
			})
		}
		messages = append(messages, map[string]any{"role": "assistant", "content": content})

		results := []any{}
		for _, call := range calls {
			input := map[string]any{}
			if encoded := call.Input.String(); strings.TrimSpace(encoded) != "" {
				_ = json.Unmarshal([]byte(encoded), &input)
			}
			results = append(results, map[string]any{
				"type": "tool_result", "tool_use_id": call.ID,
				"content": s.runTool(ctx, call.Name, input, writes, &used),
			})
		}
		messages = append(messages, map[string]any{"role": "user", "content": results})
	}

	if strings.TrimSpace(text.String()) == "" {
		return "", used, errors.New("the provider returned an empty answer")
	}
	return text.String(), used, nil
}

// googleCall is one function call the model asked for.
type googleCall struct {
	Name string
	Args map[string]any
}

func (s *Service) converseGoogle(ctx context.Context, current Settings, key string, turns []Turn, tools []Tool) (string, []string, error) {
	base := s.endpoint(current.Provider, current.BaseURL)
	endpoint, err := url.Parse(base)
	if err != nil {
		return "", nil, fmt.Errorf("the base URL is not valid: %w", err)
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/") + "/models/" + url.PathEscape(current.Model) + ":streamGenerateContent"
	query := endpoint.Query()
	query.Set("alt", "sse")
	query.Set("key", key)
	endpoint.RawQuery = query.Encode()

	contents := make([]any, 0, len(turns)*2)
	for _, turn := range turns {
		contents = append(contents, map[string]any{
			"role": "user", "parts": []any{map[string]any{"text": turn.Question}},
		})
		if turn.Answer != "" {
			contents = append(contents, map[string]any{
				"role": "model", "parts": []any{map[string]any{"text": turn.Answer}},
			})
		}
	}
	writes := toolWrites(tools)
	var text strings.Builder
	used := []string{}

	for round := 0; round < maxToolRounds; round++ {
		if err := ctx.Err(); err != nil {
			return text.String(), used, err
		}
		body := map[string]any{
			"contents":          contents,
			"systemInstruction": map[string]any{"parts": []any{map[string]any{"text": systemPrompt}}},
		}
		if len(tools) > 0 {
			declarations := make([]map[string]any, 0, len(tools))
			for _, tool := range tools {
				declarations = append(declarations, map[string]any{
					"name": tool.Name, "description": tool.Description, "parameters": tool.Schema,
				})
			}
			body["tools"] = []any{map[string]any{"functionDeclarations": declarations}}
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return text.String(), used, err
		}

		request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(encoded))
		if err != nil {
			return text.String(), used, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "text/event-stream")
		request.Header.Set("x-goog-api-key", key)

		var (
			calls     []googleCall
			roundText strings.Builder
		)
		err = s.streamSSE(request, func(payload string) error {
			var frame map[string]any
			if json.Unmarshal([]byte(payload), &frame) != nil {
				return nil
			}
			if message := providerError(frame); message != "" {
				return errors.New(message)
			}
			candidates, _ := frame["candidates"].([]any)
			if len(candidates) == 0 {
				return nil
			}
			candidate, _ := candidates[0].(map[string]any)
			content, _ := candidate["content"].(map[string]any)
			parts, _ := content["parts"].([]any)
			for _, raw := range parts {
				part, _ := raw.(map[string]any)
				if piece, ok := part["text"].(string); ok {
					roundText.WriteString(piece)
					s.emitText(piece, &text)
				}
				if function, ok := part["functionCall"].(map[string]any); ok {
					name, _ := function["name"].(string)
					args, _ := function["args"].(map[string]any)
					calls = append(calls, googleCall{Name: name, Args: args})
				}
			}
			return nil
		})
		if err != nil {
			return text.String(), used, err
		}
		if len(calls) == 0 {
			break
		}

		modelParts := []any{}
		if roundText.Len() > 0 {
			modelParts = append(modelParts, map[string]any{"text": roundText.String()})
		}
		for _, call := range calls {
			modelParts = append(modelParts, map[string]any{
				"functionCall": map[string]any{"name": call.Name, "args": call.Args},
			})
		}
		contents = append(contents, map[string]any{"role": "model", "parts": modelParts})

		responseParts := []any{}
		for _, call := range calls {
			result := s.runTool(ctx, call.Name, call.Args, writes, &used)
			var parsed any
			if json.Unmarshal([]byte(result), &parsed) != nil {
				parsed = map[string]any{"result": result}
			}
			responseParts = append(responseParts, map[string]any{
				"functionResponse": map[string]any{"name": call.Name, "response": parsed},
			})
		}
		contents = append(contents, map[string]any{"role": "user", "parts": responseParts})
	}

	if strings.TrimSpace(text.String()) == "" {
		return "", used, errors.New("the provider returned an empty answer")
	}
	return text.String(), used, nil
}
