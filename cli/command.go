// Package cli embeds the mola command line in another Go application.
package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	gocli "github.com/adrianliechti/go-cli"
	"github.com/adrianliechti/mola/internal/size"
	"github.com/adrianliechti/mola/shell"
	"github.com/adrianliechti/roomette"
)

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
	var help strings.Builder
	command, err := c.parse(args, &help)
	if errors.Is(err, flag.ErrHelp) {
		if _, err := io.WriteString(c.Config.Stdout, help.String()); err != nil {
			return 1, err
		}
		return 0, nil
	}
	if err != nil {
		return 2, err
	}
	return shell.Run(ctx, c.Config, command...)
}

// Parse into Run's copy of the configuration. Unspecified settings, including
// those read from the environment by the shell, stay under the caller's control.
func (c *Command) parse(args []string, help io.Writer) ([]string, error) {
	name := cmp.Or(c.Name, "mola")
	app := gocli.Command{
		Name:   name,
		Writer: help,
		UsageText: fmt.Sprintf(`Usage: %[1]s [OPTIONS] [--] [COMMAND [ARG...]]
       %[1]s [OPTIONS] -c 'BASH SCRIPT' [ARG...]
       %[1]s [OPTIONS] --exec COMMAND [ARG...]`, name),
		Description: `Start Debian Bash with the host home mounted at /home/user and Windows drives at /mnt/c, /mnt/d, and so on.
With no command, Bash reads from the terminal or standard input. Commands missing in Debian can run on the host. Use -- to end launcher options.`,
		StrictFlagNames: true,
		StopOnNthArg:    new(1),
		Flags: []gocli.Flag{
			gocli.BoolFlag{Name: "no-drives", Usage: "Do not mount Windows drives"},
			gocli.BoolFlag{Name: "no-host-commands", Usage: "Do not run the host's commands from Debian"},
			gocli.StringFlag{Name: "c", StopParsing: true, Usage: "Run a Bash `SCRIPT` followed by its arguments"},
			gocli.StringFlag{Name: "exec", Aliases: []string{"e"}, StopParsing: true, Usage: "Run `COMMAND` directly with the remaining arguments"},
			gocli.FlagFunc(c.settings),
		},
	}
	cmd, err := app.Parse(args)
	if err != nil {
		return nil, err
	}
	// A false switch cannot turn on host access disabled by the embedder.
	c.Config.DisableDrives = c.Config.DisableDrives || cmd.Bool("no-drives")
	c.Config.DisableHostCommands = c.Config.DisableHostCommands || cmd.Bool("no-host-commands")
	switch {
	case cmd.IsSet("c"):
		return append([]string{"/bin/bash", "-c", cmd.String("c")}, cmd.Args()...), nil
	case cmd.IsSet("exec"):
		return append([]string{cmd.String("exec")}, cmd.Args()...), nil
	case cmd.ArgsLenAtDash() < 0 && cmd.Args().First() == "-":
		return nil, fmt.Errorf("%s: unknown option %q (see --help)", name, "-")
	default:
		return cmd.Args(), nil
	}
}

// Validate each occurrence, even if a later option overrides it.
func (c *Command) settings(fs *flag.FlagSet) {
	fs.Func("home", "Share `DIR` as the guest home", func(dir string) error {
		if dir == "" {
			return errors.New("expected a directory")
		}
		c.Config.HomeDir = dir
		return nil
	})
	fs.Func("cd", "Start in the absolute Linux directory `DIR`", func(dir string) error {
		if !path.IsAbs(dir) {
			return errors.New("expected an absolute Linux path")
		}
		c.Config.Dir = dir
		return nil
	})
	fs.Func("network", "Network `MODE` (host, public-only or isolated). Only host shares localhost", func(mode string) error {
		switch mode {
		case "host":
			c.Config.NetworkPolicy = roomette.NetworkDefault
		case "public-only":
			c.Config.NetworkPolicy = roomette.NetworkPublicOnly
		case "isolated":
			c.Config.NetworkPolicy = roomette.NetworkIsolated
		default:
			return errors.New("expected host, public-only or isolated")
		}
		return nil
	})
	fs.Func("cpus", "Start the guest with `N` CPUs (MOLA_CPUS)", func(value string) error {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			return errors.New("expected a positive number of CPUs")
		}
		c.Config.CPUs = n
		return nil
	})
	fs.Func("memory", "Start the guest with `SIZE` of memory, such as 8G (MOLA_MEMORY)", sizeFlag(&c.Config.Memory))
	fs.Func("disk", "Let the disk grow to `SIZE`, such as 256G (MOLA_DISK)", sizeFlag(&c.Config.DiskSize))
}

func sizeFlag(dst *int64) func(string) error {
	return func(value string) error {
		n, err := size.Parse(value)
		if err != nil || n == 0 {
			return errors.New("expected a size such as 8G")
		}
		*dst = n
		return nil
	}
}
