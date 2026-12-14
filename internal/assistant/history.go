package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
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

const (
	// maxHistoryTurns bounds the past sent with a question, so a long chat does
	// not grow the request without limit.
	maxHistoryTurns = 10
	// maxHistoryChars bounds the past by size, because one long answer can cost
	// more than ten short ones.
	maxHistoryChars = 12000
	// historyRows is how many saved messages are read to find the past turns.
	historyRows = maxHistoryTurns * 2
	// maxSavedMessages caps the saved chat, so a long conversation keeps the
	// database small. The oldest messages are dropped as new ones arrive.
	maxSavedMessages = 400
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

// History returns the saved chat, oldest first, so the panel shows it again
// after a restart.
func (s *Service) History() ([]Message, error) {
	rows, err := s.database.Query(`
		SELECT role, text, tools, suggestions, complete
		FROM assistant_messages ORDER BY id`)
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

// NewChat clears the saved chat, so the next question starts without context.
func (s *Service) NewChat() error {
	if _, err := s.database.Exec(`DELETE FROM assistant_messages`); err != nil {
		return fmt.Errorf("clear the assistant chat: %w", err)
	}
	return nil
}

// record saves one message. A failure is reported: the chat and the screen must
// agree, or a restart would lose what the owner just read.
func (s *Service) record(role, text string, tools, suggestions []string, complete bool) error {
	done := 1
	if !complete {
		done = 0
	}

	// The insert and the trim share one transaction, so the chat never grows past
	// its cap, even when a write fails.
	tx, err := s.database.Begin()
	if err != nil {
		return fmt.Errorf("save the assistant message: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`
		INSERT INTO assistant_messages (role, text, tools, suggestions, complete)
		VALUES (?, ?, ?, ?, ?)`,
		role, text, encodeList(tools), encodeList(suggestions), done); err != nil {
		return fmt.Errorf("save the assistant message: %w", err)
	}
	if _, err := tx.Exec(`
		DELETE FROM assistant_messages
		WHERE id NOT IN (SELECT id FROM assistant_messages ORDER BY id DESC LIMIT ?)`,
		maxSavedMessages); err != nil {
		return fmt.Errorf("trim the assistant chat: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save the assistant message: %w", err)
	}
	return nil
}

// past reads the saved chat and pairs each question with its finished answer.
// A stopped answer is left out, because its text is partial.
func (s *Service) past() []Turn {
	rows, err := s.database.Query(`
		SELECT role, text, complete FROM assistant_messages
		ORDER BY id DESC LIMIT ?`, historyRows)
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
