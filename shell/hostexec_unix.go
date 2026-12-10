//go:build !windows

package shell

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

// A program without a terminal is the leader of a process group, so that
// the programs that it starts end with it.
func prepareHostCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

type ptyTerminal struct{ *os.File }

func (t ptyTerminal) wait(cmd *exec.Cmd) int {
	_ = cmd.Wait()
	return hostExitCode(cmd.ProcessState)
}

func (t ptyTerminal) Resize(rows, cols uint16) {
	_ = pty.Setsize(t.File, &pty.Winsize{Rows: rows, Cols: cols})
}

// startHostTerminal starts cmd on a pseudoterminal, as the leader of a
// session of its own.
func startHostTerminal(cmd *exec.Cmd, rows, cols uint16) (hostTerminal, error) {
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: rows, Cols: cols})
	if err != nil {
		return nil, err
	}
	return ptyTerminal{f}, nil
}

// Either way the program leads its process group.
func interruptHostCommand(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
func killHostCommand(cmd *exec.Cmd)      { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// hostExitCode is a program's exit code, or 128 and the signal's number
// for one that a signal ended, as a shell has it.
func hostExitCode(state *os.ProcessState) int {
	if state == nil {
		return 126
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	return state.ExitCode()
}
