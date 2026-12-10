package services

import (
	"database/sql"
	"fmt"
)

// KindService marks a process row that came from a service instance record.
const KindService = "service"

// Process is one engine process Locafy started for a project and still
// supervises. Its fields match the applications package's row so the interface
// can show both in one table; a service engine is not sampled for CPU and
// memory, so Measured stays false and the columns read as unknown.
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
	Measured    bool
}

// Processes lists the service engines that are running now. An empty project id
// asks for the whole machine, which is what the top bar counts; a project id
// asks for that project's tab.
func (s *Service) Processes(projectID string) ([]Process, error) {
	instances, err := processInstances(s.database, projectID)
	if err != nil {
		return nil, err
	}

	processes := make([]Process, 0, len(instances))
	for _, instance := range instances {
		if instance.PID == nil || *instance.PID <= 0 {
			continue
		}
		processes = append(processes, Process{
			ID:        instance.ID,
			Name:      instance.Name,
			Kind:      KindService,
			Status:    instance.Status,
			PID:       *instance.PID,
			Port:      instance.Port,
			StartedAt: instance.StartedAt,
			Health:    instance.Health,
		})
	}
	return processes, nil
}

// processInstances reads the records a process list is built from. The
// machine-wide read skips instances of a removed project.
func processInstances(database *sql.DB, projectID string) ([]Instance, error) {
	if projectID != "" {
		return List(database, projectID)
	}

	rows, err := database.Query(`SELECT ` + columns + `
		FROM services
		WHERE deleted_at IS NULL AND project_id IN (SELECT id FROM projects WHERE deleted_at IS NULL)
		ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, fmt.Errorf("list every service: %w", err)
	}
	defer rows.Close()

	var list []Instance
	for rows.Next() {
		service, err := scan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, service)
	}
	return list, rows.Err()
}
