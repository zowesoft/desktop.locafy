// Package downloads runs Locafy's install jobs: it downloads a portable
// archive into a directory Locafy owns, verifies it and unpacks it, so a
// managed runtime exists without elevation, system PATH writes or an
// uninstaller. Jobs are machine-scoped rows with progress, outcome and
// retry (ADR-0019).
package downloads

import (
	"runtime"
	"strings"
)

// Spec describes one installable archive: where it comes from, how it is
// unpacked, and what proves the unpack worked.
type Spec struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	URL     string `json:"url"`
	// Format is the archive's container: zip or targz.
	Format string `json:"format"`
	// MustContain is the slash-separated path that must exist after the
	// unpack, relative to the target directory.
	MustContain string `json:"mustContain"`
	// Strip is the number of leading root folders the archive wraps its
	// contents in, removed as it is unpacked.
	Strip int `json:"strip"`
	// ChecksumURL is the vendor's published checksum document, read for the
	// archive's own file name. Empty means the vendor publishes none for this
	// kind, so the archive is unpacked unverified.
	ChecksumURL string `json:"checksumUrl"`
	// ChecksumFormat says how that document is shaped: ChecksumList (the
	// default), ChecksumDigest or ChecksumGoIndex.
	ChecksumFormat string `json:"checksumFormat,omitempty"`
	// ChecksumHash is the algorithm the digest uses: HashSHA256 (the default)
	// or HashSHA512.
	ChecksumHash string `json:"checksumHash,omitempty"`
}

// checksumFormat is the spec's format, defaulting to a name-per-line list.
func (s Spec) checksumFormat() string {
	if strings.TrimSpace(s.ChecksumFormat) == "" {
		return ChecksumList
	}
	return s.ChecksumFormat
}

// checksumHash is the spec's digest algorithm, defaulting to sha256.
func (s Spec) checksumHash() string {
	if strings.TrimSpace(s.ChecksumHash) == "" {
		return HashSHA256
	}
	return s.ChecksumHash
}

// Installable is one runtime Locafy can install for its kind and this
// machine's platform. Adding a runtime or a version is a data change, not
// code.
type Installable struct {
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Version string `json:"version"`
	Spec    Spec   `json:"spec"`
}

// platform names this machine the way the spec maps are keyed.
func platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}

// entry wraps a spec into the installable the manager installs, or nothing
// when this machine has no archive for the kind.
func entry(kind string, label string, version string, spec Spec, ok bool) []Installable {
	if !ok {
		return nil
	}
	return []Installable{{Kind: kind, Label: label, Version: version, Spec: spec}}
}

// nodeSpec renders the archive for one Node.js release, whose archives wrap
// everything in a single root folder.
func nodeSpec(version string) (Spec, bool) {
	base := "https://nodejs.org/dist/v" + version + "/node-v" + version
	// nodejs.org publishes one list for every archive of the release.
	sums := "https://nodejs.org/dist/v" + version + "/SHASUMS256.txt"
	specs := map[string]Spec{
		"windows/amd64": {
			Kind: "node", Version: version,
			URL: base + "-win-x64.zip", Format: "zip",
			MustContain: "node.exe", Strip: 1,
			ChecksumURL: sums,
		},
		"darwin/arm64": {
			Kind: "node", Version: version,
			URL: base + "-darwin-arm64.tar.gz", Format: "targz",
			MustContain: "bin/node", Strip: 1,
			ChecksumURL: sums,
		},
		"darwin/amd64": {
			Kind: "node", Version: version,
			URL: base + "-darwin-x64.tar.gz", Format: "targz",
			MustContain: "bin/node", Strip: 1,
			ChecksumURL: sums,
		},
		"linux/amd64": {
			Kind: "node", Version: version,
			URL: base + "-linux-x64.tar.gz", Format: "targz",
			MustContain: "bin/node", Strip: 1,
			ChecksumURL: sums,
		},
		"linux/arm64": {
			Kind: "node", Version: version,
			URL: base + "-linux-arm64.tar.gz", Format: "targz",
			MustContain: "bin/node", Strip: 1,
			ChecksumURL: sums,
		},
	}
	spec, ok := specs[platform()]
	return spec, ok
}

// javaVersion reads the version out of a Temurin release name
// ("jdk-21.0.5+11" becomes "21.0.5").
func javaVersion(releaseName string) string {
	name := strings.TrimPrefix(strings.TrimSpace(releaseName), "jdk-")
	if index := strings.IndexAny(name, "+-"); index >= 0 {
		name = name[:index]
	}
	return name
}

// javaMajor reads the feature release out of an Adoptium release name
// ("jdk-21.0.5+11" becomes "21"), which is the folder its archives live under.
func javaMajor(releaseName string) string {
	name := strings.TrimPrefix(strings.TrimSpace(releaseName), "jdk-")
	if index := strings.IndexAny(name, ".+-"); index > 0 {
		return name[:index]
	}
	return name
}

// javaSpec renders the archive for one Eclipse Temurin release, the build of
// OpenJDK that publishes portable archives for every supported platform. The
// archive's root folder carries the vendor's version-plus-build name, so the
// wrapping folder is stripped. The release tag in the URL is escaped
// (jdk-21.0.5%2B11) because the build number joins it with a plus.
func javaSpec(major string, releaseName string) (Spec, bool) {
	version := javaVersion(releaseName)
	if version == "" || major == "" {
		return Spec{}, false
	}
	tag := strings.ReplaceAll(releaseName, "+", "%2B")
	assets := strings.ReplaceAll(strings.TrimPrefix(releaseName, "jdk-"), "+", "_")
	base := "https://github.com/adoptium/temurin" + major + "-binaries/releases/download/" +
		tag + "/OpenJDK" + major + "U-jdk_"
	specs := map[string]Spec{
		"windows/amd64": {
			Kind: "java", Version: version,
			URL: base + "x64_windows_hotspot_" + assets + ".zip", Format: "zip",
			MustContain: "bin/java.exe", Strip: 1,
		},
		"windows/arm64": {
			Kind: "java", Version: version,
			URL: base + "aarch64_windows_hotspot_" + assets + ".zip", Format: "zip",
			MustContain: "bin/java.exe", Strip: 1,
		},
		"darwin/arm64": {
			Kind: "java", Version: version,
			URL: base + "aarch64_mac_hotspot_" + assets + ".tar.gz", Format: "targz",
			MustContain: "bin/java", Strip: 1,
		},
		"darwin/amd64": {
			Kind: "java", Version: version,
			URL: base + "x64_mac_hotspot_" + assets + ".tar.gz", Format: "targz",
			MustContain: "bin/java", Strip: 1,
		},
		"linux/amd64": {
			Kind: "java", Version: version,
			URL: base + "x64_linux_hotspot_" + assets + ".tar.gz", Format: "targz",
			MustContain: "bin/java", Strip: 1,
		},
		"linux/arm64": {
			Kind: "java", Version: version,
			URL: base + "aarch64_linux_hotspot_" + assets + ".tar.gz", Format: "targz",
			MustContain: "bin/java", Strip: 1,
		},
	}
	spec, ok := specs[platform()]
	if ok {
		// Temurin publishes one <archive>.sha256.txt beside each archive.
		spec.ChecksumURL = spec.URL + ".sha256.txt"
	}
	return spec, ok
}

// pythonRelease is the python-build-standalone release the catalogue pins. A
// vendor check replaces both the version and this tag from the live release.
const pythonRelease = "20241206"

// pythonPlatformSuffix is the python-build-standalone asset naming for this
// machine. Windows arm64 has no published build.
func pythonPlatformSuffix() (string, bool) {
	suffixes := map[string]string{
		"windows/amd64": "x86_64-pc-windows-msvc",
		"darwin/arm64":  "aarch64-apple-darwin",
		"darwin/amd64":  "x86_64-apple-darwin",
		"linux/amd64":   "x86_64-unknown-linux-gnu",
		"linux/arm64":   "aarch64-unknown-linux-gnu",
	}
	suffix, ok := suffixes[platform()]
	return suffix, ok
}

// pythonSpec renders the archive for one CPython release of
// python-build-standalone: a self-contained interpreter with pip that needs no
// system Python, no elevation and no installer. The release tag is part of the
// asset name, so the interpreter version and its build move together.
func pythonSpec(version string, release string) (Spec, bool) {
	suffix, ok := pythonPlatformSuffix()
	if !ok {
		return Spec{}, false
	}
	base := "https://github.com/astral-sh/python-build-standalone/releases/download/" +
		release + "/cpython-" + version + "+" + release
	mustContain := "bin/python3"
	if runtime.GOOS == "windows" {
		mustContain = "python.exe"
	}
	return Spec{
		Kind: "python", Version: version,
		URL:         base + "-" + suffix + "-install_only.tar.gz",
		Format:      "targz",
		MustContain: mustContain,
		Strip:       1,
		// Each release publishes one sums file naming every asset, keyed by
		// the asset name that carries both the version and the release tag.
		ChecksumURL: "https://github.com/astral-sh/python-build-standalone/releases/download/" +
			release + "/SHA256SUMS",
	}, true
}

// goSpec renders the toolchain archives for one Go release. They wrap
// everything in a `go/` folder and keep the compiler in bin/.
func goSpec(version string) (Spec, bool) {
	base := "https://go.dev/dl/go" + version
	specs := map[string]Spec{
		"windows/amd64": {
			Kind: "go", Version: version,
			URL: base + ".windows-amd64.zip", Format: "zip",
			MustContain: "bin/go.exe", Strip: 1,
		},
		"windows/arm64": {
			Kind: "go", Version: version,
			URL: base + ".windows-arm64.zip", Format: "zip",
			MustContain: "bin/go.exe", Strip: 1,
		},
		"darwin/arm64": {
			Kind: "go", Version: version,
			URL: base + ".darwin-arm64.tar.gz", Format: "targz",
			MustContain: "bin/go", Strip: 1,
		},
		"darwin/amd64": {
			Kind: "go", Version: version,
			URL: base + ".darwin-amd64.tar.gz", Format: "targz",
			MustContain: "bin/go", Strip: 1,
		},
		"linux/amd64": {
			Kind: "go", Version: version,
			URL: base + ".linux-amd64.tar.gz", Format: "targz",
			MustContain: "bin/go", Strip: 1,
		},
		"linux/arm64": {
			Kind: "go", Version: version,
			URL: base + ".linux-arm64.tar.gz", Format: "targz",
			MustContain: "bin/go", Strip: 1,
		},
	}
	spec, ok := specs[platform()]
	if ok {
		// go.dev serves no checksum list: every archive's sha256 is in the
		// release index, which names the file including its version.
		spec.ChecksumURL = "https://go.dev/dl/?mode=json&include=all"
		spec.ChecksumFormat = ChecksumGoIndex
	}
	return spec, ok
}

// dotnetSpec renders the archives for one .NET SDK release. The SDK archives
// are the ones Microsoft documents for a manual, installer-free extract, and
// they have no wrapping folder: dotnet sits at the archive root.
func dotnetSpec(version string) (Spec, bool) {
	base := "https://builds.dotnet.microsoft.com/dotnet/Sdk/" + version + "/dotnet-sdk-" + version
	specs := map[string]Spec{
		"windows/amd64": {
			Kind: "dotnet", Version: version,
			URL: base + "-win-x64.zip", Format: "zip",
			MustContain: "dotnet.exe", Strip: 0,
		},
		"windows/arm64": {
			Kind: "dotnet", Version: version,
			URL: base + "-win-arm64.zip", Format: "zip",
			MustContain: "dotnet.exe", Strip: 0,
		},
		"darwin/arm64": {
			Kind: "dotnet", Version: version,
			URL: base + "-osx-arm64.tar.gz", Format: "targz",
			MustContain: "dotnet", Strip: 0,
		},
		"darwin/amd64": {
			Kind: "dotnet", Version: version,
			URL: base + "-osx-x64.tar.gz", Format: "targz",
			MustContain: "dotnet", Strip: 0,
		},
		"linux/amd64": {
			Kind: "dotnet", Version: version,
			URL: base + "-linux-x64.tar.gz", Format: "targz",
			MustContain: "dotnet", Strip: 0,
		},
		"linux/arm64": {
			Kind: "dotnet", Version: version,
			URL: base + "-linux-arm64.tar.gz", Format: "targz",
			MustContain: "dotnet", Strip: 0,
		},
	}
	spec, ok := specs[platform()]
	if ok {
		// Microsoft publishes one digest-only document beside each SDK
		// archive, hashed with SHA-512.
		spec.ChecksumURL = spec.URL + ".sha512"
		spec.ChecksumFormat = ChecksumDigest
		spec.ChecksumHash = HashSHA512
	}
	return spec, ok
}

// phpSpec renders the archive for one Windows PHP release. php.net has no
// portable build for macOS or Linux — those platforms get PHP from their own
// package manager — so only Windows is listed, and every other platform simply
// gets no card. The archive is the official NTS x64 zip: php.exe sits at its
// root with no wrapping folder, and the VC++ runtime it links against is the
// machine's, not the archive's (the same shape Laravel Herd unpacks into
// ~/.config/herd/bin/php<minor> on this machine).
func phpSpec(version string) (Spec, bool) {
	if runtime.GOOS != "windows" {
		return Spec{}, false
	}
	line := version
	if parts := strings.Split(version, "."); len(parts) >= 2 {
		line = parts[0] + "." + parts[1]
	}
	// The build toolchain follows the PHP line: 8.4 and 8.5 are VS17,
	// 8.6 onwards is VS18, and 8.3 and older are VS16.
	vs := map[string]string{"7.4": "vc15", "8.0": "vs16", "8.1": "vs16", "8.2": "vs16", "8.3": "vs16", "8.4": "vs17", "8.5": "vs17"}[line]
	if vs == "" {
		vs = "vs18"
	}
	if runtime.GOARCH != "amd64" {
		return Spec{}, false
	}
	return Spec{
		Kind: "php", Version: version,
		URL:    "https://downloads.php.net/~windows/releases/php-" + version + "-nts-Win32-" + vs + "-x64.zip",
		Format: "zip", MustContain: "php.exe", Strip: 0,
		// php.net keeps every Windows release in one sums file, so an old
		// pinned line is verified the same way as the current one.
		ChecksumURL: "https://downloads.php.net/~windows/releases/sha256sum.txt",
	}, true
}

// The catalogue entries, one per kind, built from the spec for a version.
func nodejs(version string) []Installable {
	spec, ok := nodeSpec(version)
	return entry("node", "Node.js "+version, version, spec, ok)
}

func python(version string) []Installable {
	spec, ok := pythonSpec(version, pythonRelease)
	return entry("python", "Python "+version, version, spec, ok)
}

func golang(version string) []Installable {
	spec, ok := goSpec(version)
	return entry("go", "Go "+version, version, spec, ok)
}

func java(releaseName string) []Installable {
	spec, ok := javaSpec(javaMajor(releaseName), releaseName)
	version := javaVersion(releaseName)
	return entry("java", "Java "+version+" (Temurin)", version, spec, ok)
}

func dotnet(version string) []Installable {
	spec, ok := dotnetSpec(version)
	return entry("dotnet", ".NET SDK "+version, version, spec, ok)
}

func php(version string) []Installable {
	spec, ok := phpSpec(version)
	return entry("php", "PHP "+version, version, spec, ok)
}

// The version ladder per runtime, newest first. Each list holds the newest
// patch of every line a local project still plausibly pins: an old project
// keeps its framework on the major it was written for, so offering only the
// current release would make Locafy useless to it. The versions are the ones
// the vendors serve today and were read from their own feeds on 2026-12-01.
var (
	nodeVersions   = []string{"26.14.0", "24.23.0", "22.23.5", "20.20.2", "18.20.8"}
	pythonVersions = []string{"3.13.1", "3.12.8", "3.11.11", "3.10.16", "3.9.21"}
	goVersions     = []string{"1.27.4", "1.26.9", "1.25.8", "1.24.9", "1.23.11", "1.22.12"}
	javaReleases   = []string{"jdk-25.0.5.1+2", "jdk-21.0.13.1+2", "jdk-17.0.21.1+2"}
	dotnetVersions = []string{"11.0.100", "10.0.404", "9.0.321", "8.0.428", "6.0.428"}
	phpVersions    = []string{"8.6.0", "8.5.13", "8.4.28", "8.3.37", "8.2.36", "8.1.34", "8.0.30", "7.4.33"}
)

// Catalogue lists everything this release can install: every version on each
// runtime's ladder. It is the offline baseline: a vendor check can offer
// something newer at the top of a kind, but with no network this is what the
// screen shows.
//
// The set is chosen by what a local project most often needs and what the
// vendors publish as portable archives: Node.js, Python, Go, Java, .NET and —
// on Windows only — PHP. Ruby is deliberately absent: its maintained Windows
// build is an installer rather than a portable archive, so it cannot be
// unpacked the way ADR-0019 requires.
var Catalogue = func() []Installable {
	var entries []Installable
	for _, version := range nodeVersions {
		entries = append(entries, nodejs(version)...)
	}
	for _, version := range pythonVersions {
		entries = append(entries, python(version)...)
	}
	for _, version := range goVersions {
		entries = append(entries, golang(version)...)
	}
	for _, release := range javaReleases {
		entries = append(entries, java(release)...)
	}
	for _, version := range dotnetVersions {
		entries = append(entries, dotnet(version)...)
	}
	for _, version := range phpVersions {
		entries = append(entries, php(version)...)
	}
	return entries
}

// FindVersion names the catalogue entry for one exact version, so a button for
// an older line on the ladder installs that line rather than the newest.
func FindVersion(kindID string, version string) (Installable, bool) {
	for _, installable := range Catalogue() {
		if installable.Kind == kindID && installable.Version == version {
			return installable, true
		}
	}
	return Installable{}, false
}

// Find names the catalogue's installable for a kind on this machine.
func Find(kindID string) (Installable, bool) {
	for _, installable := range Catalogue() {
		if installable.Kind == kindID {
			return installable, true
		}
	}
	return Installable{}, false
}
