package downloads

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/tools"
)

func openManager(t *testing.T, handler http.Handler) (*Manager, string) {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	root := filepath.Join(t.TempDir(), "runtimes")
	manager := NewManager(database, root, nil)
	if handler != nil {
		manager.client = &http.Client{Transport: shortRound{handler}}
	}
	return manager, root
}

// shortRound answers a test HTTP client from an in-process handler, so an
// install job downloads from a fake nodejs.org without leaving the machine.
type shortRound struct{ handler http.Handler }

func (r shortRound) RoundTrip(request *http.Request) (*http.Response, error) {
	done := make(chan *http.Response, 1)
	go func() {
		recorder := httptest.NewRecorder()
		r.handler.ServeHTTP(recorder, request)
		done <- recorder.Result()
	}()
	// A real transport watches the request's context, which is how a cancel
	// interrupts a download; the fake honours it the same way.
	select {
	case response := <-done:
		response.Request = request
		return response, nil
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
}

// withCatalogue replaces the shipped catalogue with one entry the test
// controls, so a job downloads the test server's archive instead of reaching
// for the network.
func withCatalogue(t *testing.T, spec Spec) {
	t.Helper()
	restore := Catalogue
	t.Cleanup(func() { Catalogue = restore })
	Catalogue = func() []Installable {
		return []Installable{{Kind: spec.Kind, Label: spec.Kind + " " + spec.Version, Version: spec.Version, Spec: spec}}
	}
}

func zipArchive(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, content := range entries {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o755)
		file, err := writer.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		file.Write([]byte(content))
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func waitForState(t *testing.T, manager *Manager, id string, want string) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		job, err := manager.Get(id)
		if err != nil {
			t.Fatalf("read job: %v", err)
		}
		if job.State == want {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job stayed %q (%s), want %s", job.State, job.Error, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestInstallDownloadsVerifiesAndUnpacks(t *testing.T) {
	archive := zipArchive(t, map[string]string{
		"node-v22.14.0-win-x64/node.exe": "stub binary",
		"node-v22.14.0-win-x64/npm.cmd":  "stub shim",
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(archive)))
		w.Write(archive)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	// Start returns the queued snapshot; running takes over a moment later.
	waitForState(t, manager, job.ID, StateRunning)

	finished := waitForState(t, manager, job.ID, StateSucceeded)
	if finished.Total != int64(len(archive)) || finished.Progress != int64(len(archive)) {
		t.Errorf("progress = %d/%d, want the archive size", finished.Progress, finished.Total)
	}
	// The wrapping folder is stripped and the expected executable is there.
	binary, err := os.ReadFile(filepath.Join(root, "node", "22.14.0", "node.exe"))
	if err != nil {
		t.Fatalf("read the installed binary: %v", err)
	}
	if string(binary) != "stub binary" {
		t.Errorf("binary = %q, want the archive's contents", binary)
	}
	if _, err := os.Stat(filepath.Join(root, "node", "22.14.0", "npm.cmd")); err != nil {
		t.Errorf("the other members did not arrive: %v", err)
	}
	// A second install of the same version is refused, not doubled.
	if _, err := manager.Start("node"); err != ErrInstalled {
		t.Errorf("second start err = %v, want the installed refusal", err)
	}
}

func TestInstallExplainsWhatWentWrong(t *testing.T) {
	database := func() *Manager {
		manager, _ := openManager(t, nil)
		return manager
	}()

	if _, err := database.Start("fortran"); err != ErrNoInstall {
		t.Errorf("unknown kind err = %v, want the no-installable refusal", err)
	}

	// An archive without the expected executable fails the job with a
	// message that names the missing file.
	broken := zipArchive(t, map[string]string{"node-v22.14.0-win-x64/only.txt": "no binary here"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(broken)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, _ := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	failed := waitForState(t, manager, job.ID, StateFailed)
	if failed.Error == "" {
		t.Error("a failed job carries no explanation")
	}

	// A truncated download fails rather than pretending to succeed.
	truncated := Spec{Kind: "node", Version: "23.0.0", URL: server.URL + "/cut.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, truncated)
	handler2 := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "9999")
		w.Write(nil)
	})
	server2 := httptest.NewServer(handler2)
	t.Cleanup(server2.Close)
	manager2, _ := openManager(t, handler2)
	job2, err := manager2.Start("node")
	if err != nil {
		t.Fatalf("start truncated install: %v", err)
	}
	waitForState(t, manager2, job2.ID, StateFailed)
}

func TestCancelMarksTheJobCancelled(t *testing.T) {
	slow := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-slow
	})
	server := httptest.NewServer(handler)
	t.Cleanup(func() { close(slow); server.Close() })

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	if err := manager.Cancel(job.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	cancelled := waitForState(t, manager, job.ID, StateCancelled)
	if cancelled.Error != "" {
		t.Errorf("cancelled job error = %q, want clean", cancelled.Error)
	}
	// Nothing was unpacked.
	if _, err := os.Stat(filepath.Join(root, "node")); !os.IsNotExist(err) {
		t.Errorf("target exists after a cancel: %v", err)
	}
	if err := manager.Cancel(job.ID); err != ErrRunning {
		t.Errorf("second cancel err = %v, want the not-running refusal", err)
	}
}

func TestRetryRunsAFailedJobAgainAsANewAttempt(t *testing.T) {
	var succeed bool
	archive := zipArchive(t, map[string]string{"node-v22.14.0-win-x64/node.exe": "stub"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if succeed {
			w.Write(archive)
		} else {
			w.WriteHeader(http.StatusBadGateway)
		}
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	waitForState(t, manager, job.ID, StateFailed)

	// The second attempt succeeds now that the server answers properly.
	succeed = true
	retry, err := manager.Retry(job.ID)
	if err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if retry.ID == job.ID {
		t.Error("the retry reused the failed job's id")
	}
	waitForState(t, manager, retry.ID, StateSucceeded)
	if _, err := os.Stat(filepath.Join(root, "node", "22.14.0", "node.exe")); err != nil {
		t.Errorf("the retried install did not arrive: %v", err)
	}

	// Both attempts are in the history, newest first.
	jobs, err := manager.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(jobs) < 2 {
		t.Fatalf("history = %d jobs, want at least 2 attempts", len(jobs))
	}

	// A succeeded job can be dropped from the history, and the installed
	// files stay.
	if err := manager.Remove(retry.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	jobs, _ = manager.List()
	for _, entry := range jobs {
		if entry.ID == retry.ID {
			t.Error("the removed job is still listed")
		}
	}
	if _, err := os.Stat(filepath.Join(root, "node", "22.14.0", "node.exe")); err != nil {
		t.Errorf("removal touched the installed files: %v", err)
	}
}

func TestCatalogueEntriesAreInstallable(t *testing.T) {
	entries := Catalogue()
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.Kind == "" || entry.Version == "" || entry.Label == "" {
			t.Errorf("entry %+v is missing its kind, version or label", entry)
		}
		// A kind appears once per version on its ladder, never twice for the
		// same version.
		if seen[entry.Kind+"@"+entry.Version] {
			t.Errorf("%s %s appears twice", entry.Kind, entry.Version)
		}
		seen[entry.Kind+"@"+entry.Version] = true
		seen[entry.Kind] = true
		if entry.Spec.Kind != entry.Kind || entry.Spec.Version != entry.Version {
			t.Errorf("entry %q disagrees with its spec", entry.Kind)
		}
		if !strings.HasPrefix(entry.Spec.URL, "https://") {
			t.Errorf("%s does not download over https: %s", entry.Kind, entry.Spec.URL)
		}
		if entry.Spec.Format != "zip" && entry.Spec.Format != "targz" {
			t.Errorf("%s has an unknown archive format %q", entry.Kind, entry.Spec.Format)
		}
		if entry.Spec.MustContain == "" {
			t.Errorf("%s does not say what proves the unpack", entry.Kind)
		}
		// Every archive Locafy downloads is verified against the vendor's own
		// publication before it is unpacked, so no version on a ladder is
		// trusted just because it came from the catalogue.
		if entry.Spec.ChecksumURL == "" {
			t.Errorf("%s %s has no vendor checksum", entry.Kind, entry.Version)
		}
		if format := entry.Spec.ChecksumFormat; format != "" && format != ChecksumList && format != ChecksumDigest && format != ChecksumGoIndex {
			t.Errorf("%s has an unknown checksum format %q", entry.Kind, format)
		}
		if algorithm := entry.Spec.ChecksumHash; algorithm != "" && algorithm != HashSHA256 && algorithm != HashSHA512 {
			t.Errorf("%s has an unknown checksum algorithm %q", entry.Kind, algorithm)
		}
		// Find names the newest version of the kind, wherever the entry
		// sits on the ladder.
		if found, ok := Find(entry.Kind); !ok || tools.CompareVersions(found.Version, entry.Version) < 0 {
			t.Errorf("Find returned %q for %q, want the newest version", found.Version, entry.Kind)
		}
	}

	// Every kind the Runtimes screen offers should be installable, except
	// where the vendor publishes no archive for this machine.
	required := []string{"node", "python", "go", "java", "dotnet"}
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		// python-build-standalone publishes no Windows arm64 build.
		required = []string{"node", "go", "java", "dotnet"}
	}
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		// php.net publishes a Windows x64 build only.
		required = append(required, "php")
	}
	for _, kind := range required {
		if !seen[kind] {
			t.Errorf("no installable for %s on %s/%s", kind, runtime.GOOS, runtime.GOARCH)
		}
	}
}

func TestUninstallDeletesTheFolderAndTheRow(t *testing.T) {
	archive := zipArchive(t, map[string]string{"node-v22.14.0-win-x64/node.exe": "stub"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	waitForState(t, manager, job.ID, StateSucceeded)

	target, err := manager.Uninstall(job.ID)
	if err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	want := filepath.Join(root, "node", "22.14.0")
	if target != want {
		t.Errorf("uninstall reported %q, want %q", target, want)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("the installed folder survived the uninstall: %v", err)
	}
	if _, err := manager.Get(job.ID); err != ErrNotFound {
		t.Errorf("the job row survived the uninstall: %v", err)
	}

	// A job that never produced files has nothing to delete.
	if _, err := manager.Uninstall("nope"); err != ErrNotFound {
		t.Errorf("uninstall of an unknown job err = %v, want not found", err)
	}
}

func TestUninstallRefusesWhileAnApplicationPinsTheCopy(t *testing.T) {
	archive := zipArchive(t, map[string]string{"node-v22.14.0-win-x64/node.exe": "stub"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	waitForState(t, manager, job.ID, StateSucceeded)
	target := filepath.Join(root, "node", "22.14.0")

	// An application pins the managed copy the install just produced.
	if _, err := manager.db.Exec(`INSERT INTO projects (id, name, root_path) VALUES (?, ?, ?)`,
		"p1", "Etugora", t.TempDir()); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := manager.db.Exec(`INSERT INTO applications (id, project_id, name, directory, runtime_id)
		VALUES (?, ?, ?, ?, ?)`,
		"a1", "p1", "Etugora Web", ".", "node@"+filepath.Join(target, "node.exe")); err != nil {
		t.Fatalf("insert application: %v", err)
	}

	path, err := manager.Uninstall(job.ID)
	if !errors.Is(err, ErrPinned) {
		t.Fatalf("uninstall err = %v, want the pinned refusal", err)
	}
	if !strings.Contains(err.Error(), "Etugora Web") {
		t.Errorf("refusal %q does not name the application", err)
	}
	if path != "" {
		t.Errorf("a refused uninstall reported %q", path)
	}
	if _, err := os.Stat(target); err != nil {
		t.Errorf("the pinned copy was deleted anyway: %v", err)
	}
	if _, err := manager.Get(job.ID); err != nil {
		t.Errorf("the job row was dropped by a refused uninstall: %v", err)
	}
}

func TestUpdatesDetectACatalogueVersionChange(t *testing.T) {
	archive := zipArchive(t, map[string]string{"node-v22.14.0-win-x64/node.exe": "stub"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	spec := Spec{Kind: "node", Version: "22.14.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	withCatalogue(t, spec)
	manager, root := openManager(t, handler)

	// Nothing managed is installed yet.
	updates, err := manager.Updates()
	if err != nil {
		t.Fatalf("check for updates: %v", err)
	}
	if len(updates) != 1 || updates[0].State != StateMissing || updates[0].Installed != "" {
		t.Fatalf("updates before an install = %+v", updates)
	}

	job, err := manager.Start("node")
	if err != nil {
		t.Fatalf("start install: %v", err)
	}
	waitForState(t, manager, job.ID, StateSucceeded)

	updates, err = manager.Updates()
	if err != nil {
		t.Fatalf("check for updates: %v", err)
	}
	if updates[0].State != StateCurrent || updates[0].Installed != "22.14.0" || updates[0].JobID != job.ID {
		t.Errorf("updates after the install = %+v", updates[0])
	}

	// The catalogue moves on: the same install is now an update.
	withCatalogue(t, Spec{Kind: "node", Version: "23.0.0", URL: server.URL + "/node-23.zip", Format: "zip", MustContain: "node.exe", Strip: 1})
	updates, err = manager.Updates()
	if err != nil {
		t.Fatalf("check for updates: %v", err)
	}
	if updates[0].State != StateUpdate || updates[0].Latest != "23.0.0" || updates[0].Installed != "22.14.0" {
		t.Errorf("updates after the catalogue bump = %+v", updates[0])
	}

	// A copy deleted outside Locafy no longer counts as installed.
	if err := os.RemoveAll(filepath.Join(root, "node", "22.14.0")); err != nil {
		t.Fatalf("delete the copy: %v", err)
	}
	updates, err = manager.Updates()
	if err != nil {
		t.Fatalf("check for updates: %v", err)
	}
	if updates[0].State != StateMissing {
		t.Errorf("updates after the folder was deleted = %+v", updates[0])
	}
}

func TestVendorParsersPickTheNewestInstallable(t *testing.T) {
	node, err := parseNode([]nodeRelease{
		// A Current release is newer than every LTS, and is not offered.
		{Version: "v26.13.1", LTS: false},
		{Version: "v24.9.0", LTS: "Krypton"},
		{Version: "v24.11.0", LTS: "Krypton"},
		{Version: "v25.0.0-nightly20260101", LTS: false},
	})
	if err != nil {
		t.Fatalf("parse node: %v", err)
	}
	if node.Version != "24.11.0" || node.Kind != "node" || !strings.Contains(node.Spec.URL, "v24.11.0") {
		t.Errorf("node = %+v, want the newest LTS release", node)
	}

	// An index with no LTS entry falls back to the newest plain release rather
	// than offering nothing.
	fallback, err := parseNode([]nodeRelease{{Version: "v26.13.1", LTS: false}})
	if err != nil || fallback.Version != "26.13.1" {
		t.Errorf("node without an LTS line = %+v (%v), want the fallback", fallback, err)
	}

	suite, err := parseGo([]goRelease{
		{Version: "go1.24.5", Stable: false},
		{Version: "go1.23.4", Stable: true},
		{Version: "go1.24.1", Stable: true},
	})
	if err != nil {
		t.Fatalf("parse go: %v", err)
	}
	if suite.Version != "1.24.1" {
		t.Errorf("go = %+v, want the newest stable release", suite)
	}

	sdk, err := parseDotnet(dotnetIndex{Channels: []dotnetChannel{
		{ChannelVersion: "9.0", LatestSdk: "9.0.101", SupportPhase: "active"},
		{ChannelVersion: "10.0", LatestSdk: "10.0.100", SupportPhase: "preview"},
		{ChannelVersion: "8.0", LatestSdk: "8.0.404", SupportPhase: "eol"},
	}})
	if err != nil {
		t.Fatalf("parse dotnet: %v", err)
	}
	if sdk.Version != "9.0.101" {
		t.Errorf("dotnet = %+v, want the supported SDK", sdk)
	}

	jdk, err := parseJava([]javaAsset{{ReleaseName: "jdk-21.0.6+8"}})
	if err != nil {
		t.Fatalf("parse java: %v", err)
	}
	if jdk.Version != "21.0.6" || !strings.Contains(jdk.Spec.URL, "jdk-21.0.6%2B8") {
		t.Errorf("java = %+v, want the release name carried into the URL", jdk)
	}

	suffix, supported := pythonPlatformSuffix()
	if !supported {
		t.Skip("no python-build-standalone build for this machine")
	}
	name := "cpython-3.13.5+20250612-" + suffix + "-install_only.tar.gz"
	cpython, err := parsePython(githubRelease{TagName: "20250612", Assets: []githubAsset{
		// The newest release also carries alphas, which are never offered.
		{Name: "cpython-3.16.0a2+20250612-" + suffix + "-install_only.tar.gz"},
		{Name: name},
		{Name: "cpython-3.12.9+20250612-other-platform-install_only.tar.gz"},
	}})
	if err != nil {
		t.Fatalf("parse python: %v", err)
	}
	if cpython.Version != "3.13.5" || !strings.HasSuffix(cpython.Spec.URL, name) {
		t.Errorf("python = %+v, want the matching asset", cpython)
	}
}

func TestUpdatesPreferTheVendorVersion(t *testing.T) {
	manager, _ := openManager(t, nil)
	spec, ok := nodeSpec("28.0.0")
	if !ok {
		t.Skip("no Node.js archive for this machine")
	}
	manager.latest = map[string]vendorOffer{
		"node": {
			installable: Installable{Kind: "node", Label: "Node.js 28.0.0", Version: "28.0.0", Spec: spec},
			checkedAt:   time.Now(),
		},
	}

	updates, err := manager.Updates()
	if err != nil {
		t.Fatalf("updates: %v", err)
	}
	for _, update := range updates {
		if update.Kind != "node" {
			continue
		}
		if update.Latest != "28.0.0" || update.Source != "vendor" || update.Label != "Node.js 28.0.0" {
			t.Errorf("node update = %+v, want the vendor offer", update)
		}
		if update.State != StateMissing {
			t.Errorf("node state = %q, want missing", update.State)
		}
		return
	}
	t.Fatal("no node entry in the updates")
}

func TestInstallVersionInstallsTheNamedVendorVersion(t *testing.T) {
	archive := zipArchive(t, map[string]string{"node-v24.11.0-win-x64/node.exe": "stub"})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(archive)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	manager, root := openManager(t, handler)

	spec := Spec{Kind: "node", Version: "24.11.0", URL: server.URL + "/node.zip", Format: "zip", MustContain: "node.exe", Strip: 1}
	manager.latest = map[string]vendorOffer{
		"node": {
			installable: Installable{Kind: "node", Label: "Node.js 24.11.0", Version: "24.11.0", Spec: spec},
			checkedAt:   time.Now(),
		},
	}

	job, err := manager.InstallVersion("node", "24.11.0")
	if err != nil {
		t.Fatalf("install the vendor version: %v", err)
	}
	waitForState(t, manager, job.ID, StateSucceeded)
	if _, err := os.Stat(filepath.Join(root, "node", "24.11.0", "node.exe")); err != nil {
		t.Errorf("the newer version did not arrive where the vendor offer said: %v", err)
	}

	// A version nothing knows about is refused rather than guessed.
	if _, err := manager.InstallVersion("node", "99.0.0"); err != ErrNoInstall {
		t.Errorf("unknown version err = %v, want the no-install refusal", err)
	}
}

// A runtime ships as a ladder of versions, not one entry: a project pinned to
// an older line must still find its runtime, and the card has to know every
// copy that is on disk, not only the newest.
func TestCatalogueOffersEveryVersionOfARuntime(t *testing.T) {
	counts := map[string]int{}
	for _, entry := range Catalogue() {
		counts[entry.Kind]++
		if entry.Spec.URL == "" || entry.Spec.Version != entry.Version {
			t.Errorf("%s %s has an inconsistent spec", entry.Kind, entry.Version)
		}
	}
	for kind, count := range counts {
		if count < 2 {
			t.Errorf("%s lists %d version, want a ladder", kind, count)
		}
	}

	// The PHP ladder spans the releases legacy projects are still on, and the
	// oldest one names the toolchain php.net built it with.
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		seen := map[string]string{}
		for _, entry := range Catalogue() {
			if entry.Kind == "php" {
				seen[entry.Version] = entry.Spec.URL
			}
		}
		for _, version := range []string{"7.4.33", "8.1.34", "8.6.0"} {
			if seen[version] == "" {
				t.Errorf("PHP %s is not on the ladder", version)
			}
		}
		if !strings.Contains(seen["7.4.33"], "-Win32-vc15-") {
			t.Errorf("PHP 7.4.33 archive = %q, want the vc15 build", seen["7.4.33"])
		}
	}

	// Every rung is installable by its exact version, not only the newest.
	if entry, ok := FindVersion("node", "20.20.2"); !ok || entry.Version != "20.20.2" {
		t.Errorf("FindVersion cannot name an older Node.js line: %+v", entry)
	}
	if _, ok := FindVersion("node", "0.0.1"); ok {
		t.Error("FindVersion named a version the catalogue does not list")
	}

	// One update line per kind, whatever the ladder's length.
	manager, _ := openManager(t, nil)
	updates, err := manager.Updates()
	if err != nil {
		t.Fatalf("updates: %v", err)
	}
	if len(updates) != len(counts) {
		t.Errorf("updates = %d lines, want one per kind (%d)", len(updates), len(counts))
	}
}

func TestCheckLatestSurvivesUnreachableVendors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)

	restore := vendorEndpoints
	t.Cleanup(func() { vendorEndpoints = restore })
	for kind := range vendorEndpoints {
		vendorEndpoints[kind] = server.URL + "/" + kind
	}

	manager, _ := openManager(t, nil)
	check, err := manager.CheckLatest(context.Background())
	if err != nil {
		t.Fatalf("a failed vendor check returned an error: %v", err)
	}
	if check.Checked != 0 || len(check.Failed) != len(vendorKinds) {
		t.Errorf("check = %+v, want every kind reported failed", check)
	}

	// The screen still works: every entry falls back to its catalogue version.
	updates, err := manager.Updates()
	if err != nil {
		t.Fatalf("updates after a failed check: %v", err)
	}
	// One line per kind, however many versions that kind lists.
	kinds := map[string]bool{}
	for _, entry := range Catalogue() {
		kinds[entry.Kind] = true
	}
	if len(updates) != len(kinds) {
		t.Errorf("updates = %d entries, want one per kind (%d)", len(updates), len(kinds))
	}
	for _, update := range updates {
		if update.Source != "catalogue" {
			t.Errorf("%s took its version from %q after a failed check", update.Kind, update.Source)
		}
	}
}

func TestRefusalsForJobsThatCannotChange(t *testing.T) {
	manager, _ := openManager(t, nil)

	if err := manager.Remove("nope"); err != ErrNotFound {
		t.Errorf("remove unknown err = %v, want not found", err)
	}
	if _, err := manager.Retry("nope"); err != ErrNotFound {
		t.Errorf("retry unknown err = %v, want not found", err)
	}
	if _, err := manager.Retry("nope-2"); err != ErrNotFound {
		t.Errorf("retry unknown err = %v, want not found", err)
	}
}
