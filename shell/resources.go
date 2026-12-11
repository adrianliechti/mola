package shell

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/adrianliechti/mola/internal/size"
	"github.com/adrianliechti/roomette"
)

// The guest's image and resources: Config's, else the environment's, else
// those of the config file in the state directory, else the defaults below.
type resources struct {
	// Distro is the image file that the guest boots in place of the
	// embedded Debian, or empty for that.
	Distro string
	CPUs   int
	Memory int64
	// Disk is the most the data disk grows to.
	Disk int64
}

// configFile holds a state directory's settings, one "name = value" a line.
const configFile = "config"

// The settings: their names in the config file, and in the environment
// with MOLA_ before them in capitals.
const (
	settingDistro = "distro"
	settingCPUs   = "cpus"
	settingMemory = "memory"
	settingDisk   = "disk"
)

// roometteDistro is Roomette's name for MOLA_DISTRO, which comes first.
const roometteDistro = "ROOMETTE_DISTRO"

func settingEnv(setting string) string { return "MOLA_" + strings.ToUpper(setting) }

// resourcesFor resolves cfg's image and resources for the guest of the
// state directory. A setting of 0, or an empty image, is the default. The
// client hands what it resolved to the worker, which then resolves the same.
func resourcesFor(cfg Config, state string) (resources, error) {
	path := filepath.Join(state, configFile)
	file, err := readConfig(path)
	if err != nil {
		return resources{}, err
	}
	setting := func(name string, parse func(string) error) error {
		value, from := os.Getenv(settingEnv(name)), settingEnv(name)
		if value == "" {
			value, from = file[name], fmt.Sprintf("%s in %s", name, path)
		}
		if value == "" {
			return nil
		}
		if err := parse(value); err != nil {
			return fmt.Errorf("%s: %w", from, err)
		}
		return nil
	}
	r := resources{Distro: cfg.Distro, CPUs: cfg.CPUs, Memory: cfg.Memory, Disk: cfg.DiskSize}
	for _, name := range []string{settingEnv(settingDistro), roometteDistro} {
		if r.Distro == "" {
			r.Distro = os.Getenv(name)
		}
	}
	if r.Distro == "" && file[settingDistro] != "" {
		r.Distro, err = configPath(state, file[settingDistro])
	}
	if r.CPUs == 0 && err == nil {
		err = setting(settingCPUs, func(v string) (err error) { r.CPUs, err = parseCPUs(v); return err })
	}
	if r.Memory == 0 && err == nil {
		err = setting(settingMemory, func(v string) (err error) { r.Memory, err = size.Parse(v); return err })
	}
	if r.Disk == 0 && err == nil {
		err = setting(settingDisk, func(v string) (err error) { r.Disk, err = size.Parse(v); return err })
	}
	if err != nil {
		return resources{}, err
	}
	if r.CPUs == 0 {
		r.CPUs = defaultCPUs(runtime.NumCPU())
	}
	if r.Memory == 0 {
		r.Memory = defaultMemory(runtime.GOOS, hostMemory())
	}
	if r.Disk == 0 {
		r.Disk = defaultDisk
	}
	return r, r.check()
}

func (r *resources) check() error {
	if r.CPUs < 1 || r.CPUs > roomette.MaxCPUs {
		return fmt.Errorf("the guest has from 1 to %d CPUs, not %d", roomette.MaxCPUs, r.CPUs)
	}
	// The guest's memory is whole pages of 64 KiB.
	r.Memory = (r.Memory + 64<<10 - 1) &^ (64<<10 - 1)
	if r.Memory < roomette.MinMemory || r.Memory > roomette.MaxMemory {
		return fmt.Errorf("the guest has from %s to %s of memory, not %s",
			size.Format(roomette.MinMemory), size.Format(roomette.MaxMemory), size.Format(r.Memory))
	}
	r.Disk &^= 1<<20 - 1
	if r.Disk < templateSize {
		return fmt.Errorf("the disk grows to at least %s, not %s", size.Format(templateSize), size.Format(r.Disk))
	}
	return nil
}

// defaultCPUs is the guest's CPUs on a host with n logical processors:
// half of them, at least 1 and at most 8. Each CPU has its own translations
// of the guest's code, and keeping several in step costs the kernel, so the
// same work takes more of the host than on fewer, and a CPU is worth it for
// work that the host has a processor free for. Half also leaves the host
// its own, and on Apple silicon is about its performance cores.
func defaultCPUs(n int) int {
	return min(max(n/2, 1), 8)
}

// defaultMemory is the guest's memory on a host with total bytes of
// physical memory, or 0 if that is not known: half of it, a quarter on
// Windows, to the nearest GiB (a host of 16 GiB keeps some for itself and
// says less), at least 2 GiB and at most 8 GiB. The guest's kernel keeps
// its record of every page, about 2 % of the memory, in the host's at all
// times, and on Windows all of it counts against what the system can
// commit from the start.
func defaultMemory(goos string, total int64) int64 {
	share := total / 2
	if goos == "windows" {
		share = total / 4
	}
	return min(max((share+512<<20)&^(1<<30-1), 2<<30), 8<<30)
}

func parseCPUs(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a number of CPUs", s)
	}
	return n, nil
}

// readConfig reads the settings of a config file, which may be missing.
// Blank lines and those that start with # are left out.
func readConfig(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	settings := map[string]string{}
	s := bufio.NewScanner(f)
	for line := 1; s.Scan(); line++ {
		text := strings.TrimSpace(s.Text())
		if text == "" || text[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(text, "=")
		name, value = strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(value)
		switch {
		case !ok || value == "":
			return nil, fmt.Errorf("%s:%d: not a setting such as \"memory = 8G\"", path, line)
		case name != settingDistro && name != settingCPUs && name != settingMemory && name != settingDisk:
			return nil, fmt.Errorf("%s:%d: no setting %q (distro, cpus, memory and disk are)", path, line, name)
		}
		settings[name] = value
	}
	return settings, s.Err()
}

// configPath is the absolute path of a path in the config file of the state
// directory: relative to that directory, or with ~ to the user's home.
func configPath(state, p string) (string, error) {
	rest, home := strings.CutPrefix(p, "~")
	if home && (rest == "" || os.IsPathSeparator(rest[0])) {
		dir, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, rest), nil
	}
	if filepath.IsAbs(p) {
		return p, nil
	}
	return filepath.Join(state, p), nil
}
