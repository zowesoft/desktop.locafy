package environment

import (
	"database/sql"
	"strings"
)

// Service exposes a project's environment variables to the interface. The
// storage and precedence rules live in environment.go.
type Service struct {
	database *sql.DB
}

// NewService returns an environment service backed by database.
func NewService(database *sql.DB) *Service {
	return &Service{database: database}
}

// List returns every variable of a project, project-wide ones first.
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
// variable, after application overrides are applied.
type Preview struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	// Scope of the entry that won: project or application.
	Scope string `json:"scope"`
	// Scope of a project entry the application overrides, empty otherwise.
	Overridden string `json:"overridden"`
}

// Preview resolves the variables one application would be started with.
func (s *Service) Preview(projectID string, applicationID string) ([]Preview, error) {
	variables, err := List(s.database, projectID)
	if err != nil {
		return nil, err
	}
	return Resolve(variables, applicationID), nil
}

// Resolve folds project and application entries into one row per name, keeping
// the order a process would receive them in.
func Resolve(variables []Variable, applicationID string) []Preview {
	type entry struct {
		Preview
		position int
	}
	resolved := make(map[string]*entry)
	order := make([]string, 0, len(variables))

	for _, variable := range variables {
		if variable.ApplicationID != "" && variable.ApplicationID != applicationID {
			continue
		}
		name := strings.ToUpper(variable.Key)
		current, seen := resolved[name]
		if !seen {
			current = &entry{Preview: Preview{Key: variable.Key, Value: variable.Value, Scope: variable.Scope}, position: len(order)}
			resolved[name] = current
			order = append(order, name)
			continue
		}
		if variable.Scope == ScopeApplication {
			current.Overridden = current.Scope
			current.Value = variable.Value
			current.Scope = ScopeApplication
			current.Key = variable.Key
		}
	}

	result := make([]Preview, 0, len(order))
	for _, name := range order {
		result = append(result, resolved[name].Preview)
	}
	return result
}
