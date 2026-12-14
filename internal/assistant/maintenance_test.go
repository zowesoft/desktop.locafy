package assistant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/mcp"
)

// seedProject writes a managed project at root with the given kind, and returns
// its id.
func seedProject(t *testing.T, database interface {
	Exec(query string, args ...any) (interface{ RowsAffected() (int64, error) }, error)
}, id string, name string, root string, kind string) {
	t.Helper()
	_, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES (?, ?, ?, ?)`, id, name, root, kind)
	if err != nil {
		t.Fatalf("seed project: %v", err)
	}
}

func TestFindPortOwnerNamesTheHolderAndAFreePort(t *testing.T) {
	previous := listeningPorts
	listeningPorts = func() ([]portHolder, error) {
		return []portHolder{{Port: 8000, PID: 4242, Process: "python.exe"}}, nil
	}
	t.Cleanup(func() { listeningPorts = previous })

	database := openDatabase(t)
	root := t.TempDir()
	_, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root)
	if err != nil {
		t.Fatalf("seed project: %v", err)
	}
	_, err = database.Exec(`INSERT INTO applications (id, project_id, name, directory, start_command, status, port) VALUES ('a1', 'p1', 'Other App', '.', 'npm run dev', 'running', 8000)`)
	if err != nil {
		t.Fatalf("seed application: %v", err)
	}

	maintenance := NewMaintenance(database)

	answer, err := maintenance.Call("locafy_find_port_owner", map[string]any{"port": float64(8000)})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	var holder struct {
		Port    int    `json:"port"`
		Free    bool   `json:"free"`
		PID     int    `json:"pid"`
		Process string `json:"process"`
		Owner   string `json:"owner"`
	}
	if err := json.Unmarshal([]byte(answer), &holder); err != nil {
		t.Fatalf("decode: %v (%s)", err, answer)
	}
	if holder.Port != 8000 || holder.Free || holder.PID != 4242 || holder.Process != "python.exe" {
		t.Fatalf("holder = %+v, want port 8000 held by python.exe pid 4242", holder)
	}
	if holder.Owner != "Other App" {
		t.Fatalf("owner = %q, want the running Locafy application on that port", holder.Owner)
	}

	answer, err = maintenance.Call("locafy_find_port_owner", map[string]any{"port": float64(8099)})
	if err != nil {
		t.Fatalf("call free: %v", err)
	}
	var free struct {
		Port int  `json:"port"`
		Free bool `json:"free"`
	}
	if err := json.Unmarshal([]byte(answer), &free); err != nil {
		t.Fatalf("decode free: %v", err)
	}
	if !free.Free || free.Port != 8099 {
		t.Fatalf("free = %+v, want port 8099 free", free)
	}

	if _, err := maintenance.Call("locafy_find_port_owner", map[string]any{}); err == nil {
		t.Fatal("a port-less call succeeded, want a refusal")
	}
}

func TestCleanProjectFoldersListsThenDeletesOnlyWhatWasNamed(t *testing.T) {
	database := openDatabase(t)
	root := t.TempDir()
	_, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root)
	if err != nil {
		t.Fatalf("seed project: %v", err)
	}
	for _, folder := range []string{"node_modules", "web/.next", "src", "dist"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", folder, err)
		}
		if err := os.WriteFile(filepath.Join(root, folder, "keep.txt"), []byte("x"), 0o644); err != nil {
			t.Fatalf("write in %s: %v", folder, err)
		}
	}

	maintenance := NewMaintenance(database)

	// No folders named: a preview that deletes nothing.
	answer, err := maintenance.Call("locafy_clean_project_folders", map[string]any{"project": "Demo"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !strings.Contains(answer, `"node_modules"`) || !strings.Contains(answer, `"web/.next"`) || !strings.Contains(answer, `"dist"`) {
		t.Fatalf("preview = %s, want the cleanable folders listed", answer)
	}
	if strings.Contains(answer, `"src"`) {
		t.Fatalf("preview = %s, want source folders never listed", answer)
	}
	for _, folder := range []string{"node_modules", "dist"} {
		if _, err := os.Stat(filepath.Join(root, folder)); err != nil {
			t.Fatalf("preview deleted %s: %v", folder, err)
		}
	}

	// One folder named: only that one goes.
	answer, err = maintenance.Call("locafy_clean_project_folders", map[string]any{
		"project": "Demo",
		"folders": []any{"node_modules", "../outside", "src"},
	})
	if err != nil {
		t.Fatalf("clean: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules still there after the sweep: %v", err)
	}
	for _, folder := range []string{"web/.next", "src", "dist"} {
		if _, err := os.Stat(filepath.Join(root, folder)); err != nil {
			t.Fatalf("%s was swept but was not named: %v", folder, err)
		}
	}
	if !strings.Contains(answer, `"removed":["node_modules"]`) {
		t.Fatalf("answer = %s, want node_modules removed", answer)
	}
	if !strings.Contains(answer, `"../outside"`) {
		t.Fatalf("answer = %s, want the outside path reported skipped", answer)
	}

	var actor, action, detail string
	if err := database.QueryRow(`SELECT actor, action, detail FROM activity_logs WHERE actor = 'assistant' ORDER BY rowid DESC LIMIT 1`).Scan(&actor, &action, &detail); err != nil {
		t.Fatalf("read the activity entry: %v", err)
	}
	if actor != string(activity.ActorAssistant) || !strings.Contains(detail, "node_modules") {
		t.Fatalf("entry = %q %q %q, want the assistant's sweep recorded", actor, action, detail)
	}
}

func TestCleanProjectFoldersRefusesALinkedProjectAndARunningOne(t *testing.T) {
	database := openDatabase(t)
	linkedRoot := t.TempDir()
	_, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Linked Site', ?, 'linked')`, linkedRoot)
	if err != nil {
		t.Fatalf("seed linked project: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(linkedRoot, "node_modules"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	maintenance := NewMaintenance(database)
	if _, err := maintenance.Call("locafy_clean_project_folders", map[string]any{}); err == nil {
		t.Fatal("a project-less sweep succeeded, want a refusal")
	}
	if _, err := maintenance.Call("locafy_clean_project_folders", map[string]any{"project": "p1", "folders": []any{"node_modules"}}); err == nil {
		t.Fatal("a linked project was swept, want a refusal")
	}
	if _, err := os.Stat(filepath.Join(linkedRoot, "node_modules")); err != nil {
		t.Fatalf("the linked project's folder is gone: %v", err)
	}

	managedRoot := t.TempDir()
	_, err = database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p2', 'Live Demo', ?, 'managed')`, managedRoot)
	if err != nil {
		t.Fatalf("seed managed project: %v", err)
	}
	_, err = database.Exec(`INSERT INTO applications (id, project_id, name, directory, start_command, status) VALUES ('a1', 'p2', 'Web', '.', 'npm run dev', 'running')`)
	if err != nil {
		t.Fatalf("seed application: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(managedRoot, "dist"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := maintenance.Call("locafy_clean_project_folders", map[string]any{"project": "p2", "folders": []any{"dist"}}); err == nil {
		t.Fatal("a running project's folder was swept, want a refusal")
	}
	if _, err := os.Stat(filepath.Join(managedRoot, "dist")); err != nil {
		t.Fatalf("the running project's folder is gone: %v", err)
	}
}

func TestTheMaintenanceToolsAreTheAssistantAlone(t *testing.T) {
	// The MCP definitions are the shared surface of the CLI and the MCP
	// server. The maintenance tools must not appear there.
	for _, definition := range mcp.Definitions(true) {
		if definition.Name == "locafy_find_port_owner" || definition.Name == "locafy_clean_project_folders" {
			t.Fatalf("the shared surface carries %q, want it assistant-only", definition.Name)
		}
	}

	// Wired, the assistant offers them; unwired, it does not.
	database := openDatabase(t)
	wired := NewEngineToolsWithMaintenance(database)
	names := map[string]bool{}
	for _, tool := range wired.List() {
		names[tool.Name] = true
	}
	if !names["locafy_find_port_owner"] || !names["locafy_clean_project_folders"] {
		t.Fatalf("wired tools = %v, want both maintenance tools offered", names)
	}
	unwired := NewEngineTools()
	for _, tool := range unwired.List() {
		if tool.Name == "locafy_find_port_owner" || tool.Name == "locafy_clean_project_folders" {
			t.Fatalf("unwired tools offer %q", tool.Name)
		}
	}
}
