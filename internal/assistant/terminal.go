package assistant

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/process"
)

// Terminal command limits. A command runs to completion inside one answer, so
// its output must stay small enough to read back and its run short enough that
// a stuck command cannot hold the chat open forever.
const (
	terminalDefaultTimeout = 60 * time.Second
	terminalMaxTimeout     = 120 * time.Second
	terminalOutputLimit    = 32 * 1024
)

// limitedBuffer keeps the first limit bytes and records that more arrived, so
// a command that prints without end cannot grow memory without bound.
type limitedBuffer struct {
	bytes.Buffer
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := terminalOutputLimit - b.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.Buffer.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// runTerminalCommand runs one shell command the model asks for and returns its
// output as JSON text. It is the assistant's own tool, like the maintenance
// tools: it never goes through the engine API, so the CLI and MCP never get
// it. The command runs in a project folder when one is named, else in the
// owner's home folder, and a named subfolder must stay inside that folder.
//
// Approval comes before the shell starts: the exact command and folder are
// shown in the panel and the owner agrees first. A folder limit is not a
// sandbox — a shell command can reach anywhere — so a refusal, a timeout, a
// stopped answer, or no gate wired at all means nothing runs. A refusal is
// logged as its own activity entry, and the model reads it as the error.
func (m *Maintenance) runTerminalCommand(ctx context.Context, args map[string]any) (string, error) {
	command := strings.TrimSpace(textArg(args, "command"))
	if command == "" {
		return "", fmt.Errorf("command is required")
	}

	scope := activity.ScopeMachine
	scopeID := ""
	root := ""
	reference := strings.TrimSpace(textArg(args, "project"))
	if reference != "" {
		project, err := m.resolveProject(reference)
		if err != nil {
			return "", err
		}
		scope = activity.ScopeProject
		scopeID = project.ID
		root = project.RootPath
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve the home folder: %w", err)
		}
		root = home
	}

	root, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve the working folder: %w", err)
	}
	root = filepath.Clean(root)

	directory := strings.TrimSpace(textArg(args, "directory"))
	target := root
	if directory != "" {
		if filepath.IsAbs(directory) {
			target = filepath.Clean(directory)
		} else {
			target = filepath.Join(root, filepath.FromSlash(directory))
		}
		if err := refuseOutsideFolder(root, target); err != nil {
			return "", err
		}
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", fmt.Errorf("the working folder does not exist: %s", target)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("the working folder is not a folder: %s", target)
	}

	// The gate: show the exact command and folder, and wait for the owner.
	// This is before any process starts, so nothing has run yet.
	if _, err := m.approvals.askForApproval(ctx, CommandApproval{Command: command, Directory: target}); err != nil {
		if m.database != nil {
			detail := command
			if len(detail) > 300 {
				detail = detail[:300]
			}
			_ = activity.LogAs(m.database, activity.ActorAssistant, scope, scopeID, "Terminal command refused", detail)
		}
		return "", err
	}
	timeout := terminalDefaultTimeout
	if seconds, ok := integerArg(args, "timeout_seconds"); ok && seconds > 0 {
		timeout = time.Duration(seconds) * time.Second
		if timeout > terminalMaxTimeout {
			timeout = terminalMaxTimeout
		}
	}

	// The run stops at its own timeout, or when the owner stops the answer.
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var shell string
	var shellArgs []string
	if runtime.GOOS == "windows" {
		shell = "cmd.exe"
		shellArgs = []string{"/c", command}
	} else {
		shell = "/bin/sh"
		shellArgs = []string{"-c", command}
	}
	cmd := exec.CommandContext(runCtx, shell, shellArgs...)
	cmd.Dir = target
	cmd.Env = network.CertificateEnvironment(os.Environ())
	cmd.Stdin = nil
	// The shell runs with no window, so the assistant's work does not flash
	// a console on screen for each command.
	process.HideConsole(cmd)
	// Cancelling must stop the whole tree, as in the scaffold runner: a shell's
	// helpers inherit the output pipes, and waiting only on the shell would
	// hang past the timeout.
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		process.KillTree(cmd.Process.Pid)
		return nil
	}

	output := &limitedBuffer{}
	cmd.Stdout = output
	cmd.Stderr = output

	runErr := cmd.Run()
	exitCode := 0
	if cmd.ProcessState != nil {
		exitCode = cmd.ProcessState.ExitCode()
	}
	timedOut := runCtx.Err() != nil
	if runErr != nil && cmd.ProcessState == nil && !timedOut {
		return "", fmt.Errorf("run the command: %w", runErr)
	}
	if timedOut && runErr != nil {
		exitCode = -1
	}

	if m.database != nil {
		detail := command
		if len(detail) > 300 {
			detail = detail[:300]
		}
		_ = activity.LogAs(m.database, activity.ActorAssistant, scope, scopeID, "Terminal command ran", detail)
	}

	result := map[string]any{
		"command":   command,
		"directory": target,
		"exitCode":  exitCode,
		"output":    output.String(),
	}
	if output.truncated {
		result["truncated"] = true
	}
	if timedOut {
		result["timedOut"] = true
	}
	return jsonText(result)
}

// refuseOutsideFolder refuses a working folder outside root. The root itself
// is allowed: it is the default folder a command starts in.
func refuseOutsideFolder(root string, target string) error {
	relative, err := filepath.Rel(root, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refusing to run a command outside the folder: %s", target)
	}
	return nil
}
