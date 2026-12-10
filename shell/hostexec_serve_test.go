package shell

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
)

// The host's side of mola host, on each system without a guest: the tests
// open the streams to the host's port as the guest's script does, and the
// host program is this test program (hostProgram).

// hostServer serves host commands on a loopback port, as the guest's vsock
// port is served. Its context ends with the test, or with stop, and stop
// returns once every command has ended.
type hostServer struct {
	addr   string
	mounts []hostfs.Mount
	stop   func()
}

func startHostServer(t *testing.T) *hostServer {
	t.Helper()
	base := t.TempDir()
	home, drive := filepath.Join(base, "home"), filepath.Join(base, "drive")
	for _, dir := range []string{filepath.Join(home, "sub dir"), drive} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mounts := []hostfs.Mount{{Guest: hostfs.Mountpoint, Host: home}, {Guest: "/mnt/d", Host: drive}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		serveHostCommands(ctx, ln, mounts)
		close(done)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Error("the host still runs commands 30 s after the guest stopped")
		}
	}
	t.Cleanup(stop)
	return &hostServer{addr: ln.Addr().String(), mounts: mounts, stop: stop}
}

// hostProgramPath is this test program, which runs as the host program
// with hostProgramEnv in the request's environment.
func hostProgramPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// hostProgramRequest is a request for the host program in a pipeline,
// without a terminal.
func hostProgramRequest(t *testing.T, dir string, args ...string) hostRequest {
	return hostRequest{Dir: dir, Env: []string{hostProgramEnv + "=1"}, Args: append([]string{hostProgramPath(t)}, args...)}
}

// encodeHostRequest is a request as the guest's mola host writes it: each
// field ends in a NUL byte.
func encodeHostRequest(req hostRequest) []byte {
	var b bytes.Buffer
	field := func(s string) {
		b.WriteString(s)
		b.WriteByte(0)
	}
	terminal := "no"
	if req.Terminal {
		terminal = "yes"
	}
	field("1")
	field(req.Dir)
	field(terminal)
	field(strconv.Itoa(int(req.Rows)))
	field(strconv.Itoa(int(req.Cols)))
	field(req.Term)
	field(strconv.Itoa(len(req.Env)))
	for _, e := range req.Env {
		field(e)
	}
	field(strconv.Itoa(len(req.Args)))
	for _, a := range req.Args {
		field(a)
	}
	return b.Bytes()
}

// openHostStream opens a stream of a command and names it.
func (s *hostServer) openHostStream(t *testing.T, token, name string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", s.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(2 * time.Minute))
	if _, err := fmt.Fprintf(c, "%s %s\n", token, name); err != nil {
		t.Fatal(err)
	}
	return c
}

// hostCall is a command for the host, as the guest's command has it.
type hostCall struct {
	t                     *testing.T
	control, in, out, err net.Conn
	replies               *bufio.Reader
	reply                 string // how the program runs: pipes or tty, missing, or an error
}

// call sends a request on four new streams and reads the reply.
func (s *hostServer) call(t *testing.T, req hostRequest) *hostCall {
	t.Helper()
	token := rand.Text()
	c := &hostCall{t: t}
	c.control = s.openHostStream(t, token, "control")
	c.in = s.openHostStream(t, token, "in")
	c.out = s.openHostStream(t, token, "out")
	c.err = s.openHostStream(t, token, "err")
	return c.send(req)
}

func (c *hostCall) send(req hostRequest) *hostCall {
	c.t.Helper()
	if _, err := c.control.Write(encodeHostRequest(req)); err != nil {
		c.t.Fatal(err)
	}
	c.replies = bufio.NewReader(c.control)
	reply, err := c.replies.ReadString('\n')
	if err != nil {
		c.t.Fatalf("reply to %q: %q, %v", req.Args, reply, err)
	}
	c.reply = strings.TrimSuffix(reply, "\n")
	return c
}

// finish sends input and its end, and returns the program's output, error
// and exit status.
func (c *hostCall) finish(input string) (stdout, stderr string, status int) {
	c.t.Helper()
	go func() {
		io.WriteString(c.in, input)
		c.in.Close()
	}()
	errs := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(c.err)
		errs <- string(b)
	}()
	out, _ := io.ReadAll(c.out)
	return string(out), <-errs, c.exit()
}

// exit reads the exit status that the host reports.
func (c *hostCall) exit() int {
	c.t.Helper()
	for {
		line, err := c.replies.ReadString('\n')
		if err != nil {
			c.t.Fatalf("no exit status: %q, %v", line, err)
		}
		if code, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "exit "); ok {
			n, err := strconv.Atoi(code)
			if err != nil {
				c.t.Fatalf("exit status %q", line)
			}
			return n
		}
	}
}

// expect reads the program's output until it ends in want.
func (c *hostCall) expect(r *bufio.Reader, want string) {
	c.t.Helper()
	var b strings.Builder
	for !strings.HasSuffix(b.String(), want) {
		v, err := r.ReadByte()
		if err != nil {
			c.t.Fatalf("waiting for %q: %v; output %q", want, err, b.String())
		}
		b.WriteByte(v)
	}
}

// A host program has the guest command's arguments, input, output, error
// and exit status. Arguments arrive as they were, whatever the host's
// command line makes of quotes, backslashes and spaces.
func TestHostCommandPipes(t *testing.T) {
	s := startHostServer(t)
	args := []string{"", "two words", `a "quoted" word`, `back\slash`, `trailing\`, `C:\Program Files\`, `\\server\share`,
		"Grüezi 世界", "$HOME", "%PATH%", "*", "a;b&c|d", "-flag=x y", "'single'", "new\nline", "tab\there"}
	stdout, stderr, status := s.call(t, hostProgramRequest(t, "/home/user", append([]string{"args"}, args...)...)).finish("")
	var want strings.Builder
	for _, arg := range args {
		fmt.Fprintf(&want, "%q\n", arg)
	}
	if stdout != want.String() || stderr != "the host program's error\n" || status != 7 {
		t.Errorf("args: exit %d\nstdout %q\n  want %q\nstderr %q", status, stdout, want.String(), stderr)
	}

	// The end of the guest's input is the program's, also after much of it.
	input := strings.Repeat("0123456789abcdef", 1<<18)
	if stdout, _, status := s.call(t, hostProgramRequest(t, "/home/user", "cat")).finish(input); stdout != input || status != 0 {
		t.Errorf("cat: exit %d, %d bytes of %d", status, len(stdout), len(input))
	}
	if stdout, _, status := s.call(t, hostProgramRequest(t, "/home/user", "count")).finish(input); stdout != fmt.Sprintf("read %d\n", len(input)) || status != 0 {
		t.Errorf("count: exit %d, %q", status, stdout)
	}
	if stdout, _, status := s.call(t, hostProgramRequest(t, "/home/user", "write", "5000000")).finish(""); len(stdout) != 5000000 || status != 0 {
		t.Errorf("write: exit %d, %d bytes", status, len(stdout))
	}
	// A program that does not read its input ends all the same.
	if _, _, status := s.call(t, hostProgramRequest(t, "/home/user", "exit", "0")).finish(input); status != 0 {
		t.Errorf("exit 0 with unread input: exit %d", status)
	}
}

// An exit status is the guest's: 0 to 255, and not 0 for a program that
// failed. Windows' codes are 32 bits, and a signal's is 128 and its number,
// as a shell has it.
func TestHostCommandStatus(t *testing.T) {
	s := startHostServer(t)
	for code, want := range map[int]int{0: 0, 1: 1, 42: 42, 255: 255, -1: 255, 0xC000013A: 0x3A} {
		if _, _, status := s.call(t, hostProgramRequest(t, "/home/user", "exit", strconv.Itoa(code))).finish(""); status != want {
			t.Errorf("exit %d: status %d, want %d", code, status, want)
		}
	}
	if runtime.GOOS != "windows" {
		if _, _, status := s.call(t, hostProgramRequest(t, "/home/user", "kill")).finish(""); status != 128+9 {
			t.Errorf("killed: status %d, want %d", status, 128+9)
		}
	}
}

// The program starts in the host's directory for the guest's: in the home
// or a drive, or in the home where the host has no such directory.
func TestHostCommandDirectory(t *testing.T) {
	s := startHostServer(t)
	home, drive := s.mounts[0].Host, s.mounts[1].Host
	for guest, want := range map[string]string{
		"/home/user":                         home,
		"/home/user/sub dir":                 filepath.Join(home, "sub dir"),
		"/home/user/sub dir/../":             home,
		"/mnt/d":                             drive,
		"/home/user/missing":                 home,
		"/tmp":                               home,
		"/home/user/../../etc":               home,
		"/mnt/d/" + strings.Repeat("x", 300): home,
	} {
		stdout, stderr, status := s.call(t, hostProgramRequest(t, guest, "pwd")).finish("")
		got, err := os.Stat(strings.TrimSpace(stdout))
		wantInfo, _ := os.Stat(want)
		if status != 0 || err != nil || !os.SameFile(got, wantInfo) {
			t.Errorf("in %s: %q (%v), exit %d, %q; want %s", guest, stdout, err, status, stderr, want)
		}
	}
}

// The program has the host's environment and the variables that the guest
// named in MOLAENV, with the host's paths where asked.
func TestHostCommandEnvironment(t *testing.T) {
	s := startHostServer(t)
	home := s.mounts[0].Host
	t.Setenv("MOLA_TEST_FROM_HOST", "host's")
	t.Setenv("MOLA_TEST_REPLACED", "host's")
	req := hostProgramRequest(t, "/home/user", "env", "MOLA_TEST_FROM_HOST", "MOLA_TEST_REPLACED", "PLAIN", "DIR", "LIST", "OUTSIDE", "GUEST_ONLY")
	req.Env = append(req.Env, "MOLA_TEST_REPLACED=guest's", "PLAIN=/home/user/x", "DIR/p=/home/user/sub dir", "LIST/l=/home/user:/mnt/d/bin:/usr/bin",
		"OUTSIDE/p=/etc/hosts", "GUEST_ONLY/u=x")
	stdout, stderr, status := s.call(t, req).finish("")
	sep := string(os.PathListSeparator)
	want := "MOLA_TEST_FROM_HOST=host's\nMOLA_TEST_REPLACED=guest's\nPLAIN=/home/user/x\n" +
		"DIR=" + filepath.Join(home, "sub dir") + "\n" +
		"LIST=" + home + sep + filepath.Join(s.mounts[1].Host, "bin") + sep + "/usr/bin\n" +
		"OUTSIDE=/etc/hosts\nGUEST_ONLY unset\n"
	if stdout != want || status != 0 {
		t.Errorf("environment: exit %d, %q\n got %q\nwant %q", status, stderr, stdout, want)
	}
}

// What the host does not have, and what it is not asked properly, it does
// not run.
func TestHostCommandRefused(t *testing.T) {
	s := startHostServer(t)
	for _, name := range []string{"mola-no-such-command", "./relative", "dir/name", `dir\name`, filepath.Join(t.TempDir(), "missing")} {
		c := s.call(t, hostRequest{Dir: "/home/user", Args: []string{name}})
		if c.reply != "missing" {
			t.Errorf("%s: reply %q", name, c.reply)
		}
		// The host closes the command's streams.
		if b, err := io.ReadAll(c.out); len(b) != 0 || err != nil {
			t.Errorf("%s: output %q, %v", name, b, err)
		}
	}
	c := s.call(t, hostRequest{})
	if c.reply != "error invalid request" {
		t.Errorf("a request without a command: %q", c.reply)
	}
	// A request of another version is refused too.
	token := rand.Text()
	control := s.openHostStream(t, token, "control")
	for _, name := range []string{"in", "out", "err"} {
		s.openHostStream(t, token, name)
	}
	control.Write([]byte("2\x00/\x00no\x000\x000\x00\x000\x001\x00ls\x00"))
	if reply, _ := bufio.NewReader(control).ReadString('\n'); reply != "error invalid request\n" {
		t.Errorf("another version: %q", reply)
	}
}

// The streams of a command name it, and may come in any order, and
// mixed with other commands' streams. A stream that a command has already
// is not its, and neither is one of no kind.
func TestHostCommandStreams(t *testing.T) {
	s := startHostServer(t)
	a, b := &hostCall{t: t}, &hostCall{t: t}
	ta, tb := rand.Text(), rand.Text()
	b.err = s.openHostStream(t, tb, "err")
	a.out = s.openHostStream(t, ta, "out")
	// Of two streams that name the same, the host keeps the one that it
	// read first, and closes the other.
	b.control = oneOf(t, s.openHostStream(t, tb, "control"), s.openHostStream(t, tb, "control"))
	unknown := s.openHostStream(t, ta, "stdin")
	a.control = s.openHostStream(t, ta, "control")
	b.in = s.openHostStream(t, tb, "in")
	a.err = s.openHostStream(t, ta, "err")
	b.out = s.openHostStream(t, tb, "out")
	if n, err := unknown.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Errorf("a stream of no kind: %d, %v", n, err)
	}
	a.in = s.openHostStream(t, ta, "in")
	a.send(hostProgramRequest(t, "/home/user", "args", "first"))
	b.send(hostProgramRequest(t, "/home/user", "args", "second"))
	for c, want := range map[*hostCall]string{a: "\"first\"\n", b: "\"second\"\n"} {
		if stdout, _, status := c.finish(""); stdout != want || status != 7 || c.reply != "pipes" {
			t.Errorf("%s: %q, exit %d, reply %q", want, stdout, status, c.reply)
		}
	}
}

// oneOf returns the stream of two that the host keeps open, once it has
// closed the other.
func oneOf(t *testing.T, first, second net.Conn) net.Conn {
	t.Helper()
	closed := make(chan net.Conn, 2)
	for _, c := range []net.Conn{first, second} {
		go func() {
			if n, err := c.Read(make([]byte, 1)); n == 0 && !errors.Is(err, os.ErrDeadlineExceeded) {
				closed <- c
			}
		}()
	}
	var kept net.Conn
	select {
	case c := <-closed:
		kept = first
		if c == first {
			kept = second
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the host kept both streams of the same name")
	}
	// The read of the kept stream ends without a byte, and it reads on as
	// before.
	_ = kept.SetReadDeadline(time.Now())
	time.Sleep(10 * time.Millisecond)
	_ = kept.SetReadDeadline(time.Now().Add(2 * time.Minute))
	return kept
}

// A program found on the host's PATH runs by its name: on Windows also
// without its extension, and a batch file too.
func TestHostCommandLookup(t *testing.T) {
	s := startHostServer(t)
	dir := t.TempDir()
	exe := hostProgramPath(t)
	tool := filepath.Join(dir, "mola-test-tool")
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	// Windows does not delete a name of a program that runs: a copy is
	// deleted with the test's directory.
	if runtime.GOOS == "windows" || os.Link(exe, tool) != nil {
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tool, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	script, content := filepath.Join(dir, "mola-test-script"), "#!/bin/sh\necho \"script $1\"\nexit 5\n"
	if runtime.GOOS == "windows" {
		script, content = script+".cmd", "@echo off\r\necho script %~1\r\nexit /b 5\r\n"
	}
	if err := os.WriteFile(script, []byte(content), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	stdout, _, status := s.call(t, hostRequest{Dir: "/home/user", Env: []string{hostProgramEnv + "=1"}, Args: []string{"mola-test-tool", "args", "by name"}}).finish("")
	if stdout != "\"by name\"\n" || status != 7 {
		t.Errorf("mola-test-tool: %q, exit %d", stdout, status)
	}
	stdout, stderr, status := s.call(t, hostRequest{Dir: "/home/user", Args: []string{"mola-test-script", "two words"}}).finish("")
	if strings.TrimRight(stdout, "\r\n") != "script two words" || status != 5 {
		t.Errorf("mola-test-script: %q, %q, exit %d", stdout, stderr, status)
	}
	// Only a name or an absolute path names a program of the host's.
	if c := s.call(t, hostRequest{Dir: "/home/user", Args: []string{"./mola-test-tool"}}); c.reply != "missing" {
		t.Errorf("./mola-test-tool: %q", c.reply)
	}
}

// When the guest's command is gone, its program is asked to end, and made
// to where it does not. Windows has no request to end for a program without
// a console: it is made to at once.
func TestHostCommandGone(t *testing.T) {
	s := startHostServer(t)
	c := s.call(t, hostProgramRequest(t, "/home/user/sub dir", "wait"))
	out := bufio.NewReader(c.out)
	c.expect(out, "WAITING\n")
	c.control.Close()
	start := time.Now()
	if rest, err := io.ReadAll(out); err != nil || len(rest) != 0 {
		t.Errorf("after the command: %q, %v", rest, err)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Errorf("the program ended %v after its command", elapsed)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(s.mounts[0].Host, "sub dir", "asked to end")); err != nil {
			t.Errorf("the program was not asked to end: %v", err)
		}
	}
}

// When the guest stops, its commands' programs end.
func TestHostCommandShutdown(t *testing.T) {
	s := startHostServer(t)
	c := s.call(t, hostProgramRequest(t, "/home/user", "wait"))
	out := bufio.NewReader(c.out)
	c.expect(out, "WAITING\n")
	s.stop()
	if rest, err := io.ReadAll(out); err != nil || len(rest) != 0 {
		t.Errorf("after the guest stopped: %q, %v", rest, err)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(filepath.Join(s.mounts[0].Host, "asked to end")); err != nil {
			t.Errorf("the program was not asked to end: %v", err)
		}
	}
}

// A program that a host program started may hold its output after it
// exits: the exit is reported all the same, and the output ends soon.
func TestHostCommandOrphan(t *testing.T) {
	s := startHostServer(t)
	c := s.call(t, hostProgramRequest(t, "/home/user", "orphan"))
	exited := make(chan int, 1)
	go func() { exited <- c.exit() }()
	select {
	case status := <-exited:
		if status != 3 {
			t.Errorf("exit %d, want 3", status)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no exit status while a program that it started runs")
	}
	if out, err := io.ReadAll(c.out); string(out) != "STARTED\n" || err != nil {
		t.Errorf("output %q, %v", out, err)
	}
}

// A host program gets the guest terminal's size, resize events, raw keys
// and interrupts. ConPTY may paint with cursor movements or omit a final
// newline, so match visible text independently of the line ending.
func TestHostCommandTerminal(t *testing.T) {
	s := startHostServer(t)
	tty := func(args ...string) (*hostCall, *bufio.Reader) {
		t.Helper()
		req := hostProgramRequest(t, "/home/user", args...)
		req.Terminal, req.Rows, req.Cols, req.Term = true, 30, 90, "xterm-mola"
		c := s.call(t, req)
		return c, bufio.NewReader(c.out)
	}
	c, out := tty("terminal")
	if c.reply != "tty" {
		t.Fatalf("reply %q, want tty", c.reply)
	}
	c.expect(out, "terminal 30 90 TERM=xterm-mola")
	if status := c.exit(); status != 0 {
		t.Errorf("terminal: exit %d", status)
	}

	c, _ = tty("args", `two "words"\`, "Grüezi")
	stdout, stderr, status := c.finish("")
	for _, want := range []string{strconv.Quote(`two "words"\`), "Grüezi", "the host program's error"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("terminal output %q lacks %q", stdout, want)
		}
	}
	if stderr != "" || status != 7 {
		t.Errorf("terminal args: stderr %q, exit %d", stderr, status)
	}

	c, out = tty("resize")
	c.expect(out, "READY")
	fmt.Fprintf(c.control, "size %d %d\n", 42, 110)
	c.expect(out, "NOW terminal 42 110")
	if status := c.exit(); status != 0 {
		t.Errorf("resize: exit %d", status)
	}

	c, out = tty("key")
	c.expect(out, "PRESS")
	c.in.Write([]byte("k"))
	c.expect(out, "KEY \"k\"")
	if status := c.exit(); status != 0 {
		t.Errorf("key: exit %d", status)
	}

	c, out = tty("sleep")
	c.expect(out, "SLEEPING")
	c.in.Write([]byte{3})
	if status := c.exit(); status != 128+2 {
		t.Errorf("Ctrl-C: exit %d, want %d", status, 128+2)
	}

	c, out = tty("sleep")
	c.expect(out, "SLEEPING")
	c.control.Close()
	if _, err := io.Copy(io.Discard, out); err != nil {
		t.Fatalf("terminal after disconnect: %v", err)
	}
}
