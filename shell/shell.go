// Package shell runs commands in an embedded Debian system with a live host home.
package shell

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/mola/internal/hostfs"
	"github.com/adrianliechti/mola/internal/worker"
	"golang.org/x/term"
)

// Config controls one Debian session.
type Config struct {
	// HomeDir is the host directory mounted read-write at /home/user.
	// The default is the host user's home.
	HomeDir string
	// DisableDrives skips the local Windows drives that are otherwise
	// mounted read-write at /mnt/c, /mnt/d, and so on. Other hosts have no
	// drives to mount.
	DisableDrives bool
	// DisableHostCommands keeps the guest from running the host's
	// commands. Otherwise a command that Debian does not have is looked
	// for on the host's PATH and runs there, in the host's path of the
	// guest's directory, with the guest command's input and output.
	DisableHostCommands bool
	// Dir is the absolute Linux working directory. By default Run maps the
	// host working directory into the home or a drive, falling back to
	// /home/user.
	Dir string
	// StateDir selects the shared Debian guest and persistent disk. The
	// default is MOLA_HOME or, when unset, .mola under the host user's home.
	StateDir string

	// Distro is an image file that the guest boots in place of the
	// embedded Debian, such as the rhel.erofs.zst that
	// assets/build.sh rhel makes: compressed as build.sh leaves it, or an
	// uncompressed erofs. Empty takes MOLA_DISTRO, else ROOMETTE_DISTRO,
	// else the distro of the config file in the state directory, which is
	// relative to that directory, else Debian. Distros keep their changes
	// apart on the data disk. A running guest keeps its image, and a
	// session that asks for another fails.
	Distro string

	// CPUs is the guest's processors, from 1 to 16. Memory is the guest's
	// memory in bytes, from 64 MiB to 128 GiB. DiskSize is the most that
	// the persistent disk grows to, at least 4 GiB. Zero takes the setting
	// from MOLA_CPUS, MOLA_MEMORY or MOLA_DISK, else from the config file
	// in the state directory, else the default. A running guest keeps its
	// CPUs and memory, and a session that asks for others fails. A session
	// that lets the disk grow more joins, and the disk grows for the
	// guest's next start.
	CPUs     int
	Memory   int64
	DiskSize int64

	// Stdin, Stdout, and Stderr carry guest I/O. A nil input supplies EOF,
	// and nil outputs discard their stream. Pass terminal files for stdin
	// and stdout to enable interactive Bash, job control, and resizing.
	// Run interrupts reads from *os.File on exit. Other blocking readers
	// and writers must be unblocked by their owner.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// Run starts command with its arguments in Debian, or Bash when no command
// is given. It returns the guest's exit code with a nil error even for nonzero
// exits. Startup, I/O, and context cancellation failures return an error.
func Run(ctx context.Context, cfg Config, command ...string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 130, err
	}
	if cfg.Dir != "" && !path.IsAbs(cfg.Dir) {
		return 1, errors.New("guest working directory must be an absolute Linux path")
	}
	var err error
	if cfg.HomeDir == "" {
		cfg.HomeDir, err = os.UserHomeDir()
		if err != nil {
			return 1, err
		}
	}
	home, err := filepath.Abs(cfg.HomeDir)
	if err != nil {
		return 1, err
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return 1, err
	}
	cfg.HomeDir = home
	state, err := stateDir(cfg.StateDir)
	if err != nil {
		return 1, err
	}
	state, err = filepath.Abs(state)
	if err != nil {
		return 1, err
	}
	cfg.StateDir = state
	settings, err := guestSettingsFor(cfg)
	if err != nil {
		return 1, err
	}
	mode := worker.FromContext(ctx)
	if mode == worker.Serve {
		err := serveWorker(ctx, state, settings, func(reply workerStartup) {
			writeStartup(os.Stdout, reply)
			os.Stdout.Close()
		})
		if err != nil {
			return 1, err
		}
		return 0, nil
	}
	if cfg.Dir == "" {
		if err := setWorkingDir(&cfg); err != nil {
			return 1, err
		}
	}
	input, _ := cfg.Stdin.(*os.File)
	output, _ := cfg.Stdout.(*os.File)
	if input == nil || output == nil || !term.IsTerminal(int(input.Fd())) || !term.IsTerminal(int(output.Fd())) {
		output = nil
	}
	if cfg.Stdin == nil {
		cfg.Stdin = strings.NewReader("")
	}
	if cfg.Stdout == nil {
		cfg.Stdout = io.Discard
	}
	if cfg.Stderr == nil {
		cfg.Stderr = io.Discard
	}
	if len(command) == 0 {
		command = []string{"/bin/bash"}
	}
	return runSession(ctx, mode, settings, cfg, command, output)
}

// hostMounts lists the host directories that the guest mounts: the home
// first, then the drives.
func hostMounts(settings guestSettings) []hostfs.Mount {
	mounts := []hostfs.Mount{{Guest: hostfs.Mountpoint, Host: settings.Home}}
	if !settings.DisableDrives {
		mounts = append(mounts, hostDrives()...)
	}
	return mounts
}

// openShares opens the mounts for the guest and returns those it could
// open. The home has to open. A drive can have disappeared.
func openShares(mounts []hostfs.Mount) ([]*hostfs.Share, error) {
	var shares []*hostfs.Share
	for i, m := range mounts {
		share, err := hostfs.Open(m, mounts)
		if err != nil {
			if i > 0 {
				continue
			}
			return nil, fmt.Errorf("open shared home: %w", err)
		}
		shares = append(shares, share)
	}
	return shares, nil
}

func setWorkingDir(cfg *Config) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	cfg.Dir = mappedDir(hostMounts(guestSettings{Home: cfg.HomeDir, DisableDrives: cfg.DisableDrives}), cwd)
	return nil
}

// mappedDir prefers the home, listed first, over a drive that contains it.
func mappedDir(mounts []hostfs.Mount, cwd string) string {
	if dir, ok := hostfs.GuestPath(mounts, cwd); ok {
		return dir
	}
	return hostfs.Mountpoint
}
