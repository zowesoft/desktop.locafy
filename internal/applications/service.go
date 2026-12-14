package applications

import (
	"database/sql"
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/projects"
)

// Service exposes applications over the application binding layer. Validation
// and storage rules live in the package functions; process supervision lives in
// the supervisor.
type Service struct {
	database   *sql.DB
	supervisor *Supervisor
}

// NewService returns an applications service backed by database. runtime is
// the service supervisor a project start brings up before its applications; it
// may be nil in a build that has no services wired.
func NewService(database *sql.DB, runtime ServiceRuntime) *Service {
	service := &Service{database: database}
	service.supervisor = NewSupervisor(database, func(name string, data any) {
		if app := application.Get(); app != nil {
			app.Event.Emit(name, data)
		}
	})
	service.supervisor.services = runtime
	return service
}

// List returns a project's live applications with their dependencies.
func (s *Service) List(projectID string) ([]Application, error) {
	return List(s.database, projectID)
}

// Detect proposes the applications found in a project's folders. Nothing is
// saved or executed: the result is a suggestion the operator confirms.
func (s *Service) Detect(projectID string) ([]Detection, error) {
	project, err := projects.Get(s.database, projectID)
	if err != nil {
		return nil, err
	}
	return Detect(project.RootPath)
}

// Create saves a confirmed application.
func (s *Service) Create(projectID string, input CreateInput) (Application, error) {
	return s.CreateAs(activity.ActorUser, projectID, input)
}

// CreateAs is Create with the actor that asked for it recorded on the activity
// entry.
func (s *Service) CreateAs(actor activity.Actor, projectID string, input CreateInput) (Application, error) {
	return CreateAs(s.database, projectID, input, actor)
}

// Update rewrites the fields an operator edits by hand, refusing a change to
// an application that is starting, running or stopping.
func (s *Service) Update(id string, input UpdateInput) (Application, error) {
	return Update(s.database, id, input)
}

// Remove stops an application if it is running, then takes it out of Locafy
// without touching its files.
func (s *Service) Remove(id string) error {
	return s.RemoveAs(activity.ActorUser, id)
}

// RemoveAs is Remove with the actor that asked for it recorded. The files of
// an application always stay on disk: only its record and its dependencies go.
func (s *Service) RemoveAs(actor activity.Actor, id string) error {
	if err := s.supervisor.Stop(id); err != nil && !errors.Is(err, ErrNotRunning) {
		return err
	}
	return RemoveAs(s.database, actor, id)
}

// SetDependencies replaces what an application depends on, refusing a cycle.
func (s *Service) SetDependencies(id string, dependsOn []string) error {
	return SetDependencies(s.database, id, dependsOn)
}

// SetRuntime pins or clears the runtime copy an application starts with.
func (s *Service) SetRuntime(id string, runtimeID string) error {
	return SetRuntime(s.database, id, runtimeID)
}

// Start runs an application's stored command in its stored folder.
func (s *Service) Start(id string) (Application, error) {
	return s.StartAs(activity.ActorUser, id)
}

// StartAs is Start with the actor that asked for it recorded on the activity
// entry.
func (s *Service) StartAs(actor activity.Actor, id string) (Application, error) {
	application, err := s.supervisor.Start(id)
	if err != nil {
		return application, err
	}
	s.record(actor, application, "Application started")
	return application, nil
}

// Stop kills an application's process tree.
func (s *Service) Stop(id string) error {
	return s.StopAs(activity.ActorUser, id)
}

// StopAs is Stop with the actor that asked for it recorded on the activity
// entry.
func (s *Service) StopAs(actor activity.Actor, id string) error {
	if err := s.supervisor.Stop(id); err != nil {
		return err
	}
	// A removal stops the application before it deletes the record, so the
	// record can already be gone; there is then nothing to attribute the stop
	// to.
	if application, err := Get(s.database, id); err == nil {
		s.record(actor, application, "Application stopped")
	}
	return nil
}

// Restart stops an application and starts it again from the same record.
func (s *Service) Restart(id string) (Application, error) {
	return s.RestartAs(activity.ActorUser, id)
}

// RestartAs is Restart with the actor that asked for it recorded on the
// activity entry.
func (s *Service) RestartAs(actor activity.Actor, id string) (Application, error) {
	application, err := s.supervisor.Restart(id)
	if err != nil {
		return application, err
	}
	s.record(actor, application, "Application restarted")
	return application, nil
}

// record writes one lifecycle line. It is history, so a failed write does not
// undo a start or a stop that already happened.
func (s *Service) record(actor activity.Actor, application Application, action string) {
	_ = activity.LogAs(s.database, actor, activity.ScopeProject, application.ProjectID, action, application.Name)
}

// Output returns the recent output of a running application.
func (s *Service) Output(id string) []string {
	return s.supervisor.Output(id)
}

// StopAll kills every supervised process tree, so quitting Locafy leaves no
// server behind.
func (s *Service) StopAll() {
	s.supervisor.StopAll()
}

// StartProject starts a project's applications in dependency order.
func (s *Service) StartProject(projectID string) (*ProjectReport, error) {
	return s.StartProjectAs(activity.ActorUser, projectID)
}

// StartProjectAs is StartProject with the actor that asked for it recorded on
// the activity entry.
func (s *Service) StartProjectAs(actor activity.Actor, projectID string) (*ProjectReport, error) {
	return s.supervisor.StartProjectAs(actor, projectID)
}

// StopProject stops a project's applications in reverse dependency order.
func (s *Service) StopProject(projectID string) (*ProjectReport, error) {
	return s.StopProjectAs(activity.ActorUser, projectID)
}

// StopProjectAs is StopProject with the actor that asked for it recorded on the
// activity entry.
func (s *Service) StopProjectAs(actor activity.Actor, projectID string) (*ProjectReport, error) {
	return s.supervisor.StopProjectAs(actor, projectID)
}

// RestartProject stops a project and starts it again.
func (s *Service) RestartProject(projectID string) (*ProjectReport, error) {
	return s.RestartProjectAs(activity.ActorUser, projectID)
}

// RestartProjectAs is RestartProject with the actor that asked for it recorded
// on the activity entry.
func (s *Service) RestartProjectAs(actor activity.Actor, projectID string) (*ProjectReport, error) {
	return s.supervisor.RestartProjectAs(actor, projectID)
}

// Lifecycle derives a project's state from its applications' statuses.
func (s *Service) Lifecycle(projectID string) (string, error) {
	return s.supervisor.ProjectState(projectID)
}

// Lifecycles derives a state word for every project that owns applications.
func (s *Service) Lifecycles() (map[string]string, error) {
	return s.supervisor.ProjectStates()
}

// ProjectUsage sums the CPU and memory the project's managed trees use now.
func (s *Service) ProjectUsage(projectID string) (*ProjectUsage, error) {
	return s.supervisor.ProjectUsage(projectID)
}
