package history

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/monitor"
)

func newDatabase(t *testing.T) *sql.DB {
	t.Helper()
	handle, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := db.Migrate(handle); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { handle.Close() })
	return handle
}

func snapshot(at time.Time, cpu float64, memoryUsed uint64) monitor.Snapshot {
	return monitor.Snapshot{
		CPUPercent: cpu,
		Memory:     monitor.Usage{UsedBytes: memoryUsed, TotalBytes: 1000, Percent: 0},
		Disk:       monitor.Usage{UsedBytes: 500, TotalBytes: 1000, Percent: 50},
		CapturedAt: at,
	}
}

func TestUsageReturnsOneAveragePerHourOldestFirst(t *testing.T) {
	database := newDatabase(t)
	now := time.Now().UTC()

	if err := RecordSample(database, snapshot(now, 10, 250)); err != nil {
		t.Fatalf("record sample: %v", err)
	}
	if err := RecordSample(database, snapshot(now, 30, 750)); err != nil {
		t.Fatalf("record sample: %v", err)
	}
	if err := RecordSample(database, snapshot(now.Add(-2*time.Hour), 5, 100)); err != nil {
		t.Fatalf("record sample: %v", err)
	}

	points, err := Usage(database, 3)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if len(points) != 3 {
		t.Fatalf("points = %d, want one per hour", len(points))
	}
	// Oldest first, and the empty hour in the middle is a zero gap.
	if points[0].CPUPercent != 5 {
		t.Fatalf("oldest CPU = %v, want 5", points[0].CPUPercent)
	}
	if points[1].CPUPercent != 0 {
		t.Fatalf("gap CPU = %v, want 0", points[1].CPUPercent)
	}
	if points[2].CPUPercent != 20 {
		t.Fatalf("current CPU = %v, want the average of 10 and 30", points[2].CPUPercent)
	}
	if points[2].MemoryPercent != 50 {
		t.Fatalf("current memory = %v, want 50 percent", points[2].MemoryPercent)
	}
	if points[2].DiskPercent != 50 {
		t.Fatalf("current disk = %v, want 50 percent", points[2].DiskPercent)
	}
}

func TestRecordApplicationKeepsItsNameAndProject(t *testing.T) {
	database := newDatabase(t)
	projectID := createProject(t, database)
	applicationID := db.NewID()
	if _, err := database.Exec(`INSERT INTO applications (id, project_id, name, directory) VALUES (?, ?, 'api', 'api')`,
		applicationID, projectID); err != nil {
		t.Fatalf("insert application: %v", err)
	}

	RecordApplication(database, applicationID, "running")

	changes, err := Changes(database, 10)
	if err != nil {
		t.Fatalf("changes: %v", err)
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want one", changes)
	}
	change := changes[0]
	if change.Kind != "application" || change.Name != "api" || change.ProjectID != projectID || change.Status != "running" {
		t.Fatalf("change = %+v, want the application's transition", change)
	}
}

func TestRecordServiceKeepsItsNameAndProject(t *testing.T) {
	database := newDatabase(t)
	projectID := createProject(t, database)
	serviceID := db.NewID()
	if _, err := database.Exec(`INSERT INTO services (id, project_id, name, engine, port, data_directory)
		VALUES (?, ?, 'PostgreSQL', 'postgresql', 5433, ?)`, serviceID, projectID, t.TempDir()); err != nil {
		t.Fatalf("insert service: %v", err)
	}

	RecordService(database, serviceID, "stopped")

	changes, err := Changes(database, 10)
	if err != nil {
		t.Fatalf("changes: %v", err)
	}
	if len(changes) != 1 || changes[0].Kind != "service" || changes[0].Status != "stopped" {
		t.Fatalf("changes = %+v, want the service's transition", changes)
	}
}

func TestPruneRemovesOldSamplesAndTransitions(t *testing.T) {
	database := newDatabase(t)
	projectID := createProject(t, database)
	applicationID := db.NewID()
	if _, err := database.Exec(`INSERT INTO applications (id, project_id, name, directory) VALUES (?, ?, 'api', 'api')`,
		applicationID, projectID); err != nil {
		t.Fatalf("insert application: %v", err)
	}

	if _, err := database.Exec(`INSERT INTO resource_samples (captured_at, cpu_percent) VALUES (datetime('now', '-40 days'), 5)`); err != nil {
		t.Fatalf("insert old sample: %v", err)
	}
	if _, err := database.Exec(`INSERT INTO process_events (id, scope_type, scope_id, project_id, name, status, at)
		VALUES (?, 'application', ?, ?, 'api', 'running', datetime('now', '-40 days'))`,
		db.NewID(), applicationID, projectID); err != nil {
		t.Fatalf("insert old event: %v", err)
	}
	if err := RecordSample(database, snapshot(time.Now().UTC(), 10, 100)); err != nil {
		t.Fatalf("record sample: %v", err)
	}

	removed, err := Prune(database, 30)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want the two old rows", removed)
	}

	var samples int
	if err := database.QueryRow(`SELECT count(*) FROM resource_samples`).Scan(&samples); err != nil {
		t.Fatalf("count samples: %v", err)
	}
	if samples != 1 {
		t.Fatalf("samples = %d, want the recent one kept", samples)
	}
}

func TestSamplerWritesAReadingWhenItStarts(t *testing.T) {
	database := newDatabase(t)

	sampler := NewSampler(database, func() monitor.Snapshot {
		return snapshot(time.Now().UTC(), 12.5, 400)
	}, func() int { return 30 })
	sampler.Close()

	var samples int
	if err := database.QueryRow(`SELECT count(*) FROM resource_samples`).Scan(&samples); err != nil {
		t.Fatalf("count samples: %v", err)
	}
	if samples != 1 {
		t.Fatalf("samples = %d, want one written at start", samples)
	}
}

func createProject(t *testing.T, database *sql.DB) string {
	t.Helper()
	id := db.NewID()
	if _, err := database.Exec(`INSERT INTO projects (id, name, root_path) VALUES (?, 'shop', ?)`, id, t.TempDir()); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	return id
}
