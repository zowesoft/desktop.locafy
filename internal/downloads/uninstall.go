package downloads

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrNotInstalled and ErrPinned are the refusals an uninstall returns: one for
// a job that never produced files, one for a folder an application still
// pins.
var (
	ErrNotInstalled = errors.New("that job has no installed files to remove")
	ErrPinned       = errors.New("an application still uses that runtime")
)

// Uninstall deletes the folder a succeeded job unpacked into, and then the job
// row, so the history stops claiming a runtime that is no longer on disk. It
// refuses while any application pins a copy inside that folder and names those
// applications, because deleting the copy would break their next start. It
// returns the directory it deleted, so the view can say where the files went
// instead of leaving the operator to guess.
func (m *Manager) Uninstall(id string) (string, error) {
	job, err := m.Get(id)
	if err != nil {
		return "", err
	}
	if job.State != StateSucceeded {
		return "", ErrNotInstalled
	}
	target, err := m.owned(job.TargetDir)
	if err != nil {
		return "", err
	}

	pinned, err := m.pinnedTo(target)
	if err != nil {
		return "", err
	}
	if len(pinned) > 0 {
		return "", fmt.Errorf("%w: %s", ErrPinned, strings.Join(pinned, ", "))
	}

	if err := os.RemoveAll(target); err != nil {
		return "", fmt.Errorf("delete %s: %w", target, err)
	}
	if _, err := m.db.Exec(`DELETE FROM install_jobs WHERE id = ?`, id); err != nil {
		return "", fmt.Errorf("remove install job: %w", err)
	}
	return target, nil
}

// owned resolves a job's target directory and proves it is a folder Locafy
// created: inside the managed root and not the root itself, so a corrupted row
// can never turn an uninstall into a delete somewhere else.
func (m *Manager) owned(target string) (string, error) {
	root := filepath.Clean(m.root)
	cleaned := filepath.Clean(target)
	if m.root == "" || target == "" || cleaned == root {
		return "", fmt.Errorf("%w: the job names no install folder", ErrNotInstalled)
	}
	relative, err := filepath.Rel(root, cleaned)
	if err != nil || relative == "." || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("%w: %s is outside %s", ErrNotInstalled, cleaned, root)
	}
	return cleaned, nil
}

// pinnedTo names the applications whose assigned runtime lives inside target.
// A runtime id is kind@path, so the containing folder is the test. Paths are
// compared without case because Windows resolves them that way.
func (m *Manager) pinnedTo(target string) ([]string, error) {
	rows, err := m.db.Query(`SELECT name, runtime_id FROM applications WHERE runtime_id != ''`)
	if err != nil {
		return nil, fmt.Errorf("read the applications: %w", err)
	}
	defer rows.Close()

	prefix := strings.ToLower(target + string(os.PathSeparator))
	var names []string
	for rows.Next() {
		var name, runtimeID string
		if err := rows.Scan(&name, &runtimeID); err != nil {
			return nil, fmt.Errorf("read an application: %w", err)
		}
		_, path, found := strings.Cut(runtimeID, "@")
		if !found || path == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(filepath.Clean(path)), prefix) {
			names = append(names, name)
		}
	}
	return names, rows.Err()
}
