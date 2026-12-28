package shell

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The images of both processors are as build.sh last made them, and this
// executable has the one of its own.
func TestBundledAssetsMatchBuild(t *testing.T) {
	for _, arch := range []string{"arm64", "amd64"} {
		name := "debian-" + arch + ".erofs.zst"
		sum, err := os.ReadFile(filepath.Join("assets", name+".sha256"))
		if err != nil {
			t.Fatal(err)
		}
		pin := strings.Fields(string(sum))
		if len(pin) != 2 || pin[1] != name {
			t.Fatalf("assets/%s.sha256 is %q, want SHA256 %s", name, sum, name)
		}
		image, err := os.ReadFile(filepath.Join("assets", name))
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(image)); got != pin[0] {
			t.Fatalf("assets/%s SHA-256 is %s, want %s: run assets/build.sh", name, got, pin[0])
		}
		if (string(image) == debianImage) != (arch == runtime.GOARCH) {
			t.Fatalf("the executable for %s has the wrong image", runtime.GOARCH)
		}
	}
	t.Setenv("ROOMETTE_DISTRO", "")
	disk, err := openDebianDisk("")
	if err != nil {
		t.Fatal(err)
	}
	if disk.Image == nil || disk.File != nil {
		t.Fatal("expected the Debian disk to be backed by the executable")
	}
	// All of the image decompresses, and it is an erofs with the label
	// that Roomette's /init looks for.
	image, err := io.ReadAll(io.NewSectionReader(disk.Image, 0, disk.Size))
	if err != nil || int64(len(image)) != disk.Size {
		t.Fatalf("read %d bytes of %d: %v", len(image), disk.Size, err)
	}
	if magic, label := image[1024:1028], image[1024+64:1024+70]; string(magic) != "\xe2\xe1\xf5\xe0" || string(label) != "kwroot" {
		t.Fatalf("not an erofs labelled kwroot: magic %x, label %q", magic, label)
	}
}

// A distro of the user's own is a compressed image or an image as it is.
func TestOwnDistro(t *testing.T) {
	dir := t.TempDir()
	compressed := filepath.Join(dir, "debian.erofs.zst")
	if err := os.WriteFile(compressed, []byte(debianImage), 0o644); err != nil {
		t.Fatal(err)
	}
	disk, err := openDebianDisk(compressed)
	if err != nil || disk.Image == nil || disk.File == nil {
		t.Fatalf("compressed: %+v, %v", disk, err)
	}
	disk.File.Close()
	plain := filepath.Join(dir, "debian.erofs")
	if err := os.WriteFile(plain, make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if disk, err = openDebianDisk(plain); err != nil || disk.File == nil || disk.Image != nil || disk.Size != 8192 || !disk.ReadOnly {
		t.Fatalf("plain: %+v, %v", disk, err)
	}
	disk.File.Close()
}

// A data disk grows to its limit, or to what the host has free, in steps,
// and never shrinks. What it does not hold takes no space.
func TestGrowDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.ext4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// On Windows a file is sparse once it is marked so, which sparseFiles
	// does: as roomette.Seed does, before the file is made long.
	if !sparseFiles(f) {
		t.Skip("the file system has no sparse files")
	}
	if err := f.Truncate(templateSize); err != nil {
		t.Fatal(err)
	}
	used, free, err := diskSpace(f)
	if err != nil || used > 1<<20 || free <= 0 {
		t.Fatalf("diskSpace: %d used, %d free, %v", used, free, err)
	}
	limit := int64(10 << 30)
	want := min(limit, (used+free)/diskStep*diskStep)
	if want <= templateSize {
		t.Skip("too little free space to grow")
	}
	if grown, err := growDisk(path, limit); err != nil || grown != want {
		t.Fatalf("growDisk returned %d, %v, want %d", grown, err, want)
	}
	if grown, err := growDisk(path, limit); err != nil || grown != 0 {
		t.Fatalf("growing again returned %d, %v", grown, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != want {
		t.Fatalf("disk of %d bytes, want %d: %v", info.Size(), want, err)
	}
	if used, _, err := diskSpace(f); err != nil || used > 1<<20 {
		t.Fatalf("the grown disk takes %d bytes: %v", used, err)
	}
	if grown, err := growDisk(path, templateSize); grown != 0 || err != nil {
		t.Fatalf("growDisk to a lower limit returned %d, %v", grown, err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != want {
		t.Fatalf("a lower limit shrank the disk: %d bytes, %v", info.Size(), err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("growing left files beside the disk: %v", entries)
	}
}

// A session that lets the disk grow more than the guest's settings do,
// before the guest has made its disk, has it made that large.
func TestGuestGrowDiskBeforeStart(t *testing.T) {
	g := &guest{disk: filepath.Join(t.TempDir(), "data.ext4"), diskLimit: 128 << 30}
	if n := g.growDisk(64 << 30); n != 0 || g.diskLimit != 128<<30 {
		t.Fatalf("a lower limit: grew to %d, limit %d", n, g.diskLimit)
	}
	if n := g.growDisk(256 << 30); n != 0 || g.diskLimit != 256<<30 {
		t.Fatalf("a higher limit: grew to %d, limit %d", n, g.diskLimit)
	}
}
