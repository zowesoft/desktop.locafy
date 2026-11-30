package downloads

import "context"

// Service exposes the install jobs over the binding layer. The manager runs
// the work; the service is the seam the application talks to.
type Service struct {
	manager *Manager
}

// NewService returns a downloads service. root is the directory Locafy
// unpacks managed runtimes into.
func NewService(manager *Manager) *Service {
	return &Service{manager: manager}
}

// Installables lists everything this machine can install, so the view can
// offer the buttons that start a job.
func (s *Service) Installables() []Installable {
	return Catalogue()
}

// List reports every install job, newest first.
func (s *Service) List() ([]Job, error) {
	return s.manager.List()
}

// Updates compares the managed copies on disk with the newest version each
// kind is offered, so the view can say which runtimes are outdated and offer
// the update. It is a local reading of records, folders and the last vendor
// check; it never waits on the network.
func (s *Service) Updates() ([]Update, error) {
	return s.manager.Updates()
}

// CheckLatest asks each vendor for its newest installable version. A vendor
// that cannot be reached is named in Failed and keeps its previous or
// catalogue version, so a failed check never breaks the view.
func (s *Service) CheckLatest() (LatestCheck, error) {
	return s.manager.CheckLatest(context.Background())
}

// InstallVersion installs the exact version the view named.
func (s *Service) InstallVersion(kindID string, version string) (Job, error) {
	return s.manager.InstallVersion(kindID, version)
}

// Install starts a kind's catalogue entry as a background job.
func (s *Service) Install(kindID string) (Job, error) {
	return s.manager.Start(kindID)
}

// Retry re-runs a failed or cancelled job as a fresh attempt.
func (s *Service) Retry(id string) (Job, error) {
	return s.manager.Retry(id)
}

// Cancel interrupts a running job.
func (s *Service) Cancel(id string) error {
	return s.manager.Cancel(id)
}

// Remove takes a finished job out of the history, leaving any installed files
// where they are.
func (s *Service) Remove(id string) error {
	return s.manager.Remove(id)
}

// Uninstall deletes the folder a succeeded job installed and drops its history
// row, refusing while an application still pins a copy inside it. It returns
// the directory that was deleted so the view can report where the files went.
func (s *Service) Uninstall(id string) (string, error) {
	return s.manager.Uninstall(id)
}
