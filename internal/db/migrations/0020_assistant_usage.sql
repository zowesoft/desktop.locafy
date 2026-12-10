-- Assistant usage is counted per local day, so the daily limit survives a
-- restart without keeping a running conversation in the database. Only the
-- number of completed requests is stored: no prompt, no answer and no key.
CREATE TABLE assistant_usage (
	day      TEXT PRIMARY KEY CHECK (day GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
	requests INTEGER NOT NULL DEFAULT 0 CHECK (requests >= 0)
);
