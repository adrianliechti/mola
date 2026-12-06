package shell

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/mola/internal/hostfs"
)

func TestMappedDir(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "drive", "home")
	if err := os.MkdirAll(home, 0700); err != nil {
		t.Fatal(err)
	}
	mounts := []hostfs.Mount{{Guest: "/home/user", Host: home}, {Guest: "/mnt/c", Host: filepath.Dir(home)}}
	for host, guest := range map[string]string{
		home:                                    "/home/user",
		filepath.Join(home, "src", "two words"): "/home/user/src/two words",
		filepath.Join(base, "drive", "other"):   "/mnt/c/other",
		filepath.Join(base, "drive"):            "/mnt/c",
		base:                                    "/home/user",
	} {
		if got := mappedDir(mounts, host); got != guest {
			t.Errorf("mappedDir(%q) = %q, want %q", host, got, guest)
		}
	}
}
