package shell

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The guest has the CPUs and memory of its settings, and a disk of 4 GiB,
// as earlier versions made it, grows at the next start and keeps what it
// holds.
func TestGuestResources(t *testing.T) {
	if testing.Short() {
		t.Skip("guest boot")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	// CPUs, memory in bytes, the data disk's size and its file system's.
	const probe = `set -eu
nproc
awk '/^MemTotal:/ { print $2 * 1024 }' /proc/meminfo
echo $(($(cat /sys/block/vdb/size) * 512))
echo $(($(stat -f -c '%b * %S' /data)))
cat /var/tmp/mola-kept 2>/dev/null || echo kept | sudo -n tee /var/tmp/mola-kept`
	boot := func(cfg Config) (cpus int, memory, disk, fs int64, kept string) {
		t.Helper()
		var out bytes.Buffer
		cfg.Stdout, cfg.Stderr = &out, &out
		code, err := Run(ctx, cfg, "bash", "-c", probe)
		if err != nil || code != 0 {
			t.Fatalf("Run returned %d, %v: %s", code, err, &out)
		}
		if _, err := fmt.Sscan(out.String(), &cpus, &memory, &disk, &fs, &kept); err != nil {
			t.Fatalf("%v: %q", err, &out)
		}
		return
	}
	cfg := Config{HomeDir: t.TempDir(), StateDir: t.TempDir(), Dir: "/", CPUs: 2, Memory: 1536 << 20, DiskSize: templateSize}
	cpus, memory, disk, fs, kept := boot(cfg)
	// The kernel keeps some of the memory for itself.
	if cpus != 2 || memory > cfg.Memory || memory < cfg.Memory*9/10 || disk != templateSize || kept != "kept" {
		t.Fatalf("first start: %d CPUs, %d bytes of memory, a disk of %d bytes, %q", cpus, memory, disk, kept)
	}

	path := filepath.Join(cfg.StateDir, "data.ext4")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	used, free, err := diskSpace(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	cfg.CPUs, cfg.Memory, cfg.DiskSize = 3, 2<<30, 12<<30
	want := min(cfg.DiskSize, (used+free)/diskStep*diskStep)
	if want <= templateSize {
		t.Skip("too little free space to grow the disk")
	}
	cpus, memory, disk, fs, kept = boot(cfg)
	if cpus != 3 || memory > cfg.Memory || memory < cfg.Memory*9/10 || kept != "kept" {
		t.Fatalf("second start: %d CPUs, %d bytes of memory, %q", cpus, memory, kept)
	}
	// The file system takes a little of its disk for itself.
	if disk != want || fs > want || fs < want*95/100 {
		t.Fatalf("the disk grew to %d bytes and its file system to %d, want %d", disk, fs, want)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != want {
		t.Fatalf("data.ext4: %v, %v", info, err)
	}
}
