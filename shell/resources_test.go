package shell

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/adrianliechti/roomette"
)

// A setting is Config's, else the environment's, else the config file's,
// else the default.
func TestResources(t *testing.T) {
	state := t.TempDir()
	for _, name := range []string{"MOLA_CPUS", "MOLA_MEMORY", "MOLA_DISK"} {
		t.Setenv(name, "")
	}
	r, err := resourcesFor(Config{}, state)
	if err != nil || r.CPUs < 1 || r.Memory < 2<<30 || r.Disk != defaultDisk {
		t.Fatalf("defaults: %+v, %v", r, err)
	}
	config := "# mola\n\ncpus = 3\n Memory=6GiB \ndisk = 64g\n"
	if err := os.WriteFile(filepath.Join(state, configFile), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err = resourcesFor(Config{}, state)
	if err != nil || r != (resources{CPUs: 3, Memory: 6 << 30, Disk: 64 << 30}) {
		t.Fatalf("config file: %+v, %v", r, err)
	}
	t.Setenv("MOLA_CPUS", "2")
	t.Setenv("MOLA_MEMORY", "2560M")
	r, err = resourcesFor(Config{}, state)
	if err != nil || r != (resources{CPUs: 2, Memory: 2560 << 20, Disk: 64 << 30}) {
		t.Fatalf("environment: %+v, %v", r, err)
	}
	r, err = resourcesFor(Config{CPUs: 4, Memory: 1<<30 + 1, DiskSize: 8 << 30}, state)
	if err != nil || r != (resources{CPUs: 4, Memory: 1<<30 + 64<<10, Disk: 8 << 30}) {
		t.Fatalf("Config: %+v, %v", r, err)
	}

	for _, bad := range []struct{ name, value, err string }{
		{"MOLA_CPUS", "17", "from 1 to 16 CPUs"},
		{"MOLA_CPUS", "two", "MOLA_CPUS: \"two\" is not a number of CPUs"},
		{"MOLA_MEMORY", "8", "MOLA_MEMORY: \"8\" is not a size"},
		{"MOLA_MEMORY", "32M", "from 64 MiB to 128 GiB of memory, not 32 MiB"},
		{"MOLA_DISK", "2G", "at least 4 GiB, not 2 GiB"},
	} {
		t.Run(bad.name+"="+bad.value, func(t *testing.T) {
			t.Setenv(bad.name, bad.value)
			if _, err := resourcesFor(Config{}, state); err == nil || !strings.Contains(err.Error(), bad.err) {
				t.Fatalf("error %v, want %q", err, bad.err)
			}
		})
	}
	for config, want := range map[string]string{
		"cpus 3\n":           "config:1: not a setting",
		"\nprocessors = 3\n": "config:2: no setting \"processors\"",
		"memory = 8\n":       "memory in " + filepath.Join(state, configFile) + ": \"8\" is not a size",
	} {
		if err := os.WriteFile(filepath.Join(state, configFile), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("MOLA_MEMORY", "")
		if _, err := resourcesFor(Config{}, state); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("config %q: error %v, want %q", config, err, want)
		}
	}
}

func TestDefaultResources(t *testing.T) {
	for n, want := range map[int]int{0: 1, 1: 1, 2: 1, 3: 1, 4: 2, 8: 4, 12: 6, 16: 8, 64: 8} {
		if got := defaultCPUs(n); got != want {
			t.Errorf("defaultCPUs(%d) = %d, want %d", n, got, want)
		}
	}
	for _, c := range []struct {
		goos        string
		total, want int64
	}{
		{"linux", 0, 2 << 30},
		{"linux", 2 << 30, 2 << 30},
		{"linux", 4 << 30, 2 << 30},
		{"linux", 5 << 30, 3 << 30},
		{"linux", 16<<30 - 300<<20, 8 << 30},
		{"windows", 16<<30 - 300<<20, 4 << 30},
		{"linux", 7 << 30, 4 << 30},
		{"darwin", 16 << 30, 8 << 30},
		{"darwin", 64 << 30, 8 << 30},
		{"windows", 4 << 30, 2 << 30},
		{"windows", 8 << 30, 2 << 30},
		{"windows", 12 << 30, 3 << 30},
		{"windows", 16 << 30, 4 << 30},
		{"windows", 32 << 30, 8 << 30},
	} {
		if got := defaultMemory(c.goos, c.total); got != c.want {
			t.Errorf("defaultMemory(%s, %d) = %d, want %d", c.goos, c.total, got, c.want)
		}
	}
}

// Sessions with other settings do not share a guest, and learn how theirs
// differ.
func TestGuestIdentity(t *testing.T) {
	base := guestSettings{Home: "/home/someone", resources: resources{CPUs: 2, Memory: 4 << 30, Disk: 128 << 30}}
	seen := map[[32]byte]string{base.identity(): "base"}
	for name, change := range map[string]func(*guestSettings){
		"home":        func(g *guestSettings) { g.Home = "/tmp" },
		"drives":      func(g *guestSettings) { g.DisableDrives = true },
		"distro":      func(g *guestSettings) { g.Distro = "/tmp/debian.erofs" },
		"kernel":      func(g *guestSettings) { g.Kernel = "/tmp/roomette.wasm" },
		"host":        func(g *guestSettings) { g.DisableHost = true },
		"isolated":    func(g *guestSettings) { g.NetworkPolicy = roomette.NetworkIsolated },
		"public-only": func(g *guestSettings) { g.NetworkPolicy = roomette.NetworkPublicOnly },
		"cpus":        func(g *guestSettings) { g.CPUs = 4 },
		"memory":      func(g *guestSettings) { g.Memory = 8 << 30 },
	} {
		g := base
		change(&g)
		if other, ok := seen[g.identity()]; ok {
			t.Errorf("%s: same identity as %s", name, other)
		}
		seen[g.identity()] = name
	}
	if base.identity() != base.identity() {
		t.Error("identity changes")
	}
	// A session may let the disk grow more, or less, than the running guest.
	disk := base
	disk.Disk = 256 << 30
	if disk.identity() != base.identity() {
		t.Error("the disk's limit changes the identity")
	}
	want := disk
	want.CPUs, want.Memory = 4, 8<<30
	err := base.mismatch(want)
	if err == nil || !strings.Contains(err.Error(), "has other settings: 2 CPUs, not 4; 4 GiB of memory, not 8 GiB.") {
		t.Errorf("mismatch: %v", err)
	}
	want = base
	want.DisableHost = true
	if err := base.mismatch(want); err == nil || !strings.Contains(err.Error(), "the host's commands run") {
		t.Errorf("mismatch of the host's commands: %v", err)
	}
}

// The host's memory, which the guest's default is a part of, is known on
// each system that mola runs on.
func TestHostMemory(t *testing.T) {
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
	default:
		t.Skipf("%s does not tell", runtime.GOOS)
	}
	if m := hostMemory(); m < 512<<20 || m > 64<<40 {
		t.Errorf("host memory: %d bytes", m)
	}
}
