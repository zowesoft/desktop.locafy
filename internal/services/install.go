package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/downloads"
)

// mailpitReleaseURL is the vendor feed the newest Mailpit build is read from:
// its GitHub releases carry one archive per platform and the sha256 of each
// asset. It is a variable so a test serves its own release.
var mailpitReleaseURL = "https://api.github.com/repos/axllent/mailpit/releases/latest"

// engineInstallTimeout bounds one engine install end to end. The archive is a
// few megabytes, so a longer wait means something is wrong, not merely slow.
const engineInstallTimeout = 10 * time.Minute

// enginesRoot is where Locafy unpacks the service engines it installs itself,
// beside the managed runtimes. It is a seam so a test installs into a temporary
// folder rather than the operator's data directory.
var enginesRoot = defaultEnginesRoot

func defaultEnginesRoot() (string, error) {
	home, err := db.DataHome()
	if err != nil {
		return "", fmt.Errorf("resolve data directory: %w", err)
	}
	return filepath.Join(home, db.AppDirName(), "engines"), nil
}

// installMu serialises installs: two clicks must not unpack into one folder.
var installMu sync.Mutex

// releaseAsset is one file of a GitHub release, with the digest GitHub
// publishes for it.
type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

type release struct {
	TagName string         `json:"tag_name"`
	Assets  []releaseAsset `json:"assets"`
}

// JobRecorder records an engine install in the Downloads history. The
// downloads manager implements it, so an engine install leaves the same job
// row, progress and outcome a runtime install does.
type JobRecorder interface {
	RunJob(ctx context.Context, kindID string, label string, targetDir string, work downloads.Work) (downloads.Job, error)
}

// engineLabel names an engine in the history before its version is known; the
// running job renames itself once the vendor's release is read.
func engineLabel(engine string) string {
	switch engine {
	case EngineMailpit:
		return "Mailpit"
	}
	return engine
}

// installEngine downloads the newest build of a service engine into Locafy's
// own engines folder, so the engine no longer depends on the machine having it
// on PATH. The archive is verified against the vendor's published digest before
// it is unpacked, the same rule the runtime installer follows. When a recorder
// is given, the install is a job in the Downloads history.
func installEngine(ctx context.Context, client *http.Client, recorder JobRecorder, engine string) (Template, error) {
	root, err := enginesRoot()
	if err != nil {
		return Template{}, err
	}

	installMu.Lock()
	defer installMu.Unlock()

	if recorder != nil {
		installed := Template{}
		finished, runErr := recorder.RunJob(ctx, engine, engineLabel(engine), root,
			func(workCtx context.Context, job downloads.JobHandle) error {
				template, err := runInstall(workCtx, client, engine, root, job)
				installed = template
				return err
			})
		if runErr != nil {
			return installed, runErr
		}
		if finished.State != downloads.StateSucceeded {
			return installed, fmt.Errorf("the install job ended as %s", finished.State)
		}
		return installed, nil
	}

	return runInstall(ctx, client, engine, root, downloads.JobHandle{})
}

// runInstall performs one engine's install and reports what discovery finds
// afterwards, so the caller sees what the machine can run rather than what the
// installer believes it wrote.
func runInstall(ctx context.Context, client *http.Client, engine string, root string, job downloads.JobHandle) (Template, error) {
	switch engine {
	case EngineMailpit:
		if err := installMailpit(ctx, client, root, job); err != nil {
			return Template{}, err
		}
	default:
		return Template{}, ErrUnknownEngine
	}

	template, known := templateFor(engine)
	if !known {
		return Template{}, ErrUnknownEngine
	}
	if !template.Available {
		return template, fmt.Errorf("the engine was unpacked but could not be run: %s", template.Detail)
	}
	return template, nil
}

func defaultClient() *http.Client {
	return &http.Client{Timeout: engineInstallTimeout}
}

// installMailpit fetches the newest release, checks the asset against GitHub's
// sha256 and unpacks it under <engines>/mailpit/<version>.
func installMailpit(ctx context.Context, client *http.Client, root string, job downloads.JobHandle) error {
	version, asset, err := mailpitBuild(ctx, client)
	if err != nil {
		return err
	}
	job.Rename("Mailpit " + version)

	target := filepath.Join(root, EngineMailpit, version)
	if _, err := os.Stat(filepath.Join(target, executable("mailpit"))); err == nil {
		return nil
	}

	archive, cleanup, err := downloadArchive(ctx, client, asset, job.Progress)
	if err != nil {
		return err
	}
	defer cleanup()

	if err := verifyReleaseAsset(archive, asset); err != nil {
		return err
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return fmt.Errorf("create the engine folder: %w", err)
	}
	if err := downloads.ExtractArchive(archive, archiveFormat(asset.Name), 0, target); err != nil {
		return fmt.Errorf("unpack %s: %w", asset.Name, err)
	}
	if _, err := os.Stat(filepath.Join(target, executable("mailpit"))); err != nil {
		return fmt.Errorf("the archive %s did not produce %s", asset.Name, executable("mailpit"))
	}
	return nil
}

// mailpitBuild reads the newest release and picks this machine's archive.
func mailpitBuild(ctx context.Context, client *http.Client) (string, releaseAsset, error) {
	document, err := fetch(ctx, client, mailpitReleaseURL)
	if err != nil {
		return "", releaseAsset{}, err
	}
	defer document.Close()

	var latest release
	if err := json.NewDecoder(io.LimitReader(document, 1<<20)).Decode(&latest); err != nil {
		return "", releaseAsset{}, fmt.Errorf("read Mailpit's release: %w", err)
	}
	version := strings.TrimPrefix(strings.TrimSpace(latest.TagName), "v")
	if version == "" {
		return "", releaseAsset{}, fmt.Errorf("Mailpit's release has no version")
	}

	wanted, ok := mailpitAssetName()
	if !ok {
		return "", releaseAsset{}, fmt.Errorf("Mailpit publishes no build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	for _, asset := range latest.Assets {
		if asset.Name == wanted {
			return version, asset, nil
		}
	}
	return "", releaseAsset{}, fmt.Errorf("Mailpit %s publishes no %s", version, wanted)
}

// mailpitAssetName is the release asset for this machine.
func mailpitAssetName() (string, bool) {
	architecture := runtime.GOARCH
	switch runtime.GOOS {
	case "windows":
		if architecture != "amd64" && architecture != "arm64" {
			return "", false
		}
		return "mailpit-windows-" + architecture + ".zip", true
	case "darwin":
		if architecture != "arm64" && architecture != "amd64" {
			return "", false
		}
		return "mailpit-darwin-" + architecture + ".tar.gz", true
	case "linux":
		switch architecture {
		case "amd64", "arm64", "arm", "386":
			return "mailpit-linux-" + architecture + ".tar.gz", true
		}
	}
	return "", false
}

// archiveFormat names the container from the asset's file name.
func archiveFormat(name string) string {
	if strings.HasSuffix(name, ".zip") {
		return "zip"
	}
	return "targz"
}

// downloadArchive streams the asset into a temporary file, reporting the bytes
// done so the job row can show a real fraction.
func downloadArchive(ctx context.Context, client *http.Client, asset releaseAsset, report func(done int64, total int64)) (string, func(), error) {
	body, err := fetch(ctx, client, asset.URL)
	if err != nil {
		return "", nil, fmt.Errorf("download %s: %w", asset.Name, err)
	}
	defer body.Close()

	temp, err := os.CreateTemp("", "locafy-engine-*")
	if err != nil {
		return "", nil, fmt.Errorf("make a temporary file: %w", err)
	}

	// Progress is throttled: a row write per chunk would flood the view, so the
	// counter is flushed at most a few times a second.
	var written int64
	var lastFlush time.Time
	buffer := make([]byte, 64*1024)
	for {
		read, readErr := body.Read(buffer)
		if read > 0 {
			if _, err := temp.Write(buffer[:read]); err != nil {
				temp.Close()
				os.Remove(temp.Name())
				return "", nil, fmt.Errorf("download %s: %w", asset.Name, err)
			}
			written += int64(read)
			if report != nil && time.Since(lastFlush) > 250*time.Millisecond {
				lastFlush = time.Now()
				report(written, asset.Size)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			temp.Close()
			os.Remove(temp.Name())
			return "", nil, fmt.Errorf("download %s: %w", asset.Name, readErr)
		}
	}
	if report != nil {
		report(written, asset.Size)
	}
	if err := temp.Close(); err != nil {
		os.Remove(temp.Name())
		return "", nil, fmt.Errorf("store %s: %w", asset.Name, err)
	}
	return temp.Name(), func() { os.Remove(temp.Name()) }, nil
}

// fetch opens one vendor URL with a user agent, refusing a non-200 answer.
func fetch(ctx context.Context, client *http.Client, url string) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Locafy desktop")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("read %s: the server answered %s", url, response.Status)
	}
	return response.Body, nil
}

// verifyReleaseAsset compares the archive with the digest GitHub publishes for
// it. A release that publishes no digest refuses the install rather than
// unpacking bytes nothing vouches for.
func verifyReleaseAsset(archive string, asset releaseAsset) error {
	digest := strings.TrimSpace(asset.Digest)
	if digest == "" {
		return fmt.Errorf("the vendor published no digest for %s, so it was not installed", asset.Name)
	}
	algorithm, published, found := strings.Cut(digest, ":")
	if !found || algorithm != "sha256" {
		return fmt.Errorf("the vendor published an unsupported digest for %s: %s", asset.Name, digest)
	}

	file, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("read the archive: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("hash the archive: %w", err)
	}
	got := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(got, published) {
		return fmt.Errorf("the archive %s does not match the vendor's checksum (expected %s, got %s)", asset.Name, published, got)
	}
	return nil
}
