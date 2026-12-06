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
