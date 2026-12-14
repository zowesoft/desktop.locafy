// Package projects owns project records: the primary product object that
// applications, services and domains belong to. A project is either managed
// (Locafy created its directory inside the workspace) or linked (an existing
// directory elsewhere), per ADR-0007.
package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/settings"
)

// Kind records who owns a project's directory.
const (
	KindManaged = "managed"
	KindLinked  = "linked"
)

// OverrideFile is the optional per-project settings file. It is written only
// when the operator asks for an override, never during project creation.
const OverrideFile = "locafy.project.json"

var (
	ErrNameRequired     = errors.New("a project needs a name")
	ErrPathRequired     = errors.New("a project needs a root directory")
	ErrPathMissing      = errors.New("the selected directory does not exist")
	ErrPathNotDir       = errors.New("the selected path is not a directory")
	ErrPathInUse        = errors.New("another project already uses this directory")
	ErrNotFound         = errors.New("project not found")
	ErrManagedRootFixed = errors.New("a managed project keeps the directory Locafy created; link the project to use another directory")
	ErrWorkspaceInvalid = errors.New("the workspace location must be an absolute path")
	// ErrLinkedKeepsFiles refuses to delete the folder of a linked project: the
	// owner's files are never Locafy's to remove.
	ErrLinkedKeepsFiles = errors.New("a linked project keeps its folder; only its Locafy record is removed")
	// ErrFolderOutsideWorkspace refuses a folder removal outside the workspace.
	ErrFolderOutsideWorkspace = errors.New("the project folder is outside the Locafy workspace, so it is kept")
	// ErrProjectBusy refuses a folder removal while an application or a service of
	// the project is starting, running or stopping.
	ErrProjectBusy = errors.New("stop the project before removing its folder")
)

// Project is one project record.
type Project struct {
	ID             string
	Name           string
	RootPath       string
	Description    string
	Kind           string
	Status         string
	LifecycleState string
	CreatedAt      string
	UpdatedAt      string
}

// List returns live projects, ordered by name.
func List(database *sql.DB) ([]Project, error) {
	rows, err := database.Query(`SELECT id, name, root_path, description, kind, status, lifecycle_state, created_at, updated_at
		FROM projects WHERE deleted_at IS NULL ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	var projects []Project
	for rows.Next() {
		project, err := scan(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, applyOverride(project))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// An override can change the name, so ordering follows what is shown.
	sort.SliceStable(projects, func(i, j int) bool {
		return strings.ToLower(projects[i].Name) < strings.ToLower(projects[j].Name)
	})
	return projects, nil
}

// Get returns one live project with any override file applied, or ErrNotFound.
func Get(database *sql.DB, id string) (Project, error) {
	project, err := projectRow(database, id)
	if err != nil {
		return Project{}, err
	}
	return applyOverride(project), nil
}

// projectRow reads the stored record without applying an override file, for
// operations that read or write those stored values.
func projectRow(database *sql.DB, id string) (Project, error) {
	row := database.QueryRow(`SELECT id, name, root_path, description, kind, status, lifecycle_state, created_at, updated_at
		FROM projects WHERE id = ? AND deleted_at IS NULL`, id)
	return scan(row)
}

// Create makes a managed project: a directory under projectsDir named from
// the project name, plus its database record. No file is written into the
// directory; settings stay in the database unless an override is requested.
func Create(database *sql.DB, projectsDir string, name string) (Project, error) {
	return CreateAs(database, projectsDir, name, activity.ActorUser)
}

// CreateAs is Create with the actor that asked for it recorded on the activity
// entry.
func CreateAs(database *sql.DB, projectsDir string, name string, actor activity.Actor) (Project, error) {
	name, err := cleanName(name)
	if err != nil {
		return Project{}, err
	}
	if strings.TrimSpace(projectsDir) == "" {
		return Project{}, ErrPathRequired
	}

	root, err := allocateDir(projectsDir, name)
	if err != nil {
		return Project{}, err
	}

	project, err := registerManagedAt(database, name, root, actor)
	if err != nil {
		// The directory exists only because this call created it.
		_ = os.RemoveAll(root)
		return Project{}, err
	}
	return project, nil
}

// RegisterManagedAt records a managed project whose directory a framework
// installer has already created, so the project exists only once its files do.
func RegisterManagedAt(database *sql.DB, name string, root string) (Project, error) {
	return registerManagedAt(database, name, root, activity.ActorUser)
}

// RegisterManagedAtAs is RegisterManagedAt with the actor that asked for it
// recorded on the activity entry, for a project a script scaffolded.
func RegisterManagedAtAs(database *sql.DB, name string, root string, actor activity.Actor) (Project, error) {
	return registerManagedAt(database, name, root, actor)
}

func registerManagedAt(database *sql.DB, name string, root string, actor activity.Actor) (Project, error) {
	name, err := cleanName(name)
	if err != nil {
		return Project{}, err
	}
	if strings.TrimSpace(root) == "" {
		return Project{}, ErrPathRequired
	}

	project, err := insert(database, name, root, KindManaged)
	if err != nil {
		return Project{}, err
	}
	if err := activity.LogAs(database, actor, activity.ScopeProject, project.ID, "Project created", project.Name); err != nil {
		return project, err
	}
	return project, nil
}

// AllocateManagedPath returns a unique path for a new managed project without
// creating it, so an installer can create the folder itself and a failed
// scaffold leaves no directory behind.
func AllocateManagedPath(projectsDir string, name string) (string, error) {
	name, err := cleanName(name)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(projectsDir) == "" {
		return "", ErrPathRequired
	}
	if err := os.MkdirAll(projectsDir, 0o755); err != nil {
		return "", fmt.Errorf("prepare projects directory: %w", err)
	}

	base := slugify(name)
	if base == "" {
		base = "project"
	}
	for attempt := 1; attempt <= 100; attempt++ {
		candidate := filepath.Join(projectsDir, base)
		if attempt > 1 {
			candidate = filepath.Join(projectsDir, fmt.Sprintf("%s-%d", base, attempt))
		}
		if _, err := os.Stat(candidate); errors.Is(err, fs.ErrNotExist) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("create project directory: too many projects named %q", name)
}

// WorkspaceDirectory returns where new managed projects are created: the
// operator's stored preference, or the platform default.
func WorkspaceDirectory(database *sql.DB) (string, error) {
	dir, err := settings.String(database, WorkspaceRootKey)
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

// Link registers an existing directory without taking ownership of its files.
// Nothing is written into the directory.
func Link(database *sql.DB, rootPath string) (Project, error) {
	return LinkAs(database, rootPath, activity.ActorUser)
}

// LinkAs is Link with the actor that asked for it recorded on the activity
// entry.
func LinkAs(database *sql.DB, rootPath string, actor activity.Actor) (Project, error) {
	root, err := resolveRoot(rootPath)
	if err != nil {
		return Project{}, err
	}

	name := strings.TrimSpace(filepath.Base(root))
	if name == "" || name == "." || name == string(filepath.Separator) {
		return Project{}, ErrNameRequired
	}

	inUse, err := pathInUse(database, root, "")
	if err != nil {
		return Project{}, err
	}
	if inUse {
		return Project{}, ErrPathInUse
	}

	project, err := insert(database, name, root, KindLinked)
	if err != nil {
		return Project{}, err
	}
	if err := activity.LogAs(database, actor, activity.ScopeProject, project.ID, "Project linked", project.RootPath); err != nil {
		return project, err
	}
	return project, nil
}

// Rename changes a project's display name. Managed directories keep the name
// they were created with.
func Rename(database *sql.DB, id string, name string) (Project, error) {
	name, err := cleanName(name)
	if err != nil {
		return Project{}, err
	}
	project, err := projectRow(database, id)
	if err != nil {
		return Project{}, err
	}

	if _, err := database.Exec(`UPDATE projects SET name = ? WHERE id = ? AND deleted_at IS NULL`, name, id); err != nil {
		return Project{}, fmt.Errorf("rename project %q: %w", id, err)
	}
	project.Name = name
	if err := syncOverride(project); err != nil {
		return project, err
	}
	if err := activity.Log(database, activity.ScopeProject, id, "Project renamed", name); err != nil {
		return project, err
	}
	return Get(database, id)
}

// ChangeRoot points a linked project at another existing directory. It never
// moves, copies or deletes files.
func ChangeRoot(database *sql.DB, id string, rootPath string) (Project, error) {
	project, err := projectRow(database, id)
	if err != nil {
		return Project{}, err
	}
	if project.Kind == KindManaged {
		return Project{}, ErrManagedRootFixed
	}

	root, err := resolveRoot(rootPath)
	if err != nil {
		return Project{}, err
	}
	inUse, err := pathInUse(database, root, id)
	if err != nil {
		return Project{}, err
	}
	if inUse {
		return Project{}, ErrPathInUse
	}

	if _, err := database.Exec(`UPDATE projects SET root_path = ? WHERE id = ? AND deleted_at IS NULL`, root, id); err != nil {
		return Project{}, fmt.Errorf("change project root %q: %w", id, err)
	}
	if err := activity.Log(database, activity.ScopeProject, id, "Project root changed", root); err != nil {
		return project, err
	}
	return Get(database, id)
}

// Remove takes a project out of Locafy. The directory and its files stay on
// disk, for managed and linked projects alike, and the project's live domain
// records are released with it so nothing keeps routing for a project that is
// gone.
func Remove(database *sql.DB, id string) error {
	return RemoveAs(database, activity.ActorUser, id)
}

// RemoveAs is Remove with the actor that asked for it recorded on the activity
// entry.
func RemoveAs(database *sql.DB, actor activity.Actor, id string) error {
	project, err := Get(database, id)
	if err != nil {
		return err
	}
	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("remove project %q: %w", id, err)
	}
	defer tx.Rollback()

	result, err := tx.Exec(`UPDATE projects
		SET deleted_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE id = ? AND deleted_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("remove project %q: %w", id, err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return ErrNotFound
	}
	released, err := network.ReleaseProject(tx, id)
	if err != nil {
		return fmt.Errorf("release the domains of project %q: %w", id, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("remove project %q: %w", id, err)
	}
	return activity.LogAs(database, actor, activity.ScopeProject, id, "Project removed", releasedDetail(project.Name, released))
}

// RemoveWithFiles removes a managed project and the folder Locafy created for
// it. A linked project keeps its folder: deleting the record must never delete
// the owner's own files, so the call is refused. The folder is removed only
// when it lives inside the workspace and no application or service of the
// project is starting, running or stopping.
func RemoveWithFiles(database *sql.DB, actor activity.Actor, id string) error {
	project, err := Get(database, id)
	if err != nil {
		return err
	}
	if project.Kind != KindManaged {
		return ErrLinkedKeepsFiles
	}

	// A folder cannot go while a part of it still runs: an application or a
	// service, in any state between starting and stopping.
	var running int
	if err := database.QueryRow(`
		SELECT (SELECT COUNT(*) FROM applications
			WHERE project_id = ? AND deleted_at IS NULL AND status IN ('starting', 'running', 'stopping'))
			+ (SELECT COUNT(*) FROM services
				WHERE project_id = ? AND deleted_at IS NULL AND status IN ('starting', 'running', 'stopping'))`,
		id, id).Scan(&running); err != nil {
		return fmt.Errorf("read the running parts of project %q: %w", id, err)
	}
	if running > 0 {
		return ErrProjectBusy
	}

	workspace, err := WorkspaceDirectory(database)
	if err != nil {
		return err
	}
	base, err := filepath.Abs(workspace)
	if err != nil {
		return ErrFolderOutsideWorkspace
	}
	root, err := filepath.Abs(project.RootPath)
	if err != nil {
		return ErrFolderOutsideWorkspace
	}
	relative, err := filepath.Rel(base, root)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ErrFolderOutsideWorkspace
	}

	// The record goes first: if the folder cannot be removed, the project is
	// already out of Locafy and the folders that remain are the owner's.
	if err := RemoveAs(database, actor, id); err != nil {
		return err
	}
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("remove the folder of project %q: %w", id, err)
	}
	return activity.LogAs(database, actor, activity.ScopeProject, id, "Project folder removed", project.RootPath)
}

// releasedDetail names the hostnames a removal freed, so the activity feed
// shows that the project's domains went with it.
func releasedDetail(name string, released int) string {
	switch released {
	case 0:
		return name
	case 1:
		return name + ", released 1 domain"
	default:
		return fmt.Sprintf("%s, released %d domains", name, released)
	}
}

func insert(database *sql.DB, name string, root string, kind string) (Project, error) {
	id := db.NewID()
	_, err := database.Exec(`INSERT INTO projects (id, name, root_path, kind) VALUES (?, ?, ?, ?)`, id, name, root, kind)
	if err != nil {
		if isUniqueViolation(err) {
			return Project{}, ErrPathInUse
		}
		return Project{}, fmt.Errorf("create project %q: %w", name, err)
	}
	return Get(database, id)
}

func scan(row interface{ Scan(...any) error }) (Project, error) {
	var project Project
	err := row.Scan(&project.ID, &project.Name, &project.RootPath, &project.Description,
		&project.Kind, &project.Status, &project.LifecycleState, &project.CreatedAt, &project.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, ErrNotFound
		}
		return Project{}, fmt.Errorf("scan project: %w", err)
	}
	return project, nil
}

// isUniqueViolation reports whether err is SQLite's unique-constraint
// failure, which the partial unique index on root_path produces when a
// live project already uses the directory.
func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrNameRequired
	}
	if len([]rune(name)) > 120 {
		return "", fmt.Errorf("%w: at most 120 characters", ErrNameRequired)
	}
	return name, nil
}

// resolveRoot returns the canonical absolute directory, validated.
func resolveRoot(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", ErrPathRequired
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", path, err)
	}
	abs = filepath.Clean(abs)

	info, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrPathMissing
	}
	if err != nil {
		return "", fmt.Errorf("inspect %q: %w", abs, err)
	}
	if !info.IsDir() {
		return "", ErrPathNotDir
	}
	return abs, nil
}

func pathInUse(database *sql.DB, root string, exceptID string) (bool, error) {
	var count int
	err := database.QueryRow(`SELECT COUNT(*) FROM projects
		WHERE deleted_at IS NULL AND lower(root_path) = lower(?) AND id <> ?`, root, exceptID).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check project path %q: %w", root, err)
	}
	return count > 0, nil
}

// allocateDir creates a unique slugged directory under parent. The directory
// is created by this call, so a failed insert can safely remove it.
func allocateDir(parent string, name string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", fmt.Errorf("prepare projects directory: %w", err)
	}

	base := slugify(name)
	for attempt := 1; attempt <= 100; attempt++ {
		candidate := filepath.Join(parent, base)
		if attempt > 1 {
			candidate = filepath.Join(parent, fmt.Sprintf("%s-%d", base, attempt))
		}
		err := os.Mkdir(candidate, 0o755)
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("create project directory: %w", err)
		}
	}
	return "", fmt.Errorf("create project directory: too many projects named %q", name)
}

// slugify reduces a project name to a portable directory name.
func slugify(name string) string {
	var slug strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			slug.WriteRune(r)
			dash = false
		case !dash && slug.Len() > 0:
			slug.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(slug.String(), "-")
}
