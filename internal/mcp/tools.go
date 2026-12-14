package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// tool is one MCP tool: its schema, whether it changes anything, and the API
// call behind it. A tool that changes something is listed and called only when
// the server was started with --allow-writes.
type tool struct {
	name        string
	description string
	write       bool
	schema      map[string]any
	call        func(c *Client, args map[string]any) (json.RawMessage, error)
}

// object builds a tool's input schema. A property is written as "name:type" and
// name? marks it optional; every other property is required.
func object(properties ...string) map[string]any {
	fields := map[string]any{}
	required := []string{}
	for _, property := range properties {
		name, kind, _ := strings.Cut(property, ":")
		optional := strings.HasSuffix(name, "?")
		name = strings.TrimSuffix(name, "?")
		body := map[string]any{"type": kind}
		if kind == "object" {
			body["additionalProperties"] = map[string]any{"type": "string"}
		}
		fields[name] = body
		if !optional {
			required = append(required, name)
		}
	}
	schema := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
	if len(required) > 0 {
		sort.Strings(required)
		schema["required"] = required
	}
	return schema
}

var tools = []tool{
	{
		name:        "locafy_status",
		description: "Engine state: version, start time, and the local proxy's listeners and route count.",
		schema:      object(),
		call: func(c *Client, _ map[string]any) (json.RawMessage, error) {
			return c.call("GET", "/v1/health", nil)
		},
	},
	{
		name:        "locafy_list_projects",
		description: "Every project with its id, root folder, kind and derived lifecycle.",
		schema:      object(),
		call: func(c *Client, _ map[string]any) (json.RawMessage, error) {
			return c.call("GET", "/v1/projects", nil)
		},
	},
	{
		name:        "locafy_get_project",
		description: "One project by id or unique name, with its record and derived lifecycle.",
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			return c.call("GET", "/v1/projects/"+id, nil)
		},
	},
	{
		name:        "locafy_list_applications",
		description: "The applications recorded for a project, with directory, framework, port and state.",
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			return c.call("GET", "/v1/projects/"+id+"/applications", nil)
		},
	},
	{
		name:        "locafy_list_services",
		description: "The services attached to a project, with engine, port and state.",
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			return c.call("GET", "/v1/projects/"+id+"/services", nil)
		},
	},
	{
		name:        "locafy_list_domains",
		description: "The local hostnames assigned in a project, with their application and port.",
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			return c.call("GET", "/v1/projects/"+id+"/domains", nil)
		},
	},
	{
		name:        "locafy_read_logs",
		description: "Recent captured output for a project, newest last. Optionally one application and a line count.",
		schema:      object("project:string", "application?:string", "lines?:integer"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			query := "?lines=" + number(args, "lines", 200)
			if application := text(args, "application"); application != "" {
				query += "&application=" + urlQuery(application)
			}
			return c.call("GET", "/v1/projects/"+id+"/logs"+query, nil)
		},
	},
	{
		name:        "locafy_list_recipes",
		description: "The framework recipes a scaffold can run, with their options and allowed values.",
		schema:      object(),
		call: func(c *Client, _ map[string]any) (json.RawMessage, error) {
			return c.call("GET", "/v1/scaffolds/recipes", nil)
		},
	},
	{
		name:        "locafy_list_activity",
		description: "Recent engine actions, newest first: what was created, started, stopped, changed or removed, and by whom.",
		schema:      object("limit?:integer"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("GET", "/v1/activity?limit="+number(args, "limit", 50), nil)
		},
	},
	{
		name:        "locafy_scaffold_status",
		description: "One scaffold run: its state, error and the output captured so far.",
		schema:      object("job:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("GET", "/v1/scaffolds/"+urlPath(text(args, "job")), nil)
		},
	},

	// Writes. Listed only with --allow-writes.
	{
		name:        "locafy_create_project",
		description: "Create a project from a name, or from a folder when path is given.",
		write:       true,
		schema:      object("name:string", "path?:string", "kind?:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			body := map[string]any{"name": text(args, "name")}
			if path := text(args, "path"); path != "" {
				body["path"] = path
			}
			if kind := text(args, "kind"); kind != "" {
				body["kind"] = kind
			}
			return c.call("POST", "/v1/projects", body)
		},
	},
	{
		name:        "locafy_import_project",
		description: "Register an existing folder as a linked project.",
		write:       true,
		schema:      object("path:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("POST", "/v1/projects", map[string]any{"path": text(args, "path"), "kind": "linked"})
		},
	},
	{
		name:        "locafy_add_application",
		description: "Record an application in a project without starting it.",
		write:       true,
		schema:      object("project:string", "name:string", "directory:string", "startCommand?:string", "stopCommand?:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			body := map[string]any{"name": text(args, "name"), "directory": text(args, "directory")}
			if command := text(args, "startCommand"); command != "" {
				body["startCommand"] = command
			}
			if command := text(args, "stopCommand"); command != "" {
				body["stopCommand"] = command
			}
			return c.call("POST", "/v1/projects/"+id+"/applications", body)
		},
	},
	{
		name:        "locafy_start_project",
		description: "Start every component of a project in dependency order and report what started.",
		write:       true,
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return projectAction(c, "start", text(args, "project"))
		},
	},
	{
		name:        "locafy_stop_project",
		description: "Stop every running component of a project and report what stopped.",
		write:       true,
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return projectAction(c, "stop", text(args, "project"))
		},
	},
	{
		name:        "locafy_restart_project",
		description: "Stop then start every component of a project and report what changed.",
		write:       true,
		schema:      object("project:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return projectAction(c, "restart", text(args, "project"))
		},
	},
	{
		name:        "locafy_start_application",
		description: "Start one application by id.",
		write:       true,
		schema:      object("application:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return applicationAction(c, "start", text(args, "application"))
		},
	},
	{
		name:        "locafy_stop_application",
		description: "Stop one application by id.",
		write:       true,
		schema:      object("application:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return applicationAction(c, "stop", text(args, "application"))
		},
	},
	{
		name:        "locafy_assign_domain",
		description: "Give an application a local hostname, routed through the proxy.",
		write:       true,
		schema:      object("project:string", "application:string", "hostname:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			return c.call("POST", "/v1/projects/"+id+"/domains", map[string]any{
				"applicationId": text(args, "application"),
				"hostname":      text(args, "hostname"),
			})
		},
	},
	{
		name:        "locafy_scaffold",
		description: "Run a framework recipe into a folder of a project, or into a new project when name is given. Returns the job at once; read it with locafy_scaffold_status.",
		write:       true,
		schema:      object("recipe:string", "project?:string", "directory?:string", "name?:string", "options?:object"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			body := map[string]any{"recipe": text(args, "recipe")}
			if options, ok := args["options"].(map[string]any); ok && len(options) > 0 {
				body["options"] = options
			}
			if name := text(args, "name"); name != "" {
				body["name"] = name
				return c.call("POST", "/v1/scaffolds", body)
			}
			project := text(args, "project")
			if project == "" {
				return nil, fmt.Errorf("scaffold needs a project, or a name for a new project")
			}
			id, err := resolveProject(c, project)
			if err != nil {
				return nil, err
			}
			body["directory"] = text(args, "directory")
			return c.call("POST", "/v1/projects/"+id+"/scaffolds", body)
		},
	},
	{
		name:        "locafy_cancel_scaffold",
		description: "Cancel a scaffold job that is still running. The output captured so far is kept.",
		write:       true,
		schema:      object("job:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("POST", "/v1/scaffolds/"+urlPath(text(args, "job"))+"/cancel", nil)
		},
	},
	{
		name:        "locafy_discard_scaffold",
		description: "Discard a finished scaffold job and the folder it created. Its output is lost.",
		write:       true,
		schema:      object("job:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("POST", "/v1/scaffolds/"+urlPath(text(args, "job"))+"/discard", nil)
		},
	},
	{
		name: "locafy_delete_project",
		description: "Delete a project's Locafy record. A linked project keeps its folder: only the registration is " +
			"removed, never the owner's files. Set deleteFiles to true to remove the folder of a managed project " +
			"inside the Locafy workspace; that is refused for a linked project and while any part of the project runs.",
		write:  true,
		schema: object("project:string", "deleteFiles?:boolean"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			id, err := resolveProject(c, text(args, "project"))
			if err != nil {
				return nil, err
			}
			path := "/v1/projects/" + id
			if deleteFiles, _ := args["deleteFiles"].(bool); deleteFiles {
				path += "?deleteFiles=true"
			}
			return c.call("DELETE", path, nil)
		},
	},
	{
		name:        "locafy_delete_application",
		description: "Delete an application: it is stopped first, then its Locafy record is removed. Its files always stay on disk.",
		write:       true,
		schema:      object("application:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("DELETE", "/v1/applications/"+urlPath(text(args, "application")), nil)
		},
	},
	{
		name:        "locafy_restart_application",
		description: "Stop then start one application by id.",
		write:       true,
		schema:      object("application:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return applicationAction(c, "restart", text(args, "application"))
		},
	},
	{
		name:        "locafy_start_service",
		description: "Start one service by id, such as a database or a mail server, and report what started.",
		write:       true,
		schema:      object("service:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return serviceAction(c, "start", text(args, "service"))
		},
	},
	{
		name:        "locafy_stop_service",
		description: "Stop one running service by id, such as a database or a mail server.",
		write:       true,
		schema:      object("service:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return serviceAction(c, "stop", text(args, "service"))
		},
	},
	{
		name:        "locafy_restart_service",
		description: "Stop then start one service by id, such as a database or a mail server.",
		write:       true,
		schema:      object("service:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return serviceAction(c, "restart", text(args, "service"))
		},
	},
	{
		name:        "locafy_remove_domain",
		description: "Release a local hostname from the proxy. The application keeps running.",
		write:       true,
		schema:      object("hostname:string"),
		call: func(c *Client, args map[string]any) (json.RawMessage, error) {
			return c.call("DELETE", "/v1/domains/"+urlPath(text(args, "hostname")), nil)
		},
	},
}

// Definition is a tool's public shape. The in-app assistant offers the same
// tools to a model, so its surface and the MCP server's cannot drift.
type Definition struct {
	Name        string
	Description string
	Write       bool
	Schema      map[string]any
}

// Definitions lists the tools a caller may offer, with every write tool
// included when allowWrites is true.
func Definitions(allowWrites bool) []Definition {
	visible := visibleTools(allowWrites)
	list := make([]Definition, 0, len(visible))
	for _, entry := range visible {
		list = append(list, Definition{
			Name:        entry.name,
			Description: entry.description,
			Write:       entry.write,
			Schema:      entry.schema,
		})
	}
	return list
}

// Invoke runs one tool by name. Write tools are allowed: the caller has already
// decided that its actor may act (the assistant runs with writes on by
// default, ADR-0027).
func Invoke(c *Client, name string, args map[string]any) (json.RawMessage, error) {
	entry, ok := findTool(name, true)
	if !ok {
		return nil, fmt.Errorf("no tool named %q", name)
	}
	return entry.call(c, args)
}

// visibleTools returns the tools this run may offer: a read-only server hides
// every tool that would change something.
func visibleTools(allowWrites bool) []tool {
	visible := make([]tool, 0, len(tools))
	for _, candidate := range tools {
		if candidate.write && !allowWrites {
			continue
		}
		visible = append(visible, candidate)
	}
	return visible
}

// findTool answers with the tool's definition and whether this run may call it.
func findTool(name string, allowWrites bool) (tool, bool) {
	for _, candidate := range tools {
		if candidate.name != name {
			continue
		}
		if candidate.write && !allowWrites {
			return tool{}, false
		}
		return candidate, true
	}
	return tool{}, false
}

func projectAction(c *Client, verb string, reference string) (json.RawMessage, error) {
	id, err := resolveProject(c, reference)
	if err != nil {
		return nil, err
	}
	return c.call("POST", "/v1/projects/"+id+"/"+verb, nil)
}

func applicationAction(c *Client, verb string, id string) (json.RawMessage, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("application is required")
	}
	return c.call("POST", "/v1/applications/"+urlPath(id)+"/"+verb, nil)
}

func serviceAction(c *Client, verb string, id string) (json.RawMessage, error) {
	if strings.TrimSpace(id) == "" {
		return nil, fmt.Errorf("service is required")
	}
	return c.call("POST", "/v1/services/"+urlPath(id)+"/"+verb, nil)
}

// resolveProject accepts an id or a unique name, because a model reads names
// more often than it remembers ids.
func resolveProject(c *Client, reference string) (string, error) {
	reference = strings.TrimSpace(reference)
	if reference == "" {
		return "", fmt.Errorf("project is required")
	}
	body, err := c.call("GET", "/v1/projects", nil)
	if err != nil {
		return "", err
	}
	var list []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return "", fmt.Errorf("read the project list: %w", err)
	}
	matches := []string{}
	for _, project := range list {
		if project.ID == reference || strings.EqualFold(project.Name, reference) {
			matches = append(matches, project.ID)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return "", fmt.Errorf("no project matches %q", reference)
	}
	return "", fmt.Errorf("%q names more than one project; use its id", reference)
}

func text(args map[string]any, name string) string {
	value, _ := args[name].(string)
	return value
}

func number(args map[string]any, name string, fallback int) string {
	if value, ok := args[name].(float64); ok && value > 0 {
		return fmt.Sprintf("%d", int(value))
	}
	return fmt.Sprintf("%d", fallback)
}
