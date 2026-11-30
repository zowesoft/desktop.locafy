// Package environment owns the variables Locafy adds to a project's process
// environment: project-wide values and per-application overrides. The
// precedence is recorded in ADR-0025 — the machine's own environment first,
// then the project's variables, then the application's, then Locafy's own
// runtime path and certificate, which cannot be shadowed.
package environment

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/projects"
)

// Where a variable applies.
const (
	ScopeProject     = "project"
	ScopeApplication = "application"
)

var (
	ErrKeyRequired        = errors.New("a variable needs a name")
	ErrKeyInvalid         = errors.New("a variable name must start with a letter or underscore and contain only letters, digits and underscores")
	ErrValueInvalid       = errors.New("a variable value cannot contain a null byte")
	ErrKeyInUse           = errors.New("this scope already has a variable with that name")
	ErrNotFound           = errors.New("variable not found")
	ErrApplicationScope   = errors.New("the application must belong to this project")
	ErrProjectUnavailable = errors.New("the project is not available")
)

var keyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Variable is one stored entry. ApplicationID empty means project scope.
type Variable struct {
	ID            string `json:"id"`
	ProjectID     string `json:"projectID"`
	ApplicationID string `json:"applicationID"`
	Key           string `json:"key"`
	Value         string `json:"value"`
	// Scope is project or application, derived from ApplicationID.
	Scope     string `json:"scope"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// List returns a project's variables, project-wide ones first.
func List(database *sql.DB, projectID string) ([]Variable, error) {
	rows, err := database.Query(`SELECT id, project_id, coalesce(application_id, ''), key, value, created_at, updated_at
		FROM environment_variables
		WHERE project_id = ?
		ORDER BY (application_id IS NOT NULL), coalesce(application_id, ''), key COLLATE NOCASE`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list environment variables: %w", err)
	}
	defer rows.Close()

	var variables []Variable
	for rows.Next() {
		var variable Variable
		if err := rows.Scan(&variable.ID, &variable.ProjectID, &variable.ApplicationID, &variable.Key,
			&variable.Value, &variable.CreatedAt, &variable.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan environment variable: %w", err)
		}
		variable.Scope = scopeOf(variable.ApplicationID)
		variables = append(variables, variable)
	}
	return variables, rows.Err()
}

// Get returns one variable, or ErrNotFound.
func Get(database *sql.DB, id string) (Variable, error) {
	var variable Variable
	err := database.QueryRow(`SELECT id, project_id, coalesce(application_id, ''), key, value, created_at, updated_at
		FROM environment_variables WHERE id = ?`, id).
		Scan(&variable.ID, &variable.ProjectID, &variable.ApplicationID, &variable.Key,
			&variable.Value, &variable.CreatedAt, &variable.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Variable{}, ErrNotFound
	}
	if err != nil {
		return Variable{}, fmt.Errorf("read environment variable: %w", err)
	}
	variable.Scope = scopeOf(variable.ApplicationID)
	return variable, nil
}

// Set creates the variable when input.ID is empty and updates that row's name
// and value otherwise. The scope of an existing row does not move: delete it
// and add it again to change where it applies.
func Set(database *sql.DB, input Variable) (Variable, error) {
	key, err := cleanKey(input.Key)
	if err != nil {
		return Variable{}, err
	}
	value, err := cleanValue(input.Value)
	if err != nil {
		return Variable{}, err
	}

	if input.ID != "" {
		existing, err := Get(database, input.ID)
		if err != nil {
			return Variable{}, err
		}
		_, err = database.Exec(`UPDATE environment_variables SET key = ?, value = ? WHERE id = ?`, key, value, existing.ID)
		if err != nil {
			if isUniqueViolation(err) {
				return Variable{}, ErrKeyInUse
			}
			return Variable{}, fmt.Errorf("update environment variable %q: %w", key, err)
		}
		return Get(database, existing.ID)
	}

	projectID := strings.TrimSpace(input.ProjectID)
	if _, err := projects.Get(database, projectID); err != nil {
		return Variable{}, ErrProjectUnavailable
	}
	applicationID := strings.TrimSpace(input.ApplicationID)
	if applicationID != "" {
		if err := checkApplication(database, projectID, applicationID); err != nil {
			return Variable{}, err
		}
	}

	id := db.NewID()
	_, err = database.Exec(`INSERT INTO environment_variables (id, project_id, application_id, key, value)
		VALUES (?, ?, ?, ?, ?)`, id, projectID, nullable(applicationID), key, value)
	if err != nil {
		if isUniqueViolation(err) {
			return Variable{}, ErrKeyInUse
		}
		return Variable{}, fmt.Errorf("save environment variable %q: %w", key, err)
	}
	return Get(database, id)
}

// Remove deletes one variable.
func Remove(database *sql.DB, id string) error {
	result, err := database.Exec(`DELETE FROM environment_variables WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("remove environment variable %q: %w", id, err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return ErrNotFound
	}
	return nil
}

// Inject returns env with the project's variables and then the application's
// overrides applied. The caller adds its own runtime path and certificate
// afterwards, so those stay ahead of anything a project sets.
func Inject(database *sql.DB, projectID string, applicationID string, env []string) ([]string, error) {
	variables, err := List(database, projectID)
	if err != nil {
		return nil, err
	}
	return Apply(env, variables, applicationID), nil
}

// Apply merges variables into env in precedence order: project variables, then
// the given application's. Names are compared without case on Windows, where
// the process block is case-insensitive.
func Apply(env []string, variables []Variable, applicationID string) []string {
	project := make([]Variable, 0, len(variables))
	application := make([]Variable, 0, len(variables))
	for _, variable := range variables {
		if variable.ApplicationID == "" {
			project = append(project, variable)
			continue
		}
		if applicationID != "" && variable.ApplicationID == applicationID {
			application = append(application, variable)
		}
	}

	merged := append([]string(nil), env...)
	for _, set := range [][]Variable{project, application} {
		sort.SliceStable(set, func(i, j int) bool {
			return strings.ToUpper(set[i].Key) < strings.ToUpper(set[j].Key)
		})
		for _, variable := range set {
			merged = assign(merged, variable.Key, variable.Value)
		}
	}
	return merged
}

// assign replaces the entry with the same name, or appends one. A replaced
// entry keeps its position, so PATH-like ordering is stable across runs.
func assign(env []string, key string, value string) []string {
	for index, entry := range env {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if sameName(name, key) {
			env[index] = key + "=" + value
			return env
		}
	}
	return append(env, key+"="+value)
}

func sameName(a string, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func cleanKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", ErrKeyRequired
	}
	if len(key) > 128 || !keyPattern.MatchString(key) {
		return "", ErrKeyInvalid
	}
	return key, nil
}

func cleanValue(value string) (string, error) {
	if len(value) > 8192 {
		return "", fmt.Errorf("%w: at most 8192 characters", ErrValueInvalid)
	}
	if strings.ContainsRune(value, 0) {
		return "", ErrValueInvalid
	}
	return value, nil
}

func checkApplication(database *sql.DB, projectID string, applicationID string) error {
	var count int
	err := database.QueryRow(`SELECT COUNT(*) FROM applications
		WHERE id = ? AND project_id = ? AND deleted_at IS NULL`, applicationID, projectID).Scan(&count)
	if err != nil {
		return fmt.Errorf("check the application: %w", err)
	}
	if count == 0 {
		return ErrApplicationScope
	}
	return nil
}

func scopeOf(applicationID string) string {
	if applicationID == "" {
		return ScopeProject
	}
	return ScopeApplication
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
