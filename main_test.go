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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("MOLA_TEST_CLI") == "1" {
		main()
		return
	}
	os.Exit(m.Run())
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
