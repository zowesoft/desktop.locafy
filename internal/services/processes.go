package services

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

// Processes lists the service engines of one project that are running now. An
// instance that is not running holds no process, so it is not listed.
func (s *Service) Processes(projectID string) ([]Process, error) {
	instances, err := List(s.database, projectID)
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
