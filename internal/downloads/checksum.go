package downloads

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// checksumWait bounds the vendor checksum fetch: a list that cannot be read in
// this window refuses the install rather than unpacking an unverified archive.
const checksumWait = 8 * time.Second

// verifyChecksum compares the downloaded archive with the vendor's published
// list. A spec without a ChecksumURL is unpacked unverified, and the job's
// outcome says nothing it cannot prove. A mismatch, an unreadable list or a
// list that does not name the archive all refuse the install: the point of the
// check is that the bytes on disk are the bytes the vendor published.
func verifyChecksum(client *http.Client, archive string, spec Spec) error {
	if strings.TrimSpace(spec.ChecksumURL) == "" {
		return nil
	}

	name := path.Base(spec.URL)
	want, err := publishedDigest(client, spec.ChecksumURL, name)
	if err != nil {
		return err
	}
	got, err := fileDigest(archive)
	if err != nil {
		return err
	}
	if !strings.EqualFold(want, got) {
		return fmt.Errorf("the archive %s does not match the vendor's checksum (expected %s, got %s)", name, want, got)
	}
	return nil
}

// publishedDigest reads one vendor list. Every line is "<digest>  <file>", the
// format nodejs.org, Go and most portable-archive vendors publish.
func publishedDigest(client *http.Client, url string, name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checksumWait)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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

	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		// Some lists prefix the name with "./" or "*".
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

// fileDigest hashes the archive in a stream, so a large runtime is never held
// in memory.
func fileDigest(archive string) (string, error) {
	file, err := os.Open(archive)
	if err != nil {
		return "", fmt.Errorf("read the archive: %w", err)
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("hash the archive: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
