package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
)

// Version is the MCP protocol revision this server speaks when the client asks
// for one it does not know.
const Version = "2025-06-18"

// ServerVersion names this implementation to the client.
const ServerVersion = "1.0.0"

// request is one JSON-RPC message. Notifications carry no id and get no answer.
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server answers one MCP client over stdio. It is created per process and
// keeps no state between calls except the write permission.
type Server struct {
	allowWrites bool
	dial        func() (*Client, error)
	out         io.Writer
}

// Serve runs the protocol until the input ends. Messages are newline-delimited
// JSON, as the stdio transport requires; only protocol answers go to out, so a
// log line can never corrupt the stream.
func Serve(allowWrites bool, in io.Reader, out io.Writer) error {
	return ServeWithClient(allowWrites, in, out, Dial)
}

// ServeWithClient is Serve with a known way to reach the engine, so a test can
// drive the protocol without a process.
func ServeWithClient(allowWrites bool, in io.Reader, out io.Writer, dial func() (*Client, error)) error {
	server := &Server{allowWrites: allowWrites, dial: dial, out: out}
	// A tool argument can be a whole project list, so the default 64 KB line
	// limit is not enough.
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)
	writer := bufio.NewWriter(out)
	defer writer.Flush()

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var message request
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			server.reply(writer, response{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "the message is not JSON"}})
			continue
		}
		if message.JSONRPC == "" {
			message.JSONRPC = "2.0"
		}
		if message.ID == nil {
			// A notification, such as notifications/initialized: act on it and
			// send nothing, because there is no id to answer.
			continue
		}
		server.reply(writer, server.handle(message))
		writer.Flush()
	}
	return scanner.Err()
}

func (s *Server) reply(writer *bufio.Writer, answer response) {
	encoded, err := json.Marshal(answer)
	if err != nil {
		encoded, _ = json.Marshal(response{JSONRPC: "2.0", Error: &rpcError{Code: -32603, Message: "the answer could not be encoded"}})
	}
	writer.Write(encoded)
	writer.WriteByte('\n')
}

// handle answers one request. A tool failure is a result with isError, not a
// protocol error, so the model can read the reason and try again.
func (s *Server) handle(message request) response {
	answer := response{JSONRPC: "2.0", ID: message.ID}

	switch message.Method {
	case "initialize":
		answer.Result = map[string]any{
			"protocolVersion": s.protocolVersion(message.Params),
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false, "subscribe": false},
			},
			"serverInfo": map[string]any{"name": "locafy", "version": ServerVersion},
			"instructions": "Locafy runs local development projects. Use the read tools to inspect projects, " +
				"applications, services, domains, logs and scaffolds. " + s.writeInstruction(),
		}
	case "ping":
		answer.Result = map[string]any{}
	case "tools/list":
		listed := []map[string]any{}
		for _, candidate := range visibleTools(s.allowWrites) {
			listed = append(listed, map[string]any{
				"name":        candidate.name,
				"description": candidate.description,
				"inputSchema": candidate.schema,
				"annotations": map[string]any{
					"readOnlyHint": !candidate.write,
				},
			})
		}
		answer.Result = map[string]any{"tools": listed}
	case "tools/call":
		answer.Result = s.callTool(message.Params)
	case "resources/list":
		answer.Result = map[string]any{"resources": []map[string]any{
			{"uri": "locafy://status", "name": "Engine status", "description": "Engine, proxy and route state.", "mimeType": "application/json"},
			{"uri": "locafy://projects", "name": "Projects", "description": "Every project with its derived lifecycle.", "mimeType": "application/json"},
		}}
	case "resources/read":
		result, err := s.readResource(message.Params)
		if err != nil {
			answer.Error = &rpcError{Code: -32603, Message: err.Error()}
		} else {
			answer.Result = result
		}
	case "prompts/list":
		answer.Result = map[string]any{"prompts": []any{}}
	default:
		answer.Error = &rpcError{Code: -32601, Message: fmt.Sprintf("unknown method %q", message.Method)}
	}
	return answer
}

func (s *Server) writeInstruction() string {
	if s.allowWrites {
		return "Starting, stopping and scaffolding are allowed and are recorded with actor mcp."
	}
	return "This server is read-only: it was started without --allow-writes, so every tool that changes something is hidden."
}

// protocolVersion echoes the client's revision when it is one this server
// knows, because a client may speak an older revision than the server's own.
func (s *Server) protocolVersion(params json.RawMessage) string {
	var body struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(params, &body); err == nil {
		switch body.ProtocolVersion {
		case "2024-11-05", "2025-03-26", Version:
			return body.ProtocolVersion
		}
	}
	return Version
}

func (s *Server) callTool(params json.RawMessage) any {
	var body struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(params, &body); err != nil {
		return failure("the tool call could not be read: " + err.Error())
	}
	chosen, allowed := findTool(body.Name, s.allowWrites)
	if !allowed {
		if _, hidden := findTool(body.Name, true); hidden {
			return failure(body.Name + " changes something, and this server was started without --allow-writes")
		}
		return failure("there is no tool called " + body.Name)
	}

	client, err := s.dial()
	if err != nil {
		return failure(err.Error())
	}
	result, err := chosen.call(client, body.Arguments)
	if err != nil {
		return failure(err.Error())
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(result)}},
		"isError": false,
	}
}

func failure(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func (s *Server) readResource(params json.RawMessage) (any, error) {
	var body struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(params, &body); err != nil {
		return nil, fmt.Errorf("the resource request could not be read: %w", err)
	}
	client, err := s.dial()
	if err != nil {
		return nil, err
	}
	var content json.RawMessage
	switch body.URI {
	case "locafy://status":
		content, err = client.call("GET", "/v1/health", nil)
	case "locafy://projects":
		content, err = client.call("GET", "/v1/projects", nil)
	default:
		return nil, fmt.Errorf("there is no resource %q", body.URI)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"contents": []map[string]any{{
		"uri": body.URI, "mimeType": "application/json", "text": string(content),
	}}}, nil
}

func urlPath(value string) string {
	return url.PathEscape(value)
}

func urlQuery(value string) string {
	return url.QueryEscape(value)
}
