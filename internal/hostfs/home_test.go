package hostfs

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adrianliechti/roomette/virtiofs"
)

func TestSymlinksAcrossMounts(t *testing.T) {
	// Like a Windows profile, the home lies inside the C: drive.
	base := t.TempDir()
	drive := filepath.Join(base, "c")
	home := filepath.Join(drive, "home")
	other := filepath.Join(base, "d")
	for _, dir := range []string{home, other} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if os.Symlink("probe", filepath.Join(base, "probe")) != nil {
		t.Skip("host does not permit symlinks")
	}
	mounts := []Mount{{Guest: "/home/user", Host: home}, {Guest: "/mnt/c", Host: drive}, {Guest: "/mnt/d", Host: other}}
	open := func(m Mount) *Share {
		s, err := Open(m, mounts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	inHome, inD := open(mounts[0]), open(mounts[2])
	if err := os.Symlink(filepath.Join(drive, "tools"), filepath.Join(home, "tools")); err != nil {
		t.Fatal(err)
	}
	user := virtiofs.Owner{UID: 1000, GID: 1000}
	for _, tc := range []struct {
		share         *Share
		target, host  string
		hostDir, name string
	}{
		{inHome, "/mnt/d/data", filepath.Join(other, "data"), home, "to-d"},
		{inD, "/home/user/notes", filepath.Join(home, "notes"), other, "to-home"},
		{inHome, "/etc/hosts", filepath.FromSlash("/etc/hosts"), home, "outside"},
		{inHome, "../sibling", filepath.FromSlash("../sibling"), home, "relative"},
	} {
		if err := tc.share.Symlink(tc.target, tc.name, user); err != nil {
			t.Fatalf("symlink %s: %v", tc.name, err)
		}
		if got, err := os.Readlink(filepath.Join(tc.hostDir, tc.name)); err != nil || got != tc.host {
			t.Errorf("host target of %s = %q, %v; want %q", tc.name, got, err, tc.host)
		}
	}
	for share, links := range map[*Share]map[string]string{
		inHome: {"to-d": "/mnt/d/data", "tools": "/mnt/c/tools", "outside": "/etc/hosts", "relative": "../sibling"},
		inD:    {"to-home": "/home/user/notes"},
	} {
		for name, want := range links {
			if got, err := share.Readlink(name); err != nil || got != want {
				t.Errorf("readlink %s = %q, %v; want %q", name, got, err, want)
			}
		}
	}
}

func TestPaths(t *testing.T) {
	base := t.TempDir()
	home, drive := filepath.Join(base, "c", "home"), filepath.Join(base, "c")
	mounts := []Mount{{Guest: "/home/user", Host: home}, {Guest: "/mnt/c", Host: drive}}
	for guest, host := range map[string]string{
		"/home/user":        home,
		"/home/user/a/../b": filepath.Join(home, "b"),
		"/mnt/c/x":          filepath.Join(drive, "x"),
		"/etc/passwd":       "",
		"/home/user/../x":   "",
	} {
		if got, ok := HostPath(mounts, guest); got != host || ok != (host != "") {
			t.Errorf("HostPath(%q) = %q, %v; want %q", guest, got, ok, host)
		}
	}
	for host, guest := range map[string]string{
		home:                         "/home/user",
		filepath.Join(home, "a b"):   "/home/user/a b",
		filepath.Join(drive, "x"):    "/mnt/c/x",
		filepath.Join(base, "other"): "",
	} {
		if got, ok := GuestPath(mounts, host); got != guest || ok != (guest != "") {
			t.Errorf("GuestPath(%q) = %q, %v; want %q", host, got, ok, guest)
		}
	}
}

// A host program follows an absolute link that the guest made into another
// mount, to a file and to a directory, as on Windows from the home into a
// drive.
func TestLinksAcrossMountsOnHost(t *testing.T) {
	base := t.TempDir()
	home, drive := filepath.Join(base, "home"), filepath.Join(base, "drive")
	for _, dir := range []string{home, filepath.Join(drive, "dir")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if os.Symlink("probe", filepath.Join(base, "probe")) != nil {
		t.Skip("host does not permit symlinks")
	}
	for name, content := range map[string]string{"file.txt": "file", filepath.Join("dir", "inner.txt"): "inner"} {
		if err := os.WriteFile(filepath.Join(drive, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mounts := []Mount{{Guest: "/home/user", Host: home}, {Guest: "/mnt/d", Host: drive}}
	s, err := Open(mounts[0], mounts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	user := virtiofs.Owner{UID: 1000, GID: 1000}
	for name, target := range map[string]string{"file-link": "/mnt/d/file.txt", "dir-link": "/mnt/d/dir"} {
		if err := s.Symlink(target, name, user); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
		if got, err := s.Readlink(name); err != nil || got != target {
			t.Errorf("readlink %s = %q, %v; want %q", name, got, err, target)
		}
	}
	if data, err := os.ReadFile(filepath.Join(home, "file-link")); err != nil || string(data) != "file" {
		t.Errorf("the host reads the link to a file as %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(home, "dir-link", "inner.txt")); err != nil || string(data) != "inner" {
		t.Errorf("the host reads through the link to a directory as %q, %v", data, err)
	}
	// On Windows a link is a file link or a directory link, and os.Root,
	// which the share links with, makes a directory link only for a
	// relative target in the root: Windows opens a file link to a directory
	// as a file, which it does not list.
	if entries, err := os.ReadDir(filepath.Join(home, "dir-link")); err != nil || len(entries) != 1 {
		t.Errorf("the host lists the link to a directory as %v, %v", entries, err)
	}
}

func TestNTPath(t *testing.T) {
	for p, want := range map[string]string{
		`C:\Users\me`:          `\??\C:\Users\me`,
		`d:\`:                  `\??\d:\`,
		`\\server\share\x`:     `\??\UNC\server\share\x`,
		`\\?\C:\very\long`:     `\??\C:\very\long`,
		`\\?\UNC\server\share`: `\??\UNC\server\share`,
		`relative\x`:           `relative\x`,
	} {
		if got := ntPath(p); got != want {
			t.Errorf("ntPath(%q) = %q, want %q", p, got, want)
		}
	}
}
