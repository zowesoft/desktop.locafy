package assistant

import (
	"fmt"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/mcp"
)

// Tool is one action the assistant may take. It is the MCP server's own tool
// definition, so the two surfaces cannot drift.
type Tool struct {
	Name        string
	Description string
	Write       bool
	Schema      map[string]any
}

// ToolRunner is the tool surface the assistant offers to a model.
type ToolRunner interface {
	List() []Tool
	Call(name string, args map[string]any) (string, error)
}

// EngineTools calls the engine's own JSON API through the MCP client, naming
// `assistant` as the actor, so every entry its writes record is attributed to
// the assistant (ADR-0027).
type EngineTools struct {
	// Dial returns a client for the running engine. It runs on each call, so a
	// tool call after the engine restarted reaches the new address.
	Dial func() (*mcp.Client, error)
}

// NewEngineTools returns the live tool surface of this machine.
func NewEngineTools() *EngineTools {
	return &EngineTools{Dial: func() (*mcp.Client, error) { return mcp.DialAs(string(activity.ActorAssistant)) }}
}

// List returns every tool, read and write. The assistant acts by default.
func (e *EngineTools) List() []Tool {
	definitions := mcp.Definitions(true)
	list := make([]Tool, 0, len(definitions))
	for _, definition := range definitions {
		list = append(list, Tool{
			Name:        definition.Name,
			Description: definition.Description,
			Write:       definition.Write,
			Schema:      definition.Schema,
		})
	}
	return list
}

// Call runs one tool and returns the engine's answer as JSON text, which is
// what a model reads back.
func (e *EngineTools) Call(name string, args map[string]any) (string, error) {
	client, err := e.Dial()
	if err != nil {
		return "", fmt.Errorf("the engine could not be reached: %w", err)
	}
	answer, err := mcp.Invoke(client, name, args)
	if err != nil {
		return "", err
	}
	return string(answer), nil
}
