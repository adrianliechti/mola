package shell

import (
	"os/exec"
	"testing"
)

// The terminal of a host program in a process that starts as the worker
// does: without a console, and in a process group of its own, where Windows
// has it and the programs that it starts ignore Ctrl-C.
func TestHostCommandTerminalInWorker(t *testing.T) {
	cmd := exec.Command(hostProgramPath(t), "-test.run=^TestHostCommandTerminal$")
	detachWorker(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
