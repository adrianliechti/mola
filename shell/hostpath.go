package shell

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
)

// The guest's mola command: mola host runs a command of the host's, and
// mola path prints the other side's path of a path, as wslpath does in WSL.
// The host has the mounts, so it translates the paths.
//
//go:embed guest-mola.sh
var molaScript []byte

// How mola path translates.
const (
	pathToHost  = "host"  // a guest path to the host's
	pathToMixed = "mixed" // the same, with forward slashes on Windows
	pathToGuest = "guest" // a host path to the guest's
)

// translatePath is the other side's path of p. system names the guest's
// system (guestSettings.system).
//
// A guest path is absolute, and has a host path when it is in a shared
// directory. A relative host path is the same path for the guest, which has
// the host's directory for its own, with the guest's separators.
func translatePath(mounts []hostfs.Mount, system, mode, p string) (string, error) {
	switch mode {
	case pathToHost, pathToMixed:
		host, ok := hostfs.HostPath(mounts, p)
		if !ok || !strings.HasPrefix(p, "/") {
			return "", errors.New("not in a directory shared with the host")
		}
		if mode == pathToMixed {
			host = filepath.ToSlash(host)
		}
		return host, nil
	case pathToGuest:
		if p == "" {
			return "", errors.New("not a path")
		}
		if !filepath.IsAbs(p) {
			// Windows has paths that are neither: \dir and C:dir.
			if filepath.VolumeName(p) != "" || os.IsPathSeparator(p[0]) {
				return "", fmt.Errorf("not a path that %s has", system)
			}
			return filepath.ToSlash(p), nil
		}
		guest, ok := hostfs.GuestPath(mounts, filepath.Clean(p))
		if !ok {
			return "", fmt.Errorf("not in a directory shared with %s", system)
		}
		return guest, nil
	}
	return "", errRequest
}

// servePaths answers mola path until ctx ends. A request is a mode and
// paths. The answer has a field for each path, which ends in a NUL byte:
// the translated path after a plus sign, or why there is none after a
// minus sign.
func servePaths(ctx context.Context, ln net.Listener, mounts []hostfs.Mount, system string) {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var requests sync.WaitGroup
	defer requests.Wait()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		requests.Go(func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(30 * time.Second))
			f := fields{r: bufio.NewReader(c)}
			if version, err := f.text(); err != nil || version != "1" {
				return
			}
			mode, err := f.text()
			if err != nil {
				return
			}
			paths, err := f.list()
			if err != nil {
				return
			}
			w := bufio.NewWriter(c)
			for _, p := range paths {
				if translated, err := translatePath(mounts, system, mode, p); err != nil {
					w.WriteString("-" + oneLine(err))
				} else {
					w.WriteString("+" + translated)
				}
				w.WriteByte(0)
			}
			_ = w.Flush()
		})
	}
}
