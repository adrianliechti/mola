//go:build !windows

package shell

import (
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
)

func detachWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func publishWorkerEndpoint(path string, ep workerEndpoint) (func() error, error) {
	if err := atomicFile(path, func(f *os.File) error { return json.NewEncoder(f).Encode(ep) }); err != nil {
		return nil, err
	}
	return func() error { return os.Remove(path) }, nil
}
