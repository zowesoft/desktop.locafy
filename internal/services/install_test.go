package services

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

	if err := installMailpit(context.Background(), server.Client(), root); err != nil {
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

	err := installMailpit(context.Background(), server.Client(), root)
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

	err := installMailpit(context.Background(), server.Client(), root)
	if err == nil || !strings.Contains(err.Error(), "published no digest") {
		t.Fatalf("err = %v, want the missing-digest refusal", err)
	}
}

func TestInstallRefusesAnEngineItCannotManage(t *testing.T) {
	root := t.TempDir()
	previous := enginesRoot
	enginesRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { enginesRoot = previous })

	if _, err := installEngine(context.Background(), http.DefaultClient, EnginePostgreSQL); err != ErrUnknownEngine {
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
