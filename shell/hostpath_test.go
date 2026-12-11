package shell

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adrianliechti/mola/internal/hostfs"
)

func TestTranslatePath(t *testing.T) {
	base := t.TempDir()
	home, drive := filepath.Join(base, "home"), filepath.Join(base, "drive")
	mounts := []hostfs.Mount{{Guest: hostfs.Mountpoint, Host: home}, {Guest: "/mnt/d", Host: drive}}
	for _, c := range []struct{ mode, path, want string }{
		{pathToHost, "/home/user", home},
		{pathToHost, "/home/user/src/main.go", filepath.Join(home, "src", "main.go")},
		{pathToHost, "/home/user/a/../two words/", filepath.Join(home, "two words")},
		{pathToHost, "/mnt/d/x", filepath.Join(drive, "x")},
		{pathToMixed, "/mnt/d/x/y", filepath.ToSlash(filepath.Join(drive, "x", "y"))},
		{pathToHost, "/etc/hosts", "-not in a directory shared with the host"},
		{pathToHost, "/home/user/../../etc", "-not in a directory shared with the host"},
		{pathToHost, "/home/username", "-not in a directory shared with the host"},
		{pathToHost, "relative", "-not in a directory shared with the host"},
		{pathToHost, "", "-not in a directory shared with the host"},
		{pathToGuest, home, "/home/user"},
		{pathToGuest, filepath.Join(home, "src", "main.go"), "/home/user/src/main.go"},
		{pathToGuest, filepath.Join(home, "a", "..", "two words") + string(filepath.Separator), "/home/user/two words"},
		{pathToGuest, filepath.Join(drive, "x"), "/mnt/d/x"},
		{pathToGuest, filepath.Join("src", "main.go"), "src/main.go"},
		{pathToGuest, filepath.Join("..", "x"), "../x"},
		{pathToGuest, base, "-not in a directory shared with Debian"},
		{pathToGuest, home + "name", "-not in a directory shared with Debian"},
		{pathToGuest, "", "-not a path"},
		{"another", "/home/user", "-invalid request"},
	} {
		got, err := translatePath(mounts, "Debian", c.mode, c.path)
		if want, failed := strings.CutPrefix(c.want, "-"); failed {
			if err == nil || err.Error() != want {
				t.Errorf("%s %q: %q, %v, want the error %q", c.mode, c.path, got, err, want)
			}
		} else if err != nil || got != c.want {
			t.Errorf("%s %q: %q, %v, want %q", c.mode, c.path, got, err, c.want)
		}
	}
	if runtime.GOOS != "windows" {
		return
	}
	// Windows has the same directory in other spellings, and paths that
	// start at a drive's directory or at a directory's drive.
	mounts = []hostfs.Mount{{Guest: "/mnt/c", Host: `C:\`}}
	for _, c := range []struct{ mode, path, want string }{
		{pathToHost, "/mnt/c/Users/me", `C:\Users\me`},
		{pathToMixed, "/mnt/c/Users/me", "C:/Users/me"},
		{pathToGuest, `c:\Users\me`, "/mnt/c/Users/me"},
		{pathToGuest, "C:/Users/me/", "/mnt/c/Users/me"},
		{pathToGuest, `sub\file.txt`, "sub/file.txt"},
		{pathToGuest, `\Users\me`, ""},
		{pathToGuest, `C:file.txt`, ""},
		{pathToGuest, `D:\x`, ""},
		{pathToHost, "/mnt/c/a:b", ""},
	} {
		if got, err := translatePath(mounts, "Debian", c.mode, c.path); (err == nil) != (c.want != "") || got != c.want {
			t.Errorf("%s %q: %q, %v, want %q", c.mode, c.path, got, err, c.want)
		}
	}
}
