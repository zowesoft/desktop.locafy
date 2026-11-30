package environment

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Service exposes a project's environment variables to the interface. The
// storage and precedence rules live in environment.go and dotenv.go.
type Service struct {
	database *sql.DB
}

// NewService returns an environment service backed by database.
func NewService(database *sql.DB) *Service {
	return &Service{database: database}
}

// List returns every stored variable of a project, project-wide ones first.
func (s *Service) List(projectID string) ([]Variable, error) {
	return List(s.database, projectID)
}

// Set creates a variable, or updates one when the input carries its id.
func (s *Service) Set(input Variable) (Variable, error) {
	return Set(s.database, input)
}

// Remove deletes one variable.
func (s *Service) Remove(id string) error {
	return Remove(s.database, id)
}

// Preview is what a process of the application would actually see for each
// variable, after the file layer and the stored values are applied.
type Preview struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Scope of the entry that won: project, application, or file.
	Scope string `json:"scope"`
	// Source says where the winning entry came from: stored or file.
	Source string `json:"source"`
	// Scope of an earlier entry this one overrides, empty otherwise.
	Overridden string `json:"overridden"`
}

// Preview resolves what one application would be started with: its .env files,
// then the project's stored variables, then its own stored overrides.
func (s *Service) Preview(projectID string, applicationID string) ([]Preview, error) {
	files, err := s.fileVariables(projectID, applicationID)
	if err != nil {
		return nil, err
	}
	variables, err := List(s.database, projectID)
	if err != nil {
		return nil, err
	}
	return Resolve(variables, files, applicationID), nil
}

// fileVariables reads the .env files that apply to one application: the project
// root's, then the application directory's.
func (s *Service) fileVariables(projectID string, applicationID string) ([]Variable, error) {
	if strings.TrimSpace(applicationID) == "" {
		return nil, nil
	}
	var directory, root string
	err := s.database.QueryRow(`SELECT app.directory, project.root_path
		FROM applications AS app
		JOIN projects AS project ON project.id = app.project_id
		WHERE app.id = ? AND app.project_id = ? AND app.deleted_at IS NULL AND project.deleted_at IS NULL`,
		applicationID, projectID).Scan(&directory, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrApplicationScope
	}
	if err != nil {
		return nil, fmt.Errorf("read the application's folder: %w", err)
	}
	return FromFiles(filepath.Join(root, filepath.FromSlash(directory)), root)
}

// Resolve folds the file layer and the stored entries into one row per name, in
// precedence order, keeping the position a name first appeared in.
func Resolve(variables []Variable, files []Variable, applicationID string) []Preview {
	resolved := make(map[string]*Preview, len(variables)+len(files))
	order := make([]string, 0, len(variables)+len(files))

	add := func(key string, value string, scope string, source string) {
		name := strings.ToUpper(key)
		current, seen := resolved[name]
		if !seen {
			resolved[name] = &Preview{Key: key, Value: value, Scope: scope, Source: source}
			order = append(order, name)
			return
		}
		current.Overridden = current.Scope
		current.Key = key
		current.Value = value
		current.Scope = scope
		current.Source = source
	}

	for _, file := range files {
		add(file.Key, file.Value, ScopeFile, "file")
	}
	for _, variable := range variables {
		if variable.ApplicationID == "" {
			add(variable.Key, variable.Value, ScopeProject, "stored")
		}
	}
	for _, variable := range variables {
		if variable.ApplicationID != "" && variable.ApplicationID == applicationID {
			add(variable.Key, variable.Value, ScopeApplication, "stored")
		}
	}

	result := make([]Preview, 0, len(order))
	for _, name := range order {
		result = append(result, *resolved[name])
	}
	return result
}
