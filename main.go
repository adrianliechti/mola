package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/adrianliechti/mola/cli"
	"github.com/adrianliechti/mola/internal/worker"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	args := os.Args[1:]
	mode := worker.Subprocess
	if len(args) > 0 && args[0] == worker.Argument {
		mode, args = worker.Serve, args[1:]
	}
	code, err := (cli.Command{}).Run(worker.WithMode(ctx, mode), args)
	stop()
	if err != nil && code == 2 {
		fmt.Fprintln(os.Stderr, err) // argument errors include the command name
	} else if err != nil {
		fmt.Fprintln(os.Stderr, "mola:", err)
	}
	os.Exit(code)
}
