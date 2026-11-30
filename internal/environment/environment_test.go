package environment

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"locafy.dev/desktop/internal/db"
)

// newDatabase returns a migrated database with one project and one application.
func newDatabase(t *testing.T) (*sql.DB, string, string) {
	t.Helper()
	handle, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if err := db.Migrate(handle); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { handle.Close() })

	projectID := db.NewID()
	if _, err := handle.Exec(`INSERT INTO projects (id, name, root_path) VALUES (?, 'shop', ?)`,
		projectID, t.TempDir()); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	applicationID := db.NewID()
	if _, err := handle.Exec(`INSERT INTO applications (id, project_id, name, directory) VALUES (?, ?, 'api', 'api')`,
		applicationID, projectID); err != nil {
		t.Fatalf("insert application: %v", err)
	}
	return handle, projectID, applicationID
}

func TestSetRejectsANameThatIsNotAnEnvironmentName(t *testing.T) {
	database, projectID, _ := newDatabase(t)

	for _, key := range []string{"", "  ", "DB HOST", "1PORT", "DB-HOST"} {
		if _, err := Set(database, Variable{ProjectID: projectID, Key: key}); !errors.Is(err, ErrKeyRequired) && !errors.Is(err, ErrKeyInvalid) {
			t.Fatalf("Set(%q) error = %v, want a name error", key, err)
		}
	}
}

func TestSetRejectsANullByteInAValue(t *testing.T) {
	database, projectID, _ := newDatabase(t)

	_, err := Set(database, Variable{ProjectID: projectID, Key: "APP_ENV", Value: "local\x00"})
	if !errors.Is(err, ErrValueInvalid) {
		t.Fatalf("error = %v, want ErrValueInvalid", err)
	}
}

func TestSetKeepsOneValuePerNamePerScope(t *testing.T) {
	database, projectID, _ := newDatabase(t)
	handle := database

	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "APP_ENV", Value: "local"}); err != nil {
		t.Fatalf("set project variable: %v", err)
	}
	// Names are compared without case, as Windows compares its process block.
	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "app_env", Value: "test"}); !errors.Is(err, ErrKeyInUse) {
		t.Fatalf("duplicate error = %v, want ErrKeyInUse", err)
	}
}

func TestSetLetsAnApplicationScopeRepeatAProjectName(t *testing.T) {
	database, projectID, applicationID := newDatabase(t)
	handle := database

	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "DB_HOST", Value: "127.0.0.1"}); err != nil {
		t.Fatalf("set project variable: %v", err)
	}
	if _, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: applicationID, Key: "DB_HOST", Value: "db.internal"}); err != nil {
		t.Fatalf("set application variable: %v", err)
	}

	variables, err := List(handle, projectID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(variables) != 2 || variables[1].Scope != ScopeApplication {
		t.Fatalf("list = %+v, want the application entry second", variables)
	}
}

func TestSetRefusesAnApplicationFromAnotherProject(t *testing.T) {
	database, projectID, _ := newDatabase(t)
	handle := database

	otherProject := db.NewID()
	if _, err := handle.Exec(`INSERT INTO projects (id, name, root_path) VALUES (?, 'other', ?)`,
		otherProject, t.TempDir()); err != nil {
		t.Fatalf("insert other project: %v", err)
	}
	otherApplication := db.NewID()
	if _, err := handle.Exec(`INSERT INTO applications (id, project_id, name, directory) VALUES (?, ?, 'web', 'web')`,
		otherApplication, otherProject); err != nil {
		t.Fatalf("insert other application: %v", err)
	}

	_, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: otherApplication, Key: "APP_ENV", Value: "local"})
	if !errors.Is(err, ErrApplicationScope) {
		t.Fatalf("error = %v, want ErrApplicationScope", err)
	}
}

func TestUpdateKeepsTheVariablesScope(t *testing.T) {
	database, projectID, applicationID := newDatabase(t)
	handle := database

	saved, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: applicationID, Key: "APP_ENV", Value: "local"})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	updated, err := Set(handle, Variable{ID: saved.ID, ProjectID: projectID, Key: "APP_ENV", Value: "test"})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Value != "test" || updated.Scope != ScopeApplication || updated.ApplicationID != applicationID {
		t.Fatalf("updated = %+v, want the value changed and the scope kept", updated)
	}
}

func TestInjectLetsTheApplicationOverrideTheProjectAndTheMachine(t *testing.T) {
	database, projectID, applicationID := newDatabase(t)
	handle := database

	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "DB_HOST", Value: "127.0.0.1"}); err != nil {
		t.Fatalf("set project variable: %v", err)
	}
	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "APP_ENV", Value: "local"}); err != nil {
		t.Fatalf("set project variable: %v", err)
	}
	if _, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: applicationID, Key: "DB_HOST", Value: "db.internal"}); err != nil {
		t.Fatalf("set application variable: %v", err)
	}

	env, err := Inject(handle, projectID, applicationID, []string{"DB_HOST=machine", "PATH=/usr/bin", "KEEP=1"})
	if err != nil {
		t.Fatalf("inject: %v", err)
	}

	got := envMap(env)
	if got["DB_HOST"] != "db.internal" {
		t.Fatalf("DB_HOST = %q, want the application's value", got["DB_HOST"])
	}
	if got["APP_ENV"] != "local" {
		t.Fatalf("APP_ENV = %q, want the project's value", got["APP_ENV"])
	}
	if got["PATH"] != "/usr/bin" || got["KEEP"] != "1" {
		t.Fatalf("env = %v, want untouched entries kept", env)
	}
	if count := countName(env, "DB_HOST"); count != 1 {
		t.Fatalf("DB_HOST appears %d times, want once", count)
	}
}

func TestInjectSkipsAnotherApplicationsOverrides(t *testing.T) {
	database, projectID, applicationID := newDatabase(t)
	handle := database

	if _, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: applicationID, Key: "DB_HOST", Value: "db.internal"}); err != nil {
		t.Fatalf("set: %v", err)
	}

	env, err := Inject(handle, projectID, "another-application", []string{"DB_HOST=machine"})
	if err != nil {
		t.Fatalf("inject: %v", err)
	}
	if got := envMap(env)["DB_HOST"]; got != "machine" {
		t.Fatalf("DB_HOST = %q, want the machine value for an unrelated application", got)
	}
}

func TestResolveMarksTheProjectEntryAnApplicationOverrides(t *testing.T) {
	variables := []Variable{
		{Key: "DB_HOST", Value: "127.0.0.1", Scope: ScopeProject},
		{Key: "DB_HOST", Value: "db.internal", ApplicationID: "a1", Scope: ScopeApplication},
	}

	resolved := Resolve(variables, nil, "a1")
	if len(resolved) != 1 {
		t.Fatalf("resolved = %+v, want one row", resolved)
	}
	if resolved[0].Value != "db.internal" || resolved[0].Scope != ScopeApplication || resolved[0].Overridden != ScopeProject {
		t.Fatalf("resolved = %+v, want the application's value over the project's", resolved[0])
	}
}

func TestRemoveDeletesTheVariable(t *testing.T) {
	database, projectID, _ := newDatabase(t)
	handle := database

	saved, err := Set(handle, Variable{ProjectID: projectID, Key: "APP_ENV", Value: "local"})
	if err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := Remove(handle, saved.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := Remove(handle, saved.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove = %v, want ErrNotFound", err)
	}
}

func TestListKeepsProjectVariablesFirst(t *testing.T) {
	database, projectID, applicationID := newDatabase(t)
	handle := database

	if _, err := Set(handle, Variable{ProjectID: projectID, ApplicationID: applicationID, Key: "A", Value: "1"}); err != nil {
		t.Fatalf("set: %v", err)
	}
	if _, err := Set(handle, Variable{ProjectID: projectID, Key: "Z", Value: "2"}); err != nil {
		t.Fatalf("set: %v", err)
	}

	variables, err := List(handle, projectID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(variables) != 2 || variables[0].Key != "Z" {
		t.Fatalf("list = %+v, want the project variable first", variables)
	}
}

func envMap(env []string) map[string]string {
	values := make(map[string]string, len(env))
	for _, entry := range env {
		name, value, found := strings.Cut(entry, "=")
		if found {
			values[name] = value
		}
	}
	return values
}

func countName(env []string, want string) int {
	count := 0
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if name == want {
			count++
		}
	}
	return count
}
