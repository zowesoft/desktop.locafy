package assistant

// Turn is one finished exchange: what the owner asked and what the assistant
// answered. Tool calls inside the exchange are not kept.
type Turn struct {
	Question string
	Answer   string
}

const (
	// maxHistoryTurns bounds the past sent with a question, so a long chat does
	// not grow the request without limit.
	maxHistoryTurns = 10
	// maxHistoryChars bounds the past by size, because one long answer can cost
	// more than ten short ones.
	maxHistoryChars = 12000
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

// remember keeps a finished exchange for the next question.
func (s *Service) remember(question, answer string) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	s.history = append(s.history, Turn{Question: question, Answer: answer})
	if len(s.history) > maxHistoryTurns {
		s.history = s.history[len(s.history)-maxHistoryTurns:]
	}
}

// past copies the kept turns, so a provider call never holds the lock.
func (s *Service) past() []Turn {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()
	return append([]Turn{}, s.history...)
}
