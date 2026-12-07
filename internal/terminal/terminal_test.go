package terminal

import (
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/process"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/settings"
)

// fakeProcess is a session that never produces output until it is closed, so a
// test can inspect what the manager asked for without a real shell.
type fakeProcess struct {
	closed chan struct{}
	once   sync.Once
}

func newFakeProcess() *fakeProcess { return &fakeProcess{closed: make(chan struct{})} }

func (f *fakeProcess) Read(buffer []byte) (int, error) {
	<-f.closed
	return 0, io.EOF
}
func (f *fakeProcess) Write(buffer []byte) (int, error) { return len(buffer), nil }
func (f *fakeProcess) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}
func (f *fakeProcess) Resize(cols uint16, rows uint16) error { return nil }
func (f *fakeProcess) Wait() (int, error)                    { return 0, nil }
func (f *fakeProcess) Pid() int                              { return 4242 }

// stubProfiles replaces this machine's shells with the given list for one test.
func stubProfiles(t *testing.T, profiles ...Profile) {
	t.Helper()
	previous := profileSource
	profileSource = func() []Profile { return profiles }
	t.Cleanup(func() { profileSource = previous })
}

func TestStartUsesTheDefaultProfileAndTheHomeDirectory(t *testing.T) {
	stubProfiles(t,
		Profile{ID: "one", Name: "First shell", Command: "fake-shell", Default: true},
		Profile{ID: "two", Name: "Second shell", Command: "other-shell"},
	)
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })
	var started Spec
	startPTY = func(spec Spec) (Process, error) {
		started = spec
		return newFakeProcess(), nil
	}

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(manager.StopAll)

	if started.Command != "fake-shell" || session.Shell != "fake-shell" {
		t.Fatalf("shell = %q / %q, want the default profile's shell", started.Command, session.Shell)
	}
	if session.ProfileID != "one" || session.Description != "First shell" {
		t.Fatalf("session = %+v, want the default profile named", session)
	}
	home, _ := os.UserHomeDir()
	if started.Dir != home || session.Directory != home {
		t.Fatalf("directory = %q / %q, want the home directory %q", started.Dir, session.Directory, home)
	}
	if session.ID == "" || session.PID != 4242 || session.Scope != ScopeGlobal {
		t.Fatalf("session = %+v, want an identified global session", session)
	}
	if started.Cols != 80 || started.Rows != 24 {
		t.Fatalf("size = %dx%d, want the 80x24 default", started.Cols, started.Rows)
	}
}

func TestStartUsesTheChosenProfile(t *testing.T) {
	stubProfiles(t,
		Profile{ID: "one", Name: "First shell", Command: "fake-shell", Default: true},
		Profile{ID: "two", Name: "Second shell", Command: "other-shell", Args: []string{"--login", "-i"}},
	)
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })
	var started Spec
	startPTY = func(spec Spec) (Process, error) {
		started = spec
		return newFakeProcess(), nil
	}

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "", "two")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(manager.StopAll)

	if started.Command != "other-shell" || len(started.Args) != 2 || started.Args[0] != "--login" {
		t.Fatalf("started = %+v, want the chosen profile and its arguments", started)
	}
	if session.ProfileID != "two" {
		t.Fatalf("profile = %q, want two", session.ProfileID)
	}

	if _, err := manager.Start(ScopeGlobal, "", "gone"); !errors.Is(err, ErrNoProfile) {
		t.Fatalf("err = %v, want the missing-profile refusal", err)
	}
}

func TestStartReportsAMissingShell(t *testing.T) {
	stubProfiles(t)

	manager := NewManager(nil, nil)
	if _, err := manager.Start(ScopeGlobal, "", ""); !errors.Is(err, ErrNoShell) {
		t.Fatalf("err = %v, want the missing-shell refusal", err)
	}
}

func TestWriteAndResizeNameTheSession(t *testing.T) {
	stubProfiles(t, Profile{ID: "one", Name: "Shell", Command: "fake-shell", Default: true})
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })
	startPTY = func(spec Spec) (Process, error) { return newFakeProcess(), nil }

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(manager.StopAll)

	if err := manager.Write(session.ID, "echo hi\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := manager.Resize(session.ID, 100, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := manager.Resize(session.ID, 0, 40); err == nil {
		t.Fatal("resize accepted a zero column count")
	}
	if err := manager.Write("no-such-session", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want the unknown-session refusal", err)
	}
	if err := manager.Close("no-such-session"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want the unknown-session refusal", err)
	}
}

// Closing a session really ends the shell Locafy started, using its process
// tree — the rule a quit depends on.
func TestCloseEndsTheRealShell(t *testing.T) {
	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "", "")
	if errors.Is(err, ErrUnsupported) || errors.Is(err, ErrNoShell) {
		t.Skipf("this machine cannot start a shell: %v", err)
	}
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if !process.Alive(session.PID) {
		t.Fatalf("the shell %d is not running after start", session.PID)
	}

	if err := manager.Close(session.ID); err != nil {
		t.Fatalf("close: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for process.Alive(session.PID) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if process.Alive(session.PID) {
		t.Fatalf("the shell %d outlived its session", session.PID)
	}
}

// Quitting Locafy ends every session, so no shell outlives the engine.
func TestStopAllEndsEverySession(t *testing.T) {
	stubProfiles(t, Profile{ID: "one", Name: "Shell", Command: "fake-shell", Default: true})
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })

	started := make(chan *fakeProcess, 2)
	startPTY = func(spec Spec) (Process, error) {
		process := newFakeProcess()
		started <- process
		return process, nil
	}

	manager := NewManager(nil, nil)
	for range 2 {
		if _, err := manager.Start(ScopeGlobal, "", ""); err != nil {
			t.Fatalf("start: %v", err)
		}
	}
	manager.StopAll()

	for range 2 {
		select {
		case ptyProcess := <-started:
			select {
			case <-ptyProcess.closed:
			case <-time.After(time.Second):
				t.Fatal("a session was left open after StopAll")
			}
		default:
			t.Fatal("startPTY was not called twice")
		}
	}
}

// The platform PTY really runs a program: the marker comes back through the
// pseudo-terminal and the exit code is reported.
func TestPseudoTerminalRunsACommandAndReportsItsExit(t *testing.T) {
	spec := Spec{Cols: 80, Rows: 24, Env: os.Environ()}
	if runtime.GOOS == "windows" {
		spec.Command = "cmd.exe"
		spec.Args = []string{"/c", "echo locafy-pty-ok"}
	} else {
		spec.Command = "/bin/sh"
		spec.Args = []string{"-c", "echo locafy-pty-ok"}
	}

	ptyProcess, err := platformStart(spec)
	if errors.Is(err, ErrUnsupported) {
		t.Skipf("this machine has no pseudo-console: %v", err)
	}
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer ptyProcess.Close()

	if err := ptyProcess.Resize(100, 40); err != nil {
		t.Fatalf("resize: %v", err)
	}

	output := make(chan string, 1)
	go func() {
		var collected strings.Builder
		buffer := make([]byte, 4096)
		for {
			read, err := ptyProcess.Read(buffer)
			if read > 0 {
				collected.Write(buffer[:read])
				if strings.Contains(collected.String(), "locafy-pty-ok") {
					output <- collected.String()
					return
				}
			}
			if err != nil {
				output <- collected.String()
				return
			}
		}
	}()

	select {
	case text := <-output:
		if !strings.Contains(text, "locafy-pty-ok") {
			t.Fatalf("output = %q, want the marker through the pseudo-terminal", text)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the marker did not arrive within 20s")
	}

	code, err := ptyProcess.Wait()
	if err != nil || code != 0 {
		t.Fatalf("exit = %d, %v, want 0", code, err)
	}
}

// The list this machine offers is real: every profile names a program that
// exists, exactly one is the default, and the ids are unique.
func TestProfilesListTheMachineShells(t *testing.T) {
	profiles := DiscoverProfiles()
	if len(profiles) == 0 {
		t.Skip("this machine has no shell to offer")
	}

	seen := map[string]bool{}
	defaults := 0
	for _, profile := range profiles {
		if profile.ID == "" || profile.Name == "" {
			t.Fatalf("profile %+v has no id or name", profile)
		}
		if seen[profile.ID] {
			t.Fatalf("profile id %q was listed twice", profile.ID)
		}
		seen[profile.ID] = true
		if _, err := os.Stat(profile.Command); err != nil {
			t.Fatalf("profile %q names %q, which does not exist: %v", profile.ID, profile.Command, err)
		}
		if profile.Default {
			defaults++
		}
	}
	if defaults != 1 {
		t.Fatalf("%d profiles are marked default, want exactly one", defaults)
	}
	if runtime.GOOS == "windows" && !seen["command-prompt"] {
		t.Fatalf("the profile list %v does not include Command Prompt", seen)
	}
}

// terminalDatabase is a migrated database, so a manager can keep its notes
// between sessions the way a running engine does.
func terminalDatabase(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return database
}

// A tab reopens with the shell last chosen for its surface: the global tab and
// each project keep their own choice.
func TestStartReopensWithTheLastChosenProfile(t *testing.T) {
	stubProfiles(t,
		Profile{ID: "one", Name: "First shell", Command: "fake-shell", Default: true},
		Profile{ID: "two", Name: "Second shell", Command: "other-shell"},
	)
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })
	startPTY = func(spec Spec) (Process, error) { return newFakeProcess(), nil }

	database := terminalDatabase(t)
	manager := NewManager(database, nil)
	t.Cleanup(manager.StopAll)

	if _, err := manager.Start(ScopeGlobal, "", "two"); err != nil {
		t.Fatalf("start with the chosen shell: %v", err)
	}
	reopened, err := manager.Start(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("start with no choice: %v", err)
	}
	if reopened.ProfileID != "two" || reopened.Shell != "other-shell" {
		t.Fatalf("reopened = %+v, want the global tab's last choice", reopened)
	}

	project, err := projects.Create(database, t.TempDir(), "Remembers shells")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	fresh, err := manager.Start(ScopeProject, project.ID, "")
	if err != nil {
		t.Fatalf("start a project tab: %v", err)
	}
	if fresh.ProfileID != "one" {
		t.Fatalf("profile = %q, want the default for a project with no choice", fresh.ProfileID)
	}

	if _, err := manager.Start(ScopeProject, project.ID, "two"); err != nil {
		t.Fatalf("choose a project shell: %v", err)
	}
	again, err := manager.Start(ScopeProject, project.ID, "")
	if err != nil {
		t.Fatalf("reopen the project tab: %v", err)
	}
	if again.ProfileID != "two" {
		t.Fatalf("profile = %q, want the project's last choice", again.ProfileID)
	}
	stillGlobal, err := manager.Start(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("reopen the global tab: %v", err)
	}
	if stillGlobal.ProfileID != "two" {
		t.Fatalf("profile = %q, want the global choice left alone", stillGlobal.ProfileID)
	}
}

// A remembered shell that is no longer on this machine falls back to the
// default instead of leaving the tab with an error.
func TestStartFallsBackWhenTheRememberedProfileIsGone(t *testing.T) {
	stubProfiles(t,
		Profile{ID: "one", Name: "First shell", Command: "fake-shell", Default: true},
		Profile{ID: "two", Name: "Second shell", Command: "other-shell"},
	)
	previousPTY := startPTY
	t.Cleanup(func() { startPTY = previousPTY })
	startPTY = func(spec Spec) (Process, error) { return newFakeProcess(), nil }

	database := terminalDatabase(t)
	if err := settings.SetString(database, profileSettingKey(ScopeGlobal, ""), "uninstalled-shell"); err != nil {
		t.Fatalf("store a stale choice: %v", err)
	}

	manager := NewManager(database, nil)
	t.Cleanup(manager.StopAll)
	session, err := manager.Start(ScopeGlobal, "", "")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if session.ProfileID != "one" {
		t.Fatalf("profile = %q, want the default when the chosen shell is gone", session.ProfileID)
	}
}
