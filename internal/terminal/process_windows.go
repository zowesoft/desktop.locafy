//go:build windows

package terminal

import (
	"context"
	"fmt"
	"strings"

	"github.com/UserExistsError/conpty"
)

// conptyProcess runs the shell on a Windows pseudo-console, the mechanism
// Windows Terminal and VS Code use (ADR-0024). ConPTY needs Windows 10 version
// 1809 or later; older builds are refused with that stated rather than degraded
// to a pipe that would break full-screen programs.
type conptyProcess struct {
	pty *conpty.ConPty
}

func platformStart(spec Spec) (Process, error) {
	if !conpty.IsConPtyAvailable() {
		return nil, fmt.Errorf("%w: the Windows console requires Windows 10 version 1809 or later", ErrUnsupported)
	}

	commandLine := quoteWindowsArgument(spec.Command)
	for _, argument := range spec.Args {
		commandLine += " " + quoteWindowsArgument(argument)
	}

	options := []conpty.ConPtyOption{
		conpty.ConPtyDimensions(int(spec.Cols), int(spec.Rows)),
	}
	if spec.Dir != "" {
		options = append(options, conpty.ConPtyWorkDir(spec.Dir))
	}
	if len(spec.Env) > 0 {
		options = append(options, conpty.ConPtyEnv(spec.Env))
	}

	pty, err := conpty.Start(commandLine, options...)
	if err != nil {
		return nil, fmt.Errorf("start the shell on a pseudo-console: %w", err)
	}
	return &conptyProcess{pty: pty}, nil
}

// quoteWindowsArgument keeps a program or argument with spaces together.
func quoteWindowsArgument(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\"") {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

func (p *conptyProcess) Read(buffer []byte) (int, error)  { return p.pty.Read(buffer) }
func (p *conptyProcess) Write(buffer []byte) (int, error) { return p.pty.Write(buffer) }
func (p *conptyProcess) Close() error                     { return p.pty.Close() }
func (p *conptyProcess) Pid() int                         { return p.pty.Pid() }

func (p *conptyProcess) Resize(cols uint16, rows uint16) error {
	return p.pty.Resize(int(cols), int(rows))
}

func (p *conptyProcess) Wait() (int, error) {
	code, err := p.pty.Wait(context.Background())
	return int(code), err
}
