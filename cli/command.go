// Package cli embeds the mola command line in another Go application.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"

	"github.com/adrianliechti/mola/internal/size"
	"github.com/adrianliechti/mola/shell"
	"github.com/adrianliechti/roomette"
)

const usage = `Usage: %[1]s [--home HOST_DIR] [--no-drives] [--no-host-commands] [--cd GUEST_DIR] [COMMAND [ARG...]]
       %[1]s [OPTIONS] -c 'BASH SCRIPT' [ARG...]
       %[1]s [OPTIONS] --exec COMMAND [ARG...]

Start Debian Bash with the host home mounted at /home/user and, on
Windows, local drives at /mnt/c, /mnt/d, and so on.
With no command, Bash reads from the terminal or standard input.
A command that Debian does not have runs on the host, if the host has it.
--home DIR          Share another directory as the guest home.
--no-drives         Do not mount Windows drives.
--no-host-commands  Do not run the host's commands from Debian.
--network MODE      host (default), public-only or isolated. Only host shares localhost.
--cd DIR            Start in an absolute Linux directory.
--cpus N            Start the guest with N CPUs (MOLA_CPUS).
--memory SIZE       Start the guest with SIZE of memory, such as 8G (MOLA_MEMORY).
--disk SIZE         Let the disk grow to SIZE, such as 256G (MOLA_DISK).
--                  End launcher option processing.`

type options struct {
	home     string
	noDrives bool
	noHost   bool
	network  *roomette.NetworkPolicy
	dir      string
	cpus     int
	memory   int64
	disk     int64
	command  []string
}

func parse(args []string) (options, error) {
	var o options
	for len(args) > 0 {
		switch args[0] {
		case "--help", "-h":
			return o, errHelp
		case "--no-drives":
			o.noDrives = true
			args = args[1:]
		case "--no-host-commands":
			o.noHost = true
			args = args[1:]
		case "--network":
			if len(args) < 2 {
				return o, errors.New("--network needs host, public-only or isolated")
			}
			var policy roomette.NetworkPolicy
			switch args[1] {
			case "host":
				policy = roomette.NetworkDefault
			case "public-only":
				policy = roomette.NetworkPublicOnly
			case "isolated":
				policy = roomette.NetworkIsolated
			default:
				return o, fmt.Errorf("invalid --network %q, expected host, public-only or isolated", args[1])
			}
			o.network = &policy
			args = args[2:]
		case "--home", "--cd":
			if len(args) < 2 || args[1] == "" {
				return o, fmt.Errorf("%s needs a directory", args[0])
			}
			if args[0] == "--home" {
				o.home = args[1]
			} else {
				if !path.IsAbs(args[1]) {
					return o, errors.New("--cd needs an absolute Linux path")
				}
				o.dir = args[1]
			}
			args = args[2:]
		case "--cpus":
			if len(args) < 2 {
				return o, errors.New("--cpus needs a number of CPUs")
			}
			n, err := strconv.Atoi(args[1])
			if err != nil || n < 1 {
				return o, errors.New("--cpus needs a number of CPUs")
			}
			o.cpus = n
			args = args[2:]
		case "--memory", "--disk":
			if len(args) < 2 {
				return o, fmt.Errorf("%s needs a size such as 8G", args[0])
			}
			n, err := size.Parse(args[1])
			if err != nil || n == 0 {
				return o, fmt.Errorf("%s needs a size such as 8G", args[0])
			}
			if args[0] == "--memory" {
				o.memory = n
			} else {
				o.disk = n
			}
			args = args[2:]
		case "-c":
			if len(args) < 2 {
				return o, errors.New("-c needs a Bash command string")
			}
			o.command = append([]string{"/bin/bash"}, args...)
			return o, nil
		case "--":
			o.command = args[1:]
			return o, nil
		case "-e", "--exec":
			if len(args) < 2 {
				return o, fmt.Errorf("%s needs a command", args[0])
			}
			o.command = args[1:]
			return o, nil
		default:
			if len(args[0]) > 0 && args[0][0] == '-' {
				return o, fmt.Errorf("unknown option %q (see --help)", args[0])
			}
			o.command = args
			return o, nil
		}
	}
	return o, nil
}

var errHelp = errors.New("help")

// Command embeds the standalone shell's argument syntax in another CLI.
// Name appears in help, and Config supplies defaults for the session.
// The zero value uses the name "mola" and the process standard streams.
type Command struct {
	Name   string
	Config shell.Config
}

// Run parses shell arguments and returns the guest exit code or a launcher error.
// The caller owns signal handling and process exit.
func (c Command) Run(ctx context.Context, args []string) (int, error) {
	if c.Config.Stdin == nil {
		c.Config.Stdin = os.Stdin
	}
	if c.Config.Stdout == nil {
		c.Config.Stdout = os.Stdout
	}
	if c.Config.Stderr == nil {
		c.Config.Stderr = os.Stderr
	}
	o, err := parse(args)
	if errors.Is(err, errHelp) {
		if c.Name == "" {
			c.Name = "mola"
		}
		if _, err := fmt.Fprintf(c.Config.Stdout, usage+"\n", c.Name); err != nil {
			return 1, err
		}
		return 0, nil
	}
	if err != nil {
		return 2, err
	}
	if o.home != "" {
		c.Config.HomeDir = o.home
	}
	if o.noDrives {
		c.Config.DisableDrives = true
	}
	if o.noHost {
		c.Config.DisableHostCommands = true
	}
	if o.network != nil {
		c.Config.NetworkPolicy = *o.network
	}
	if o.dir != "" {
		c.Config.Dir = o.dir
	}
	if o.cpus != 0 {
		c.Config.CPUs = o.cpus
	}
	if o.memory != 0 {
		c.Config.Memory = o.memory
	}
	if o.disk != 0 {
		c.Config.DiskSize = o.disk
	}
	return shell.Run(ctx, c.Config, o.command...)
}
