# ADR-0025 — Environment variables and their precedence

- **Status:** Proposed — implemented on 2026-11-30; operator approval is outstanding
- **Date:** 2026-11-30
- **Feature:** DESK-DEVX-001

## Context

A project needs values its processes cannot infer: a database URL, a mail host,
a feature flag, an API key. Today an application starts with the machine's own
environment plus Locafy's runtime `PATH` and certificate variables, so there is
nowhere to say `APP_ENV=local` once and have every application see it.

Three questions had to be answered before code: where a value applies, which
scope wins when two set the same name, and what Locafy writes into the project's
files. PRD sections 12 and 20 require the precedence rule to be documented and
require secrets not to be exposed by the interface; ADR-0004 requires variables
to hold either a value or an OS-credential-store reference, and forbids storing
a plaintext secret in SQLite.

## Decision

**Two scopes, stored in SQLite.** `environment_variables` rows belong to a
project and optionally to one of its applications. A row without an application
is project-wide; a row with one is that application's. Names are unique within
a scope, compared without case, because Windows compares its process block that
way. Deleting a project or an application cascades to its rows.

**Precedence, applied at start.** In order, each later layer replacing an
earlier value of the same name:

1. the machine's environment (`os.Environ()`), inherited as it is today;
2. the project root's `.env`, then its `.env.local`;
3. the application directory's `.env`, then its `.env.local`;
4. the project's stored variables;
5. the application's stored variables;
6. Locafy's own values — the assigned runtime's directory ahead of `PATH` and
   the local certificate variables (ADR-0018, ADR-0023).

A replaced entry keeps its position in the block, so a variable that participates
in `PATH`-like ordering keeps a stable place across starts. Application
variables only reach the application that owns them; every other application
of the project starts with the project scope alone.

**Files are read at start, never imported.** A project that already carries a
`.env` keeps working without anyone copying it into the panel: each start reads
the project root's and the application directory's `.env` and `.env.local` and
adds them as a layer. The parser reads the `KEY=VALUE` subset only — an optional
`export`, `#` comments, surrounding quotes removed, nothing expanded — and skips
a line it cannot read rather than failing the start. A missing file is normal.
Reading rather than importing keeps the file the single source of truth, avoids
duplicating secrets into SQLite, and means deleting a key from the file removes
it from the next process instead of leaving a copy behind.

**Stored values beat the file.** A name the operator set in Locafy wins over the
same name in a file, so a forgotten `.env` cannot silently defeat the panel. The
interface shows the file's entries read-only, tagged `from .env`, and never
writes to the file.

**Locafy never writes the project's files.** Values live in the control-plane
database and are injected into the process it starts. The project's source
`.env` files are untouched, and a framework's own `.env` reading is not
intercepted, so a project that prefers its file keeps working; Locafy's values
are simply what the process receives, which a `.env` loader in the application
may still override in its own view — a framework that replaces its environment
from the file wins regardless of this order, and the panel says so rather than
promising precedence it cannot enforce.

**Names are validated, values are not interpreted.** A name must match
`[A-Za-z_][A-Za-z0-9_]*` and be at most 128 characters; a value may not contain a
null byte and is capped at 8192 characters. Nothing is expanded: `$HOME` in a
value stays the four characters the operator typed.

**Secrets are not delivered yet.** Values are stored as plain text, so the
interface does not offer a "secret" flag and the panel is not a vault. Per
ADR-0004 a secret must travel through the OS credential store; that adapter,
its behavior on all three platforms and the masking rules across the API surface
are a separate decision. Until then the tab states that values are stored in the
local database, and API keys belong in the application's own secret store.

## Consequences

- One place to set a value for every application, and a narrower scope when only
  one process should see it — the common "web has a different `DB_HOST`" case.
- The interface can show what a process will actually receive, including which
  project value an application overrides, and the resolved view is computed from
  the same rows the start uses.
- A running process keeps the environment it started with; editing a variable
  takes effect on the next start, which the panel says rather than pretending to
  reload a live process.
- Nothing is written into project directories, so a linked project stays
  untouched, consistent with ADR-0007 and ADR-0012.
- Service instances are not affected: a database engine starts with Locafy's
  own environment, not the project's, so a project variable cannot break an
  engine that other projects share.

## Open questions for the operator

1. **Secret storage.** Which credential store per platform — Windows Credential
   Manager, macOS Keychain, libsecret — and does a missing store degrade to a
   plain value with a warning, or refuse the save?
2. **`.env` import and export.** Reading the files at start is delivered above.
   A one-way import (copy the file's entries into stored rows so they can be
   edited, never write back) and an export remain open; an imported row would
   win over the file, per the precedence above.
3. **Service-scope variables.** Services are machine-level (ADR-0008). Should a
   project ever inject variables into an engine it shares with other projects?
   This record assumes no.
