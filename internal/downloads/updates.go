package downloads

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"locafy.dev/desktop/internal/tools"
)

// The states an update check reports for one catalogue kind.
const (
	// StateCurrent means the newest managed copy is the catalogue's version.
	StateCurrent = "current"
	// StateUpdate means an older managed copy is installed and a newer
	// version is in the catalogue, so the view can offer the update.
	StateUpdate = "update"
	// StateMissing means nothing managed is installed for the kind.
	StateMissing = "missing"
	// StateAhead means the installed copy is newer than this release of
	// Locafy knows about; it is kept and no downgrade is offered.
	StateAhead = "ahead"
)

// Update is one kind's managed-versus-catalogue comparison: what is installed,
// what this release offers, and which of the two is newer. The view needs no
// version parsing of its own, and a catalogue bump changes the state without a
// migration.
type Update struct {
	Kind string `json:"kind"`
	// Label and Latest describe the version on offer: the newest a vendor
	// check found, or the catalogue's own when no check reached the vendor.
	Label  string `json:"label"`
	Latest string `json:"latest"`
	// Source says where Latest came from: "vendor" or "catalogue".
	Source string `json:"source"`
	// URL is the archive the offered version installs from, so the card can
	// name the file a click will fetch.
	URL string `json:"url"`
	// Installed is the newest managed version on disk, empty when none is.
	Installed string `json:"installed"`
	// Versions lists every managed version of the kind on disk, newest
	// first, so the screen can mark each ladder entry that is installed.
	Versions []string `json:"versions"`
	// JobID and TargetDir name the installed copy, so the view can point at
	// the folder an update would sit beside and the history row that can
	// uninstall it.
	JobID     string `json:"jobId"`
	TargetDir string `json:"targetDir"`
	State     string `json:"state"`
}

// Updates compares every kind's offered version with the newest managed copy
// installed for it. The offer is the newest version a vendor check found; with
// no check, or none that reached that vendor, it is the catalogue's. It reads
// the machine each time, so a copy the user removed by hand stops counting as
// installed.
func (m *Manager) Updates() ([]Update, error) {
	installed, err := m.installedCopies()
	if err != nil {
		return nil, err
	}
	vendor, _ := m.vendorOffers()

	// The offer is the newest entry on each kind's ladder, in the ladder's
	// own order, so a kind is one line however many versions it lists.
	order := []string{}
	newest := map[string]Installable{}
	for _, catalogueEntry := range Catalogue() {
		current, seen := newest[catalogueEntry.Kind]
		if !seen {
			order = append(order, catalogueEntry.Kind)
			newest[catalogueEntry.Kind] = catalogueEntry
			continue
		}
		if tools.CompareVersions(current.Version, catalogueEntry.Version) < 0 {
			newest[catalogueEntry.Kind] = catalogueEntry
		}
	}

	updates := []Update{}
	for _, kind := range order {
		installable := newest[kind]
		source := "catalogue"
		if checked, ok := vendor[kind]; ok && tools.CompareVersions(checked.Version, installable.Version) > 0 {
			installable = checked
			source = "vendor"
		}
		update := Update{
			Kind:   installable.Kind,
			Label:  installable.Label,
			Latest: installable.Version,
			Source: source,
			URL:    installable.Spec.URL,
			State:  StateMissing,
		}
		if copy, ok := installed[installable.Kind]; ok {
			update.Installed = copy.Installed
			update.Versions = copy.Versions
			update.JobID = copy.JobID
			update.TargetDir = copy.TargetDir
			switch newer := tools.CompareVersions(copy.Installed, installable.Version); {
			case newer < 0:
				update.State = StateUpdate
			case newer > 0:
				update.State = StateAhead
			default:
				update.State = StateCurrent
			}
		}
		updates = append(updates, update)
	}
	return updates, nil
}

// installedCopies reads every succeeded install that still exists on disk,
// grouped by kind with the newest first. A job whose folder is gone no longer
// describes an installed runtime, so it is skipped rather than reported as
// current.
func (m *Manager) installedCopies() (map[string]Update, error) {
	rows, err := m.db.Query(`SELECT id, kind_id, spec, target_dir FROM install_jobs WHERE state = ?`, StateSucceeded)
	if err != nil {
		return nil, fmt.Errorf("read the install jobs: %w", err)
	}
	defer rows.Close()

	copies := map[string]Update{}
	for rows.Next() {
		var id, kindID, specJSON, target string
		if err := rows.Scan(&id, &kindID, &specJSON, &target); err != nil {
			return nil, fmt.Errorf("read an install job: %w", err)
		}
		var spec Spec
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil || spec.Version == "" {
			continue
		}
		if info, err := os.Stat(target); err != nil || !info.IsDir() {
			continue
		}
		copy := copies[kindID]
		copy.Kind = kindID
		copy.Versions = append(copy.Versions, spec.Version)
		if tools.CompareVersions(spec.Version, copy.Installed) > 0 {
			copy.Installed = spec.Version
			copy.JobID = id
			copy.TargetDir = target
		}
		copies[kindID] = copy
	}
	for kind, copy := range copies {
		sort.Sort(sort.Reverse(sort.StringSlice(copy.Versions)))
		copies[kind] = copy
	}
	return copies, rows.Err()
}
