package shell

import (
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The worker has no console. A console program would open a window for
// one of its own; without one it writes to its pipes all the same. A
// program with windows of its own shows them as ever.
func prepareHostCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	createPseudoConsole   = kernel32.NewProc("CreatePseudoConsole")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

type pseudoConsole struct {
	input, output *os.File
	mu            sync.Mutex // serializes resizing and closing the console
	handle        windows.Handle
}

func consoleSize(rows, cols uint16) windows.Coord {
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	return windows.Coord{X: int16(min(cols, math.MaxInt16)), Y: int16(min(rows, math.MaxInt16))}
}

func startHostTerminal(cmd *exec.Cmd, rows, cols uint16) (hostTerminal, error) {
	if createPseudoConsole.Find() != nil { // Windows before 10 version 1809
		return nil, errors.ErrUnsupported
	}
	// ConPTY requires synchronous pipe handles. Neither end needs to be
	// inherited by the child: the pseudoconsole supplies its stdio.
	var input, writer, reader, output windows.Handle
	if err := windows.CreatePipe(&input, &writer, nil, 0); err != nil {
		return nil, err
	}
	defer windows.CloseHandle(input)
	if err := windows.CreatePipe(&reader, &output, nil, 0); err != nil {
		windows.CloseHandle(writer)
		return nil, err
	}
	defer windows.CloseHandle(output)
	t := &pseudoConsole{
		input:  os.NewFile(uintptr(writer), "ConPTY input"),
		output: os.NewFile(uintptr(reader), "ConPTY output"),
	}
	if err := windows.CreatePseudoConsole(consoleSize(rows, cols), input, output, 0, &t.handle); err != nil {
		t.Close()
		return nil, fmt.Errorf("create pseudoconsole: %w", err)
	}
	if err := t.start(cmd); err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

// os/exec cannot attach a pseudoconsole. Pass its HPCON as a startup
// attribute to CreateProcess, keeping the same resolved path, arguments,
// working directory and environment as the piped command.
func (t *pseudoConsole) start(cmd *exec.Cmd) error {
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	// This attribute takes the opaque pointer value itself.
	handle := *(*unsafe.Pointer)(unsafe.Pointer(&t.handle))
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, handle, unsafe.Sizeof(t.handle)); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	// Leave all three handles zero so ConPTY supplies console handles even
	// when the worker itself has redirected standard streams.
	si.Flags = windows.STARTF_USESTDHANDLES
	path, err := windows.UTF16PtrFromString(cmd.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(cmd.Args))
	if err != nil {
		return err
	}
	var dir *uint16
	if cmd.Dir != "" {
		dir, err = windows.UTF16PtrFromString(cmd.Dir)
		if err != nil {
			return err
		}
	}
	env := consoleEnvironment(cmd.Environ())
	// Windows has the worker ignore Ctrl-C, as the first process of a group
	// of its own (detachWorker), and a program inherits that from the process
	// that starts it. On its terminal, Ctrl-C is to end it. The worker has no
	// console, and gets no Ctrl-C itself.
	if ok, _, err := setConsoleCtrlHandler.Call(0, 0); ok == 0 {
		return fmt.Errorf("enable Ctrl-C: %w", err)
	}
	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_UNICODE_ENVIRONMENT)
	if err := windows.CreateProcess(path, line, nil, nil, false, flags, &env[0], dir, &si.StartupInfo, &pi); err != nil {
		return fmt.Errorf("start %s: %w", cmd.Path, err)
	}
	defer windows.CloseHandle(pi.Thread)
	defer windows.CloseHandle(pi.Process)
	cmd.Process, err = os.FindProcess(int(pi.ProcessId))
	if err != nil {
		windows.TerminateProcess(pi.Process, 1)
	}
	return err
}

// CreateProcess expects entries sorted by name, each terminated by NUL,
// followed by an empty entry. cmd.Environ has already resolved overrides.
func consoleEnvironment(env []string) []uint16 {
	key := func(entry string) string {
		// Drive-specific entries begin with '=' (for example, =C:=C:\).
		name, _, _ := strings.Cut(entry[1:], "=")
		return strings.ToUpper(entry[:1] + name)
	}
	slices.SortFunc(env, func(a, b string) int { return strings.Compare(key(a), key(b)) })
	return utf16.Encode([]rune(strings.Join(env, "\x00") + "\x00\x00"))
}

func (t *pseudoConsole) Read(p []byte) (int, error)  { return t.output.Read(p) }
func (t *pseudoConsole) Write(p []byte) (int, error) { return t.input.Write(p) }

func (t *pseudoConsole) Resize(rows, cols uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle != 0 && rows != 0 && cols != 0 {
		_ = windows.ResizePseudoConsole(t.handle, consoleSize(rows, cols))
	}
}

func (t *pseudoConsole) closeConsole() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.handle != 0 {
		windows.ClosePseudoConsole(t.handle)
		t.handle = 0
	}
}

func (t *pseudoConsole) wait(cmd *exec.Cmd) int {
	cmd.ProcessState, _ = cmd.Process.Wait()
	// Closing ConPTY flushes its final frame and signals EOF. On older
	// Windows it can block until the output is read. Keep the bridge free
	// to close the pipes if the guest stops draining them.
	go t.closeConsole()
	code := hostExitCode(cmd.ProcessState)
	if uint32(code) == uint32(windows.STATUS_CONTROL_C_EXIT) {
		return 130
	}
	return code
}

func (t *pseudoConsole) Close() error {
	outErr := t.output.Close()
	inErr := t.input.Close()
	t.closeConsole()
	return errors.Join(outErr, inErr)
}

// Windows has no signal that asks a program without a console to end.
func interruptHostCommand(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
func killHostCommand(cmd *exec.Cmd)      { _ = cmd.Process.Kill() }

func hostExitCode(state *os.ProcessState) int {
	if state == nil {
		return 126
	}
	return state.ExitCode()
}
