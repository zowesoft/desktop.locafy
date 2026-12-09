-- Who asked for an action: the window, the CLI, MCP or the assistant. Existing
-- rows were all written by the window, which is why that is the default.
ALTER TABLE activity_logs ADD COLUMN actor TEXT NOT NULL DEFAULT 'user'
	CHECK (actor IN ('user', 'cli', 'mcp', 'assistant'));

CREATE INDEX idx_activity_logs_actor ON activity_logs (actor, created_at DESC);
