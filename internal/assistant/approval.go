package assistant

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
)

// approvalTimeout bounds how long a command waits for an answer. An answer
// that never comes is a refusal, not a silent run.
const approvalTimeout = 5 * time.Minute

// ErrCommandRefused means the owner said no, or never answered in time, or
// stopped the answer. The command did not run. It is returned to the model as
// a tool error, so the answer says plainly that nothing ran.
var ErrCommandRefused = fmt.Errorf("the owner did not agree to run this command; nothing ran")

// CommandApproval is one command asking to run. ID answers the panel's click
// (ApproveCommand / RefuseCommand); Command and Directory are exactly what
// would run, so the owner reads them before agreeing.
type CommandApproval struct {
	ID        string
	Command   string
	Directory string
}

// approvals holds the commands waiting for the owner's answer. Tool rounds
// are sequential inside one answer, so only one command is pending at a time.
//
// The gate is fail-closed. With no panel wired (emit nil) a command is
// refused, never run. A folder limit is not a sandbox, because a shell
// command can reach anywhere on the machine, so the owner's answer is the
// only lock.
type approvals struct {
	mu      sync.Mutex
	pending map[string]chan bool
	// emit sends the approval event to the panel, carrying the id, the exact
	// command and the folder it would run in.
	emit func(name string, data any)
	// timeout bounds the wait. It is a field so a test can use a short one.
	timeout time.Duration
}

// newApprovals returns an empty approval gate that tells the panel through emit.
func newApprovals(emit func(name string, data any)) *approvals {
	return &approvals{pending: map[string]chan bool{}, emit: emit, timeout: approvalTimeout}
}

// askForApproval shows one command and waits for the owner's answer, the
// timeout, or the answer's context ending (the owner pressed Stop). No
// answer, in any form, means no run.
func (a *approvals) askForApproval(ctx context.Context, request CommandApproval) (bool, error) {
	if a == nil || a.emit == nil {
		return false, ErrCommandRefused
	}
	minted := db.NewID()
	request.ID = minted

	answer := make(chan bool, 1)
	a.mu.Lock()
	a.pending[minted] = answer
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, minted)
		a.mu.Unlock()
	}()

	// The panel reads id, command and directory exactly as they would run.
	a.emit(EventApproval, map[string]any{
		"id":        minted,
		"command":   request.Command,
		"directory": request.Directory,
	})

	timeout := a.timeout
	if timeout <= 0 {
		timeout = approvalTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case agreed := <-answer:
		if agreed {
			return true, nil
		}
		return false, ErrCommandRefused
	case <-timer.C:
		return false, ErrCommandRefused
	case <-ctx.Done():
		return false, ErrCommandRefused
	}
}

// answer records the owner's click for one pending command. An unknown or
// settled id is ignored, so a double click cannot run a command twice.
func (a *approvals) answer(id string, agreed bool) bool {
	if a == nil {
		return false
	}
	id = strings.TrimSpace(id)
	a.mu.Lock()
	answer, ok := a.pending[id]
	a.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case answer <- agreed:
		return true
	default:
		return false
	}
}

// ApproveCommand is the panel binding that lets one pending command run.
func (s *Service) ApproveCommand(id string) bool {
	if s == nil || s.approvals == nil {
		return false
	}
	return s.approvals.answer(id, true)
}

// RefuseCommand is the panel binding that stops one pending command. The
// command does not run, and the model reads the refusal as the tool result.
func (s *Service) RefuseCommand(id string) bool {
	if s == nil || s.approvals == nil {
		return false
	}
	return s.approvals.answer(id, false)
}
