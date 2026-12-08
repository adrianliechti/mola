package shell

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getCompressedFileSize = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetCompressedFileSizeW")

// diskSpace is the space of the host's file system that f takes, and what
// that has free for this user.
func diskSpace(f *os.File) (used, free int64, err error) {
	name, err := windows.UTF16PtrFromString(f.Name())
	if err != nil {
		return 0, 0, err
	}
	// For a sparse file, what it takes, not its length. INVALID_FILE_SIZE
	// is also the low half of some sizes.
	var high uint32
	low, _, e := getCompressedFileSize.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&high)))
	if uint32(low) == 0xffffffff && e != windows.ERROR_SUCCESS {
		return 0, 0, e
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(f.Name()))
	if err != nil {
		return 0, 0, err
	}
	var available, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(dir, &available, &total, &totalFree); err != nil {
		return 0, 0, err
	}
	return int64(high)<<32 | int64(uint32(low)), int64(available), nil
}

// sparseFiles marks f sparse, which it then stays, and says whether its
// file system keeps sparse files: NTFS and ReFS do, FAT and exFAT do not.
func sparseFiles(f *os.File) bool {
	var returned uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE,
		nil, 0, nil, 0, &returned, nil) == nil
}
