package terminal

import (
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"locafy.dev/desktop/internal/process"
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

func TestStartUsesTheResolvedShellAndTheHomeDirectory(t *testing.T) {
	previousShell, previousPTY := resolveShell, startPTY
	t.Cleanup(func() { resolveShell, startPTY = previousShell, previousPTY })

	resolveShell = func() (Shell, error) {
		return Shell{Command: "fake-shell", Description: "test shell"}, nil
	}
	var started Spec
	startPTY = func(spec Spec) (Process, error) {
		started = spec
		return newFakeProcess(), nil
	}

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(manager.StopAll)

	if started.Command != "fake-shell" || session.Shell != "fake-shell" {
		t.Fatalf("shell = %q / %q, want the resolved shell", started.Command, session.Shell)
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

func TestStartReportsAMissingShell(t *testing.T) {
	previousShell := resolveShell
	t.Cleanup(func() { resolveShell = previousShell })
	resolveShell = func() (Shell, error) { return Shell{}, ErrNoShell }

	manager := NewManager(nil, nil)
	if _, err := manager.Start(ScopeGlobal, ""); !errors.Is(err, ErrNoShell) {
		t.Fatalf("err = %v, want the missing-shell refusal", err)
	}
}

func TestWriteAndResizeNameTheSession(t *testing.T) {
	previousShell, previousPTY := resolveShell, startPTY
	t.Cleanup(func() { resolveShell, startPTY = previousShell, previousPTY })
	resolveShell = func() (Shell, error) { return Shell{Command: "fake-shell"}, nil }
	startPTY = func(spec Spec) (Process, error) { return newFakeProcess(), nil }

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "")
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
	shell, err := discoverShell()
	if err != nil {
		t.Skipf("no shell on this machine: %v", err)
	}
	previousShell := resolveShell
	t.Cleanup(func() { resolveShell = previousShell })
	resolveShell = func() (Shell, error) { return shell, nil }

	manager := NewManager(nil, nil)
	session, err := manager.Start(ScopeGlobal, "")
	if errors.Is(err, ErrUnsupported) {
		t.Skipf("this machine has no pseudo-console: %v", err)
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

// Quitting Locafy ends every session, so no shell outlives the engine.
func TestStopAllEndsEverySession(t *testing.T) {
	previousShell, previousPTY := resolveShell, startPTY
	t.Cleanup(func() { resolveShell, startPTY = previousShell, previousPTY })
	resolveShell = func() (Shell, error) { return Shell{Command: "fake-shell"}, nil }

	started := make(chan *fakeProcess, 2)
	startPTY = func(spec Spec) (Process, error) {
		process := newFakeProcess()
		started <- process
		return process, nil
	}

	manager := NewManager(nil, nil)
	for range 2 {
		if _, err := manager.Start(ScopeGlobal, ""); err != nil {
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

func TestResolveShellFindsARunnableProgram(t *testing.T) {
	shell, err := discoverShell()
	if err != nil {
		t.Skipf("no shell on this machine: %v", err)
	}
	if _, err := os.Stat(shell.Command); err != nil {
		t.Fatalf("shell %q does not exist: %v", shell.Command, err)
	}
	if shell.Description == "" {
		t.Fatal("the shell was resolved without saying why it was chosen")
	}
}
