package shell

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/mola/internal/hostfs"
)

// Windows' local drives are /mnt/c, /mnt/d and so on, the system's drive
// among them. Other systems have none.
func TestHostDrives(t *testing.T) {
	drives := hostDrives()
	if runtime.GOOS != "windows" {
		if drives != nil {
			t.Errorf("drives of %s: %v", runtime.GOOS, drives)
		}
		return
	}
	system := os.Getenv("SystemDrive")
	if len(system) != 2 || system[1] != ':' {
		t.Fatalf("SystemDrive %q", system)
	}
	want := hostfs.Mount{Guest: "/mnt/" + strings.ToLower(system[:1]), Host: strings.ToUpper(system[:1]) + `:\`}
	if !slices.Contains(drives, want) {
		t.Errorf("drives %v, without %v", drives, want)
	}
	for _, d := range drives {
		if len(d.Host) != 3 || d.Guest != "/mnt/"+strings.ToLower(d.Host[:1]) || d.Host[1:] != `:\` {
			t.Errorf("drive %+v", d)
		}
	}
	// The home, as a profile is, is reached through a drive too.
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := hostfs.GuestPath(drives, home); !ok {
		t.Errorf("the profile %s is on none of the drives %v", home, drives)
	}
}
