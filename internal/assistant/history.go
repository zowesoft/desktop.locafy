package assistant

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/settings"
)

// Turn is one finished exchange: what the owner asked and what the assistant
// answered. Tool calls inside the exchange are not kept.
type Turn struct {
	Question string
	Answer   string
}

// Message is one line of the saved chat, as the panel draws it.
type Message struct {
	Role        string
	Text        string
	Tools       []string
	Suggestions []string
	// Stopped marks an answer the owner ended, so its text is partial.
	Stopped bool
}

// Chat is one saved conversation. Active marks the chat the panel shows.
type Chat struct {
	ID        string
	Title     string
	CreatedAt string
	Active    bool
}

// keyChat names the chat the next question joins.
const keyChat = "assistant.chat_id"

const (
	// maxHistoryTurns bounds the past sent with a question, so a long chat does
	// not grow the request without limit.
	maxHistoryTurns = 10
	// maxHistoryChars bounds the past by size, because one long answer can cost
	// more than ten short ones.
	maxHistoryChars = 12000
	// historyRows is how many saved messages are read to find the past turns.
	historyRows = maxHistoryTurns * 2
	// maxSavedMessages caps each saved chat, so the database stays small. The
	// oldest messages are dropped as new ones arrive.
	maxSavedMessages = 400
	// titleLength keeps a chat's title short enough for the picker.
	titleLength = 60
)

// historyFor returns the past to send with question, oldest first, ending with
// the new question. The oldest turns are dropped until the size fits.
func historyFor(past []Turn, question string) []Turn {
	kept := past
	if len(kept) > maxHistoryTurns {
		kept = kept[len(kept)-maxHistoryTurns:]
	}

	start := len(kept)
	total := len(question)
	for start > 0 {
		size := len(kept[start-1].Question) + len(kept[start-1].Answer)
		if total+size > maxHistoryChars {
			break
		}
		total += size
		start--
	}

	turns := make([]Turn, 0, len(kept)-start+1)
	turns = append(turns, kept[start:]...)
	return append(turns, Turn{Question: question})
}

// Chats lists the saved chats, newest first, with the current one marked.
func (s *Service) Chats() ([]Chat, error) {
	if _, err := s.ensureChat(); err != nil {
		return nil, err
	}
	current, err := s.currentChat()
	if err != nil {
		return nil, err
	}

	rows, err := s.database.Query(`
		SELECT id, title, created_at FROM assistant_chats
		ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, fmt.Errorf("read the assistant chats: %w", err)
	}
	defer rows.Close()

	chats := []Chat{}
	for rows.Next() {
		var (
			chat    Chat
			created string
		)
		if err := rows.Scan(&chat.ID, &chat.Title, &created); err != nil {
			return nil, fmt.Errorf("read the assistant chats: %w", err)
		}
		chat.Title = chatTitle(chat.Title)
		chat.CreatedAt = created
		chat.Active = chat.ID == current
		chats = append(chats, chat)
	}
	return chats, rows.Err()
}

// NewChat starts a chat and makes it the current one. Empty chats are removed
// first, so clicking the button twice does not leave a trail of blank chats.
func (s *Service) NewChat() (Chat, error) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()

	// The new chat is made current first, so the clean-up below can drop every
	// other chat that was never used without dropping the one just made.
	chat, err := s.createChat()
	if err != nil {
		return Chat{}, err
	}
	if _, err := s.database.Exec(`
		DELETE FROM assistant_chats
		WHERE id <> ? AND NOT EXISTS (
			SELECT 1 FROM assistant_messages WHERE chat_id = assistant_chats.id)`,
		chat.ID); err != nil {
		return Chat{}, fmt.Errorf("remove empty chats: %w", err)
	}
	return chat, nil
}

// OpenChat makes id the current chat and returns its messages, oldest first.
func (s *Service) OpenChat(id string) ([]Message, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return nil, errors.New("choose a chat first")
	}
	var exists int
	err := s.database.QueryRow(`SELECT 1 FROM assistant_chats WHERE id = ?`, trimmed).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("no chat with id %q", trimmed)
	}
	if err != nil {
		return nil, fmt.Errorf("read the assistant chat: %w", err)
	}
	if err := settings.SetString(s.database, keyChat, trimmed); err != nil {
		return nil, err
	}
	return s.History()
}

// History returns the messages of the current chat, oldest first, so the panel
// shows it again after a restart.
func (s *Service) History() ([]Message, error) {
	chatID, err := s.ensureChat()
	if err != nil {
		return nil, err
	}

	rows, err := s.database.Query(`
		SELECT role, text, tools, suggestions, complete
		FROM assistant_messages WHERE chat_id = ? ORDER BY id`, chatID)
	if err != nil {
		return nil, fmt.Errorf("read the assistant chat: %w", err)
	}
	defer rows.Close()

	messages := []Message{}
	for rows.Next() {
		var (
			message Message
			tools   string
			follows string
			done    int
		)
		if err := rows.Scan(&message.Role, &message.Text, &tools, &follows, &done); err != nil {
			return nil, fmt.Errorf("read the assistant chat: %w", err)
		}
		message.Tools = decodeList(tools)
		message.Suggestions = decodeList(follows)
		message.Stopped = done == 0
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

// currentChat reports the chat the next question joins, or "" when none is set.
func (s *Service) currentChat() (string, error) {
	value, err := settings.String(s.database, keyChat)
	if errors.Is(err, settings.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(value), nil
}

// ensureChat returns the current chat, creating one when none is set or when
// the saved one no longer exists.
func (s *Service) ensureChat() (string, error) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()

	current, err := s.currentChat()
	if err != nil {
		return "", err
	}
	if current != "" {
		var exists int
		err := s.database.QueryRow(`SELECT 1 FROM assistant_chats WHERE id = ?`, current).Scan(&exists)
		if err == nil {
			return current, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("read the assistant chat: %w", err)
		}
	}

	chat, err := s.createChat()
	if err != nil {
		return "", err
	}
	return chat.ID, nil
}

func (s *Service) createChat() (Chat, error) {
	chat := Chat{ID: db.NewID(), CreatedAt: time.Now().UTC().Format(time.RFC3339)}
	if _, err := s.database.Exec(`INSERT INTO assistant_chats (id, title) VALUES (?, '')`, chat.ID); err != nil {
		return Chat{}, fmt.Errorf("create the assistant chat: %w", err)
	}
	if err := settings.SetString(s.database, keyChat, chat.ID); err != nil {
		return Chat{}, err
	}
	chat.Title = chatTitle("")
	chat.Active = true
	return chat, nil
}

// record saves one message in chatID and returns its row id. A failure is
// reported: the chat and the screen must agree, or a restart would lose what
// the owner just read.
func (s *Service) record(
	chatID, role, text string,
	tools, suggestions []string,
	complete bool,
) (int64, error) {
	done := 1
	if !complete {
		done = 0
	}

	// The insert and the trim share one transaction, so the chat never grows past
	// its cap, even when a write fails.
	tx, err := s.database.Begin()
	if err != nil {
		return 0, fmt.Errorf("save the assistant message: %w", err)
	}
	defer tx.Rollback()

	inserted, err := tx.Exec(`
		INSERT INTO assistant_messages (chat_id, role, text, tools, suggestions, complete)
		VALUES (?, ?, ?, ?, ?, ?)`,
		chatID, role, text, encodeList(tools), encodeList(suggestions), done)
	if err != nil {
		return 0, fmt.Errorf("save the assistant message: %w", err)
	}
	id, err := inserted.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("save the assistant message: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM assistant_messages
		WHERE chat_id = ? AND id NOT IN (
			SELECT id FROM assistant_messages WHERE chat_id = ? ORDER BY id DESC LIMIT ?)`,
		chatID, chatID, maxSavedMessages); err != nil {
		return 0, fmt.Errorf("trim the assistant chat: %w", err)
	}
	// The first question names the chat, so the picker shows what it was about.
	if role == "user" {
		if _, err := tx.Exec(`
			UPDATE assistant_chats SET title = ?
			WHERE id = ? AND title = ''`, firstLine(text), chatID); err != nil {
			return 0, fmt.Errorf("name the assistant chat: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("save the assistant message: %w", err)
	}
	return id, nil
}

// forget removes one saved message. A question that never got an answer is
// dropped, so the saved chat holds only finished exchanges. When that question
// was the chat's only message, the chat loses the title it gave it.
func (s *Service) forget(id int64) {
	var chatID string
	if err := s.database.QueryRow(`SELECT chat_id FROM assistant_messages WHERE id = ?`, id).Scan(&chatID); err != nil {
		return
	}
	if _, err := s.database.Exec(`DELETE FROM assistant_messages WHERE id = ?`, id); err != nil {
		return
	}
	_, _ = s.database.Exec(`
		UPDATE assistant_chats SET title = ''
		WHERE id = ? AND NOT EXISTS (
			SELECT 1 FROM assistant_messages WHERE chat_id = assistant_chats.id)`, chatID)
}

// past reads the saved messages of chatID and pairs each question with its
// finished answer. A stopped answer is left out, because its text is partial.
func (s *Service) past(chatID string) []Turn {
	rows, err := s.database.Query(`
		SELECT role, text, complete FROM assistant_messages
		WHERE chat_id = ? ORDER BY id DESC LIMIT ?`, chatID, historyRows)
	if err != nil {
		return nil
	}
	defer rows.Close()

	// Rows arrive newest first, so each user row is read after the answer it
	// belongs to. The pairs are collected newest first and reversed at the end.
	newest := []Turn{}
	answer := ""
	answerReady := false
	for rows.Next() {
		var (
			role string
			text string
			done int
		)
		if err := rows.Scan(&role, &text, &done); err != nil {
			return nil
		}
		switch role {
		case "assistant":
			answer = text
			answerReady = done == 1
		case "user":
			if answerReady {
				newest = append(newest, Turn{Question: text, Answer: answer})
			}
			answer = ""
			answerReady = false
		}
	}

	turns := make([]Turn, 0, len(newest))
	for index := len(newest) - 1; index >= 0; index-- {
		turns = append(turns, newest[index])
	}
	return turns
}

// firstLine cuts a question down to a title the picker can show.
func firstLine(text string) string {
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	runes := []rune(line)
	if len(runes) > titleLength {
		return strings.TrimSpace(string(runes[:titleLength])) + "…"
	}
	return line
}

func chatTitle(title string) string {
	if strings.TrimSpace(title) == "" {
		return "New chat"
	}
	return title
}

func encodeList(values []string) string {
	if len(values) == 0 {
		return ""
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func decodeList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(value), &list); err != nil {
		return nil
	}
	return list
}
