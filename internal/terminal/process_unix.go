//go:build !windows

package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/creack/pty"
)

// unixProcess runs the shell on a pseudo-terminal master/slave pair through
// creack/pty, which is CGO-free and handles the grantpt/unlockpt/typescript
// differences between Linux and macOS (ADR-0024).
type unixProcess struct {
	master  *os.File
	command *exec.Cmd
}

func platformStart(spec Spec) (Process, error) {
	command := exec.Command(spec.Command, spec.Args...)
	command.Dir = spec.Dir
	command.Env = spec.Env

	master, err := pty.StartWithSize(command, &pty.Winsize{Cols: spec.Cols, Rows: spec.Rows})
	if err != nil {
		return nil, fmt.Errorf("start the shell on a pseudo-terminal: %w", err)
	}
	return &unixProcess{master: master, command: command}, nil
}

func (p *unixProcess) Read(buffer []byte) (int, error)  { return p.master.Read(buffer) }
func (p *unixProcess) Write(buffer []byte) (int, error) { return p.master.Write(buffer) }
func (p *unixProcess) Close() error                     { return p.master.Close() }

func (p *unixProcess) Pid() int {
	if p.command.Process == nil {
		return 0
	}
	return p.command.Process.Pid
}

func (p *unixProcess) Resize(cols uint16, rows uint16) error {
	return pty.Setsize(p.master, &pty.Winsize{Cols: cols, Rows: rows})
}

func (p *unixProcess) Wait() (int, error) {
	err := p.command.Wait()
	if err == nil {
		return 0, nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return exitError.ExitCode(), nil
	}
	return 0, err
}

// windowsBuildNumber is zero off Windows: there is no ConPTY to account for.
func windowsBuildNumber() int {
	return 0
}
