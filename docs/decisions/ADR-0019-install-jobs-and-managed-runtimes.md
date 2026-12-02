# ADR-0019: Install jobs and Locafy-managed runtimes

- **Status:** Accepted
- **Date:** 2026-11-19
- **Depends on:** ADR-0018 (runtime registry and assignment), ADR-0011 (scaffold jobs as the proven job pattern), ADR-0004 (SQLite control plane)

## Context

DESK-RUN-001 delivered the runtime registry as a read-only fact of the
machine: Locafy sees what is installed but never installs anything. The
Downloads view (DESK-DL-001) is where managed components arrive, and the
operator stance is recorded: Locafy-managed runtimes are the primary path,
with the machine's own copies still visible and still usable. The scaffold
already runs long jobs with a row, a log file, live events and a cancel.

## Decision

### Installs are portable archives in a directory Locafy owns

An install job downloads a portable archive (zip or tar.gz, both stdlib)
into `<data home>/Locafy/runtimes/<kind>/<version>/`, verifies it opens and
contains the expected executable, and unpacks it there. No elevation, no
system PATH writes, no uninstaller, no registry entries — removing a managed
runtime is removing a directory. The archive's checksum verification arrives
with the catalogue work that pins versions; until then a successful install
is one whose archive opens and names the expected binary, which the record
states plainly.

### Managed copies surface through the ordinary registry

Discovery gains one more location per kind: the managed runtimes directory.
A copy found there carries the source `managed`, the catalog lists it before
the machine's copies of the same kind, and the runtime picker shows it
marked. Nothing about assignment changes — ADR-0018's resolution applies.

### Jobs are machine-scoped rows with a proven lifecycle

`install_jobs` mirrors `scaffold_jobs`: id, kind, label, the spec as JSON,
state (`queued`, `running`, `succeeded`, `failed`, `cancelled`), progress in
bytes against the archive size, an error message and a log file path. A job
runs on a goroutine that writes its log as it goes and emits the row as a
`downloads:jobs` event, the same shape the scaffold manager uses. Retry
creates a fresh job from the failed spec, so history keeps every attempt;
Cancel interrupts a running download and marks it cancelled. Removal takes a
finished row out of the list without touching the installed files it
produced.

### The first catalogue is small and data-driven

The installable catalogue is data: kind, version, per-OS archive URL,
archive format, the path inside the archive that must exist, and the root
folders to strip. The first entry is Node.js (the zip for Windows, the
tar.gz for macOS and Linux, pinned versions of the official distribution).
Adding PHP, Python or Go is a catalogue entry, not code.

## Consequences

- The Downloads screen lists in-progress and finished jobs with progress,
  outcome and retry, machine-scoped, working without an account.
- After an install, the runtime appears in the Runtimes screen as `managed`
  without any registration step, and the picker prefers it.
- A machine's own runtimes remain first-class; Locafy prefers its managed
  copies but never hides or refuses the machine's.
- The job record keeps the archive it downloaded only long enough to unpack
  it; nothing is cached between installs.

## Update 2026-11-30 — vendor checksums and a periodic check

The follow-up above is partly delivered. A spec may now carry a `ChecksumURL`,
the vendor's published list of `<sha256>  <file name>` lines. When it does, the
downloaded archive is hashed before it is unpacked and a mismatch, an
unreadable list or a list that does not name the archive refuses the install;
when it does not, the archive is unpacked unverified and nothing claims
otherwise. Node.js entries carry `https://nodejs.org/dist/v<version>/SHASUMS256.txt`,
which was read live on 2026-11-30 and does name `node-v26.13.1-win-x64.zip`.
Python, Go, Java, .NET and PHP still have no list wired in: their vendors
publish digests in forms not yet implemented (an API field, a `.sha256` sibling,
a release asset digest), so those entries remain unverified rather than
pretending a check happened.

The engine also re-checks the vendors every six hours (`downloads.RefreshInterval`),
so the update cards no longer depend on someone opening the screen and a vendor
that was unreachable at startup is retried on its own.

## Update 2026-12-01 — a runtime is a ladder, not one version

The catalogue used to hold one version per runtime. That served new projects
and nobody else: a project pinned to PHP 7.4, Node.js 18 or Go 1.22 had no way
to get the runtime it needs. Each kind is now a ladder of the newest patch on
every line a local project plausibly still pins, read from the vendor's own
feed: Node.js 18/20/22/24/26, Python 3.9–3.13, Go 1.22–1.27, Java 17/21/25,
.NET 6/8/9/10/11 and PHP 7.4–8.6 (the 7.4 archive names the vc15 toolchain,
the later lines vs16, vs17 and vs18). The Downloads screen groups the ladder
under one card per runtime, marks which copies are installed, and keeps a
vendor-found version at the top of its kind.

`Updates` therefore reports one line per kind, with `versions` listing every
managed copy on disk so the screen can mark each ladder entry; the newest copy
still decides whether an update is offered.

## Update 2026-12-02 — every kind is verified before it is unpacked

The 2026-11-30 note left five vendors unverified because their digests are not
published as a `<sha256>  <file>` list. Each one does publish a digest, just in
a different shape, so a spec now names both the document's format and its
algorithm:

| Kind | Document | Format | Digest |
| --- | --- | --- | --- |
| Node.js | `nodejs.org/dist/v<version>/SHASUMS256.txt` | list | sha256 |
| Python | `…/python-build-standalone/releases/download/<tag>/SHA256SUMS` | list | sha256 |
| Go | `go.dev/dl/?mode=json&include=all` | release index, matched by file name | sha256 |
| Java | Temurin's `<archive>.sha256.txt` beside each archive | list | sha256 |
| .NET | Microsoft's `<archive>.sha512` beside each archive | digest only | sha512 |
| PHP | `downloads.php.net/~windows/releases/sha256sum.txt` | list (`*name` entries) | sha256 |

The rule is unchanged and now applies to every entry, including the older
rungs a project may still pin: a mismatch, an unreadable or empty document, or
a document that does not name the archive refuses the install with the reason
in the job row. `.sha512` is the first algorithm other than sha256, so the
hash function is chosen per spec. Go is the one that costs a download of its
own: go.dev serves no per-file checksum, so the release index (about 2 MB) is
read and searched by file name, inside the same bounded window.

Verified live on 2026-12-02: the digest resolved for a pinned version of every
kind (Node.js 26.14.0, Python 3.13.1, Go 1.27.4, Java 25.0.5.1, .NET 11.0.100,
PHP 7.4.33), and PHP 7.4.33 (26,132,214 bytes) plus Python 3.9.21 were
downloaded and hashed against the vendor's own value.
