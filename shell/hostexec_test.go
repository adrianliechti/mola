package shell

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/mola/internal/hostfs"
)

func hostRequestOf(fields ...string) (hostRequest, *bufio.Reader, error) {
	r := bufio.NewReader(strings.NewReader(strings.Join(fields, "\x00")))
	req, err := readHostRequest(r)
	return req, r, err
}

func TestHostRequest(t *testing.T) {
	req, rest, err := hostRequestOf("1", "/home/user/proj", "yes", "30", "90", "xterm", "2", "FOO=bar", "DIR/p=/home/user/x",
		"3", "code", "", "two words", "size 42 110\n")
	want := hostRequest{Dir: "/home/user/proj", Terminal: true, Rows: 30, Cols: 90, Term: "xterm",
		Env: []string{"FOO=bar", "DIR/p=/home/user/x"}, Args: []string{"code", "", "two words"}}
	if err != nil || req.Dir != want.Dir || req.Terminal != want.Terminal || req.Rows != want.Rows || req.Cols != want.Cols ||
		req.Term != want.Term || !slices.Equal(req.Env, want.Env) || !slices.Equal(req.Args, want.Args) {
		t.Fatalf("request: %+v, %v", req, err)
	}
	// What follows the request is the stream's still.
	if line, _ := rest.ReadString('\n'); line != "size 42 110\n" {
		t.Errorf("after the request: %q", line)
	}
	for name, fields := range map[string][]string{
		"another version": {"2", "/", "no", "0", "0", "", "0", "1", "ls", ""},
		"no command":      {"1", "/", "no", "0", "0", "", "0", "0", ""},
		"a size":          {"1", "/", "no", "-1", "0", "", "0", "1", "ls", ""},
		"a count":         {"1", "/", "no", "0", "0", "", "70000", "1", "ls", ""},
		"an early end":    {"1", "/", "no", "0", "0", "", "0", "2", "ls"},
	} {
		if req, _, err := hostRequestOf(fields...); err == nil {
			t.Errorf("accepted a request with %s: %+v", name, req)
		}
	}
}

func TestHostCommandEnv(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	mounts := []hostfs.Mount{{Guest: "/home/user", Host: home}}
	list := "/home/user/a:/etc:relative:/home/user"
	req := hostRequest{Term: "xterm", Env: []string{
		"PLAIN=/home/user/kept", "DIR/p=/home/user/dir", "OUT/p=/etc/hosts", "LIST/l=" + list, "BOTH/pl=/home/user/b",
		"GUEST/u=only for the guest", "HOST/w=for the host", "PATH/x=replaced", "bad name=x", "NOVALUE",
	}}
	got := hostCommandEnv([]string{"PATH=/bin", "KEEP=1"}, req, true, mounts)
	want := []string{"PATH=/bin", "KEEP=1", "TERM=xterm", "PLAIN=/home/user/kept", "DIR=" + filepath.Join(home, "dir"), "OUT=/etc/hosts",
		"LIST=" + strings.Join([]string{filepath.Join(home, "a"), "/etc", "relative", home}, string(os.PathListSeparator)),
		"BOTH=" + filepath.Join(home, "b"), "HOST=for the host", "PATH=replaced"}
	if !slices.Equal(got, want) {
		t.Errorf("environment:\n got %q\nwant %q", got, want)
	}
	// Without a terminal the host's own TERM stays.
	if got := hostCommandEnv([]string{"TERM=dumb"}, req, false, nil); got[0] != "TERM=dumb" || slices.Contains(got, "TERM=xterm") {
		t.Errorf("environment without a terminal: %q", got)
	}
}

func TestHostDirAndStatus(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "proj"), 0700); err != nil {
		t.Fatal(err)
	}
	mounts := []hostfs.Mount{{Guest: "/home/user", Host: home}}
	for guest, want := range map[string]string{
		"/home/user": home, "/home/user/proj": filepath.Join(home, "proj"), "/home/user/gone": home, "/tmp": home, "": home,
	} {
		if got := hostDir(mounts, guest); got != want {
			t.Errorf("hostDir(%q) = %q, want %q", guest, got, want)
		}
	}
	for code, want := range map[int]int{0: 0, 7: 7, 255: 255, 256: 1, 257: 1, -1: 255, 0xC000013A: 0x3A, 0x40010000: 1} {
		if got := exitStatus(code); got != want {
			t.Errorf("exitStatus(%#x) = %d, want %d", code, got, want)
		}
	}
	for _, name := range []string{"", "./relative", "dir/name", `dir\name`, "no-such-command-on-this-host"} {
		if path, err := lookHostCommand(name); err == nil {
			t.Errorf("lookHostCommand(%q) = %q", name, path)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if path, err := lookHostCommand(exe); err != nil || path != exe {
		t.Errorf("lookHostCommand(%q) = %q, %v", exe, path, err)
	}
}
