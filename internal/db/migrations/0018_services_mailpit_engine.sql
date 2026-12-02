-- Mailpit joins the catalogue: an SMTP capture server with a web inbox. It is
-- the first engine that listens on two ports, so the instance row records the
-- second one. The engine column's CHECK constraint is part of the table
-- definition, which SQLite cannot alter, so the table is rebuilt with the same
-- columns and constraints plus `http_port` and one wider engine list. Indexes
-- and the updated_at trigger are recreated with it.
CREATE TABLE services_new (
	id             TEXT PRIMARY KEY,
	project_id     TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
	name           TEXT NOT NULL CHECK (length(trim(name)) > 0),
	engine         TEXT NOT NULL CHECK (engine IN ('postgresql', 'mysql', 'mailpit')),
	version        TEXT NOT NULL DEFAULT '',
	port           INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
	-- The engine's second port: Mailpit's HTTP inbox and API. Zero for an engine
	-- that listens on one port.
	http_port      INTEGER NOT NULL DEFAULT 0 CHECK (http_port BETWEEN 0 AND 65535),
	data_directory TEXT NOT NULL CHECK (length(trim(data_directory)) > 0),
	database_name  TEXT NOT NULL DEFAULT 'locafy',
	user_name      TEXT NOT NULL DEFAULT 'locafy',
	status         TEXT NOT NULL DEFAULT 'stopped'
		CHECK (status IN ('stopped', 'starting', 'running', 'stopping', 'error')),
	error          TEXT NOT NULL DEFAULT '',
	started_at     TEXT NOT NULL DEFAULT '',
	health         TEXT NOT NULL DEFAULT '' CHECK (health IN ('', 'healthy', 'unhealthy')),
	health_detail  TEXT NOT NULL DEFAULT '',
	health_checked_at TEXT NOT NULL DEFAULT '',
	pid            INTEGER,
	created_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
	updated_at     TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
	deleted_at     TEXT
);

INSERT INTO services_new (id, project_id, name, engine, version, port, http_port, data_directory,
	database_name, user_name, status, error, started_at, health, health_detail,
	health_checked_at, pid, created_at, updated_at, deleted_at)
SELECT id, project_id, name, engine, version, port, 0, data_directory,
	database_name, user_name, status, error, started_at, health, health_detail,
	health_checked_at, pid, created_at, updated_at, deleted_at
FROM services;

DROP TABLE services;
ALTER TABLE services_new RENAME TO services;

CREATE INDEX idx_services_project ON services (project_id, name COLLATE NOCASE) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX idx_services_project_name
	ON services (project_id, lower(name)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX idx_services_port ON services (port) WHERE deleted_at IS NULL;
-- A second port is held by one live row too, when the engine has one.
CREATE UNIQUE INDEX idx_services_http_port ON services (http_port) WHERE deleted_at IS NULL AND http_port > 0;

CREATE TRIGGER trg_services_updated_at AFTER UPDATE ON services
BEGIN
	UPDATE services SET updated_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now') WHERE id = NEW.id;
END;
