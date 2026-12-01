package downloads

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func archiveWith(t *testing.T, contents string) (string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "node-v22.14.0-win-x64.zip")
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	sum := sha256.Sum256([]byte(contents))
	return path, hex.EncodeToString(sum[:])
}

func TestVerifyChecksumAcceptsTheVendorsDigest(t *testing.T) {
	archive, digest := archiveWith(t, "portable archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A real list has an entry per platform and a header line.
		_, _ = w.Write([]byte("0000  node-v22.14.0-darwin-arm64.tar.gz\n" +
			digest + "  node-v22.14.0-win-x64.zip\n"))
	}))
	defer server.Close()

	spec := Spec{URL: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip", ChecksumURL: server.URL}
	if err := verifyChecksum(server.Client(), archive, spec); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyChecksumRefusesADifferentArchive(t *testing.T) {
	archive, _ := archiveWith(t, "tampered archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 64) + "  node-v22.14.0-win-x64.zip\n"))
	}))
	defer server.Close()

	spec := Spec{URL: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip", ChecksumURL: server.URL}
	err := verifyChecksum(server.Client(), archive, spec)
	if err == nil || !strings.Contains(err.Error(), "does not match the vendor's checksum") {
		t.Fatalf("error = %v, want a checksum mismatch", err)
	}
}

func TestVerifyChecksumRefusesAListWithoutTheArchive(t *testing.T) {
	archive, _ := archiveWith(t, "portable archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("0000  node-v22.14.0-darwin-arm64.tar.gz\n"))
	}))
	defer server.Close()

	spec := Spec{URL: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip", ChecksumURL: server.URL}
	err := verifyChecksum(server.Client(), archive, spec)
	if err == nil || !strings.Contains(err.Error(), "does not name") {
		t.Fatalf("error = %v, want the missing entry named", err)
	}
}

func TestVerifyChecksumRefusesAnUnreadableList(t *testing.T) {
	archive, _ := archiveWith(t, "portable archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer server.Close()

	spec := Spec{URL: "https://nodejs.org/dist/v22.14.0/node-v22.14.0-win-x64.zip", ChecksumURL: server.URL}
	if err := verifyChecksum(server.Client(), archive, spec); err == nil {
		t.Fatal("verify succeeded against a missing list")
	}
}

func TestVerifyChecksumSkipsAKindWithoutPublishedSums(t *testing.T) {
	spec := Spec{URL: "https://example.com/archive.zip"}
	if err := verifyChecksum(&http.Client{Timeout: time.Second}, "does-not-exist", spec); err != nil {
		t.Fatalf("verify = %v, want no check when the vendor publishes none", err)
	}
}
