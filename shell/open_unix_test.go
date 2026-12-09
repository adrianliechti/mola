//go:build !windows

package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// xdg-open, or on macOS open, opens what the guest asks for on the host,
// with the target as one argument, and its failure is the request's. The
// test has a program of that name of its own on PATH.
func TestHostOpenProgram(t *testing.T) {
	dir := t.TempDir()
	name, before := "xdg-open", ""
	if runtime.GOOS == "darwin" {
		name, before = "open", "--\n"
	}
	log := filepath.Join(dir, "opened")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + log + "'\n" +
		"case \"$*\" in *fail*) echo 'cannot open it' >&2; exit 3;; esac\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, target := range []string{"https://example.com/a?b=c&d=e", "/Users/me/two words; $HOME.html", "-n"} {
		if err := hostOpen(target); err != nil {
			t.Errorf("open %q: %v", target, err)
		}
		if data, err := os.ReadFile(log); err != nil || string(data) != before+target+"\n" {
			t.Errorf("open %q ran with %q, %v", target, data, err)
		}
	}
	err := hostOpen("/Users/me/fail.txt")
	if err == nil || runtime.GOOS == "darwin" && err.Error() != "cannot open it" || runtime.GOOS != "darwin" && !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("a failed open: %v", err)
	}
	t.Setenv("PATH", t.TempDir())
	if err := hostOpen("https://example.com"); err == nil || runtime.GOOS != "darwin" && err.Error() != "the host has no xdg-open" {
		t.Errorf("without %s: %v", name, err)
	}
}
