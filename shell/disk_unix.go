//go:build !windows

package shell

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// diskSpace is the space of the host's file system that f takes, and what
// that has free for this user.
func diskSpace(f *os.File) (used, free int64, err error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return 0, 0, err
	}
	var fs unix.Statfs_t
	if err := unix.Fstatfs(int(f.Fd()), &fs); err != nil {
		return 0, 0, err
	}
	return st.Blocks * 512, int64(fs.Bavail) * int64(fs.Bsize), nil
}

// sparseFiles says whether f's file system keeps what was never written of
// a file without taking space for it, as APFS, ext4, XFS and Btrfs do, and
// HFS+ and exFAT do not. A file beside f tells.
func sparseFiles(f *os.File) bool {
	probe, err := os.CreateTemp(filepath.Dir(f.Name()), ".sparse-*")
	if err != nil {
		return false
	}
	defer os.Remove(probe.Name())
	defer probe.Close()
	if probe.Truncate(64<<20) != nil {
		return false
	}
	var st unix.Stat_t
	return unix.Fstat(int(probe.Fd()), &st) == nil && st.Blocks*512 < 32<<20
}
