package shell

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The SHA-256 of assets/debian.erofs.zst as build.sh last made it.
//
//go:embed assets/debian.erofs.zst.sha256
var bundledImageSum string

func TestBundledAssetsMatchBuild(t *testing.T) {
	pin := strings.Fields(bundledImageSum)
	if len(pin) != 2 || pin[1] != "debian.erofs.zst" {
		t.Fatalf("assets/debian.erofs.zst.sha256 is %q, want SHA256 debian.erofs.zst", bundledImageSum)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(debianImage))); got != pin[0] {
		t.Fatalf("assets/debian.erofs.zst SHA-256 is %s, want %s: run assets/build.sh", got, pin[0])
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
