package shell

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// checkPrivate checks that the file has a protected DACL that only allows
// the user who runs the test, with no entry that it inherits.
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
	sddl := sd.String()
	flags, aces, ok := strings.Cut(strings.TrimPrefix(sddl, "D:"), "(")
	if !strings.HasPrefix(sddl, "D:") || !ok || !strings.Contains(flags, "P") || "("+aces != "(A;;FA;;;"+user.User.Sid.String()+")" {
		t.Errorf("DACL of %s: %s; want only the user's full access, protected", path, sddl)
	}
}
