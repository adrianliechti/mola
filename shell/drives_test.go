package shell

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/adrianliechti/mola/internal/hostfs"
	"github.com/adrianliechti/mola/internal/worker"
)

// Boot with temporary directories in place of Windows drives.
func TestDriveMounts(t *testing.T) {
	if testing.Short() {
		t.Skip("guest boot")
	}
	home, c, d := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(c, "from-host"), []byte("host"), 0600); err != nil {
		t.Fatal(err)
	}
	mounts := []hostfs.Mount{{Guest: hostfs.Mountpoint, Host: home}, {Guest: "/mnt/c", Host: c}, {Guest: "/mnt/d", Host: d}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	var out bytes.Buffer
	cfg := Config{StateDir: t.TempDir(), Dir: "/mnt/c", Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out}
	const script = `set -eu
test "$(cat from-host)" = host
test "$(stat -c %u /mnt/c/from-host)" = 1000
printf guest > /mnt/d/from-guest
ln -s /mnt/c/from-host ~/link
test "$(cat ~/link)" = host`
	settings := guestSettings{Home: home}
	started := make(chan workerStartup, 1)
	go serveMountedWorker(ctx, cfg.StateDir, settings, mounts, func(reply workerStartup) { started <- reply })
	if reply := <-started; reply.Error != "" || reply.Busy {
		t.Fatalf("start guest: %+v", reply)
	}
	code, err := runSession(ctx, worker.InProcess, settings, cfg, []string{"bash", "-c", script}, nil)
	if err != nil || code != 0 {
		t.Fatalf("guest returned %d, %v: %s", code, err, &out)
	}
	if b, err := os.ReadFile(filepath.Join(d, "from-guest")); err != nil || string(b) != "guest" {
		t.Fatalf("file written to /mnt/d = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(home, "link")); err != nil || string(b) != "host" {
		t.Fatalf("host reads link into /mnt/c as %q, %v", b, err)
	}
}
