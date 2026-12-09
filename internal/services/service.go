package services

import (
	"context"
	"database/sql"
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"

	"locafy.dev/desktop/internal/activity"
)

// Service exposes service instances over the application binding layer. Storage
// rules live in the package functions; process supervision lives in the
// supervisor.
type Service struct {
	database   *sql.DB
	root       string
	supervisor *Supervisor
	jobs       JobRecorder
}

// SupervisorOf returns the supervisor a services service drives. Project
// orchestration uses it so a project start and a manual start share one set of
// records and processes.
func SupervisorOf(service *Service) *Supervisor {
	return service.supervisor
}

// NewService returns a services service backed by database. installJobs
// records engine installs in the Downloads history; a nil recorder runs them
// without a history row.
func NewService(database *sql.DB, installJobs JobRecorder) *Service {
	root, _ := DataRoot()
	service := &Service{database: database, root: root, jobs: installJobs}
	service.supervisor = NewSupervisor(database, func(name string, data any) {
		if app := application.Get(); app != nil {
			app.Event.Emit(name, data)
		}
	})
	return service
}

// Catalogue lists the engines that can be attached, and whether each is
// installed on this machine.
func (s *Service) Catalogue() []Template {
	return Catalogue()
}

// InstallEngine downloads a service engine into Locafy's own engines folder,
// so a machine that has never had it keeps a copy Locafy can run without PATH.
// The install is a job in the Downloads history when a recorder is set.
func (s *Service) InstallEngine(engine string) (Template, error) {
	ctx, cancel := context.WithTimeout(context.Background(), engineInstallTimeout)
	defer cancel()
	return installEngine(ctx, defaultClient(), s.jobs, engine)
}

// List returns a project's services.
func (s *Service) List(projectID string) ([]Instance, error) {
	return List(s.database, projectID)
}

// Create attaches a service to a project without starting it.
func (s *Service) Create(projectID string, input CreateInput) (Instance, error) {
	root, err := s.rootDirectory()
	if err != nil {
		return Instance{}, err
	}
	return Create(s.database, root, projectID, input)
}

// Start initialises, if needed, and runs the instance's engine.
func (s *Service) Start(id string) (Instance, error) {
	return s.StartAs(activity.ActorUser, id)
}

// StartAs is Start with the actor that asked for it recorded on the activity
// entry.
func (s *Service) StartAs(actor activity.Actor, id string) (Instance, error) {
	instance, err := s.supervisor.Start(id)
	if err != nil {
		return instance, err
	}
	s.record(actor, instance, "Service started")
	return instance, nil
}

// Stop shuts the instance down, preferring the engine's own stop command.
func (s *Service) Stop(id string) error {
	return s.StopAs(activity.ActorUser, id)
}

// StopAs is Stop with the actor that asked for it recorded on the activity
// entry.
func (s *Service) StopAs(actor activity.Actor, id string) error {
	if err := s.supervisor.Stop(id); err != nil {
		return err
	}
	// A removal stops the instance before it deletes the record, so the record
	// can already be gone; there is then nothing to attribute the stop to.
	if instance, err := Get(s.database, id); err == nil {
		s.record(actor, instance, "Service stopped")
	}
	return nil
}

// Restart stops and starts the same instance, keeping its data and port.
func (s *Service) Restart(id string) (Instance, error) {
	return s.RestartAs(activity.ActorUser, id)
}

// RestartAs is Restart with the actor that asked for it recorded on the
// activity entry.
func (s *Service) RestartAs(actor activity.Actor, id string) (Instance, error) {
	instance, err := s.supervisor.Restart(id)
	if err != nil {
		return instance, err
	}
	s.record(actor, instance, "Service restarted")
	return instance, nil
}

// record writes one lifecycle line. It is history, so a failed write does not
// undo a start or a stop that already happened.
func (s *Service) record(actor activity.Actor, instance Instance, action string) {
	_ = activity.LogAs(s.database, actor, activity.ScopeProject, instance.ProjectID, action, instance.Name)
}

// Remove stops the instance and deletes the record, keeping its data directory.
func (s *Service) Remove(id string) (Removal, error) {
	if err := s.supervisor.Stop(id); err != nil && !errors.Is(err, ErrNotRunning) {
		return Removal{}, err
	}
	return Remove(s.database, id)
}

// Output returns the recent output of a running instance.
func (s *Service) Output(id string) []string {
	return s.supervisor.Output(id)
}

// StopAll stops every supervised instance, so quitting Locafy leaves no server
// behind.
func (s *Service) StopAll() {
	s.supervisor.StopAll()
}

func (s *Service) rootDirectory() (string, error) {
	if s.root != "" {
		return s.root, nil
	}
	return DataRoot()
}
