package applications

import (
	"os"
	"path/filepath"
	"testing"

	"locafy.dev/desktop/internal/projects"
)

func TestProcessesListsTheWholeMachineWhenNoProjectIsGiven(t *testing.T) {
	database := openDatabase(t)
	first, err := projects.Create(database, testDir(t), "First")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	second, err := projects.Create(database, testDir(t), "Second")
	if err != nil {
		t.Fatalf("create second project: %v", err)
	}

	one, err := Create(database, first.ID, CreateInput{Directory: ".", Name: "One"})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	two, err := Create(database, second.ID, CreateInput{Directory: ".", Name: "Two"})
	if err != nil {
		t.Fatalf("create second application: %v", err)
	}

	service := NewService(database, nil)
	service.supervisor.runs[one.ID] = &run{pid: 111}
	service.supervisor.runs[two.ID] = &run{pid: 222}

	processes, err := service.Processes("")
	if err != nil {
		t.Fatalf("machine-wide processes: %v", err)
	}
	if len(processes) != 2 {
		t.Fatalf("processes = %+v, want both projects' applications", processes)
	}

	// A removed project takes its applications out of the machine-wide count
	// even if a run still exists in memory.
	if _, err := database.Exec(`UPDATE projects SET deleted_at = ? WHERE id = ?`, "2026-12-10T00:00:00Z", second.ID); err != nil {
		t.Fatalf("remove project: %v", err)
	}
	processes, err = service.Processes("")
	if err != nil {
		t.Fatalf("machine-wide processes after removal: %v", err)
	}
	if len(processes) != 1 || processes[0].ID != one.ID {
		t.Fatalf("processes = %+v, want only the live project's application", processes)
	}
}

func TestProcessesListsTheApplicationsThatAreRunning(t *testing.T) {
	database := openDatabase(t)
	project, err := projects.Create(database, testDir(t), "Process list")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	running, err := Create(database, project.ID, CreateInput{Directory: ".", Name: "Web server"})
	if err != nil {
		t.Fatalf("create application: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(project.RootPath, "web"), 0o755); err != nil {
		t.Fatalf("create folder: %v", err)
	}
	idle, err := Create(database, project.ID, CreateInput{Directory: "web", Name: "Idle server"})
	if err != nil {
		t.Fatalf("create second application: %v", err)
	}

	service := NewService(database, nil)
	// A live run for one application, and one whose sampler has not ticked
	// yet: the second must not read as a measured zero.
	service.supervisor.runs[running.ID] = &run{
		pid:   4242,
		usage: Usage{CPUPercent: 3.5, MemoryBytes: 2048},
	}
	service.supervisor.runs[idle.ID] = &run{pid: 4343}

	processes, err := service.Processes(project.ID)
	if err != nil {
		t.Fatalf("processes: %v", err)
	}
	if len(processes) != 2 {
		t.Fatalf("processes = %+v, want the two running applications", processes)
	}

	byID := map[string]Process{}
	for _, process := range processes {
		byID[process.ID] = process
	}

	measured := byID[running.ID]
	if measured.Name != "Web server" || measured.Kind != KindApplication || measured.PID != 4242 {
		t.Fatalf("process = %+v, want the running application and its pid", measured)
	}
	if !measured.Measured || measured.CPUPercent != 3.5 || measured.MemoryBytes != 2048 {
		t.Fatalf("process = %+v, want the measured usage", measured)
	}
	if byID[idle.ID].Measured {
		t.Fatalf("process = %+v, want an unsampled run reported as unmeasured", byID[idle.ID])
	}

	// A record with no live process owns nothing, so it leaves the list.
	delete(service.supervisor.runs, running.ID)
	delete(service.supervisor.runs, idle.ID)
	processes, err = service.Processes(project.ID)
	if err != nil {
		t.Fatalf("processes after stop: %v", err)
	}
	if len(processes) != 0 {
		t.Fatalf("processes = %+v, want nothing once no process is live", processes)
	}
}
