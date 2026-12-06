package shell

import (
	"os"

	"github.com/adrianliechti/mola/internal/hostfs"
	"golang.org/x/sys/windows"
)

// hostDrives lists each local drive for /mnt/<letter>, as WSL does. It skips
// network and optical drives, and drives without media or with a locked
// volume.
func hostDrives() []hostfs.Mount {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var drives []hostfs.Mount
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		dir := string(rune('A'+i)) + `:\`
		p, err := windows.UTF16PtrFromString(dir)
		if err != nil {
			continue
		}
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_RAMDISK:
		default:
			continue
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			continue
		}
		root.Close()
		drives = append(drives, hostfs.Mount{Guest: "/mnt/" + string(rune('a'+i)), Host: dir})
	}
	return drives
}
