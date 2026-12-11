package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/mola/internal/worker"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
)

func terminalSize(terminal *os.File) windowSize {
	cols, rows, err := term.GetSize(int(terminal.Fd()))
	if err != nil || cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	return windowSize{Rows: uint32(rows), Cols: uint32(cols)}
}

func updateTerminal(ctx context.Context, ch ssh.Channel, terminal *os.File, size windowSize) {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			next := terminalSize(terminal)
			if next != size {
				if _, err := ch.SendRequest("window-change", false, ssh.Marshal(next)); err != nil {
					return
				}
				size = next
			}
		}
	}
}

func runSession(parent context.Context, mode worker.Mode, settings guestSettings, cfg Config, command []string, terminal *os.File) (int, error) {
	if strings.IndexByte(cfg.Dir, 0) >= 0 {
		return 1, errors.New("guest working directory cannot contain NUL bytes")
	}
	request := sessionRequest{
		Guest: settings.identity(), Settings: settings, Dir: []byte(cfg.Dir), Term: os.Getenv("TERM"), Terminal: terminal != nil,
		Command: make([][]byte, len(command)), Env: sessionEnv(),
	}
	for i, arg := range command {
		if strings.IndexByte(arg, 0) >= 0 {
			return 1, errors.New("command arguments cannot contain NUL bytes")
		}
		request.Command[i] = []byte(arg)
	}
	client, err := connectWorker(parent, mode, cfg.StateDir, settings)
	if err != nil {
		if parent.Err() != nil {
			return 130, context.Cause(parent)
		}
		return 1, err
	}
	defer client.Close()
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()

	if terminal != nil {
		if request.Term == "" {
			request.Term = "xterm-256color"
		}
		request.Size = terminalSize(terminal)
		fd := int(cfg.Stdin.(*os.File).Fd())
		old, err := term.MakeRaw(fd)
		if err != nil {
			return 1, err
		}
		defer term.Restore(fd, old)
		restore, err := enableTerminalOutput(terminal)
		if err != nil {
			return 1, err
		}
		defer restore()
	}

	data, err := json.Marshal(request)
	if err != nil {
		return 1, err
	}
	ch, requests, err := client.OpenChannel(sessionChannel, nil)
	if err != nil {
		if parent.Err() != nil {
			return 130, context.Cause(parent)
		}
		return 1, fmt.Errorf("open %s session: %w", settings.system(), err)
	}
	defer ch.Close()
	if _, err := ch.Write(data); err != nil {
		if parent.Err() != nil {
			return 130, context.Cause(parent)
		}
		return 1, fmt.Errorf("send %s session request: %w", settings.system(), err)
	}

	var input, output sync.WaitGroup
	if terminal != nil {
		input.Go(func() { updateTerminal(ctx, ch, terminal, request.Size) })
	}
	input.Go(func() {
		var err error
		if f, ok := cfg.Stdin.(*os.File); ok {
			err = copyFileInput(ctx, ch, f)
		} else {
			err = copyInputBytes(ctx, ch, cfg.Stdin.Read)
		}
		if err != nil && ctx.Err() == nil {
			cancel(fmt.Errorf("read stdin: %w", err))
		}
		_ = ch.CloseWrite()
	})
	// An embedding caller may capture both streams in the same bytes.Buffer.
	if reflect.ValueOf(cfg.Stdout).Comparable() && cfg.Stdout == cfg.Stderr {
		w := &lockedWriter{w: cfg.Stdout}
		cfg.Stdout, cfg.Stderr = w, w
	}
	stream := func(w io.Writer, r io.Reader) {
		if _, err := io.Copy(w, r); err != nil {
			cancel(fmt.Errorf("stream guest output: %w", err))
		}
	}
	output.Go(func() { stream(cfg.Stdout, ch) })
	output.Go(func() { stream(cfg.Stderr, ch.Stderr()) })

	var res sessionResult
	reported := false
	for req := range requests {
		if req.Type == "mola-result" && json.Unmarshal(req.Payload, &res) == nil {
			reported = true
		}
	}
	output.Wait()
	cause := context.Cause(ctx)
	cancel(nil)
	client.Close()
	input.Wait()
	if parent.Err() != nil {
		return 130, context.Cause(parent)
	}
	if cause != nil {
		return 1, cause
	}
	if !reported {
		return 1, fmt.Errorf("%s guest disconnected before reporting an exit status", settings.system())
	}
	if res.Error != "" {
		return 1, errors.New(res.Error)
	}
	return res.Code, nil
}
