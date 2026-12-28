package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/term"
)

func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == hostToolName {
		hostToolMain()
	}
	if os.Getenv("MOLA_TEST_CLI") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

// hostToolName is a command that only the host has in these tests: this
// test program under another name, in a directory of the host's PATH.
const hostToolName = "mola-test-tool"

// hostTool returns PATH with the directory of the host's tool first.
func hostTool(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	tool := filepath.Join(dir, hostToolName)
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	if os.Link(exe, tool) != nil {
		data, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tool, data, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return "PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")
}

// hostToolMain is the host's tool: it tells what it was given, does what
// its first argument names, and exits with 7.
func hostToolMain() {
	if len(os.Args) == 3 && os.Args[1] == "write" {
		// Much output, and nothing else.
		n, _ := strconv.Atoi(os.Args[2])
		os.Stdout.Write(bytes.Repeat([]byte{'x'}, n))
		os.Exit(0)
	}
	dir, _ := os.Getwd()
	fmt.Printf("tool in %s with %q\n", dir, os.Args[1:])
	stdin, stdout := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	size := func() string {
		if !term.IsTerminal(stdin) || !term.IsTerminal(stdout) {
			return "no terminal"
		}
		cols, rows, _ := term.GetSize(stdout)
		return fmt.Sprintf("terminal %d %d", rows, cols)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "stdin":
			data, _ := io.ReadAll(os.Stdin)
			fmt.Printf("input %q\n", data)
		case "env":
			for _, name := range os.Args[2:] {
				fmt.Printf("%s=%s\n", name, os.Getenv(name))
			}
		case "terminal":
			fmt.Println(size(), "TERM="+os.Getenv("TERM"))
		case "resize":
			fmt.Println("READY")
			for until := time.Now().Add(30 * time.Second); size() != "terminal 42 110" && time.Now().Before(until); {
				time.Sleep(50 * time.Millisecond)
			}
			fmt.Println("NOW", size())
		case "key":
			// Each key is the program's, without a line's end.
			if old, err := term.MakeRaw(stdin); err == nil {
				fmt.Print("PRESS\r\n")
				key := make([]byte, 1)
				os.Stdin.Read(key)
				term.Restore(stdin, old)
				fmt.Printf("KEY %q\n", key)
			}
		case "sleep":
			fmt.Println("SLEEPING")
			time.Sleep(time.Minute)
		case "count":
			n, _ := io.Copy(io.Discard, os.Stdin)
			fmt.Println("read", n)
		case "wait":
			// Asked to end, it says so in a file.
			asked := make(chan os.Signal, 1)
			signal.Notify(asked, os.Interrupt, syscall.SIGTERM)
			fmt.Println("WAITING")
			select {
			case <-asked:
				os.WriteFile("asked to end", nil, 0600)
			case <-time.After(time.Minute):
			}
		}
	}
	fmt.Fprintln(os.Stderr, "tool's error")
	os.Exit(7)
}

func guestCommand(t *testing.T, state, home string, args ...string) *exec.Cmd {
	t.Helper()
	if testing.Short() {
		t.Skip("guest boot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, append([]string{"--home", home}, args...)...)
	cmd.Dir = home
	cmd.Env = append(os.Environ(), "MOLA_TEST_CLI=1", "MOLA_HOME="+state, "TERM=xterm",
		"ROOMETTE_DISTRO=", "ROOMETTE_DIR=", "ROOMETTE_KERNEL=")
	return cmd
}

func TestRestrictedNetwork(t *testing.T) {
	if testing.Short() {
		t.Skip("guest boot")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	const script = `set -eu
test -d /sys/class/net/eth0
test -z "${http_proxy-}${HTTP_PROXY-}"
for host in 127.0.0.1 192.168.127.254; do
    if (exec 3<>/dev/tcp/"$host"/"$1") 2>/dev/null; then exit 1; fi
done
echo restricted`
	for _, mode := range []string{"isolated", "public-only"} {
		cmd := guestCommand(t, t.TempDir(), t.TempDir(), "--network", mode, "--cpus", "1", "--memory", "1G",
			"-c", script, "bash", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
		cmd.Env = append(cmd.Env, "http_proxy=http://"+ln.Addr().String())
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != "restricted\n" {
			t.Errorf("%s: %v: %q", mode, err, out)
		}
	}
}

// Debian is the one for the host's processor.
func TestDebianArchitecture(t *testing.T) {
	cmd := guestCommand(t, t.TempDir(), t.TempDir(), "--cpus", "1", "--memory", "1G", "-c", "dpkg --print-architecture")
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != runtime.GOARCH+"\n" {
		t.Fatalf("%v: %q, want %s", err, out, runtime.GOARCH)
	}
}

func TestDebianShell(t *testing.T) {
	base := t.TempDir()
	home, state := filepath.Join(base, "host home"), filepath.Join(base, "state")
	work := filepath.Join(home, "project's files")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "shared"), []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	linkAllowed := os.Symlink("shared", filepath.Join(home, "probe-link")) == nil
	const script = `set -eu
. /etc/os-release
test "$ID" = debian
test "$(cat /sys/block/vda/ro)" = 1
test "$HOME" = /home/user
test "$(id -u)" = 1000
test -z "$(sudo -n find /var/lib/apt/lists /var/cache/apt -type f -print -quit)"
apt-config dump | grep -Fqx 'Dir::Cache::srcpkgcache "";'
apt-config dump | grep -Fqx 'Dir::Cache::pkgcache "";'
dpkg-query -W bash >/dev/null
test "$(cat ~/shared)" = before
printf '%s\n' "$PWD"
IFS= read -r data
test "$(cat ~/shared)" = after
printf '%s' "$data" > "$1"
if [[ $2 == true ]]; then
    ln -s "$HOME/shared" shared-link
    test "$(cat shared-link)" = after
fi
printf persistent | sudo -n tee /var/tmp/mola-test >/dev/null
printf diagnostic >&2
exit 37`
	file := "file with ' and $ and spaces"
	cmd := guestCommand(t, state, home, "-c", script, "bash", file, fmt.Sprint(linkAllowed))
	cmd.Dir = work
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	r := bufio.NewReader(out)
	line, err := r.ReadString('\n')
	if err != nil || line != "/home/user/project's files\n" {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatalf("startup %q: %v\n%s", line, err, &stderr)
	}
	if err = os.WriteFile(filepath.Join(home, "shared"), []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = fmt.Fprintln(in, "through stdin"); err != nil {
		t.Fatal(err)
	}
	in.Close()
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 37 || stderr.String() != "diagnostic" {
		t.Fatalf("exit %v, stderr %q", err, &stderr)
	}
	data, err := os.ReadFile(filepath.Join(work, file))
	if err != nil || string(data) != "through stdin" {
		t.Fatalf("host file %q: %v", data, err)
	}
	if linkAllowed {
		data, err = os.ReadFile(filepath.Join(work, "shared-link"))
		if err != nil || string(data) != "after" {
			t.Fatalf("host symlink %q: %v", data, err)
		}
	}
	next := guestCommand(t, state, home, "--", "cat", "/var/tmp/mola-test")
	data, err = next.CombinedOutput()
	if err != nil || string(data) != "persistent" {
		t.Fatalf("second boot %q: %v", data, err)
	}
}

func TestConcurrentShells(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	start := func(script, ready string) (*exec.Cmd, io.WriteCloser) {
		t.Helper()
		cmd := guestCommand(t, state, home, "-c", script)
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				cmd.Process.Kill()
				cmd.Wait()
			}
		})
		line, err := bufio.NewReader(out).ReadString('\n')
		if err != nil || line != ready+"\n" {
			t.Fatalf("session ready: %q, %v, want %q", line, err, ready)
		}
		return cmd, in
	}
	resume := func(in io.Writer) {
		t.Helper()
		if _, err := fmt.Fprintln(in, "continue"); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(cmd *exec.Cmd, want int) {
		t.Helper()
		var exit *exec.ExitError
		if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != want {
			t.Fatalf("session exit: %v, want %d", err, want)
		}
	}

	first, firstInput := start(`set -eu
printf first | sudo -n tee /var/tmp/mola-first >/dev/null
: > "$HOME/mola-appends"
echo first-ready
read -r _
test "$(cat /var/tmp/mola-second)" = second
for path in /var/tmp/mola-appends "$HOME/mola-appends"; do
    for ((i = 0; i < 128; i++)); do printf 'first\n'; done >> "$path"
done
printf closed | sudo -n tee /var/tmp/mola-first >/dev/null
exit 17`, "first-ready")
	second, secondInput := start(`set -eu
test "$(cat /var/tmp/mola-first)" = first
printf second | sudo -n tee /var/tmp/mola-second >/dev/null
echo second-ready
read -r _
for path in /var/tmp/mola-appends "$HOME/mola-appends"; do
    for ((i = 0; i < 128; i++)); do printf 'second\n'; done >> "$path"
done
read -r _
test "$(cat /var/tmp/mola-first)" = closed
for path in /var/tmp/mola-appends "$HOME/mola-appends"; do
    test "$(grep -Fxc first "$path")" = 128
    test "$(grep -Fxc second "$path")" = 128
done
exit 29`, "second-ready")
	resume(firstInput)
	resume(secondInput)
	firstInput.Close()
	finish(first, 17)
	resume(secondInput)
	secondInput.Close()
	finish(second, 29)
	if _, err := os.Stat(filepath.Join(state, "session.json")); !os.IsNotExist(err) {
		t.Fatalf("guest endpoint after both shells exit: %v", err)
	}
}

// A session that asks for other CPUs or memory than the running guest has
// fails and says how they differ. One that asks for the same joins it.
func TestOtherSettings(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	first := guestCommand(t, state, home, "--cpus", "2", "--memory", "1G", "--disk", "4G", "-c", "nproc; read -r _ || :")
	first.Stderr = os.Stderr
	in, err := first.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := first.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if first.ProcessState == nil {
			first.Process.Kill()
			first.Wait()
		}
	}()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "2\n" {
		t.Fatalf("first session: %q, %v", line, err)
	}
	other, err := guestCommand(t, state, home, "--cpus", "3", "--memory", "1G", "--", "true").CombinedOutput()
	if want := "has other settings: 2 CPUs, not 3. It keeps them"; !bytes.Contains(other, []byte(want)) {
		t.Errorf("session with other CPUs: %v: %q, want %q", err, other, want)
	}
	other, err = guestCommand(t, state, home, "--cpus", "2", "--memory", "1G", "--network", "isolated", "true").CombinedOutput()
	if err == nil || !bytes.Contains(other, []byte("network mode host (requested isolated)")) {
		t.Errorf("session with a different network: %v: %q", err, other)
	}
	same, err := guestCommand(t, state, home, "--memory", "1024M", "--cpus", "2", "--disk", "4096M", "--", "nproc").CombinedOutput()
	if err != nil || string(same) != "2\n" {
		t.Errorf("session with the same settings: %v: %q", err, same)
	}
	// A session that lets the disk grow more joins, and the disk grows for
	// the guest's next start, where the host has the space.
	var stdout, stderr bytes.Buffer
	join := guestCommand(t, state, home, "--memory", "1G", "--cpus", "2", "--disk", "8G", "--", "nproc")
	join.Stdout, join.Stderr = &stdout, &stderr
	err = join.Run()
	grew := stderr.String() == "mola: the disk grew to 8 GiB, which Debian sees from its next start\n"
	if err != nil || stdout.String() != "2\n" || !grew && stderr.Len() > 0 {
		t.Errorf("session with another disk limit: %v: %q, %q", err, stdout.String(), stderr.String())
	}
	in.Close()
	if err := first.Wait(); err != nil {
		t.Fatalf("first session: %v", err)
	}
	disk := int64(4 << 30)
	if grew {
		disk = 8 << 30
	} else {
		t.Log("the host has no room for the disk to grow")
	}
	if info, err := os.Stat(filepath.Join(state, "data.ext4")); err != nil || info.Size() != disk {
		t.Fatalf("disk after the sessions: %v, want %d bytes", err, disk)
	}
	// The disk does not shrink to a lower limit.
	next, err := guestCommand(t, state, home, "--memory", "1G", "--disk", "4G", "-c",
		"echo $(($(cat /sys/block/vdb/size) * 512))").Output()
	if err != nil || strings.TrimSpace(string(next)) != strconv.FormatInt(disk, 10) {
		t.Errorf("the next guest's disk: %v: %q, want %d bytes", err, next, disk)
	}
}

func TestHostIntegration(t *testing.T) {
	state, home := t.TempDir(), t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	// A service on the host's loopback, which is the guest's localhost too.
	onHost, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer onHost.Close()
	go func() {
		for {
			c, err := onHost.Accept()
			if err != nil {
				return
			}
			fmt.Fprintln(c, "from-host")
			c.Close()
		}
	}()
	hostPort := onHost.Addr().(*net.TCPAddr).Port
	// A UDP port for the guest that the host has free, below the ones that
	// a system gives out itself: the ones from there on are not shared.
	udpPort := 0
	for p := 21000 + rand.IntN(5000); p < 32768 && udpPort == 0; p++ {
		if c, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(p))); err == nil {
			c.Close()
			udpPort = p
		}
	}
	const script = `set -eu
test "$(hostname)" = mola
# Debian lacks the host's locale, but keeps its character set.
test "$LANG" = C.UTF-8
test "$http_proxy" = http://192.168.127.254:3128
[[ ,$no_proxy, == *,host.containers.internal,* ]]
test -d "$XDG_RUNTIME_DIR" -a -O "$XDG_RUNTIME_DIR"
cd ~
touch lockfile
flock -n lockfile -c '! flock -n lockfile true'
flock -n lockfile true
mkfifo pipe
test -p pipe
echo through-fifo > pipe &
test "$(cat pipe)" = through-fifo
rm pipe
perl -MIO::Socket::UNIX -e '
    my $s = IO::Socket::UNIX->new(Local => "sock", Listen => 1) or die "bind: $!";
    if (!fork) { my $c = IO::Socket::UNIX->new(Peer => "sock") or die "connect: $!"; print $c "over-socket\n"; exit }
    my $c = $s->accept; print scalar <$c>; wait' | grep -qx over-socket
test -S sock
# The host's service, at the guest's own localhost, by either address.
test "$(cat < /dev/tcp/127.0.0.1/"$2")" = from-host
test "$(cat < /dev/tcp/::1/"$2")" = from-host
# A port that neither side has is refused.
! (exec 3<> /dev/tcp/127.0.0.1/1) 2> /dev/null
# A service on the guest's loopback only, as dev servers often bind.
/run/kw-lower/bin/busybox nc -lk -s 127.0.0.1 -p "$1" -e sh -c 'read -r _; echo from-guest' &
# A UDP service at all addresses, which answers each datagram to its sender.
perl -MIO::Socket::INET -e '
    my $s = IO::Socket::INET->new(Proto => "udp", LocalPort => $ARGV[0]) or die "udp: $!";
    while (defined $s->recv(my $m, 100)) { $s->send("udp-$m") }' "$3" &
echo ready
read -r _ || :`
	cmd := guestCommand(t, state, home, "-c", script, "bash", strconv.Itoa(port), strconv.Itoa(hostPort), strconv.Itoa(udpPort))
	cmd.Env = append(cmd.Env, "LANG=de_CH.UTF-8", "http_proxy=http://127.0.0.1:3128", "no_proxy=")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("session: %q, %v", line, err)
	}
	// The guest's ports are the host's within about a second.
	var reply string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
		if err != nil {
			continue
		}
		c.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprintln(c, "hello")
		b, _ := io.ReadAll(c)
		c.Close()
		if reply = string(b); reply != "" {
			break
		}
	}
	if reply != "from-guest\n" {
		t.Fatalf("the guest's port %d replied %q on the host", port, reply)
	}
	// UDP too, with the answer of the guest's service.
	var answer string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline) && answer == ""; time.Sleep(200 * time.Millisecond) {
		c, err := net.Dial("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(udpPort)))
		if err != nil {
			continue
		}
		c.SetDeadline(time.Now().Add(time.Second))
		fmt.Fprint(c, "hello")
		b := make([]byte, 100)
		n, _ := c.Read(b)
		c.Close()
		answer = string(b[:n])
	}
	if answer != "udp-hello" {
		t.Fatalf("the guest's UDP port %d replied %q on the host", udpPort, answer)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("session: %v", err)
	}
	// The guest has stopped: its socket's host file is gone, and so is the port.
	if _, err := os.Lstat(filepath.Join(home, "sock")); !os.IsNotExist(err) {
		t.Errorf("socket placeholder after the guest stopped: %v", err)
	}
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second); err == nil {
		c.Close()
		t.Errorf("port %d still open after the guest stopped", port)
	}
}

// A command that Debian does not have is the host's, if the host has it:
// from Bash and its scripts, and as mola's own command. It runs in the
// host's directory for the guest's, with the guest command's arguments,
// input, output, error and exit status, and with the variables that
// MOLAENV names.
func TestHostCommands(t *testing.T) {
	base := t.TempDir()
	home, state := filepath.Join(base, "home"), filepath.Join(base, "state")
	work := filepath.Join(home, "work dir")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	path := hostTool(t)
	// As mola has them, and as the tool reports its own.
	hostHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	hostWork := filepath.Join(hostHome, "work dir")
	run := func(state string, args ...string) (string, string, int) {
		t.Helper()
		cmd := guestCommand(t, state, home, args...)
		cmd.Dir = work
		cmd.Env = append(cmd.Env, path)
		cmd.Stdin = strings.NewReader("")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatalf("%v\n%s", err, &stderr)
		}
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}
	const script = `out=$(printf 'from the guest' | mola-test-tool stdin 'two words' 2>error.txt)
echo "status $? error $(cat error.txt)"
echo "$out"
# The host program's output is the guest's to pipe.
mola-test-tool piped 2>/dev/null | tr a-z A-Z | head -n 1 | cut -c 1-12
export FOO=bar DIR=$HOME/dir LIST=$PWD:/etc UNNAMED=x GUEST=x
MOLAENV=FOO:DIR/p:LIST/l:GUEST/u:UNSET mola-test-tool env FOO DIR LIST UNNAMED GUEST 2>/dev/null | tail -n +2
# A directory that the host does not have is the shared home there.
(cd /tmp && mola host mola-test-tool elsewhere 2>/dev/null)
# A script of Bash's has the host's commands too.
echo 'mola-test-tool script 2>/dev/null' > script.sh
bash script.sh
# What neither has is not found, as ever.
no-such-command-anywhere
echo "status $?"
mola host no-such-command-anywhere
echo "status $?"
-no-such-command 2>&1
# Debian's own commands are Debian's.
type -P ls env
# Much output and much input arrive whole, with the input's end.
mola-test-tool write 3000000 | wc -c
head -c 3000000 /dev/zero | mola-test-tool count 2>/dev/null | tail -n 1
# The host program ends when the guest's command does. Windows has no
# request to end for it, only an end.
timeout 2 mola host mola-test-tool wait 2>/dev/null | tail -n 1
echo "status ${PIPESTATUS[0]}"
if [[ $1 != windows ]]; then
    for _ in {1..100}; do [[ -e 'asked to end' ]] && break; sleep 0.1; done
    [[ -e 'asked to end' ]] || echo "the host program was not asked to end"
fi
# The host's paths of Debian's, and Debian's of the host's.
mola path . ~ 'a file' /mnt/../home/user/x/
mola path -m sub | tr -d '\\' | tail -c 14
mola path -g "$(mola path .)" "$2" "$(mola path -m sub/file)" sub/file
mola path /etc/hosts sub
echo "status $?"
# A link of Debian's leads to a directory that the host has.
ln -s "$PWD" /tmp/link
(cd /tmp/link && mola-test-tool link 2>/dev/null)
mola path /tmp/link/file
mola path 2>/dev/null
echo "status $?"
mola 2>&1 | head -n 1`
	stdout, stderr, code := run(state, "-c", script, "bash", runtime.GOOS, hostHome)
	wantOut := "status 7 error tool's error\n" +
		fmt.Sprintf("tool in %s with %q\ninput %q\n", hostWork, []string{"stdin", "two words"}, "from the guest") +
		strings.ToUpper(fmt.Sprintf("tool in %s", hostWork))[:12] + "\n" +
		"FOO=bar\nDIR=" + filepath.Join(hostHome, "dir") + "\nLIST=" + hostWork + string(os.PathListSeparator) + "/etc\nUNNAMED=\nGUEST=\n" +
		fmt.Sprintf("tool in %s with %q\n", hostHome, []string{"elsewhere"}) +
		fmt.Sprintf("tool in %s with %q\n", hostWork, []string{"script"}) +
		"status 127\nstatus 127\nbash: -no-such-command: command not found\n/usr/bin/ls\n/usr/bin/env\n" +
		"3000000\nread 3000000\nWAITING\nstatus 124\n" +
		hostWork + "\n" + hostHome + "\n" + filepath.Join(hostWork, "a file") + "\n" + filepath.Join(hostHome, "x") + "\n" +
		"/work dir/sub\n" +
		"/home/user/work dir\n/home/user\n/home/user/work dir/sub/file\nsub/file\n" +
		filepath.Join(hostWork, "sub") + "\nstatus 1\n" +
		fmt.Sprintf("tool in %s with %q\n", hostWork, []string{"link"}) +
		filepath.Join(hostWork, "file") + "\nstatus 2\nUsage: mola host COMMAND [ARG...]\n"
	wantErr := "bash: no-such-command-anywhere: command not found\nmola: no-such-command-anywhere: not found on the host\n" +
		"mola: /etc/hosts: not in a directory shared with the host\n"
	if code != 0 || stdout != wantOut || stderr != wantErr {
		t.Errorf("host commands: exit %d\nstdout %q\n  want %q\nstderr %q\n  want %q", code, stdout, wantOut, stderr, wantErr)
	}
	// As the command of mola itself.
	stdout, stderr, code = run(state, "--", hostToolName, "direct")
	if want := fmt.Sprintf("tool in %s with %q\n", hostWork, []string{"direct"}); code != 7 || stdout != want || stderr != "tool's error\n" {
		t.Errorf("mola -- %s: exit %d, stdout %q, stderr %q", hostToolName, code, stdout, stderr)
	}
	if _, stderr, code = run(state, "--", "no-such-command-anywhere"); code != 127 || stderr != "bash: no-such-command-anywhere: command not found\n" {
		t.Errorf("mola -- no-such-command-anywhere: exit %d, stderr %q", code, stderr)
	}
	// A guest that may not run the host's commands has none, and the
	// host's paths still.
	stdout, stderr, code = run(filepath.Join(base, "state without"), "--no-host-commands", "-c",
		hostToolName+"; echo \"status $?\"; declare -F command_not_found_handle; echo \"status $?\"; "+
			"mola host "+hostToolName+"; echo \"status $?\"; mola path .")
	if code != 0 || stdout != "status 127\nstatus 1\nstatus 126\n"+hostWork+"\n" ||
		!strings.Contains(stderr, hostToolName+": command not found") ||
		!strings.Contains(stderr, "mola: this guest does not run the host's commands") {
		t.Errorf("--no-host-commands: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
