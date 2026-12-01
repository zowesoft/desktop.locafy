-- One machine reading, taken once a minute by the engine. Rows are bounded by
-- the analytics retention preference rather than kept forever (ADR-0026).
CREATE TABLE resource_samples (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	captured_at   TEXT NOT NULL,
	cpu_percent   REAL NOT NULL DEFAULT 0,
	memory_used   INTEGER NOT NULL DEFAULT 0,
	memory_total  INTEGER NOT NULL DEFAULT 0,
	disk_used     INTEGER NOT NULL DEFAULT 0,
	disk_total    INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_resource_samples_captured ON resource_samples (captured_at);

-- One application or service state change. Only the state is stored: the
-- engine's free-text errors can quote a command line, so they stay in the
-- record and the log store, which masks credentials.
CREATE TABLE process_events (
	id         TEXT PRIMARY KEY,
	scope_type TEXT NOT NULL CHECK (scope_type IN ('application', 'service')),
	scope_id   TEXT NOT NULL,
	project_id TEXT NOT NULL,
	name       TEXT NOT NULL,
	status     TEXT NOT NULL,
	at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

CREATE INDEX idx_process_events_at ON process_events (at DESC);
CREATE INDEX idx_process_events_scope ON process_events (scope_type, scope_id, at DESC);
