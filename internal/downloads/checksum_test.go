package downloads

import (
	"crypto/sha256"
	"crypto/sha512"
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

// php.net marks binary entries with a leading star and Temurin writes a
// single-line list; both are read as the same name-per-line format.
func TestVerifyChecksumAcceptsStarredAndSingleLineLists(t *testing.T) {
	contents := "portable archive"
	archive := filepath.Join(t.TempDir(), "php-7.4.33-nts-Win32-vc15-x64.zip")
	if err := os.WriteFile(archive, []byte(contents), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	sum := sha256.Sum256([]byte(contents))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + " *php-7.4.33-nts-Win32-vc15-x64.zip\n"))
	}))
	defer server.Close()

	spec := Spec{
		URL:         "https://downloads.php.net/~windows/releases/php-7.4.33-nts-Win32-vc15-x64.zip",
		ChecksumURL: server.URL,
	}
	if err := verifyChecksum(server.Client(), archive, spec); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

// Microsoft publishes one digest-only document beside each .NET archive, and
// it is SHA-512 rather than SHA-256.
func TestVerifyChecksumReadsASingleSHA512Digest(t *testing.T) {
	contents := "dotnet sdk archive"
	archive := filepath.Join(t.TempDir(), "dotnet-sdk-8.0.428-win-x64.zip")
	if err := os.WriteFile(archive, []byte(contents), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	sum := sha512.Sum512([]byte(contents))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "\n"))
	}))
	defer server.Close()

	spec := Spec{
		URL:            "https://builds.dotnet.microsoft.com/dotnet/Sdk/8.0.428/dotnet-sdk-8.0.428-win-x64.zip",
		ChecksumURL:    server.URL,
		ChecksumFormat: ChecksumDigest,
		ChecksumHash:   HashSHA512,
	}
	if err := verifyChecksum(server.Client(), archive, spec); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyChecksumRefusesASingleDigestThatDiffers(t *testing.T) {
	archive, _ := archiveWith(t, "tampered dotnet archive")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("b", 128) + "\n"))
	}))
	defer server.Close()

	spec := Spec{
		URL:            "https://builds.dotnet.microsoft.com/dotnet/Sdk/8.0.428/dotnet-sdk-8.0.428-win-x64.zip",
		ChecksumURL:    server.URL,
		ChecksumFormat: ChecksumDigest,
		ChecksumHash:   HashSHA512,
	}
	err := verifyChecksum(server.Client(), archive, spec)
	if err == nil || !strings.Contains(err.Error(), "does not match the vendor's checksum") {
		t.Fatalf("error = %v, want a checksum mismatch", err)
	}
}

// go.dev serves no checksum list: the sha256 travels in its release index.
func TestVerifyChecksumReadsGoDevsReleaseIndex(t *testing.T) {
	contents := "go toolchain"
	archive := filepath.Join(t.TempDir(), "go1.22.12.windows-amd64.zip")
	if err := os.WriteFile(archive, []byte(contents), 0o644); err != nil {
		t.Fatalf("write archive: %v", err)
	}
	sum := sha256.Sum256([]byte(contents))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[
			{"version": "go1.27.4", "files": [{"filename": "go1.27.4.windows-amd64.zip", "sha256": "` +
			strings.Repeat("c", 64) + `"}]},
			{"version": "go1.22.12", "files": [{"filename": "go1.22.12.windows-amd64.zip", "sha256": "` +
			hex.EncodeToString(sum[:]) + `"}]}
		]`))
	}))
	defer server.Close()

	spec := Spec{
		URL:            "https://go.dev/dl/go1.22.12.windows-amd64.zip",
		ChecksumURL:    server.URL,
		ChecksumFormat: ChecksumGoIndex,
	}
	if err := verifyChecksum(server.Client(), archive, spec); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestVerifyChecksumRefusesAGoArchiveMissingFromTheIndex(t *testing.T) {
	archive, _ := archiveWith(t, "go toolchain")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"version": "go1.27.4", "files": [{"filename": "go1.27.4.windows-amd64.zip", "sha256": "` +
			strings.Repeat("c", 64) + `"}]}]`))
	}))
	defer server.Close()

	spec := Spec{
		URL:            "https://go.dev/dl/go1.22.12.windows-amd64.zip",
		ChecksumURL:    server.URL,
		ChecksumFormat: ChecksumGoIndex,
	}
	err := verifyChecksum(server.Client(), archive, spec)
	if err == nil || !strings.Contains(err.Error(), "does not name") {
		t.Fatalf("error = %v, want the missing entry named", err)
	}
}
