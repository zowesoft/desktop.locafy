-- Past chats are kept, so the owner can go back to an earlier conversation.
-- Each message now belongs to one chat.
CREATE TABLE assistant_chats (
	id         TEXT PRIMARY KEY,
	title      TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

ALTER TABLE assistant_messages ADD COLUMN chat_id TEXT NOT NULL DEFAULT '';

-- Messages saved before chats existed become one chat, so nothing is lost.
INSERT INTO assistant_chats (id, title)
SELECT 'legacy', 'Earlier chat' WHERE EXISTS (SELECT 1 FROM assistant_messages);

UPDATE assistant_messages SET chat_id = 'legacy';

CREATE INDEX assistant_messages_chat ON assistant_messages (chat_id, id);
