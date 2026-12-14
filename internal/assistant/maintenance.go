package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/projects"
)

// These three tools are the assistant's own. They do not go through the engine
// API, so the CLI and the MCP server do not get them: the API's callers stay on
// the recorded-application surface, and only the in-app assistant, which already
// runs in this process with a database handle, may sweep a folder, name a
// port holder, or run a terminal command. Their writes are still logged as
// `assistant`, like every other write the assistant makes.

// cleanableFolders is the allow list for a folder sweep. A name is on this list
// by the folder's own name, at any depth inside the project, and nothing else
// may be removed: source, configuration and the owner's own folders are never
// swept. Every entry is a folder a build or a run recreates.
var cleanableFolders = map[string]bool{
	"node_modules": true,
	".next":        true,
	"dist":         true,
	"build":        true,
	"target":       true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	".turbo":       true,
	".cache":       true,
	"vendor":       true,
}

// Maintenance is the assistant's local tool surface over the database. It finds
// who holds a port, sweeps allow-listed build and dependency folders out of a
// stopped managed project, and runs one terminal command inside a project
// folder (or the home folder). The operations are in sub-interfaces so a test
// can stub one without the other.
//
// A terminal command can reach anywhere a shell can, whatever folder it
// starts in, so it runs only after the owner agrees in the panel. approvals
// is that gate; it is nil until SetTools wires it, and then every command is
// refused. The folder limit stays as a starting point, never as the lock.
type Maintenance struct {
	database *sql.DB
	// approvals asks the owner before a terminal command runs. Nil refuses.
	approvals *approvals
}

// NewMaintenance returns the maintenance tools over database.
func NewMaintenance(database *sql.DB) *Maintenance {
	return &Maintenance{database: database}
}

func maintenanceTools() []Tool {
	schema := func(properties map[string]any, required ...string) map[string]any {
		body := map[string]any{
			"type":                 "object",
			"properties":           properties,
			"additionalProperties": false,
		}
		if len(required) > 0 {
			sort.Strings(required)
			body["required"] = required
		}
		return body
	}
	return []Tool{
		{
			Name:        "locafy_find_port_owner",
			Description: "Find who is listening on a TCP port: the process name and id, and whether it is another Locafy application. Read-only; it stops nothing.",
			Write:       false,
			Schema: schema(map[string]any{
				"port": map[string]any{"type": "integer"},
			}, "port"),
		},
		{
			Name:        "locafy_clean_project_folders",
			Description: "Delete build and dependency folders the project can recreate (node_modules, .next, dist, build, target, .venv, __pycache__, .turbo, .cache, vendor) inside a project. With no folders named, every such folder found is listed and nothing is deleted. The project must be stopped, its applications and services not running, and it must be a managed project: a linked project's folders are the owner's and are never swept. Say exactly what will go and wait for the owner to agree before deleting.",
			Write:       true,
			Schema: schema(map[string]any{
				"project": map[string]any{"type": "string"},
				"folders": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}, "project"),
		},
		{
			Name:        "locafy_run_terminal_command",
			Description: "Run one shell command on this machine and return its output, exit code, and whether it was cut short. Before anything runs, the exact command and the folder it would run in are shown in the assistant panel and the command runs only if the owner agrees: a folder limit is not a sandbox, because a shell can reach anywhere. It runs in a project folder when project is named, else in the owner's home folder; directory names a subfolder inside that folder and is refused outside it. Output stops at 32 KB and a run stops after timeout_seconds (default 60, at most 120). There is no interactive input: a command that waits for typing times out. Use curl with --resolve here to prove a local domain routes through the proxy without editing hosts.",
			Write:       true,
			Schema: schema(map[string]any{
				"command":         map[string]any{"type": "string"},
				"project":         map[string]any{"type": "string"},
				"directory":       map[string]any{"type": "string"},
				"timeout_seconds": map[string]any{"type": "integer"},
			}, "command"),
		},
	}
}

// Call runs one maintenance tool and returns the answer as JSON text.
func (m *Maintenance) Call(name string, args map[string]any) (string, error) {
	return m.CallContext(context.Background(), name, args)
}

// CallContext runs one maintenance tool under ctx. A terminal command waits
// for approval inside it, under the same context the owner's Stop cancels.
func (m *Maintenance) CallContext(ctx context.Context, name string, args map[string]any) (string, error) {
	switch name {
	case "locafy_find_port_owner":
		return m.findPortOwner(args)
	case "locafy_clean_project_folders":
		return m.cleanProjectFolders(args)
	case "locafy_run_terminal_command":
		return m.runTerminalCommand(ctx, args)
	}
	return "", fmt.Errorf("no maintenance tool named %q", name)
}

// findPortOwner names the process listening on the port, and whether Locafy
// started it. It never stops the holder: freeing a port is the owner's call.
func (m *Maintenance) findPortOwner(args map[string]any) (string, error) {
	port, ok := integerArg(args, "port")
	if !ok || port < 1 || port > 65535 {
		return "", fmt.Errorf("port is required and must be between 1 and 65535")
	}

	listeners, err := listeningPorts()
	if err != nil {
		return "", err
	}
	holder, found := holderOn(port, listeners)
	if !found {
		return jsonText(map[string]any{
			"port": port,
			"free": true,
		})
	}

	owner := "another program"
	if name, ok := m.locafyAppOnPort(port); ok {
		owner = name
	}
	process := holder.Process
	if process == "" {
		process = "a program"
	}
	return jsonText(map[string]any{
		"port":    port,
		"free":    false,
		"pid":     holder.PID,
		"process": process,
		"owner":   owner,
		"detail":  fmt.Sprintf("Port %d is used by %s (PID %d).", port, process, holder.PID),
	})
}

// locafyAppOnPort names a running Locafy application whose recorded port is
// this port. A recorded port alone is not evidence: the application must also
// be starting or running, and the port is what the supervisor recorded while
// it listened. A stopped application's last port proves nothing about the
// process holding it now.
func (m *Maintenance) locafyAppOnPort(port int) (string, bool) {
	if m.database == nil || port <= 0 {
		return "", false
	}
	var name string
	err := m.database.QueryRow(`SELECT name FROM applications
		WHERE deleted_at IS NULL AND status IN ('starting', 'running') AND port = ?
		LIMIT 1`, port).Scan(&name)
	if err != nil {
		return "", false
	}
	return name, true
}

type cleanResult struct {
	Project string   `json:"project"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept,omitempty"`
	Skipped []string `json:"skipped,omitempty"`
}

// cleanProjectFolders sweeps allow-listed folders from a stopped managed
// project. With no folders named it only lists what it would remove; with
// folders named it removes exactly those, refusing anything off the list.
func (m *Maintenance) cleanProjectFolders(args map[string]any) (string, error) {
	reference := textArg(args, "project")
	if strings.TrimSpace(reference) == "" {
		return "", fmt.Errorf("project is required")
	}
	project, err := m.resolveProject(reference)
	if err != nil {
		return "", err
	}
	if project.Kind == projects.KindLinked {
		return "", fmt.Errorf("%w: %s is linked, so its folders are the owner's and are never swept", projects.ErrLinkedKeepsFiles, project.Name)
	}
	if err := m.refuseWhileRunning(project.ID); err != nil {
		return "", err
	}

	root, err := filepath.Abs(project.RootPath)
	if err != nil {
		return "", fmt.Errorf("resolve the project folder: %w", err)
	}
	root = filepath.Clean(root)

	found, err := findCleanable(root)
	if err != nil {
		return "", err
	}

	requested := stringListArg(args, "folders")
	result := cleanResult{Project: project.Name, Removed: []string{}}

	if len(requested) == 0 {
		// Preview: name what would go, delete nothing.
		result.Kept = found
		return jsonText(result)
	}

	want := map[string]bool{}
	for _, entry := range requested {
		want[filepath.ToSlash(filepath.Clean(entry))] = true
	}
	for _, relative := range found {
		if !want[relative] {
			result.Kept = append(result.Kept, relative)
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(relative))
		if err := refuseOutsideRoot(root, target); err != nil {
			return "", err
		}
		if err := os.RemoveAll(target); err != nil {
			return "", fmt.Errorf("remove %s: %w", relative, err)
		}
		result.Removed = append(result.Removed, relative)
	}
	for _, entry := range requested {
		cleaned := filepath.ToSlash(filepath.Clean(entry))
		if !contains(result.Removed, cleaned) && !contains(result.Kept, cleaned) {
			result.Skipped = append(result.Skipped, cleaned)
		}
	}

	if len(result.Removed) > 0 {
		detail := strings.Join(result.Removed, ", ")
		if err := activity.LogAs(m.database, activity.ActorAssistant, activity.ScopeProject, project.ID, "Project folders cleaned", detail); err != nil {
			return "", err
		}
	}
	return jsonText(result)
}

// resolveProject accepts an id or a unique name, like the engine tools do.
func (m *Maintenance) resolveProject(reference string) (projects.Project, error) {
	reference = strings.TrimSpace(reference)
	if byID, err := projects.Get(m.database, reference); err == nil {
		return byID, nil
	} else if !errors.Is(err, projects.ErrNotFound) {
		return projects.Project{}, err
	}
	list, err := projects.List(m.database)
	if err != nil {
		return projects.Project{}, err
	}
	var matches []projects.Project
	for _, project := range list {
		if strings.EqualFold(project.Name, reference) {
			matches = append(matches, project)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return projects.Project{}, fmt.Errorf("no project matches %q", reference)
	}
	return projects.Project{}, fmt.Errorf("%q names more than one project; use its id", reference)
}

// refuseWhileRunning refuses a sweep while any application or service of the
// project is starting, running or stopping: deleting folders under a live
// process is exactly the accident the refusal exists to stop.
func (m *Maintenance) refuseWhileRunning(projectID string) error {
	var running int
	if err := m.database.QueryRow(`
		SELECT (SELECT COUNT(*) FROM applications
			WHERE project_id = ? AND deleted_at IS NULL AND status IN ('starting', 'running', 'stopping'))
			+ (SELECT COUNT(*) FROM services
			WHERE project_id = ? AND deleted_at IS NULL AND status IN ('starting', 'running', 'stopping'))`,
		projectID, projectID).Scan(&running); err != nil {
		return fmt.Errorf("read the running parts of the project: %w", err)
	}
	if running > 0 {
		return fmt.Errorf("%w: %s has a part starting, running or stopping", projects.ErrProjectBusy, "the project")
	}
	return nil
}

// findCleanable walks root and returns the folders whose own name is on the
// allow list, as slash paths relative to root, sorted. A found folder is not
// descended into: its contents go with it, whatever they are named.
func findCleanable(root string) ([]string, error) {
	found := []string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() || path == root {
			return nil
		}
		if cleanableFolders[entry.Name()] {
			relative, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return nil
			}
			found = append(found, filepath.ToSlash(relative))
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan the project folder: %w", err)
	}
	sort.Strings(found)
	return found, nil
}

// refuseOutsideRoot is the second lock on a removal: the resolved target must
// stay strictly inside the project root, never the root itself.
func refuseOutsideRoot(root string, target string) error {
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to remove a folder outside the project: %s", target)
	}
	return nil
}

func integerArg(args map[string]any, name string) (int, bool) {
	switch value := args[name].(type) {
	case float64:
		return int(value), true
	case int:
		return value, true
	case int64:
		return int(value), true
	}
	return 0, false
}

func textArg(args map[string]any, name string) string {
	value, _ := args[name].(string)
	return value
}

func stringListArg(args map[string]any, name string) []string {
	raw, ok := args[name].([]any)
	if !ok {
		if list, ok := args[name].([]string); ok {
			return list
		}
		return nil
	}
	list := make([]string, 0, len(raw))
	for _, entry := range raw {
		if text, ok := entry.(string); ok && strings.TrimSpace(text) != "" {
			list = append(list, text)
		}
	}
	return list
}

func contains(list []string, value string) bool {
	for _, entry := range list {
		if entry == value {
			return true
		}
	}
	return false
}

func jsonText(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
