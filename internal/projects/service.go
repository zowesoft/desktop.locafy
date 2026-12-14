package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/settings"
)

// WorkspaceRootKey stores the operator's chosen default location for
// managed projects.
const WorkspaceRootKey = "projects.workspace_root"

// Service exposes projects over the application binding layer. Validation and
// storage rules live in the package functions.
type Service struct {
	database *sql.DB
}

// NewService returns a projects service backed by database.
func NewService(database *sql.DB) *Service {
	return &Service{database: database}
}

// List returns live projects ordered by name.
func (s *Service) List() ([]Project, error) {
	return List(s.database)
}

// Create makes a managed project inside the workspace root: the stored
// preference when the operator has chosen one, the platform default
// otherwise.
func (s *Service) Create(name string) (Project, error) {
	return s.CreateAs(activity.ActorUser, name)
}

// CreateAs is Create with the actor that asked for it recorded on the activity
// entry, so a project made by the CLI is not attributed to the window.
func (s *Service) CreateAs(actor activity.Actor, name string) (Project, error) {
	dir, err := s.workspaceDir()
	if err != nil {
		return Project{}, fmt.Errorf("resolve projects directory: %w", err)
	}
	return CreateAs(s.database, dir, name, actor)
}

// WorkspaceDir returns where new managed projects are created.
func (s *Service) WorkspaceDir() (string, error) {
	return s.workspaceDir()
}

// SetWorkspaceDir stores the operator's default location for new managed
// projects. An empty path restores the platform default. Existing projects
// keep their recorded root.
func (s *Service) SetWorkspaceDir(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return settings.SetString(s.database, WorkspaceRootKey, "")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: %q", ErrWorkspaceInvalid, path)
	}
	return settings.SetString(s.database, WorkspaceRootKey, path)
}

// workspaceDir returns the stored workspace root when one is set, and the
// platform default otherwise.
func (s *Service) workspaceDir() (string, error) {
	dir, err := settings.String(s.database, WorkspaceRootKey)
	if errors.Is(err, settings.ErrNotFound) {
		return db.DefaultProjectsDir()
	}
	if err != nil {
		return "", err
	}
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return db.DefaultProjectsDir()
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: %q", ErrWorkspaceInvalid, dir)
	}
	return dir, nil
}

// Link registers an existing directory anywhere on the machine.
func (s *Service) Link(rootPath string) (Project, error) {
	return s.LinkAs(activity.ActorUser, rootPath)
}

// LinkAs is Link with the actor that asked for it recorded on the activity
// entry.
func (s *Service) LinkAs(actor activity.Actor, rootPath string) (Project, error) {
	return LinkAs(s.database, strings.TrimSpace(rootPath), actor)
}

// ScanFolder reports a folder for import: the folder itself with its own
// marker, and the child directories inside it that are not already projects.
func (s *Service) ScanFolder(path string) (ScanResult, error) {
	return ScanFolder(s.database, path)
}

// LinkMany links every selected directory as a linked project.
func (s *Service) LinkMany(paths []string) ([]ImportOutcome, error) {
	return LinkMany(s.database, paths)
}

// Rename changes a project's display name.
func (s *Service) Rename(id string, name string) (Project, error) {
	return Rename(s.database, id, name)
}

// ChangeRoot points a linked project at another directory.
func (s *Service) ChangeRoot(id string, rootPath string) (Project, error) {
	return ChangeRoot(s.database, id, rootPath)
}

// Remove takes a project out of Locafy without touching its files.
func (s *Service) Remove(id string) error {
	return Remove(s.database, id)
}

// RemoveAs is Remove with the actor that asked for it recorded.
func (s *Service) RemoveAs(actor activity.Actor, id string) error {
	return RemoveAs(s.database, actor, id)
}

// RemoveWithFiles removes a managed project and the folder Locafy created. A
// linked project is refused, so its own folder always stays.
func (s *Service) RemoveWithFiles(actor activity.Actor, id string) error {
	return RemoveWithFiles(s.database, actor, id)
}

// OverrideStatus reports where the project's override file lives and whether
// the operator has enabled it.
func (s *Service) OverrideStatus(id string) (OverrideState, error) {
	return OverrideStatus(s.database, id)
}

// SetOverrideFile writes or removes the project's override file. This is the
// only operation that creates it.
func (s *Service) SetOverrideFile(id string, enabled bool) (OverrideState, error) {
	return SetOverrideFile(s.database, id, enabled)
}
