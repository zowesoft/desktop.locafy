// Package history keeps the two facts the analytics screen cannot derive from
// the live state: what the machine was doing over time, and when an
// application or service changed state. Both are bounded by the analytics
// retention preference, per ADR-0026.
package history

import (
	"database/sql"
	"fmt"
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/monitor"
)

// SampleInterval is how often a machine reading is written. A minute keeps a
// day at 1440 rows while still showing a spike.
const SampleInterval = time.Minute

// pruneInterval is how often old rows are removed between engine starts.
const pruneInterval = time.Hour

// Point is one hourly average of the machine readings.
type Point struct {
	At            string  `json:"at"`
	CPUPercent    float64 `json:"cpuPercent"`
	MemoryPercent float64 `json:"memoryPercent"`
	DiskPercent   float64 `json:"diskPercent"`
}

// Change is one recorded state transition.
type Change struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	ScopeID   string `json:"scopeId"`
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	At        string `json:"at"`
}

// RecordSample writes one machine reading.
func RecordSample(database *sql.DB, snapshot monitor.Snapshot) error {
	_, err := database.Exec(`INSERT INTO resource_samples
		(captured_at, cpu_percent, memory_used, memory_total, disk_used, disk_total)
		VALUES (?, ?, ?, ?, ?, ?)`,
		snapshot.CapturedAt.UTC().Format("2006-01-02T15:04:05Z"),
		snapshot.CPUPercent,
		snapshot.Memory.UsedBytes, snapshot.Memory.TotalBytes,
		snapshot.Disk.UsedBytes, snapshot.Disk.TotalBytes)
	if err != nil {
		return fmt.Errorf("record resource sample: %w", err)
	}
	return nil
}

// RecordApplication notes an application's new state. It is best-effort: a
// history row that cannot be written must not fail a start or a stop.
func RecordApplication(database *sql.DB, id string, status string) {
	_, _ = database.Exec(`INSERT INTO process_events (id, scope_type, scope_id, project_id, name, status, at)
		SELECT ?, 'application', app.id, app.project_id, app.name, ?,
			strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		FROM applications AS app
		WHERE app.id = ?`, db.NewID(), status, id)
}

// RecordService notes a service instance's new state, best-effort like its
// application counterpart.
func RecordService(database *sql.DB, id string, status string) {
	_, _ = database.Exec(`INSERT INTO process_events (id, scope_type, scope_id, project_id, name, status, at)
		SELECT ?, 'service', service.id, service.project_id, service.name, ?,
			strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		FROM services AS service
		WHERE service.id = ?`, db.NewID(), status, id)
}

// Usage returns the machine readings of the last hours hours as one average per
// hour, oldest first, with an hour that saw no sample left as a gap of zeros so
// a stopped engine is visible instead of a straight line through it.
func Usage(database *sql.DB, hours int) ([]Point, error) {
	if hours < 1 {
		hours = 24
	}
	if hours > 24*30 {
		hours = 24 * 30
	}
	since := time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format("2006-01-02T15:04:05Z")
	rows, err := database.Query(`SELECT substr(captured_at, 1, 13) AS hour,
			avg(cpu_percent),
			avg(CASE WHEN memory_total > 0 THEN 100.0 * memory_used / memory_total ELSE 0 END),
			avg(CASE WHEN disk_total > 0 THEN 100.0 * disk_used / disk_total ELSE 0 END)
		FROM resource_samples
		WHERE captured_at >= ?
		GROUP BY hour
		ORDER BY hour`, since)
	if err != nil {
		return nil, fmt.Errorf("read resource history: %w", err)
	}
	defer rows.Close()

	type reading struct{ cpu, memory, disk float64 }
	samples := make(map[string]reading, hours)
	for rows.Next() {
		var hour string
		var value reading
		if err := rows.Scan(&hour, &value.cpu, &value.memory, &value.disk); err != nil {
			return nil, fmt.Errorf("scan resource history: %w", err)
		}
		samples[hour] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read resource history: %w", err)
	}

	points := make([]Point, 0, hours)
	current := time.Now().UTC().Truncate(time.Hour)
	for offset := hours - 1; offset >= 0; offset-- {
		bucket := current.Add(-time.Duration(offset) * time.Hour)
		key := bucket.Format("2006-01-02T15")
		value := samples[key]
		points = append(points, Point{
			At:            key + ":00:00Z",
			CPUPercent:    round1(value.cpu),
			MemoryPercent: round1(value.memory),
			DiskPercent:   round1(value.disk),
		})
	}
	return points, nil
}

// Changes returns the newest recorded state transitions.
func Changes(database *sql.DB, limit int) ([]Change, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := database.Query(`SELECT id, scope_type, scope_id, project_id, name, status, at
		FROM process_events
		ORDER BY at DESC, rowid DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("read status history: %w", err)
	}
	defer rows.Close()

	changes := make([]Change, 0, limit)
	for rows.Next() {
		var change Change
		if err := rows.Scan(&change.ID, &change.Kind, &change.ScopeID, &change.ProjectID,
			&change.Name, &change.Status, &change.At); err != nil {
			return nil, fmt.Errorf("scan status history: %w", err)
		}
		changes = append(changes, change)
	}
	return changes, rows.Err()
}

// Prune removes samples and transitions older than keepDays and reports how
// many rows went. History is a local debugging aid, not an archive.
func Prune(database *sql.DB, keepDays int) (int, error) {
	if keepDays < 1 {
		keepDays = 90
	}
	cutoff := fmt.Sprintf("-%d days", keepDays)
	removed := 0
	for _, table := range []struct{ name, column string }{
		{"resource_samples", "captured_at"},
		{"process_events", "at"},
	} {
		result, err := database.Exec(`DELETE FROM `+table.name+` WHERE `+table.column+` < datetime('now', ?)`, cutoff)
		if err != nil {
			return removed, fmt.Errorf("prune %s: %w", table.name, err)
		}
		if affected, err := result.RowsAffected(); err == nil {
			removed += int(affected)
		}
	}
	return removed, nil
}

// Sampler writes one reading a minute for the life of the engine and prunes the
// tables hourly. It samples once at construction so a fresh engine has a point
// before the first minute passes.
type Sampler struct {
	database  *sql.DB
	usage     func() monitor.Snapshot
	retention func() int
	stop      chan struct{}
	stopped   sync.Once
}

// NewSampler starts sampling. usage returns the current machine reading;
// retention returns how many days to keep.
func NewSampler(database *sql.DB, usage func() monitor.Snapshot, retention func() int) *Sampler {
	sampler := &Sampler{database: database, usage: usage, retention: retention, stop: make(chan struct{})}
	sampler.capture()
	go sampler.run()
	return sampler
}

// Close stops the sampler. It is safe to call more than once.
func (s *Sampler) Close() {
	s.stopped.Do(func() { close(s.stop) })
}

func (s *Sampler) run() {
	ticker := time.NewTicker(SampleInterval)
	defer ticker.Stop()
	pruner := time.NewTicker(pruneInterval)
	defer pruner.Stop()

	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.capture()
		case <-pruner.C:
			if _, err := Prune(s.database, s.retention()); err != nil {
				// A failed prune is not worth stopping the engine over; the
				// tables stay bounded by the next start's retention pass.
				continue
			}
		}
	}
}

func (s *Sampler) capture() {
	// A sample failing (a locked database, say) is skipped rather than retried:
	// the next minute brings another reading.
	_ = RecordSample(s.database, s.usage())
}

func round1(value float64) float64 {
	return float64(int(value*10+0.5)) / 10
}
