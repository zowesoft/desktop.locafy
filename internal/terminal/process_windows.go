//go:build windows

package terminal

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// This file is Locafy's own ConPTY layer (ADR-0024). It follows the Windows
// pseudo-console API directly instead of a wrapper library so the child's
// startup info can hide its window: Locafy is a windowed program with no
// console, so without STARTF_USESHOWWINDOW and SW_HIDE Windows shows the
// console window ConPTY creates, which flashes each time a tab opens.
// CREATE_NO_WINDOW cannot be used here: the child needs its console to be the
// pseudo-console, and suppressing the console leaves a shell that prints
// nothing.

var (
	kernel32                         = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole          = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole          = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole           = kernel32.NewProc("ClosePseudoConsole")
	procInitializeProcThreadAttrList = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttribute    = kernel32.NewProc("UpdateProcThreadAttribute")
)

const (
	sOK                                      = 0
	stillActive                      uint32  = 259
	procThreadAttributePseudoConsole uintptr = 0x20016
	extendedStartupInfoPresent               = 0x00080000
	createUnicodeEnvironment                 = 0x00000400
	startfUseShowWindow                      = 0x00000001
	swHide                                   = 0
)

// isConPtyAvailable reports whether this Windows build exports the ConPTY
// entry points, which arrived in Windows 10 version 1809.
func isConPtyAvailable() bool {
	return procCreatePseudoConsole.Find() == nil &&
		procResizePseudoConsole.Find() == nil &&
		procClosePseudoConsole.Find() == nil &&
		procInitializeProcThreadAttrList.Find() == nil &&
		procUpdateProcThreadAttribute.Find() == nil
}

type coord struct{ x, y int16 }

func (c coord) packed() uintptr {
	return uintptr(int32(c.y)<<16 | int32(c.x))
}

type pseudoConsole windows.Handle

type ptyHandle struct {
	handle windows.Handle
}

func (h *ptyHandle) Read(buffer []byte) (int, error) {
	var read uint32
	if err := windows.ReadFile(h.handle, buffer, &read, nil); err != nil {
		return int(read), err
	}
	return int(read), nil
}

func (h *ptyHandle) Write(buffer []byte) (int, error) {
	var written uint32
	if err := windows.WriteFile(h.handle, buffer, &written, nil); err != nil {
		return int(written), err
	}
	return int(written), nil
}

func (h *ptyHandle) Close() error {
	if h.handle == 0 || h.handle == windows.InvalidHandle {
		return nil
	}
	return windows.CloseHandle(h.handle)
}

// conptyProcess is one shell on a Windows pseudo-console.
type conptyProcess struct {
	console       pseudoConsole
	info          *windows.ProcessInformation
	ptyIn, ptyOut *ptyHandle
	cmdIn, cmdOut *ptyHandle
}

func createPseudoConsole(size coord, input windows.Handle, output windows.Handle) (pseudoConsole, error) {
	var console pseudoConsole
	result, _, _ := procCreatePseudoConsole.Call(
		size.packed(),
		uintptr(input),
		uintptr(output),
		0,
		uintptr(unsafe.Pointer(&console)))
	if result != sOK {
		return 0, fmt.Errorf("CreatePseudoConsole failed with status 0x%x", result)
	}
	return console, nil
}

func resizePseudoConsole(console pseudoConsole, size coord) error {
	result, _, _ := procResizePseudoConsole.Call(uintptr(console), size.packed())
	if result != sOK {
		return fmt.Errorf("ResizePseudoConsole failed with status 0x%x", result)
	}
	return nil
}

func closePseudoConsole(console pseudoConsole) {
	// Closing the console ends the attached process; there is no result.
	procClosePseudoConsole.Call(uintptr(console))
}

// startupInfoFor builds the STARTUPINFOEX that attaches the child to the
// pseudo-console and keeps its window hidden.
func startupInfoFor(console pseudoConsole) (*windows.StartupInfoEx, []byte, error) {
	var size uintptr
	// The first call reports the size the attribute list needs.
	procInitializeProcThreadAttrList.Call(0, 1, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return nil, nil, fmt.Errorf("InitializeProcThreadAttributeList reported no size")
	}
	attributes := make([]byte, size)

	initialized, _, err := procInitializeProcThreadAttrList.Call(
		uintptr(unsafe.Pointer(&attributes[0])),
		1,
		0,
		uintptr(unsafe.Pointer(&size)))
	if initialized != 1 {
		return nil, nil, fmt.Errorf("InitializeProcThreadAttributeList: %w", err)
	}

	updated, _, err := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(&attributes[0])),
		0,
		procThreadAttributePseudoConsole,
		uintptr(console),
		unsafe.Sizeof(console),
		0,
		0)
	if updated != 1 {
		return nil, nil, fmt.Errorf("UpdateProcThreadAttribute: %w", err)
	}

	info := &windows.StartupInfoEx{}
	info.Cb = uint32(unsafe.Sizeof(windows.StartupInfo{}) + unsafe.Sizeof(&attributes[0]))
	info.Flags |= windows.STARTF_USESTDHANDLES | startfUseShowWindow
	info.ShowWindow = swHide
	info.ProcThreadAttributeList = (*windows.ProcThreadAttributeList)(unsafe.Pointer(&attributes[0]))
	return info, attributes, nil
}

// environmentBlock builds the UTF-16 double-NUL-terminated block CreateProcess
// expects.
func environmentBlock(env []string) (*uint16, error) {
	if len(env) == 0 {
		return nil, nil
	}
	var block []uint16
	for _, entry := range env {
		converted, err := windows.UTF16FromString(entry)
		if err != nil {
			continue
		}
		block = append(block, converted...)
	}
	block = append(block, 0)
	return &block[0], nil
}

func platformStart(spec Spec) (Process, error) {
	if !isConPtyAvailable() {
		return nil, fmt.Errorf("%w: the Windows console requires Windows 10 version 1809 or later", ErrUnsupported)
	}

	var ptyIn, cmdIn, cmdOut, ptyOut windows.Handle
	if err := windows.CreatePipe(&ptyIn, &cmdIn, nil, 0); err != nil {
		return nil, fmt.Errorf("create the console input pipe: %w", err)
	}
	if err := windows.CreatePipe(&cmdOut, &ptyOut, nil, 0); err != nil {
		windows.CloseHandle(ptyIn)
		windows.CloseHandle(cmdIn)
		return nil, fmt.Errorf("create the console output pipe: %w", err)
	}

	console, err := createPseudoConsole(coord{int16(spec.Cols), int16(spec.Rows)}, ptyIn, ptyOut)
	if err != nil {
		closeHandles(ptyIn, cmdIn, cmdOut, ptyOut)
		return nil, err
	}

	process, err := startShell(console, spec)
	if err != nil {
		closeHandles(ptyIn, cmdIn, cmdOut, ptyOut)
		closePseudoConsole(console)
		return nil, err
	}

	return &conptyProcess{
		console: console,
		info:    process,
		ptyIn:   &ptyHandle{ptyIn},
		ptyOut:  &ptyHandle{ptyOut},
		cmdIn:   &ptyHandle{cmdIn},
		cmdOut:  &ptyHandle{cmdOut},
	}, nil
}

// startShell creates the shell on the pseudo-console with its window hidden:
// Locafy has no console, so Windows would otherwise show the console window
// that flashes when a tab opens.
func startShell(console pseudoConsole, spec Spec) (*windows.ProcessInformation, error) {
	info, attributes, err := startupInfoFor(console)
	if err != nil {
		return nil, err
	}
	_ = attributes // kept alive until CreateProcess returns

	commandLine := quoteWindowsArgument(spec.Command)
	for _, argument := range spec.Args {
		commandLine += " " + quoteWindowsArgument(argument)
	}
	command, err := windows.UTF16PtrFromString(commandLine)
	if err != nil {
		return nil, err
	}

	var directory *uint16
	if spec.Dir != "" {
		if directory, err = windows.UTF16PtrFromString(spec.Dir); err != nil {
			return nil, err
		}
	}

	var environment *uint16
	flags := uint32(extendedStartupInfoPresent)
	if len(spec.Env) > 0 {
		environment, err = environmentBlock(spec.Env)
		if err != nil {
			return nil, err
		}
		flags |= createUnicodeEnvironment
	}

	var process windows.ProcessInformation
	if err := windows.CreateProcess(nil, command, nil, nil, false, flags, environment, directory, &info.StartupInfo, &process); err != nil {
		return nil, fmt.Errorf("start the shell on a pseudo-console: %w", err)
	}
	return &process, nil
}

// quoteWindowsArgument keeps a program or argument with spaces together.
func quoteWindowsArgument(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\"") {
		return value
	}
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

func closeHandles(handles ...windows.Handle) {
	for _, handle := range handles {
		if handle != 0 && handle != windows.InvalidHandle {
			_ = windows.CloseHandle(handle)
		}
	}
}

func (p *conptyProcess) Read(buffer []byte) (int, error)  { return p.cmdOut.Read(buffer) }
func (p *conptyProcess) Write(buffer []byte) (int, error) { return p.cmdIn.Write(buffer) }
func (p *conptyProcess) Pid() int                         { return int(p.info.ProcessId) }

func (p *conptyProcess) Resize(cols uint16, rows uint16) error {
	return resizePseudoConsole(p.console, coord{int16(cols), int16(rows)})
}

func (p *conptyProcess) Close() error {
	closePseudoConsole(p.console)
	closeHandles(p.info.Process, p.info.Thread, p.ptyIn.handle, p.ptyOut.handle, p.cmdIn.handle, p.cmdOut.handle)
	return nil
}

// Wait blocks until the shell exits and returns its exit code.
func (p *conptyProcess) Wait() (int, error) {
	var code uint32 = stillActive
	for {
		event, _ := windows.WaitForSingleObject(p.info.Process, 1000)
		if event != uint32(windows.WAIT_TIMEOUT) {
			err := windows.GetExitCodeProcess(p.info.Process, &code)
			return int(code), err
		}
	}
}

// windowsBuildNumber names the build ConPTY's behaviour depends on, so the
// emulator can pick the right scrollback rules for this session.
func windowsBuildNumber() int {
	return int(windows.RtlGetVersion().BuildNumber)
}
