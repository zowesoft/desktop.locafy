package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"locafy.dev/desktop/internal/mcp"
)

// answeredMaintenance returns a Maintenance with a gate wired that answers
// each command through its emit, the way the panel does through
// ApproveCommand / RefuseCommand, with the given answer. Every command shown
// is appended to shown, when one is given, with its exact command and folder.
func answeredMaintenance(database *sql.DB, agreed bool, shown *[]CommandApproval, mu *sync.Mutex) *Maintenance {
	var gate *approvals
	gate = newApprovals(func(name string, data any) {
		if name != EventApproval {
			return
		}
		payload, _ := data.(map[string]any)
		id, _ := payload["id"].(string)
		command, _ := payload["command"].(string)
		directory, _ := payload["directory"].(string)
		request := CommandApproval{ID: id, Command: command, Directory: directory}
		if shown != nil {
			guard := mu
			if guard == nil {
				*shown = append(*shown, request)
			} else {
				guard.Lock()
				*shown = append(*shown, request)
				guard.Unlock()
			}
		}
		gate.answer(id, agreed)
	})
	m := NewMaintenance(database)
	m.approvals = gate
	return m
}

func TestRunTerminalCommandRunsEchoAndRecordsIt(t *testing.T) {
	database := openDatabase(t)
	root := t.TempDir()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}

	var shown []CommandApproval
	maintenance := answeredMaintenance(database, true, &shown, nil)
	answer, err := maintenance.Call("locafy_run_terminal_command", map[string]any{
		"command": "echo hello-from-terminal",
		"project": "Demo",
	})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	var result struct {
		Command   string `json:"command"`
		ExitCode  int    `json:"exitCode"`
		Output    string `json:"output"`
		TimedOut  bool   `json:"timedOut"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(answer), &result); err != nil {
		t.Fatalf("decode: %v (%s)", err, answer)
	}
	if result.ExitCode != 0 {
		t.Fatalf("exitCode = %d, output = %s", result.ExitCode, result.Output)
	}
	if !strings.Contains(result.Output, "hello-from-terminal") {
		t.Fatalf("output = %q, want the echo text", result.Output)
	}
	if result.TimedOut || result.Truncated {
		t.Fatalf("result = %+v, want a plain run", result)
	}

	var action, detail string
	if err := database.QueryRow(`SELECT action, detail FROM activity_logs WHERE actor = 'assistant' ORDER BY rowid DESC LIMIT 1`).Scan(&action, &detail); err != nil {
		t.Fatalf("read the activity entry: %v", err)
	}
	if action != "Terminal command ran" || detail != "echo hello-from-terminal" {
		t.Fatalf("entry = %q %q, want the terminal command recorded", action, detail)
	}
}

func TestRunTerminalCommandRefusesAnOutsideFolderAndAnEmptyCommand(t *testing.T) {
	var shown []CommandApproval
	database := openDatabase(t)
	root := t.TempDir()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	maintenance := answeredMaintenance(database, true, &shown, nil)
	if _, err := maintenance.Call("locafy_run_terminal_command", map[string]any{
		"command":   "echo no",
		"project":   "Demo",
		"directory": "../outside",
	}); err == nil {
		t.Fatal("a command outside the project folder ran, want a refusal")
	}
	if _, err := maintenance.Call("locafy_run_terminal_command", map[string]any{
		"command": "  ",
		"project": "Demo",
	}); err == nil {
		t.Fatal("an empty command ran, want a refusal")
	}
	// A subfolder inside the project is allowed.
	if err := os.MkdirAll(filepath.Join(root, "web"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := maintenance.Call("locafy_run_terminal_command", map[string]any{
		"command":   "echo inside-web",
		"project":   "Demo",
		"directory": "web",
	}); err != nil {
		t.Fatalf("a subfolder inside the project was refused: %v", err)
	}
}

func TestRunTerminalCommandRefusedRunsNothing(t *testing.T) {
	var shown []CommandApproval
	database := openDatabase(t)
	root := t.TempDir()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	maintenance := answeredMaintenance(database, false, &shown, nil)
	_, err := maintenance.Call("locafy_run_terminal_command", map[string]any{"command": "echo should-not-run", "project": "Demo"})
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("call = %v, want the refusal", err)
	}
	if len(shown) != 1 || shown[0].Command != "echo should-not-run" {
		t.Fatalf("shown = %+v, want the one exact command", shown)
	}
	var refused int
	if err := database.QueryRow(`SELECT COUNT(*) FROM activity_logs WHERE action = 'Terminal command refused'`).Scan(&refused); err != nil {
		t.Fatalf("count refusals: %v", err)
	}
	if refused != 1 {
		t.Fatalf("refusals = %d, want the one refusal recorded", refused)
	}
}

func TestRunTerminalCommandWithoutAGateRunsNothing(t *testing.T) {
	database := openDatabase(t)
	root := t.TempDir()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	maintenance := NewMaintenance(database) // no gate wired: fail closed
	_, err := maintenance.Call("locafy_run_terminal_command", map[string]any{"command": "echo should-not-run", "project": "Demo"})
	if !errors.Is(err, ErrCommandRefused) {
		t.Fatalf("call = %v, want the refusal", err)
	}
}

func TestRunTerminalCommandCancelledWhileWaitingRunsNothing(t *testing.T) {
	database := openDatabase(t)
	root := t.TempDir()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES ('p1', 'Demo', ?, 'managed')`, root); err != nil {
		t.Fatalf("seed project: %v", err)
	}
	waiting := make(chan CommandApproval, 1)
	gate := newApprovals(func(name string, data any) {
		payload, _ := data.(map[string]any)
		id, _ := payload["id"].(string)
		command, _ := payload["command"].(string)
		directory, _ := payload["directory"].(string)
		waiting <- CommandApproval{ID: id, Command: command, Directory: directory}
	})
	gate.timeout = 30 * time.Second
	maintenance := NewMaintenance(database)
	maintenance.approvals = gate
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := maintenance.CallContext(ctx, "locafy_run_terminal_command", map[string]any{"command": "echo should-not-run", "project": "Demo"})
		done <- err
	}()
	select {
	case shown := <-waiting:
		if shown.Command != "echo should-not-run" {
			t.Fatalf("shown = %+v", shown)
		}
		cancel()
	case <-time.After(10 * time.Second):
		t.Fatal("never asked for approval")
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrCommandRefused) {
			t.Fatalf("call = %v, want refusal", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancel did not stop waiting")
	}
}

func TestRunTerminalCommandIsAssistantAloneAndMCPFree(t *testing.T) {
	for _, definition := range mcp.Definitions(true) {
		if definition.Name == "locafy_run_terminal_command" {
			t.Fatal("the shared MCP surface carries the terminal command")
		}
	}
	database := openDatabase(t)
	wired := NewEngineToolsWithMaintenance(database)
	found := false
	for _, tool := range wired.List() {
		if tool.Name == "locafy_run_terminal_command" {
			found = true
			if !tool.Write {
				t.Fatal("the terminal command tool must be marked as a write")
			}
		}
	}
	if !found {
		t.Fatal("the wired assistant does not offer the terminal command")
	}
	// The tools dispatcher routes it to Maintenance, not to the engine API.
	var routed ToolRunner = wired
	if _, err := routed.Call(context.Background(), "locafy_run_terminal_command", map[string]any{}); err == nil {
		t.Fatal("an empty terminal command succeeded through the dispatcher")
	}
}
