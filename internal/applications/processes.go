package applications

import (
	"database/sql"
	"fmt"
)

// KindApplication marks a process row that came from an application record.
const KindApplication = "application"

// Process is one process Locafy started for a project and still supervises.
// Kind separates an application's process from a service engine's, so the two
// lists merge into one table without either package knowing the other.
type Process struct {
	ID          string
	Name        string
	Kind        string
	Status      string
	PID         int
	Port        int
	StartedAt   string
	Health      string
	CPUPercent  float64
	MemoryBytes uint64
	// Measured separates a real zero reading from a process nothing has
	// sampled yet, so the interface can show a dash instead of a false 0%.
	Measured bool
}

// liveProcess reports the process a running application owns: its root pid and
// the last measured usage. A record that is not running has none.
func (s *Supervisor) liveProcess(id string) (pid int, usage Usage, measured bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live, ok := s.runs[id]
	if !ok || live.pid <= 0 || live.exited {
		return 0, Usage{}, false
	}
	// An empty usage is the sampler's state before its first tick, not 0%.
	return live.pid, live.usage, live.usage != (Usage{})
}

// Processes lists the applications that are running now. An empty project id
// asks for the whole machine, which is what the top bar counts; a project id
// asks for that project's tab.
func (s *Service) Processes(projectID string) ([]Process, error) {
	apps, err := processApplications(s.database, projectID)
	if err != nil {
		return nil, err
	}

	processes := make([]Process, 0, len(apps))
	for _, app := range apps {
		pid, usage, measured := s.supervisor.liveProcess(app.ID)
		if pid == 0 {
			continue
		}
		port := 0
		if app.Port != nil {
			port = *app.Port
		}
		processes = append(processes, Process{
			ID:          app.ID,
			Name:        app.Name,
			Kind:        KindApplication,
			Status:      app.Status,
			PID:         pid,
			Port:        port,
			StartedAt:   app.StartedAt,
			Health:      app.Health,
			CPUPercent:  usage.CPUPercent,
			MemoryBytes: usage.MemoryBytes,
			Measured:    measured,
		})
	}
	return processes, nil
}

// processApplications reads the records a process list is built from. The
// machine-wide read skips applications of a removed project, so a project that
// is gone cannot leave a row behind in the count.
func processApplications(database *sql.DB, projectID string) ([]Application, error) {
	if projectID != "" {
		return List(database, projectID)
	}

	rows, err := database.Query(`SELECT id, project_id, name, directory, language, framework, marker,
			start_command, stop_command, status, exit_code, error, started_at, port, port_conflict,
			health, health_detail, health_checked_at, runtime_id, source, scaffold_recipe, scaffold_options, created_at, updated_at
		FROM applications
		WHERE deleted_at IS NULL AND project_id IN (SELECT id FROM projects WHERE deleted_at IS NULL)
		ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, fmt.Errorf("list every application: %w", err)
	}
	defer rows.Close()

	var apps []Application
	for rows.Next() {
		app, err := scan(rows)
		if err != nil {
			return nil, err
		}
		apps = append(apps, app)
	}
	return apps, rows.Err()
}
