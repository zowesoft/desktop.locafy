// Package terminal owns Locafy's integrated terminal: one interactive shell
// session per tab, attached to a pseudo-terminal the engine owns and streamed
// as raw bytes to xterm.js (ADR-0024). Nothing a terminal prints or receives is
// logged or stored anywhere.
package terminal

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/process"
	"locafy.dev/desktop/internal/projects"
)

// The surfaces a session can be opened from.
const (
	ScopeGlobal  = "global"
	ScopeProject = "project"
)

// Events the manager emits, keyed by session id.
const (
	EventOutput = "terminal:output"
	EventExit   = "terminal:exit"
)

var (
	ErrNoShell     = errors.New("no usable shell was found on this machine")
	ErrNotFound    = errors.New("that terminal session does not exist")
	ErrUnsupported = errors.New("the interactive shell is unavailable on this machine")
	errClosed      = errors.New("that terminal session is closing")
)

// Session is what the interface needs to render a tab.
type Session struct {
	ID        string `json:"id"`
	Scope     string `json:"scope"`
	ProjectID string `json:"projectId"`
	// Shell is the program that was started, and Description says why it was
	// chosen; the tab writes both on its first line.
	Shell       string `json:"shell"`
	Description string `json:"description"`
	Directory   string `json:"directory"`
	PID         int    `json:"pid"`
}

// Spec describes one shell to start: the program, its arguments (empty in
// production — Locafy never builds a command line the user did not type), the
// folder it runs in and the environment it inherits.
type Spec struct {
	Command string
	Args    []string
	Dir     string
	Env     []string
	Cols    uint16
	Rows    uint16
}

// Process is the pseudo-terminal one session runs on. Each platform provides
// it; the rest of the package never sees ConPTY or a Unix master fd.
type Process interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Wait() (int, error)
	Pid() int
}

// startPTY opens a shell on a pseudo-terminal; it is the platform seam.
var startPTY = platformStart

// resolveShell finds the shell to run; it is a seam so a test describes one.
var resolveShell = discoverShell

// closeGrace is how long a closing session's shell is given to exit after its
// pseudo-terminal is closed before its process tree is terminated (ADR-0013).
var closeGrace = 2 * time.Second

type session struct {
	info    Session
	process Process
	closed  bool
}

// Manager runs terminal sessions and streams their bytes. Output is never
// written to the log store, the database or a file: it exists in xterm.js.
type Manager struct {
	database *sql.DB
	emit     func(name string, data any)

	mu       sync.Mutex
	sessions map[string]*session
}

// NewManager returns a manager for sessions in database. emit may be nil.
func NewManager(database *sql.DB, emit func(string, any)) *Manager {
	return &Manager{database: database, emit: emit, sessions: map[string]*session{}}
}

// Start opens one session for a surface: the user's home directory for a
// global tab, the project's root for a project tab.
func (m *Manager) Start(scope string, projectID string) (Session, error) {
	shell, err := resolveShell()
	if err != nil {
		return Session{}, err
	}
	directory, err := m.directoryFor(scope, projectID)
	if err != nil {
		return Session{}, err
	}

	spec := Spec{
		Command: shell.Command,
		Dir:     directory,
		// The engine's own environment plus the same local CA every process
		// Locafy starts receives, so curl inside the tab trusts local HTTPS
		// (ADR-0023).
		Env:  network.CertificateEnvironment(os.Environ()),
		Cols: 80,
		Rows: 24,
	}
	ptyProcess, err := startPTY(spec)
	if err != nil {
		return Session{}, err
	}

	info := Session{
		ID:          db.NewID(),
		Scope:       scope,
		ProjectID:   projectID,
		Shell:       shell.Command,
		Description: shell.Description,
		Directory:   directory,
		PID:         ptyProcess.Pid(),
	}

	m.mu.Lock()
	m.sessions[info.ID] = &session{info: info, process: ptyProcess}
	m.mu.Unlock()

	go m.pump(info.ID, ptyProcess)
	return info, nil
}

// directoryFor names where a session starts: the project's root, or the
// operator's home directory for a global tab. The folder is fixed for the life
// of the session; a `cd` inside the shell does not move it.
func (m *Manager) directoryFor(scope string, projectID string) (string, error) {
	if scope == ScopeProject {
		project, err := projects.Get(m.database, projectID)
		if err != nil {
			return "", err
		}
		return project.RootPath, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve the home directory: %w", err)
	}
	return home, nil
}

// pump streams the session's bytes until it exits, then announces the exit
// code once. Terminal bytes stay in memory: nothing here reaches the log store.
func (m *Manager) pump(id string, ptyProcess Process) {
	buffer := make([]byte, 32*1024)
	for {
		read, err := ptyProcess.Read(buffer)
		if read > 0 {
			m.emitEvent(EventOutput, map[string]any{"id": id, "data": string(buffer[:read])})
		}
		if err != nil {
			break
		}
	}

	code, waitErr := ptyProcess.Wait()
	m.mu.Lock()
	delete(m.sessions, id)
	m.mu.Unlock()

	reason := ""
	if waitErr != nil && code == 0 {
		reason = waitErr.Error()
	}
	m.emitEvent(EventExit, map[string]any{"id": id, "code": code, "reason": reason})
}

// Write sends keystrokes to a session.
func (m *Manager) Write(id string, data string) error {
	ptyProcess, err := m.lookup(id)
	if err != nil {
		return err
	}
	if _, err := ptyProcess.Write([]byte(data)); err != nil {
		return fmt.Errorf("write to the terminal: %w", err)
	}
	return nil
}

// Resize reports the emulator's size to the shell.
func (m *Manager) Resize(id string, cols int, rows int) error {
	ptyProcess, err := m.lookup(id)
	if err != nil {
		return err
	}
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("a terminal size needs positive columns and rows")
	}
	if err := ptyProcess.Resize(uint16(cols), uint16(rows)); err != nil {
		return fmt.Errorf("resize the terminal: %w", err)
	}
	return nil
}

// Close ends a session: the pseudo-terminal is closed so the shell sees EOF,
// and a shell that has not exited within the grace is terminated with its tree
// (ADR-0013 and ADR-0024).
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	live, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return ErrNotFound
	}
	if live.closed {
		m.mu.Unlock()
		return errClosed
	}
	live.closed = true
	pid := live.info.PID
	m.mu.Unlock()

	_ = live.process.Close()
	go func() {
		time.Sleep(closeGrace)
		if pid > 0 {
			process.KillTree(pid)
		}
	}()
	return nil
}

// Sessions lists the live sessions, so a reopened tab can say what is running.
func (m *Manager) Sessions() []Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := make([]Session, 0, len(m.sessions))
	for _, live := range m.sessions {
		list = append(list, live.info)
	}
	return list
}

// StopAll ends every session; quitting Locafy must leave no shell behind.
func (m *Manager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Close(id)
	}
}

func (m *Manager) lookup(id string) (Process, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	live, ok := m.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	return live.process, nil
}

func (m *Manager) emitEvent(name string, data any) {
	if m.emit != nil {
		m.emit(name, data)
	}
}

// Shell is the program a session starts, with the reason it was chosen.
type Shell struct {
	Command     string
	Description string
}

// discoverShell resolves the shell to run: pwsh, then powershell, then the
// machine's COMSPEC on Windows; the login shell from $SHELL, then /bin/sh,
// elsewhere. Locafy does not assume zsh or bash.
func discoverShell() (Shell, error) {
	if runtime.GOOS == "windows" {
		for _, name := range []string{"pwsh.exe", "powershell.exe"} {
			if path, err := exec.LookPath(name); err == nil {
				return Shell{Command: path, Description: "Windows shell: " + name + " (found on PATH)"}, nil
			}
		}
		if comspec := strings.TrimSpace(os.Getenv("COMSPEC")); comspec != "" {
			if info, err := os.Stat(comspec); err == nil && !info.IsDir() {
				return Shell{Command: comspec, Description: "Windows shell: COMSPEC (" + comspec + ")"}, nil
			}
		}
		return Shell{}, fmt.Errorf("%w: looked for pwsh.exe, powershell.exe and COMSPEC", ErrNoShell)
	}

	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		if info, err := os.Stat(shell); err == nil && !info.IsDir() {
			return Shell{Command: shell, Description: "Login shell: $SHELL"}, nil
		}
	}
	for _, candidate := range []string{"/bin/sh", "/usr/bin/sh"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return Shell{Command: candidate, Description: "Fallback shell: " + candidate}, nil
		}
	}
	return Shell{}, fmt.Errorf("%w: $SHELL did not resolve and /bin/sh is missing", ErrNoShell)
}
