package applications

import (
	"database/sql"
	"strings"
	"testing"

	"locafy.dev/desktop/internal/activity"
)

// A lifecycle call made for a script must land in the activity feed as the
// CLI's, while the same call from the window stays the window's.
func TestLifecycleEntriesNameTheirActor(t *testing.T) {
	database := openDatabase(t)
	fastReady(t)
	project := newProject(t, database)

	live := quoteCommand(script(t, scriptDir(t), "live", 0, true))
	app := projectApplication(t, database, project, "api", live)

	service := NewService(database, nil)
	t.Cleanup(service.StopAll)

	if _, err := service.StartAs(activity.ActorCLI, app.ID); err != nil {
		t.Fatalf("start as cli: %v", err)
	}
	if err := service.StopAs(activity.ActorCLI, app.ID); err != nil {
		t.Fatalf("stop as cli: %v", err)
	}
	if _, err := service.Start(app.ID); err != nil {
		t.Fatalf("start as the window: %v", err)
	}
	if err := service.Stop(app.ID); err != nil {
		t.Fatalf("stop as the window: %v", err)
	}

	if got, want := lifecycleActors(t, database), "cli,cli,user,user"; got != want {
		t.Fatalf("actors = %q, want %q", got, want)
	}
}

// The same rule holds for a project run, whose entry the supervisor writes.
func TestProjectRunEntriesNameTheirActor(t *testing.T) {
	database := openDatabase(t)
	fastReady(t)
	project := newProject(t, database)

	live := quoteCommand(script(t, scriptDir(t), "live", 0, true))
	projectApplication(t, database, project, "api", live)

	service := NewService(database, nil)
	t.Cleanup(service.StopAll)

	if _, err := service.StartProjectAs(activity.ActorCLI, project.ID); err != nil {
		t.Fatalf("start project as cli: %v", err)
	}
	if _, err := service.StopProjectAs(activity.ActorCLI, project.ID); err != nil {
		t.Fatalf("stop project as cli: %v", err)
	}
	if _, err := service.StartProject(project.ID); err != nil {
		t.Fatalf("start project as the window: %v", err)
	}
	if _, err := service.StopProject(project.ID); err != nil {
		t.Fatalf("stop project as the window: %v", err)
	}

	if got, want := projectRunActors(t, database), "cli,cli,user,user"; got != want {
		t.Fatalf("actors = %q, want %q", got, want)
	}
}

// lifecycleActors lists the actor of every application start and stop in the
// order it was written.
func lifecycleActors(t *testing.T, database interface {
	Query(string, ...any) (*sql.Rows, error)
}) string {
	t.Helper()
	return actorsWhere(t, database, "action IN ('Application started', 'Application stopped')")
}

// projectRunActors lists the actor of every project run in the order it was
// written.
func projectRunActors(t *testing.T, database interface {
	Query(string, ...any) (*sql.Rows, error)
}) string {
	t.Helper()
	return actorsWhere(t, database, "action IN ('Project started', 'Project stopped')")
}

func actorsWhere(t *testing.T, database interface {
	Query(string, ...any) (*sql.Rows, error)
}, condition string) string {
	t.Helper()
	rows, err := database.Query(`SELECT actor FROM activity_logs WHERE ` + condition + ` ORDER BY rowid`)
	if err != nil {
		t.Fatalf("read actors: %v", err)
	}
	defer rows.Close()

	var actors []string
	for rows.Next() {
		var actor string
		if err := rows.Scan(&actor); err != nil {
			t.Fatalf("scan actor: %v", err)
		}
		actors = append(actors, actor)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read actors: %v", err)
	}
	return strings.Join(actors, ",")
}
