package downloads

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// The digest algorithms the vendors publish.
const (
	HashSHA256 = "sha256"
	HashSHA512 = "sha512"
)

// The shapes a vendor publishes its digests in.
const (
	// ChecksumList is one "<digest>  <file name>" per line, as nodejs.org,
	// php.net, python-build-standalone and Temurin publish. It is the
	// default, so a spec that names no format is read this way.
	ChecksumList = "list"
	// ChecksumDigest is a document holding only the archive's digest, as
	// Microsoft publishes beside each .NET archive as <archive>.sha512.
	ChecksumDigest = "digest"
	// ChecksumGoIndex is go.dev's release JSON, which carries a sha256 for
	// every file rather than serving a list of its own.
	ChecksumGoIndex = "goindex"
)

// checksumWait bounds the vendor checksum fetch: a list that cannot be read in
// this window refuses the install rather than unpacking an unverified archive.
// go.dev's index is a couple of megabytes, so the window allows for a slow
// link while still being far shorter than the archive download itself.
const checksumWait = 30 * time.Second

// verifyChecksum compares the downloaded archive with the vendor's published
// digest. A spec without a ChecksumURL is unpacked unverified, and the job's
// outcome says nothing it cannot prove. A mismatch, an unreadable document or
// a document that does not name the archive all refuse the install: the point
// of the check is that the bytes on disk are the bytes the vendor published.
func verifyChecksum(client *http.Client, archive string, spec Spec) error {
	if strings.TrimSpace(spec.ChecksumURL) == "" {
		return nil
	}

	name := path.Base(spec.URL)
	want, err := publishedDigest(client, spec, name)
	if err != nil {
		return err
	}
	got, err := fileDigest(archive, spec.checksumHash())
	if err != nil {
		return err
	}
	if !strings.EqualFold(want, got) {
		return fmt.Errorf("the archive %s does not match the vendor's checksum (expected %s, got %s)", name, want, got)
	}
	return nil
}

// publishedDigest reads one vendor document and returns the digest it
// publishes for the named archive.
func publishedDigest(client *http.Client, spec Spec, name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checksumWait)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.ChecksumURL, nil)
	if err != nil {
		return "", fmt.Errorf("prepare the checksum request: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("read the vendor's checksums: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read the vendor's checksums: the server answered %s", response.Status)
	}

	switch spec.checksumFormat() {
	case ChecksumDigest:
		return singleDigest(response.Body)
	case ChecksumGoIndex:
		return goIndexDigest(response.Body, name)
	default:
		return listDigest(response.Body, name)
	}
}

// listDigest reads a "<digest>  <file>" list, the format nodejs.org, Go and
// most portable-archive vendors publish.
func listDigest(body io.Reader, name string) (string, error) {
	scanner := bufio.NewScanner(body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		// Some lists prefix the name with "./" or "*" (php.net and Temurin
		// mark binary files that way).
		listed := strings.TrimPrefix(strings.TrimPrefix(fields[len(fields)-1], "*"), "./")
		if listed == name {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read the vendor's checksums: %w", err)
	}
	return "", fmt.Errorf("the vendor's checksum list does not name %s", name)
}

// singleDigest reads a document that holds nothing but the archive's digest,
// as Microsoft publishes for each .NET SDK archive.
func singleDigest(body io.Reader) (string, error) {
	contents, err := io.ReadAll(io.LimitReader(body, 4<<10))
	if err != nil {
		return "", fmt.Errorf("read the vendor's checksum: %w", err)
	}
	fields := strings.Fields(string(contents))
	if len(fields) == 0 {
		return "", fmt.Errorf("the vendor's checksum document is empty")
	}
	return fields[0], nil
}

// goIndexRelease is one release in go.dev/dl/?mode=json&include=all: the JSON
// that carries every toolchain archive's sha256, since go.dev serves no list.
type goIndexRelease struct {
	Version string `json:"version"`
	Files   []struct {
		Filename string `json:"filename"`
		SHA256   string `json:"sha256"`
	} `json:"files"`
}

// goIndexDigest finds the named archive in go.dev's release index.
func goIndexDigest(body io.Reader, name string) (string, error) {
	var releases []goIndexRelease
	if err := json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&releases); err != nil {
		return "", fmt.Errorf("read go.dev's release index: %w", err)
	}
	for _, release := range releases {
		for _, file := range release.Files {
			if file.Filename == name {
				if file.SHA256 == "" {
					return "", fmt.Errorf("go.dev publishes no checksum for %s", name)
				}
				return file.SHA256, nil
			}
		}
	}
	return "", fmt.Errorf("the vendor's checksum list does not name %s", name)
}

// fileDigest hashes the archive in a stream, so a large runtime is never held
// in memory.
func fileDigest(archive string, algorithm string) (string, error) {
	file, err := os.Open(archive)
	if err != nil {
		return "", fmt.Errorf("read the archive: %w", err)
	}
	defer file.Close()

	var hasher hash.Hash
	switch algorithm {
	case HashSHA512:
		hasher = sha512.New()
	default:
		hasher = sha256.New()
	}
	if _, err := io.Copy(hasher, file); err != nil {
		return "", fmt.Errorf("hash the archive: %w", err)
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}
