//go:build unix

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/creack/pty"
)

// terminal returns what a test does at a terminal: wait for output that
// ends in a text, and type.
func terminal(t *testing.T, f *os.File) (expect, send func(string)) {
	r := bufio.NewReader(f)
	expect = func(want string) {
		t.Helper()
		var b strings.Builder
		for {
			v, err := r.ReadByte()
			if err != nil {
				t.Fatalf("waiting for %q: %v; terminal %q", want, err, b.String())
			}
			b.WriteByte(v)
			if strings.HasSuffix(b.String(), want) {
				return
			}
		}
	}
	send = func(s string) {
		t.Helper()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	return expect, send
}

// Bash at a terminal, with no ~/.bashrc, has Mola's prompt: the working
// directory and an arrow. Rocky Linux's Bash has it from the image's
// bashrc, which reads /etc/bashrc.
func TestPrompt(t *testing.T) {
	cmd := guestCommand(t, t.TempDir(), t.TempDir())
	cmd.Env = append(cmd.Env, "LANG=C.UTF-8", "LC_ALL=C.UTF-8")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 90})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	expect, send := terminal(t, f)
	expect("\x1b[36m~ \x1b[35m⇒\x1b[0m ")
	send("cd /tmp\r")
	expect("\x1b[36m/tmp \x1b[35m⇒\x1b[0m ")
	send("exit 0\r")
	if err := cmd.Wait(); err != nil {
		t.Fatalf("terminal exit: %v", err)
	}
}

func TestInteractiveBash(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("PS1='mola-test> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := guestCommand(t, t.TempDir(), home)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 90})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	expect, send := terminal(t, f)
	expect("mola-test> ")
	send("stty size\r")
	expect("30 90\r\n")
	if err = pty.Setsize(f, &pty.Winsize{Rows: 42, Cols: 110}); err != nil {
		t.Fatal(err)
	}
	// Wait in the guest until it receives the asynchronous resize.
	send("until [ \"$(stty size)\" = '42 110' ]; do sleep 0.1; done; printf 'SIZE-%s\\n' ready\r")
	expect("SIZE-ready\r\n")
	expect("mola-test> ")
	// Signal the test only after Bash has given the child the foreground.
	send("sh -c 'printf \"JOB-%s\\n\" started; exec sleep 30'\r")
	expect("JOB-started\r\n")
	send("\x03")
	expect("mola-test> ")
	send("printf 'STATUS-%d\\n' \"$?\"\r")
	expect("STATUS-130\r\n")
	expect("mola-test> ")
	// Exiting tmux's last pane must leave the outer PTY usable.
	send("tmux -L mola-test -f /dev/null new-session env 'PS1=PANE-\\u-$?> ' bash --noprofile --norc -i\r")
	expect("PANE-user-0>")
	send("\x03")
	expect("PANE-user-130>")
	send("exit\r")
	expect("[exited]")
	expect("mola-test> ")
	send("printf 'OUTER-%s\\n' ready\r")
	expect("OUTER-ready\r\n")
	expect("mola-test> ")
	send("exit 23\r")
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("terminal exit: %v", err)
	}
}

// A host command at a terminal has a terminal of the host's: with the
// guest terminal's size, also when that changes, with each key as it is
// pressed, and with Ctrl-C as its interrupt. In the background it has
// none, and does not stop for the terminal's input. The guest's terminal
// is afterwards as it was.
func TestHostCommandTerminal(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("PS1='mola-test> '\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := guestCommand(t, t.TempDir(), home)
	cmd.Env = append(cmd.Env, hostTool(t))
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 90})
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	expect, send := terminal(t, f)
	expect("mola-test> ")
	send("mola-test-tool terminal\r")
	expect("terminal 30 90 TERM=xterm\r\n")
	expect("mola-test> ")
	send("mola-test-tool resize\r")
	expect("READY\r\n")
	if err = pty.Setsize(f, &pty.Winsize{Rows: 42, Cols: 110}); err != nil {
		t.Fatal(err)
	}
	expect("NOW terminal 42 110\r\n")
	expect("mola-test> ")
	send("mola-test-tool key\r")
	expect("PRESS\r\n")
	send("k")
	expect("KEY \"k\"\r\n")
	expect("mola-test> ")
	send("mola-test-tool sleep\r")
	expect("SLEEPING\r\n")
	send("\x03")
	expect("mola-test> ")
	send("printf 'STATUS-%d\\n' \"$?\"\r")
	expect("STATUS-130\r\n")
	expect("mola-test> ")
	send("mola-test-tool terminal 2>errors; cat errors\r")
	expect("no terminal TERM=")
	expect("tool's error\r\n")
	expect("mola-test> ")
	send("mola-test-tool terminal 2>/dev/null & wait $!; printf 'BACKGROUND-%d\\n' \"$?\"\r")
	expect("no terminal TERM=")
	expect("BACKGROUND-7\r\n")
	expect("mola-test> ")
	send("stty -a | grep -o 'icanon\\| echo ' | tr -d '\\n '; echo -AS-BEFORE\r")
	expect("icanonecho-AS-BEFORE\r\n")
	expect("mola-test> ")
	send("exit 23\r")
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("terminal exit: %v", err)
	}
}
