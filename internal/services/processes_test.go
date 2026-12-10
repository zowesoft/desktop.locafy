package services

import (
	"testing"
	"time"

	"locafy.dev/desktop/internal/db"
)

func TestProcessesListsEveryProjectWhenNoneIsGiven(t *testing.T) {
	database, projectID, root := setup(t)
	first := create(t, database, root, projectID, "first")

	secondProject := db.NewID()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES (?, ?, ?, 'managed')`,
		secondProject, "Second", root); err != nil {
		t.Fatalf("create second project: %v", err)
	}
	second := create(t, database, root, secondProject, "second")

	if _, err := database.Exec(`UPDATE services SET status = ?, pid = ? WHERE id = ?`, StatusRunning, 6001, first.ID); err != nil {
		t.Fatalf("mark first running: %v", err)
	}
	if _, err := database.Exec(`UPDATE services SET status = ?, pid = ? WHERE id = ?`, StatusRunning, 6002, second.ID); err != nil {
		t.Fatalf("mark second running: %v", err)
	}

	service := &Service{database: database}
	processes, err := service.Processes("")
	if err != nil {
		t.Fatalf("machine-wide processes: %v", err)
	}
	if len(processes) != 2 {
		t.Fatalf("processes = %+v, want both projects' services", processes)
	}
}

func TestProcessesListsTheServicesThatAreRunning(t *testing.T) {
	database, projectID, root := setup(t)
	running := create(t, database, root, projectID, "database")
	create(t, database, root, projectID, "cache")

	// The lifecycle writes these fields; the test sets them directly so no
	// engine has to run.
	started := time.Now().UTC().Format(time.RFC3339)
	if _, err := database.Exec(`UPDATE services SET status = ?, pid = ?, started_at = ? WHERE id = ?`,
		StatusRunning, 5151, started, running.ID); err != nil {
		t.Fatalf("mark running: %v", err)
	}

	service := &Service{database: database}
	processes, err := service.Processes(projectID)
	if err != nil {
		t.Fatalf("processes: %v", err)
	}
	if len(processes) != 1 {
		t.Fatalf("processes = %+v, want only the running service", processes)
	}

	process := processes[0]
	if process.ID != running.ID || process.Name != "database" || process.Kind != KindService {
		t.Fatalf("process = %+v, want the running service row", process)
	}
	if process.PID != 5151 || process.Port != running.Port || process.StartedAt != started {
		t.Fatalf("process = %+v, want the recorded pid, port and start time", process)
	}
	if process.Measured {
		t.Fatalf("process = %+v, want a service reported as unmeasured", process)
	}
}
