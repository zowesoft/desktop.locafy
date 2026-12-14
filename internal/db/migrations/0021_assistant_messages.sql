-- The assistant's chat, so a restart continues where it stopped. A row is one
-- message; the actions and follow-ups of an answer are JSON text. No key is
-- stored here: keys stay in the operating system's protected store.
CREATE TABLE assistant_messages (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	created_at  TEXT    NOT NULL DEFAULT (datetime('now')),
	role        TEXT    NOT NULL CHECK (role IN ('user', 'assistant')),
	text        TEXT    NOT NULL,
	tools       TEXT    NOT NULL DEFAULT '',
	suggestions TEXT    NOT NULL DEFAULT '',
	complete    INTEGER NOT NULL DEFAULT 1 CHECK (complete IN (0, 1))
);

CREATE INDEX assistant_messages_created ON assistant_messages (id);
