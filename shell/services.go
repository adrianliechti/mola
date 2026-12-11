package shell

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

type windowSize struct {
	Rows, Cols uint32
}

type sessionRequest struct {
	Guest [32]byte
	// Settings are those that Guest is the identity of, for the error
	// that says how they differ from the running guest's.
	Settings guestSettings
	Dir      []byte
	Term     string
	Terminal bool
	Size     windowSize
	Command  [][]byte
	// Env holds NAME=value settings from the host, such as LANG.
	Env []string
}

// config is the request as the Bash assignments that the guest's session
// script evaluates.
func (r sessionRequest) config() string {
	var config strings.Builder
	fmt.Fprintf(&config, "workdir=%s\nexport TERM=%s\n", quote(string(r.Dir)), quote(r.Term))
	for _, kv := range r.Env {
		// The guest evaluates the names, so only plain names pass.
		if name, value, ok := strings.Cut(kv, "="); ok && envName.MatchString(name) && !strings.ContainsRune(value, 0) {
			fmt.Fprintf(&config, "export %s=%s\n", name, quote(value))
		}
	}
	if r.Terminal {
		fmt.Fprintf(&config, "terminal=yes rows=%d cols=%d\n", r.Size.Rows, r.Size.Cols)
	} else {
		fmt.Fprintln(&config, "terminal=no")
	}
	config.WriteString("command=(")
	for _, arg := range r.Command {
		config.WriteByte(' ')
		config.WriteString(quote(string(arg)))
	}
	config.WriteString(" )\n")
	return config.String()
}

// session runs one command in the guest. The host opens the session's
// stream and names a port on it. The guest opens the command's input, output
// and error streams to that port, in that order. Then the stream carries the
// settings and the terminal's sizes to the guest, and the exit status back.
// Closing it ends the command.
func (g *guest) session(request sessionRequest, in io.Reader, ch ssh.Channel, requests <-chan *ssh.Request) (int, error) {
	ctx, cancel := context.WithCancel(g.ctx)
	defer cancel()
	sizes := make(chan windowSize, 1)
	go func() {
		for {
			select {
			case req, ok := <-requests:
				if !ok {
					cancel()
					return
				}
				var size windowSize
				if req.Type == "window-change" && ssh.Unmarshal(req.Payload, &size) == nil && size.Rows > 0 && size.Cols > 0 {
					// A terminal only needs the latest size while the guest boots.
					select {
					case <-sizes:
					default:
					}
					sizes <- size
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	select {
	case <-g.ready:
	case <-ctx.Done():
		return 1, context.Cause(ctx)
	}

	streams, err := g.sockets.Listen(0)
	if err != nil {
		return 1, err
	}
	defer streams.Close()
	control, err := g.sockets.Dial(ctx, guestSessionPort)
	if err != nil {
		return 1, fmt.Errorf("start %s session: %w", g.system, err)
	}
	defer control.Close()
	stop := context.AfterFunc(ctx, func() {
		streams.Close()
		control.Close()
	})
	defer stop()
	if _, err := fmt.Fprintln(control, streams.Port()); err != nil {
		return 1, fmt.Errorf("start %s session: %w", g.system, err)
	}

	// The guest reports once, when the command has exited or the session
	// could not start. A report before the streams are open is a failure,
	// so it also ends the wait for them.
	type result struct {
		code int
		err  error
	}
	status := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(control, 256)).ReadString('\n')
		streams.Close()
		line = strings.TrimSpace(line)
		message, failed := strings.CutPrefix(line, "error ")
		code, numErr := strconv.Atoi(line)
		switch {
		case err != nil:
			status <- result{err: fmt.Errorf("read %s session status: %w", g.system, err)}
		case failed:
			status <- result{err: fmt.Errorf("%s session setup failed %s", g.system, message)}
		case numErr != nil || code < 0 || code > 255:
			status <- result{err: fmt.Errorf("%s session setup failed", g.system)}
		default:
			status <- result{code: code}
		}
	}()
	var stdio [3]net.Conn
	for i := range stdio {
		c, err := streams.Accept()
		if err != nil {
			select {
			case r := <-status:
				if r.err != nil {
					err = r.err
				}
			case <-ctx.Done():
				err = context.Cause(ctx)
			}
			return 1, err
		}
		defer c.Close()
		stdio[i] = c
	}
	streams.Close()
	if _, err := io.WriteString(control, request.config()+"\x00"); err != nil {
		return 1, fmt.Errorf("start %s session: %w", g.system, err)
	}

	go func() {
		// The guest reads the end of the input when the stream closes.
		_, _ = io.Copy(stdio[0], in)
		stdio[0].Close()
	}()
	output := make(chan error, 2)
	go func() {
		_, err := io.Copy(ch, stdio[1])
		output <- err
	}()
	go func() {
		_, err := io.Copy(ch.Stderr(), stdio[2])
		output <- err
	}()
	if request.Terminal {
		go func() {
			for {
				select {
				case size := <-sizes:
					if _, err := fmt.Fprintf(control, "%d %d\n", size.Rows, size.Cols); err != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	var code int
	select {
	case r := <-status:
		if r.err != nil {
			return 1, r.err
		}
		code = r.code
	case <-ctx.Done():
		return 1, context.Cause(ctx)
	}
	// The command's processes are gone, and what they wrote follows.
	for range 2 {
		select {
		case err := <-output:
			if err != nil {
				return 1, err
			}
		case <-ctx.Done():
			return 1, context.Cause(ctx)
		}
	}
	return code, nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}
