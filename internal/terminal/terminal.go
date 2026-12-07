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
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/process"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/settings"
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
	// ProfileID names the shell the operator chose; Shell is the program it
	// started and Description is the profile's name for the tab's status line.
	ProfileID   string `json:"profileId"`
	Shell       string `json:"shell"`
	Description string `json:"description"`
	Directory   string `json:"directory"`
	PID         int    `json:"pid"`
	// WindowsBuild is the Windows build number (0 elsewhere), so xterm.js can
	// apply its ConPTY behaviour to this session's scrollback.
	WindowsBuild int `json:"windowsBuild"`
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
// global tab, the project's root for a project tab. An empty profileID starts
// the shell last chosen for that surface, or the machine's default when none
// was chosen, so reopening a tab does not forget the operator's choice.
func (m *Manager) Start(scope string, projectID string, profileID string) (Session, error) {
	profile, err := m.profileFor(scope, projectID, profileID)
	if err != nil {
		return Session{}, err
	}
	directory, err := m.directoryFor(scope, projectID)
	if err != nil {
		return Session{}, err
	}

	spec := Spec{
		Command: profile.Command,
		Args:    profile.Args,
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
		ID:           db.NewID(),
		Scope:        scope,
		ProjectID:    projectID,
		ProfileID:    profile.ID,
		Shell:        profile.Command,
		Description:  profile.Name,
		Directory:    directory,
		PID:          ptyProcess.Pid(),
		WindowsBuild: windowsBuildNumber(),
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

// profileSettingPrefix keys the shell a surface last chose. The global tab and
// each project keep their own choice.
const profileSettingPrefix = "terminal.profile."

// profileSettingKey names the setting that holds one surface's last choice.
func profileSettingKey(scope string, projectID string) string {
	if scope == ScopeProject {
		return profileSettingPrefix + "project." + projectID
	}
	return profileSettingPrefix + "global"
}

// profileFor picks the shell a tab opens with: the one asked for, the one last
// chosen for this surface, or the machine's default. Only an explicit choice is
// remembered; a tab that asks for nothing keeps the stored choice.
func (m *Manager) profileFor(scope string, projectID string, requested string) (Profile, error) {
	if requested != "" {
		chosen, err := profile(requested)
		if err != nil {
			return Profile{}, err
		}
		m.rememberProfile(scope, projectID, chosen.ID)
		return chosen, nil
	}
	if stored := m.storedProfile(scope, projectID); stored != "" {
		if chosen, err := profile(stored); err == nil {
			return chosen, nil
		}
		// The chosen shell is gone from this machine; the default opens instead
		// of failing the tab.
	}
	return profile("")
}

// storedProfile reads the shell a surface last opened with.
func (m *Manager) storedProfile(scope string, projectID string) string {
	if m.database == nil {
		return ""
	}
	value, err := settings.String(m.database, profileSettingKey(scope, projectID))
	if err != nil {
		return ""
	}
	return value
}

// rememberProfile records a choice so the next tab for this surface opens the
// same shell. A stored row that cannot be written is not worth failing a tab
// over; the session still starts.
func (m *Manager) rememberProfile(scope string, projectID string, profileID string) {
	if m.database == nil || profileID == "" {
		return
	}
	_ = settings.SetString(m.database, profileSettingKey(scope, projectID), profileID)
}

// profile picks the shell to start: the one asked for, or this machine's
// default when a tab opens.
func profile(id string) (Profile, error) {
	profiles := profileSource()
	if len(profiles) == 0 {
		return Profile{}, fmt.Errorf("%w: no shell was found on this machine", ErrNoShell)
	}
	if id == "" {
		for _, candidate := range profiles {
			if candidate.Default {
				return candidate, nil
			}
		}
		return profiles[0], nil
	}
	for _, candidate := range profiles {
		if candidate.ID == id {
			return candidate, nil
		}
	}
	return Profile{}, fmt.Errorf("%w: %s", ErrNoProfile, id)
}
