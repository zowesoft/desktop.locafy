package services

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/downloads"
)

// engineArchive builds the kind of archive Mailpit publishes for this machine,
// holding one file named like the engine's executable.
func engineArchive(t *testing.T, contents string) []byte {
	t.Helper()
	name, ok := mailpitAssetName()
	if !ok {
		t.Skip("Mailpit publishes no build for this machine")
	}
	if strings.HasSuffix(name, ".zip") {
		var buffer bytes.Buffer
		writer := zip.NewWriter(&buffer)
		file, err := writer.Create(executable("mailpit"))
		if err != nil {
			t.Fatalf("write archive: %v", err)
		}
		if _, err := file.Write([]byte(contents)); err != nil {
			t.Fatalf("write archive: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close archive: %v", err)
		}
		return buffer.Bytes()
	}

	var buffer bytes.Buffer
	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)
	if err := tarWriter.WriteHeader(&tar.Header{Name: executable("mailpit"), Mode: 0o755, Size: int64(len(contents))}); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if _, err := tarWriter.Write([]byte(contents)); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatalf("close archive: %v", err)
	}
	return buffer.Bytes()
}

// releaseServer serves a Mailpit release whose single asset is archive, with
// the digest the installer should compare against.
func releaseServer(t *testing.T, archive []byte, digest string) *httptest.Server {
	t.Helper()
	name, ok := mailpitAssetName()
	if !ok {
		t.Skip("Mailpit publishes no build for this machine")
	}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			fmt.Fprintf(w, `{"tag_name": "v9.9.9", "assets": [{"name": %q, "browser_download_url": %q, "digest": %q, "size": %d}]}`,
				name, server.URL+"/asset", digest, len(archive))
		case "/asset":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	previous := mailpitReleaseURL
	mailpitReleaseURL = server.URL + "/release"
	t.Cleanup(func() {
		mailpitReleaseURL = previous
		server.Close()
	})
	return server
}

func sha256Of(contents []byte) string {
	sum := sha256.Sum256(contents)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestInstallMailpitVerifiesAndUnpacksIntoTheEnginesFolder(t *testing.T) {
	archive := engineArchive(t, "fake mailpit binary")
	server := releaseServer(t, archive, sha256Of(archive))
	root := t.TempDir()

	if err := installMailpit(context.Background(), server.Client(), root, downloads.JobHandle{}); err != nil {
		t.Fatalf("install: %v", err)
	}

	installed := filepath.Join(root, EngineMailpit, "9.9.9", executable("mailpit"))
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("the engine was not unpacked where discovery looks: %v", err)
	}
}

func TestInstallMailpitRefusesAnArchiveThatDoesNotMatchItsDigest(t *testing.T) {
	archive := engineArchive(t, "fake mailpit binary")
	server := releaseServer(t, archive, "sha256:"+strings.Repeat("a", 64))
	root := t.TempDir()

	err := installMailpit(context.Background(), server.Client(), root, downloads.JobHandle{})
	if err == nil || !strings.Contains(err.Error(), "does not match the vendor's checksum") {
		t.Fatalf("err = %v, want the checksum refusal", err)
	}
	if _, statErr := os.Stat(filepath.Join(root, EngineMailpit, "9.9.9", executable("mailpit"))); statErr == nil {
		t.Fatal("an unverified archive was unpacked")
	}
}

func TestInstallMailpitRefusesAReleaseWithoutADigest(t *testing.T) {
	archive := engineArchive(t, "fake mailpit binary")
	server := releaseServer(t, archive, "")
	root := t.TempDir()

	err := installMailpit(context.Background(), server.Client(), root, downloads.JobHandle{})
	if err == nil || !strings.Contains(err.Error(), "published no digest") {
		t.Fatalf("err = %v, want the missing-digest refusal", err)
	}
}

func TestInstallRefusesAnEngineItCannotManage(t *testing.T) {
	root := t.TempDir()
	previous := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previous })

	if _, err := installEngine(context.Background(), http.DefaultClient, nil, EnginePostgreSQL); err != ErrUnknownEngine {
		t.Fatalf("err = %v, want the unknown-engine refusal", err)
	}
}

// A binary that cannot answer its version probe — a freshly unpacked one can be
// held by a virus scanner — is still offered, named by the folder Locafy put it
// in, instead of being reported as not installed.
func TestMailpitDiscoveryOffersACopyThatCannotReportItsVersion(t *testing.T) {
	root := t.TempDir()
	previous := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previous })

	installed := filepath.Join(root, EngineMailpit, "1.2.3")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatalf("make engine folder: %v", err)
	}
	// A file that exists but cannot run reports no version.
	if err := os.WriteFile(filepath.Join(installed, executable("mailpit")), []byte("not a program"), 0o755); err != nil {
		t.Fatalf("write binary: %v", err)
	}

	programs, err := findMailpit()
	if err != nil {
		t.Fatalf("findMailpit: %v", err)
	}
	if programs.version != "1.2.3" {
		t.Fatalf("version = %q, want the folder's version", programs.version)
	}
}

// A copy Locafy unpacked is discovered without any PATH entry, which is what
// makes the engine available on a machine that never had it.
func TestMailpitDiscoveryFindsTheManagedCopy(t *testing.T) {
	root := t.TempDir()
	previous := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previous })

	installed := filepath.Join(root, EngineMailpit, "9.9.9")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatalf("make engine folder: %v", err)
	}

	found := false
	for _, directory := range mailpitDirectories() {
		if filepath.Clean(directory) == filepath.Clean(installed) {
			found = true
		}
	}
	if !found {
		t.Fatalf("mailpitDirectories() = %+v, want the managed folder %s", mailpitDirectories(), installed)
	}
}

// An engine install is a job in the Downloads history: a row that ends
// succeeded, named once the version is known, with the bytes it downloaded.
func TestInstallEngineLeavesASucceededJob(t *testing.T) {
	archive := engineArchive(t, "fake mailpit binary")
	server := releaseServer(t, archive, sha256Of(archive))
	root := t.TempDir()
	previousRoot := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previousRoot })

	manager := historyManager(t)

	if _, err := installEngine(context.Background(), server.Client(), manager, EngineMailpit); err != nil {
		t.Fatalf("install: %v", err)
	}

	jobs, err := manager.List()
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want one row for the install", len(jobs))
	}
	job := jobs[0]
	if job.State != downloads.StateSucceeded {
		t.Fatalf("state = %q, want succeeded (error %q)", job.State, job.Error)
	}
	if job.Label != "Mailpit 9.9.9" {
		t.Fatalf("label = %q, want the version the release published", job.Label)
	}
	if job.KindID != EngineMailpit || job.TargetDir != root {
		t.Fatalf("job = %+v, want the engine's kind and folder", job)
	}
	if job.Progress != int64(len(archive)) || job.Total != int64(len(archive)) {
		t.Fatalf("progress = %d/%d, want %d bytes", job.Progress, job.Total, len(archive))
	}
}

// A failed engine install leaves its outcome in the history too.
func TestInstallEngineLeavesAFailedJob(t *testing.T) {
	archive := engineArchive(t, "fake mailpit binary")
	server := releaseServer(t, archive, "sha256:"+strings.Repeat("a", 64))
	root := t.TempDir()
	previousRoot := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previousRoot })

	manager := historyManager(t)

	_, err := installEngine(context.Background(), server.Client(), manager, EngineMailpit)
	if err == nil {
		t.Fatal("install succeeded with a mismatched checksum")
	}

	jobs, listErr := manager.List()
	if listErr != nil {
		t.Fatalf("list jobs: %v", listErr)
	}
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want one row for the failed install", len(jobs))
	}
	job := jobs[0]
	if job.State != downloads.StateFailed {
		t.Fatalf("state = %q, want failed", job.State)
	}
	if !strings.Contains(job.Error, "does not match the vendor's checksum") {
		t.Fatalf("error = %q, want the checksum refusal recorded", job.Error)
	}
	// Engine work has no spec to replay, so the row is removed instead.
	if _, err := manager.Retry(job.ID); !errors.Is(err, downloads.ErrNotRetryable) {
		t.Fatalf("retry err = %v, want the not-retryable refusal", err)
	}
}

// A failed release read is recorded too, so an offline machine still sees why.
func TestInstallEngineRecordsAnUnreadableRelease(t *testing.T) {
	root := t.TempDir()
	previousRoot := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previousRoot })
	previousURL := mailpitReleaseURL
	mailpitReleaseURL = "http://127.0.0.1:1/release"
	t.Cleanup(func() { mailpitReleaseURL = previousURL })

	manager := historyManager(t)

	if _, err := installEngine(context.Background(), http.DefaultClient, manager, EngineMailpit); err == nil {
		t.Fatal("install succeeded without reading the release")
	}

	jobs, listErr := manager.List()
	if listErr != nil {
		t.Fatalf("list jobs: %v", listErr)
	}
	if len(jobs) != 1 || jobs[0].State != downloads.StateFailed {
		t.Fatalf("jobs = %+v, want one failed row", jobs)
	}
	if jobs[0].Label != "Mailpit" {
		t.Fatalf("label = %q, want the engine's name before a version is known", jobs[0].Label)
	}
}

// historyManager is a downloads manager over a fresh migrated database, so an
// install can record real job rows.
func historyManager(t *testing.T) *downloads.Manager {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return downloads.NewManager(database, t.TempDir(), nil)
}
