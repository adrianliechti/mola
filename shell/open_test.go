package shell

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
	"github.com/adrianliechti/mola/internal/worker"
)

func TestOpenOnHost(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "report.html"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	mounts := []hostfs.Mount{{Guest: hostfs.Mountpoint, Host: home}}
	var opened []string
	openHost = func(target string) error {
		opened = append(opened, target)
		return nil
	}
	t.Cleanup(func() { openHost = hostOpen })
	for target, want := range map[string]string{
		"https://example.com/a?b=c":      "https://example.com/a?b=c",
		"HTTP://example.com":             "HTTP://example.com",
		"mailto:someone@example.com":     "mailto:someone@example.com",
		"/home/user/report.html":         filepath.Join(home, "report.html"),
		"/home/user":                     home,
		"ftp://example.com/file":         "links of this kind",
		"vscode://file/x":                "links of this kind",
		"/etc/passwd":                    "not in a directory shared",
		"/home/user/missing.txt":         "does not exist",
		"/home/user/../../../etc/passwd": "not in a directory shared",
	} {
		opened = nil
		err := openOnHost(mounts, target)
		switch {
		case err == nil && (len(opened) != 1 || opened[0] != want):
			t.Errorf("%s opened %q, want %q", target, opened, want)
		case err != nil && (opened != nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: %v (opened %q), want an error about %q", target, err, opened, want)
		}
	}
}

// The guest's xdg-open reaches the host, and reports what the host answers.
func TestGuestOpen(t *testing.T) {
	if testing.Short() {
		t.Skip("guest boot")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "report.html"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var opened []string
	openHost = func(target string) error {
		mu.Lock()
		defer mu.Unlock()
		opened = append(opened, target)
		if strings.Contains(target, "broken") {
			return errors.New("no application")
		}
		return nil
	}
	t.Cleanup(func() { openHost = hostOpen })
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	var out bytes.Buffer
	cfg := Config{StateDir: t.TempDir(), Dir: hostfs.Mountpoint, Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out}
	const script = `set -u
xdg-open 'https://example.com/a?b=c' || exit 10
xdg-open report.html || exit 11
xdg-open /etc/passwd 2>err; test $? = 4 || exit 12
grep -q 'not in a directory shared' err || exit 13
xdg-open missing.txt 2>/dev/null; test $? = 2 || exit 14
xdg-open https://example.com/broken 2>err; test $? = 4 || exit 15
grep -q 'no application' err || exit 16`
	settings := guestSettings{Home: home}
	started := make(chan workerStartup, 1)
	go serveMountedWorker(ctx, cfg.StateDir, settings, hostMounts(settings), func(reply workerStartup) { started <- reply })
	if reply := <-started; reply.Error != "" || reply.Busy {
		t.Fatalf("start guest: %+v", reply)
	}
	code, err := runSession(ctx, worker.InProcess, settings, cfg, []string{"bash", "-c", script}, nil)
	if err != nil || code != 0 {
		t.Fatalf("guest returned %d, %v: %s", code, err, &out)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"https://example.com/a?b=c", filepath.Join(home, "report.html"), "https://example.com/broken"}
	if !slices.Equal(opened, want) {
		t.Errorf("the host opened %q, want %q", opened, want)
	}
}
