// Package hostfs shares live host directories with the guest over virtio-fs.
package hostfs

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/adrianliechti/roomette/virtiofs"
)

// Mountpoint is where the guest mounts the shared home.
const Mountpoint = "/home/user"

// Mount places a host directory at an absolute Linux path in the guest.
type Mount struct {
	Guest string
	Host  string
}

// GuestPath maps an absolute host path to the guest through the first mount
// that contains it.
func GuestPath(mounts []Mount, host string) (string, bool) {
	for _, m := range mounts {
		rel, err := filepath.Rel(m.Host, host)
		if err == nil && filepath.IsLocal(rel) {
			return path.Join(m.Guest, filepath.ToSlash(rel)), true
		}
	}
	return "", false
}

// HostPath maps an absolute guest path to the host through the mount that
// contains it. It reports false for a path outside every mount, and for a
// name that the host cannot have.
func HostPath(mounts []Mount, guest string) (string, bool) {
	_, host, ok := hostPath(mounts, guest)
	return host, ok && host != ""
}

// hostPath reports the mount that contains an absolute guest path, and the
// host path, which is empty for a name that the host cannot have.
func hostPath(mounts []Mount, guest string) (Mount, string, bool) {
	clean := path.Clean(guest)
	for _, m := range mounts {
		if clean == m.Guest {
			return m, m.Host, true
		}
		if rel, ok := strings.CutPrefix(clean, m.Guest+"/"); ok {
			local, err := filepath.Localize(rel)
			if err != nil {
				return m, "", true
			}
			return m, filepath.Join(m.Host, local), true
		}
	}
	return Mount{}, "", false
}

// Share is one mount as the file system that the guest mounts. The files
// belong to the guest's user. The guest's kernel provides file locks, and
// FIFOs and Unix sockets, for which the host has an empty file until Close.
type Share struct {
	*virtiofs.Dir
	mount Mount
	// all lists every mount of the guest, including this one. Absolute
	// symlink targets inside any of them are translated between host and
	// guest paths. Earlier mounts win where host directories overlap.
	all []Mount
}

// Mount is the mount that the share is of.
func (s *Share) Mount() Mount { return s.mount }

// Open returns the share of a mount in a guest that has all the mounts.
// Close it after the guest has stopped.
func Open(m Mount, all []Mount) (*Share, error) {
	dir, err := virtiofs.NewDir(m.Host)
	if err != nil {
		return nil, err
	}
	dir.Owner = virtiofs.Owner{UID: 1000, GID: 1000}
	return &Share{Dir: dir, mount: m, all: all}, nil
}

// Symlink translates an absolute link into a shared directory so host
// applications can follow it too. Relative links already work in both
// namespaces.
func (s *Share) Symlink(target, name string, as virtiofs.Owner) error {
	if m, host, shared := hostPath(s.all, target); shared && path.IsAbs(target) {
		if host == "" {
			return virtiofs.EINVAL
		}
		target = host
		if runtime.GOOS == "windows" && m.Guest == s.mount.Guest {
			// A relative NTFS link works for both files and directories.
			rel, err := filepath.Rel(filepath.Join(s.mount.Host, filepath.FromSlash(path.Dir(name))), host)
			if err != nil {
				return err
			}
			target = rel
		}
	}
	return s.Dir.Symlink(target, name, as)
}

func (s *Share) Readlink(name string) (string, error) {
	target, err := s.Dir.Readlink(name)
	if err != nil {
		return "", err
	}
	if host := filepath.FromSlash(target); filepath.IsAbs(host) {
		if guest, ok := GuestPath(s.all, host); ok {
			return guest, nil
		}
	}
	return target, nil
}
