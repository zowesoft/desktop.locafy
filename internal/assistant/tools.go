package assistant

import (
	"context"
	"database/sql"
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

// ToolRunner is the tool surface the assistant offers to a model. Call takes
// the answer's context, so Stop cancels a tool that is waiting or running
// (a terminal command awaiting approval, or running, ends with the answer).
type ToolRunner interface {
	List() []Tool
	Call(ctx context.Context, name string, args map[string]any) (string, error)
}

// EngineTools calls the engine's own JSON API through the MCP client, naming
// `assistant` as the actor, so every entry its writes record is attributed to
// the assistant (ADR-0027).
type EngineTools struct {
	// Dial returns a client for the running engine. It runs on each call, so a
	// tool call after the engine restarted reaches the new address.
	Dial func() (*mcp.Client, error)
	// Maintenance is the assistant's own local tools (port owner, folder
	// sweep). They do not go through the API, so they are offered only here,
	// never to the CLI or the MCP server.
	Maintenance *Maintenance
}

// NewEngineTools returns the live tool surface of this machine.
func NewEngineTools() *EngineTools {
	return &EngineTools{Dial: func() (*mcp.Client, error) { return mcp.DialAs(string(activity.ActorAssistant)) }}
}

// NewEngineToolsWithMaintenance returns the engine tools plus the assistant's
// own local maintenance tools over database.
func NewEngineToolsWithMaintenance(database *sql.DB) *EngineTools {
	tools := NewEngineTools()
	tools.Maintenance = NewMaintenance(database)
	return tools
}

// List returns every tool, read and write. The assistant acts by default.
// The maintenance tools, when wired, join the engine's own list. They are
// the assistant's alone: the MCP definitions do not carry them.
func (e *EngineTools) List() []Tool {
	definitions := mcp.Definitions(true)
	list := make([]Tool, 0, len(definitions)+2)
	for _, definition := range definitions {
		list = append(list, Tool{
			Name:        definition.Name,
			Description: definition.Description,
			Write:       definition.Write,
			Schema:      definition.Schema,
		})
	}
	if e.Maintenance != nil {
		list = append(list, maintenanceTools()...)
	}
	return list
}

// Call runs one tool and returns the engine's answer as JSON text, which is
// what a model reads back. A maintenance tool, when wired, runs locally and
// never reaches the engine API.
func (e *EngineTools) Call(ctx context.Context, name string, args map[string]any) (string, error) {
	if e.Maintenance != nil && isMaintenanceTool(name) {
		return e.Maintenance.CallContext(ctx, name, args)
	}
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

func isMaintenanceTool(name string) bool {
	return name == "locafy_find_port_owner" || name == "locafy_clean_project_folders" || name == "locafy_run_terminal_command"
}
