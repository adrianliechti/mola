package shell

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
)

// A command that Debian does not have may be the host's: Bash in the guest
// hands it to mola host (command_not_found_handle), which asks the host to
// run it. The host program has the host's environment and the host's path
// of the guest's directory, and its input, output, error and exit status
// are those of the guest's command, so that pipes and redirections of the
// guest's shell work with it. WSL runs Windows programs the same way.
//
//go:embed guest-host.sh
var hostCommandScript []byte

// The guest opens four streams to the host's port for a command, and names
// each in its first line: a token of the command, and what the stream is.
// The control stream carries the request, then the terminal's sizes, and
// back how the program runs and its exit status. Closing it ends the
// program.
const (
	hostControl = iota
	hostInput
	hostOutput
	hostError
	hostStreamCount
)

var hostStreamNames = map[string]int{"control": hostControl, "in": hostInput, "out": hostOutput, "err": hostError}

// hostCommandGrace is what a host program gets to end by itself when the
// guest's command is gone, and what its output gets to end when it has
// exited: a program that it started may still hold the streams.
const hostCommandGrace = time.Second

// hostRequest is one command for the host.
type hostRequest struct {
	Dir      string // the guest's working directory
	Terminal bool   // the guest's command has a terminal for all three streams
	Rows     uint16
	Cols     uint16
	Term     string
	// Env is MOLAENV's variables as the guest has them, each NAME=value
	// or NAME/flags=value.
	Env  []string
	Args []string
}

// fields reads a request of the guest's: fields that each end in a NUL
// byte.
type fields struct {
	r    *bufio.Reader
	size int
}

var errRequest = errors.New("invalid request")

func (f *fields) text() (string, error) {
	const limit = 4 << 20
	s, err := f.r.ReadString(0)
	if f.size += len(s); err != nil || f.size > limit {
		return "", errRequest
	}
	return s[:len(s)-1], nil
}

func (f *fields) number(max int) (int, error) {
	s, err := f.text()
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > max {
		return 0, errRequest
	}
	return n, nil
}

// list reads a count and as many fields.
func (f *fields) list() ([]string, error) {
	n, err := f.number(1 << 16)
	if err != nil {
		return nil, err
	}
	l := make([]string, n)
	for i := range l {
		if l[i], err = f.text(); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// readHostRequest reads a command for the host.
func readHostRequest(r *bufio.Reader) (hostRequest, error) {
	f := fields{r: r}
	var req hostRequest
	version, err := f.text()
	if err != nil || version != "1" {
		return req, errRequest
	}
	if req.Dir, err = f.text(); err != nil {
		return req, err
	}
	terminal, err := f.text()
	if err != nil {
		return req, err
	}
	req.Terminal = terminal == "yes"
	rows, err := f.number(1<<16 - 1)
	if err != nil {
		return req, err
	}
	cols, err := f.number(1<<16 - 1)
	if err != nil {
		return req, err
	}
	req.Rows, req.Cols = uint16(rows), uint16(cols)
	if req.Term, err = f.text(); err != nil {
		return req, err
	}
	if req.Env, err = f.list(); err != nil {
		return req, err
	}
	if req.Args, err = f.list(); err != nil {
		return req, err
	}
	if len(req.Args) == 0 {
		return req, errRequest
	}
	return req, nil
}

// lookHostCommand finds a command on the host's PATH, as the host's shell
// would. A path names a host program only when it is absolute.
func lookHostCommand(name string) (string, error) {
	if strings.ContainsAny(name, `/\`) && !filepath.IsAbs(name) {
		return "", exec.ErrNotFound
	}
	return exec.LookPath(name)
}

// hostDir is the host's path of a guest directory, or the shared home for
// one that the host does not have.
func hostDir(mounts []hostfs.Mount, dir string) string {
	if host, ok := hostfs.HostPath(mounts, dir); ok {
		if info, err := os.Stat(host); err == nil && info.IsDir() {
			return host
		}
	}
	if len(mounts) > 0 {
		return mounts[0].Host
	}
	return ""
}

// hostCommandEnv is the environment of a host program: the host's own, the
// terminal's kind for a program with one, and the variables that the guest
// named in MOLAENV, which has WSLENV's syntax: names separated by colons,
// each with flags after a slash. With p the value is a path, and with l a
// list of paths, which are the host's paths of the guest's where the host
// has them. A variable with u is for the other direction and is left out.
func hostCommandEnv(environ []string, req hostRequest, terminal bool, mounts []hostfs.Mount) []string {
	env := append([]string(nil), environ...)
	if terminal && req.Term != "" {
		env = append(env, "TERM="+req.Term)
	}
	translate := func(p string) string {
		if host, ok := hostfs.HostPath(mounts, p); ok && strings.HasPrefix(p, "/") {
			return host
		}
		return p
	}
	for _, entry := range req.Env {
		spec, value, ok := strings.Cut(entry, "=")
		name, flags, _ := strings.Cut(spec, "/")
		if !ok || !envName.MatchString(name) || strings.Contains(flags, "u") {
			continue
		}
		switch {
		case strings.Contains(flags, "l"):
			paths := strings.Split(value, ":")
			for i, p := range paths {
				paths[i] = translate(p)
			}
			value = strings.Join(paths, string(os.PathListSeparator))
		case strings.Contains(flags, "p"):
			value = translate(value)
		}
		env = append(env, name+"="+value)
	}
	return env
}

// exitStatus is a host program's exit status as a guest command's: 0 to
// 255, and not 0 for a program that failed.
func exitStatus(code int) int {
	if code < 0 || code > 255 {
		if code &= 0xff; code == 0 {
			code = 1
		}
	}
	return code
}

// serveHostCommands runs the host commands that the guest asks for until
// ctx ends.
func serveHostCommands(ctx context.Context, ln net.Listener, mounts []hostfs.Mount) {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	var commands sync.WaitGroup
	defer commands.Wait()
	var mu sync.Mutex
	pending := map[string]*[hostStreamCount]net.Conn{}
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		commands.Go(func() {
			_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
			token, stream, err := readHostStream(c)
			if err != nil {
				c.Close()
				return
			}
			_ = c.SetReadDeadline(time.Time{})
			mu.Lock()
			streams := pending[token]
			if streams == nil {
				streams = new([hostStreamCount]net.Conn)
				pending[token] = streams
				// A command whose streams do not all come is none.
				time.AfterFunc(10*time.Second, func() {
					mu.Lock()
					defer mu.Unlock()
					if pending[token] == streams {
						delete(pending, token)
						for _, c := range streams {
							if c != nil {
								c.Close()
							}
						}
					}
				})
			}
			if streams[stream] != nil {
				mu.Unlock()
				c.Close()
				return
			}
			streams[stream] = c
			for _, c := range streams {
				if c == nil {
					mu.Unlock()
					return
				}
			}
			delete(pending, token)
			mu.Unlock()
			runHostCommand(ctx, *streams, mounts)
		})
	}
}

// readHostStream reads the line that names a stream, and no byte after it.
func readHostStream(c net.Conn) (token string, stream int, err error) {
	var line []byte
	for b := make([]byte, 1); ; {
		if _, err := io.ReadFull(c, b); err != nil {
			return "", 0, err
		}
		if b[0] == '\n' {
			break
		}
		if line = append(line, b[0]); len(line) > 128 {
			return "", 0, errors.New("invalid stream")
		}
	}
	token, name, _ := strings.Cut(string(line), " ")
	stream, ok := hostStreamNames[name]
	if !ok || token == "" {
		return "", 0, errors.New("invalid stream")
	}
	return token, stream, nil
}

// hostTerminal is a terminal of the host's, with a program on it.
type hostTerminal interface {
	io.ReadWriteCloser
	Resize(rows, cols uint16)
	wait(*exec.Cmd) int
}

// runHostCommand runs one command and closes its streams.
func runHostCommand(ctx context.Context, streams [hostStreamCount]net.Conn, mounts []hostfs.Mount) {
	defer func() {
		for _, c := range streams {
			c.Close()
		}
	}()
	control := streams[hostControl]
	requests := bufio.NewReader(control)
	req, err := readHostRequest(requests)
	if err != nil {
		fmt.Fprintf(control, "error %v\n", err)
		return
	}
	path, err := lookHostCommand(req.Args[0])
	if err != nil {
		fmt.Fprintln(control, "missing")
		return
	}
	cmd := exec.Command(path, req.Args[1:]...)
	cmd.Dir = hostDir(mounts, req.Dir)

	// A program with a terminal in the guest has one on the host, where
	// the host can make one.
	var terminal hostTerminal
	if req.Terminal {
		cmd.Env = hostCommandEnv(os.Environ(), req, true, mounts)
		terminal, err = startHostTerminal(cmd, req.Rows, req.Cols)
		if err != nil && !errors.Is(err, errors.ErrUnsupported) {
			fmt.Fprintf(control, "error %s\n", oneLine(err))
			return
		}
	}
	output := make(chan struct{})
	if terminal != nil {
		defer terminal.Close()
		go func() { _, _ = io.Copy(terminal, streams[hostInput]) }()
		go func() {
			_, _ = io.Copy(streams[hostOutput], terminal)
			close(output)
		}()
		fmt.Fprintln(control, "tty")
	} else {
		cmd.Env = hostCommandEnv(os.Environ(), req, false, mounts)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			fmt.Fprintf(control, "error %s\n", oneLine(err))
			return
		}
		// The program's output is copied until it ends, or for a while
		// after the program has exited.
		cmd.Stdout, cmd.Stderr = streams[hostOutput], streams[hostError]
		cmd.WaitDelay = hostCommandGrace
		prepareHostCommand(cmd)
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(control, "error %s\n", oneLine(err))
			return
		}
		go func() {
			// The end of the guest's input is the program's.
			_, _ = io.Copy(stdin, streams[hostInput])
			stdin.Close()
		}()
		close(output)
		fmt.Fprintln(control, "pipes")
	}

	// The guest's command sends the terminal's sizes, and is gone when its
	// stream ends.
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		for {
			line, err := requests.ReadString('\n')
			if err != nil {
				return
			}
			var rows, cols uint16
			if _, err := fmt.Sscanf(line, "size %d %d\n", &rows, &cols); err == nil && terminal != nil {
				terminal.Resize(rows, cols)
			}
		}
	}()
	exited := make(chan struct{})
	var status int
	go func() {
		if terminal != nil {
			status = terminal.wait(cmd)
		} else {
			_ = cmd.Wait()
			status = hostExitCode(cmd.ProcessState)
		}
		close(exited)
	}()
	select {
	case <-exited:
	case <-gone:
		endHostCommand(cmd, terminal, exited)
	case <-ctx.Done():
		endHostCommand(cmd, terminal, exited)
	}
	// What the program wrote to its terminal follows it.
	select {
	case <-output:
	case <-time.After(hostCommandGrace):
	}
	streams[hostOutput].Close()
	streams[hostError].Close()
	fmt.Fprintf(control, "exit %d\n", exitStatus(status))
}

// endHostCommand ends a program whose guest command is gone: it is asked
// to, and then made to.
func endHostCommand(cmd *exec.Cmd, terminal hostTerminal, exited <-chan struct{}) {
	if terminal != nil {
		// The program's terminal hangs up.
		terminal.Close()
	}
	interruptHostCommand(cmd)
	select {
	case <-exited:
		return
	case <-time.After(hostCommandGrace):
	}
	killHostCommand(cmd)
	<-exited
}

func oneLine(err error) string { return strings.ReplaceAll(err.Error(), "\n", " ") }
