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

// The guest's resources: Config's, else the environment's, else those of
// the config file in the state directory, else the defaults below.
type resources struct {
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
	settingCPUs   = "cpus"
	settingMemory = "memory"
	settingDisk   = "disk"
)

func settingEnv(setting string) string { return "MOLA_" + strings.ToUpper(setting) }

// resourcesFor resolves cfg's resources for the guest of the state
// directory. A setting of 0 is the default. The client hands what it
// resolved to the worker, which then resolves the same.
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
	r := resources{CPUs: cfg.CPUs, Memory: cfg.Memory, Disk: cfg.DiskSize}
	if r.CPUs == 0 {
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
	if r.Disk < templateSize {
		return fmt.Errorf("the disk grows to at least %s, not %s", size.Format(templateSize), size.Format(r.Disk))
	}
	return nil
}

// defaultCPUs is the guest's CPUs on a host with n logical processors.
func defaultCPUs(n int) int {
	return min(max(n, 1), roomette.MaxCPUs)
}

// defaultMemory is the guest's memory on a host with total bytes of
// physical memory, or 0 if it is not known.
func defaultMemory(goos string, total int64) int64 {
	if total <= 0 {
		return roomette.DefaultMemory
	}
	m := total / 2 &^ (1<<30 - 1)
	return min(max(m, roomette.DefaultMemory), roomette.MaxMemory)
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
		case name != settingCPUs && name != settingMemory && name != settingDisk:
			return nil, fmt.Errorf("%s:%d: no setting %q (cpus, memory and disk are)", path, line, name)
		}
		settings[name] = value
	}
	return settings, s.Err()
}
