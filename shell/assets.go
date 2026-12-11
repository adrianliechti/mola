package shell

import (
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/adrianliechti/roomette"
	"github.com/adrianliechti/roomette/zdisk"
)

// The guest's read-only root: Debian, which assets/build.sh builds with
// Docker from debian.Dockerfile there and compresses, unless the guest boots
// an image file (Config.Distro). The guest gets the image's bytes; what it
// reads is decompressed here, from the executable. The kernel is the one
// Roomette embeds.
//
//go:embed assets/debian.erofs.zst
var debianImage string

func stateDir(dir string) (string, error) {
	if dir == "" {
		dir = os.Getenv("MOLA_HOME")
	}
	if dir == "" {
		base, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(base, ".mola")
	}
	return dir, os.MkdirAll(dir, 0700)
}

// openRoot returns the root's disk: the bundled Debian, or the image file
// at path, which is compressed as build.sh leaves it or an uncompressed
// erofs. The caller closes the disk's file, if it has one.
func openRoot(path string) (roomette.Disk, error) {
	if path == "" {
		image, err := zdisk.Open(strings.NewReader(debianImage), int64(len(debianImage)))
		if err != nil {
			return roomette.Disk{}, err
		}
		return roomette.Disk{Image: image, Size: image.Size()}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return roomette.Disk{}, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return roomette.Disk{}, err
	}
	image, err := zdisk.Open(f, info.Size())
	if errors.Is(err, zdisk.ErrFormat) {
		return roomette.Disk{File: f, Size: (info.Size() + 511) &^ 511, ReadOnly: true}, nil
	}
	if err != nil {
		f.Close()
		return roomette.Disk{}, err
	}
	// The guest reads the image; the file is the disk's for whoever closes it.
	return roomette.Disk{File: f, Image: image, Size: image.Size()}, nil
}

func atomicFile(path string, fill func(*os.File) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = fill(f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// A data disk grows to defaultDisk, in steps of diskStep, from the size of
// the template that roomette.Seed writes.
const (
	defaultDisk  = 128 << 30
	diskStep     = 4 << 30
	templateSize = 4 << 30
)

// dataDisk makes the guest's persistent disk at path from the kernel's
// template where there is none, and grows it (growDisk).
func dataDisk(path string, kernel []byte, limit int64) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		template, err := roomette.DataDiskTemplate(kernel)
		if err != nil {
			return err
		}
		if err := atomicFile(path, func(f *os.File) error { return roomette.Seed(f, template) }); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	// A disk that cannot grow is the size it was.
	_, _ = growDisk(path, limit)
	return nil
}

// growDisk makes the disk at path larger, up to limit, where the host's file
// system has sparse files: there the disk takes the space of what the guest
// keeps, and what it frees goes back to the host. It grows to what it takes
// and what the file system has free, in steps of diskStep, so that the
// guest finds its disk full before it fills the host's. It never shrinks,
// as the file system on it cannot. The guest's /init grows that to the disk
// when it starts. growDisk returns the disk's new size, or 0 if it did not
// grow.
func growDisk(path string, limit int64) (int64, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	used, free, err := diskSpace(f)
	if err != nil {
		return 0, err
	}
	size := min(limit, (used+free)/diskStep*diskStep)
	if size <= info.Size() || !sparseFiles(f) {
		return 0, nil
	}
	return size, f.Truncate(size)
}
