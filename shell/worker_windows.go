package shell

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func detachWorker(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

// Create the endpoint with its final DACL. A restricted process can create
// its own private files even when it cannot change a DACL after creation.
// Closing the handle removes the endpoint, including when the worker dies.
func publishWorkerEndpoint(path string, ep workerEndpoint) (func() error, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	create := func() (windows.Handle, error) {
		return windows.CreateFile(name, windows.GENERIC_WRITE|windows.DELETE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, &sa, windows.CREATE_NEW,
			windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	}
	h, err := create()
	if errors.Is(err, os.ErrExist) {
		// We hold session.lock. An older worker could leave a stale endpoint.
		if err := os.Remove(path); err != nil {
			return nil, err
		}
		h, err = create()
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	// A racing client retries under session.lock until it reads a full
	// endpoint. The launching client is notified after this write.
	if err := json.NewEncoder(f).Encode(ep); err != nil {
		f.Close()
		return nil, err
	}
	return f.Close, nil
}
