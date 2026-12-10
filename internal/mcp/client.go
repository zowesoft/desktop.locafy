// Package mcp is Locafy's Model Context Protocol server: a stdio process that
// speaks JSON-RPC to an AI client and forwards each tool call to the running
// engine's local API (ADR-0022). It never opens the database and never starts a
// process, and it names itself as `mcp` on the activity entry of every write.
package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"locafy.dev/desktop/internal/api"
)

// ActorHeader tells the engine who asked for a request. The API applies it to
// that request only, so this server's writes carry `mcp` while the CLI's carry
// `cli` on the same engine.
const ActorHeader = "X-Locafy-Actor"

// Client talks to one engine: the endpoint the discovery file published.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	// Actor is the name this client's writes carry. Empty means `mcp`, so a
	// caller that is not the MCP server names itself explicitly.
	Actor string
}

// Dial reads the engine's discovery file and returns a client for it. It runs
// on the first tool call rather than at startup, so an MCP client can connect
// while Locafy is closed and receives a clear error when it calls a tool.
func Dial() (*Client, error) {
	return DialAs("mcp")
}

// DialAs is Dial with the actor a write is recorded as, so the in-app
// assistant's writes read `assistant` in the activity feed while the MCP
// server's read `mcp`.
func DialAs(actor string) (*Client, error) {
	published, err := api.ReadDiscovery()
	if err != nil {
		return nil, err
	}
	return &Client{
		BaseURL: fmt.Sprintf("http://127.0.0.1:%d", published.Port),
		Token:   published.Token,
		Actor:   actor,
		// A scaffold start probes the tools before it answers; the install
		// itself runs after the call returns.
		HTTP: &http.Client{Timeout: 60 * time.Second},
	}, nil
}

// do performs one request and returns the status and body. A non-nil body is
// sent as JSON. The actor header is always `mcp`: this process is the caller.
func (c *Client) do(method string, path string, body any) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, c.BaseURL+path, reader)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+c.Token)
	request.Header.Set("Accept", "application/json")
	actor := c.Actor
	if actor == "" {
		actor = "mcp"
	}
	request.Header.Set(ActorHeader, actor)
	response, err := c.HTTP.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return response.StatusCode, nil, err
	}
	return response.StatusCode, answer, nil
}

// call performs a request and fails on any non-2xx answer, with the engine's
// own message rather than a status number.
func (c *Client) call(method string, path string, body any) (json.RawMessage, error) {
	status, answer, err := c.do(method, path, body)
	if err != nil {
		return nil, fmt.Errorf("the engine did not answer: %w", err)
	}
	if status < 200 || status > 299 {
		var refusal struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(answer, &refusal) == nil && refusal.Error.Message != "" {
			return nil, fmt.Errorf("%s (%s)", refusal.Error.Message, refusal.Error.Code)
		}
		return nil, fmt.Errorf("the engine answered %d: %s", status, string(answer))
	}
	return answer, nil
}
