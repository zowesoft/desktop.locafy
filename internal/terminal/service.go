package terminal

import (
	"database/sql"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Service exposes terminal sessions over the application binding layer. The
// session, PTY and platform rules live in the manager.
type Service struct {
	manager *Manager
}

// NewService returns a terminal service whose sessions stream as application
// events.
func NewService(database *sql.DB) *Service {
	service := &Service{}
	service.manager = NewManager(database, func(name string, data any) {
		if app := application.Get(); app != nil {
			app.Event.Emit(name, data)
		}
	})
	return service
}

// Profiles lists the shells installed on this machine, the default first.
func (s *Service) Profiles() []Profile {
	return profileSource()
}

// Start opens a session for a surface: a global tab or one project's tab, with
// the chosen shell or the default when profileID is empty.
func (s *Service) Start(scope string, projectID string, profileID string) (Session, error) {
	return s.manager.Start(scope, projectID, profileID)
}

// Write sends the emulator's keystrokes to the session's shell.
func (s *Service) Write(id string, data string) error {
	return s.manager.Write(id, data)
}

// Resize reports the emulator's settled size to the session.
func (s *Service) Resize(id string, cols int, rows int) error {
	return s.manager.Resize(id, cols, rows)
}

// Close ends a session, terminating a shell that does not exit on its own.
func (s *Service) Close(id string) error {
	return s.manager.Close(id)
}

// Sessions lists the live sessions.
func (s *Service) Sessions() []Session {
	return s.manager.Sessions()
}

// StopAll ends every session, so quitting Locafy leaves no shell behind.
func (s *Service) StopAll() {
	s.manager.StopAll()
}
