package downloads

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/tools"
)

// The vendor check is best-effort: a slow or unreachable vendor must never
// keep the Downloads screen waiting or break it, so each request is bounded
// and a failure simply leaves that kind on its catalogue version.
const vendorTimeout = 8 * time.Second

// vendorClient is the client the probes use, and the seam a test replaces.
var vendorClient = &http.Client{Timeout: vendorTimeout}

// vendorEndpoints are the per-kind latest-version sources. PHP is absent on
// purpose: php.net publishes no release feed, so PHP stays on its catalogue
// version.
var vendorEndpoints = map[string]string{
	"node":   "https://nodejs.org/dist/index.json",
	"go":     "https://go.dev/dl/?mode=json",
	"dotnet": "https://builds.dotnet.microsoft.com/dotnet/release-metadata/releases-index.json",
	"python": "https://api.github.com/repos/astral-sh/python-build-standalone/releases/latest",
	"java":   "https://api.adoptium.net/v3/assets/latest/21/hotspot",
}

// vendorKinds is the fixed order a check reports in, matching the catalogue.
var vendorKinds = []string{"node", "python", "go", "java", "dotnet"}

// LatestCheck reports how a vendor check went. A check never fails as a
// whole: every kind that could not be reached is named and keeps its
// catalogue version.
type LatestCheck struct {
	// Checked counts the kinds whose vendor answered with an installable.
	Checked int `json:"checked"`
	// Failed names the kinds whose vendor did not answer usefully.
	Failed []string `json:"failed"`
	// CheckedAt is when this check finished, RFC 3339 in UTC.
	CheckedAt string `json:"checkedAt"`
}

type vendorOffer struct {
	installable Installable
	checkedAt   time.Time
}

// nodeRelease is one entry of nodejs.org/dist/index.json. lts is the release
// name for an LTS line and false for a Current release, so it is decoded as
// whichever JSON value arrives.
type nodeRelease struct {
	Version string `json:"version"`
	LTS     any    `json:"lts"`
}

// ltsName reports the LTS line a release belongs to, empty for Current.
func (r nodeRelease) ltsName() string {
	name, ok := r.LTS.(string)
	if !ok {
		return ""
	}
	return name
}

// goRelease is one entry of go.dev/dl/?mode=json.
type goRelease struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

// javaAsset is one entry of the Adoptium assets API.
type javaAsset struct {
	ReleaseName string `json:"release_name"`
	Version     struct {
		Semver string `json:"semver"`
	} `json:"version"`
}

// dotnetIndex is Microsoft's release metadata index.
type dotnetIndex struct {
	Channels []dotnetChannel `json:"releases-index"`
}

type dotnetChannel struct {
	ChannelVersion string `json:"channel-version"`
	LatestSdk      string `json:"latest-sdk"`
	SupportPhase   string `json:"support-phase"`
}

// githubRelease is the part of a GitHub release the Python probe reads.
type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name string `json:"name"`
}

// CheckLatest asks each vendor for its newest installable version and caches
// what it finds. Kinds that fail keep whatever was cached before, or their
// catalogue version. The returned error is only ever about the local records,
// never about the network.
func (m *Manager) CheckLatest(ctx context.Context) (LatestCheck, error) {
	type answer struct {
		kind        string
		installable Installable
		err         error
	}
	answers := make(chan answer, len(vendorKinds))
	var wait sync.WaitGroup
	for _, kind := range vendorKinds {
		kind := kind
		wait.Add(1)
		go func() {
			defer wait.Done()
			installable, err := probeLatest(ctx, kind)
			answers <- answer{kind: kind, installable: installable, err: err}
		}()
	}
	wait.Wait()
	close(answers)

	check := LatestCheck{Failed: []string{}}
	m.latestMu.Lock()
	if m.latest == nil {
		m.latest = map[string]vendorOffer{}
	}
	for result := range answers {
		if result.err != nil || result.installable.Version == "" {
			check.Failed = append(check.Failed, result.kind)
			continue
		}
		m.latest[result.kind] = vendorOffer{installable: result.installable, checkedAt: time.Now()}
		check.Checked++
	}
	check.CheckedAt = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	m.latestAt = time.Now()
	m.latestMu.Unlock()

	sort.Strings(check.Failed)
	return check, nil
}

// vendorOffers returns the newest checked installable per kind, and the time
// of the last completed check.
func (m *Manager) vendorOffers() (map[string]Installable, time.Time) {
	m.latestMu.Lock()
	defer m.latestMu.Unlock()
	offers := make(map[string]Installable, len(m.latest))
	for kind, offer := range m.latest {
		offers[kind] = offer.installable
	}
	return offers, m.latestAt
}

// installableFor names the installable for an exact kind and version, so an
// install always fetches the archive the button named: a cached vendor offer
// when it matches, otherwise the catalogue entry.
func (m *Manager) installableFor(kindID string, version string) (Installable, bool) {
	if offer, ok := m.cachedInstallable(kindID, version); ok {
		return offer, true
	}
	if catalogue, ok := FindVersion(kindID, version); ok {
		return catalogue, true
	}
	return Installable{}, false
}

func (m *Manager) cachedInstallable(kindID string, version string) (Installable, bool) {
	m.latestMu.Lock()
	defer m.latestMu.Unlock()
	offer, ok := m.latest[kindID]
	if !ok || offer.installable.Version != version {
		return Installable{}, false
	}
	return offer.installable, true
}

// probeLatest fetches and parses one vendor's newest installable.
func probeLatest(ctx context.Context, kind string) (Installable, error) {
	endpoint := vendorEndpoints[kind]
	if endpoint == "" {
		return Installable{}, fmt.Errorf("no vendor endpoint for %s", kind)
	}
	switch kind {
	case "node":
		var releases []nodeRelease
		if err := getJSON(ctx, endpoint, &releases); err != nil {
			return Installable{}, err
		}
		return parseNode(releases)
	case "go":
		var releases []goRelease
		if err := getJSON(ctx, endpoint, &releases); err != nil {
			return Installable{}, err
		}
		return parseGo(releases)
	case "java":
		var assets []javaAsset
		if err := getJSON(ctx, endpoint+"?"+javaQuery(), &assets); err != nil {
			return Installable{}, err
		}
		return parseJava(assets)
	case "dotnet":
		var index dotnetIndex
		if err := getJSON(ctx, endpoint, &index); err != nil {
			return Installable{}, err
		}
		return parseDotnet(index)
	case "python":
		var release githubRelease
		if err := getJSON(ctx, endpoint, &release); err != nil {
			return Installable{}, err
		}
		return parsePython(release)
	}
	return Installable{}, fmt.Errorf("no vendor endpoint for %s", kind)
}

// javaQuery names this machine the way the Adoptium API does.
func javaQuery() string {
	architecture := "x64"
	if runtime.GOARCH == "arm64" {
		architecture = "aarch64"
	}
	osName := map[string]string{"windows": "windows", "darwin": "mac", "linux": "linux"}[runtime.GOOS]
	return "architecture=" + architecture + "&image_type=jdk&os=" + osName + "&vendor=eclipse"
}

// parseNode picks the newest LTS release from nodejs.org's index. The Current
// line is newer but often newer than the runtimes local projects support, so
// it is only used when the index carries no LTS release at all. Nightlies (a
// version with a dash) are never offered.
func parseNode(releases []nodeRelease) (Installable, error) {
	best := newestNode(releases, true)
	if best.Version == "" {
		best = newestNode(releases, false)
	}
	if best.Version == "" {
		return Installable{}, fmt.Errorf("nodejs.org listed no installable release")
	}
	return best, nil
}

// newestNode returns the newest release, optionally restricted to the LTS
// lines, that has an archive for this machine.
func newestNode(releases []nodeRelease, ltsOnly bool) Installable {
	best := Installable{}
	for _, release := range releases {
		if ltsOnly && release.ltsName() == "" {
			continue
		}
		version := strings.TrimPrefix(strings.TrimSpace(release.Version), "v")
		if version == "" || strings.Contains(version, "-") {
			continue
		}
		spec, ok := nodeSpec(version)
		if !ok {
			continue
		}
		if best.Version == "" || tools.CompareVersions(version, best.Version) > 0 {
			best = Installable{Kind: "node", Label: "Node.js " + version, Version: version, Spec: spec}
		}
	}
	return best
}

// parseGo picks the newest stable toolchain; go.dev also lists betas and RCs,
// which are never offered.
func parseGo(releases []goRelease) (Installable, error) {
	best := Installable{}
	for _, release := range releases {
		if !release.Stable {
			continue
		}
		version := strings.TrimPrefix(strings.TrimSpace(release.Version), "go")
		spec, ok := goSpec(version)
		if !ok {
			continue
		}
		if best.Version == "" || tools.CompareVersions(version, best.Version) > 0 {
			best = Installable{Kind: "go", Label: "Go " + version, Version: version, Spec: spec}
		}
	}
	if best.Version == "" {
		return Installable{}, fmt.Errorf("go.dev listed no stable release")
	}
	return best, nil
}

// parseJava reads the release name the Adoptium API returns for this machine
// and derives the archive URL from it.
func parseJava(assets []javaAsset) (Installable, error) {
	for _, asset := range assets {
		if asset.ReleaseName == "" {
			continue
		}
		spec, ok := javaSpec(javaMajor(asset.ReleaseName), asset.ReleaseName)
		if !ok {
			continue
		}
		version := javaVersion(asset.ReleaseName)
		return Installable{Kind: "java", Label: "Java " + version + " (Temurin)", Version: version, Spec: spec}, nil
	}
	return Installable{}, fmt.Errorf("Adoptium listed no JDK for this machine")
}

// parseDotnet picks the newest SDK from a supported release channel; preview
// and end-of-life channels are skipped.
func parseDotnet(index dotnetIndex) (Installable, error) {
	best := Installable{}
	for _, channel := range index.Channels {
		if channel.LatestSdk == "" {
			continue
		}
		switch strings.ToLower(channel.SupportPhase) {
		case "preview", "eol":
			continue
		}
		version := channel.LatestSdk
		spec, ok := dotnetSpec(version)
		if !ok {
			continue
		}
		if best.Version == "" || tools.CompareVersions(version, best.Version) > 0 {
			best = Installable{Kind: "dotnet", Label: ".NET SDK " + version, Version: version, Spec: spec}
		}
	}
	if best.Version == "" {
		return Installable{}, fmt.Errorf("the .NET release metadata listed no supported SDK")
	}
	return best, nil
}

// parsePython finds the newest CPython asset for this machine in the latest
// python-build-standalone release. The asset name carries both the interpreter
// version and the release tag, so the two cannot drift apart.
func parsePython(release githubRelease) (Installable, error) {
	suffix, ok := pythonPlatformSuffix()
	if !ok {
		return Installable{}, fmt.Errorf("python-build-standalone has no build for this machine")
	}
	market := "-" + suffix + "-install_only.tar.gz"
	best := Installable{}
	for _, asset := range release.Assets {
		if !strings.HasPrefix(asset.Name, "cpython-") || !strings.HasSuffix(asset.Name, market) {
			continue
		}
		core := strings.TrimSuffix(strings.TrimPrefix(asset.Name, "cpython-"), market)
		version, tag, found := strings.Cut(core, "+")
		if !found || tag != release.TagName {
			continue
		}
		// python-build-standalone also publishes alphas and release
		// candidates (3.16.0a2), which are never offered as an update.
		if !plainVersion(version) {
			continue
		}
		spec, ok := pythonSpec(version, tag)
		if !ok {
			continue
		}
		if best.Version == "" || tools.CompareVersions(version, best.Version) > 0 {
			best = Installable{Kind: "python", Label: "Python " + version, Version: version, Spec: spec}
		}
	}
	if best.Version == "" {
		return Installable{}, fmt.Errorf("python-build-standalone published no build for this machine")
	}
	return best, nil
}

// plainVersion reports whether a version is a release: dotted numbers only,
// at least major.minor.patch, and no pre-release suffix such as 3.16.0a2.
func plainVersion(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) < 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, r := range part {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

// getJSON reads one JSON document, bounded so a hostile or broken answer
// cannot exhaust memory.
func getJSON(ctx context.Context, url string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	// GitHub's API rejects a request without a user agent.
	request.Header.Set("User-Agent", "Locafy desktop")
	response, err := vendorClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, response.Status)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(out); err != nil {
		return fmt.Errorf("read %s: %w", url, err)
	}
	return nil
}
