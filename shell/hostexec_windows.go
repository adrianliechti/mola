package shell

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// The worker has no console. A console program would open a window for
// one of its own; without one it writes to its pipes all the same. A
// program with windows of its own shows them as ever.
func prepareHostCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// startHostTerminal makes no terminal: a program of Windows runs with
// pipes, and the guest's terminal edits and echoes its input lines.
func startHostTerminal(*exec.Cmd, uint16, uint16) (hostTerminal, error) {
	return nil, errors.ErrUnsupported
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
