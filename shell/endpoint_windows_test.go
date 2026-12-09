package shell

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// checkPrivate checks that the file has a protected DACL that only allows
// the user who runs the test, with no entry that it inherits. It compares
// the SIDs, not their text: the text of a well-known account, such as the
// built-in administrator that runs CI, is an alias like LA.
// fileAllAccess is FILE_ALL_ACCESS, the access that SDDL calls FA.
const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff

func checkPrivate(t *testing.T, path string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 || acl == nil || acl.AceCount != 1 {
		t.Fatalf("DACL of %s: %s; want only the user's full access, protected", path, sd)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		t.Fatal(err)
	}
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags&windows.INHERITED_ACE != 0 ||
		ace.Mask != fileAllAccess || !sid.Equals(user.User.Sid) {
		t.Errorf("DACL of %s: %s; want only the full access of %s, protected", path, sd, user.User.Sid)
	}
}
