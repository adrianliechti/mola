// Package cli embeds the mola command line in another Go application.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"

	"github.com/adrianliechti/mola/shell"
	"github.com/sirupsen/logrus"
)

// QuietLogs discards output from the process-wide standard Logrus logger used
// by the virtual network. Call it once at application startup. Guest stdout,
// guest stderr, and errors returned by Command.Run use separate channels.
func QuietLogs() {
	logrus.SetOutput(io.Discard)
}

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
--cd DIR            Start in an absolute Linux directory.
--                  End launcher option processing.`

type options struct {
	home     string
	noDrives bool
	noHost   bool
	dir      string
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
	if o.dir != "" {
		c.Config.Dir = o.dir
	}
	return shell.Run(ctx, c.Config, o.command...)
}
