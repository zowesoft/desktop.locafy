-- A variable Locafy injects into a project's processes. A row without an
-- application_id is project-wide; a row with one belongs to that application
-- and overrides the project's value of the same key (ADR-0025).
CREATE TABLE environment_variables (
	id             TEXT PRIMARY KEY,
	project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	application_id TEXT REFERENCES applications(id) ON DELETE CASCADE,
	key            TEXT NOT NULL CHECK (length(trim(key)) > 0),
	value          TEXT NOT NULL DEFAULT '',
	created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
	updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);

-- One value per name in each scope. Keys are environment names, which Windows
-- compares without case, so uniqueness follows.
CREATE UNIQUE INDEX idx_environment_variables_scope_key
	ON environment_variables (project_id, coalesce(application_id, ''), upper(key));

CREATE INDEX idx_environment_variables_project ON environment_variables (project_id);

CREATE TRIGGER trg_environment_variables_updated_at AFTER UPDATE ON environment_variables
BEGIN
	UPDATE environment_variables SET updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = NEW.id;
END;
