package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/adrianliechti/mola/shell"
)

func TestEmbeddedHelp(t *testing.T) {
	var out bytes.Buffer
	c := Command{Name: "mytool shell", Config: shell.Config{Stdout: &out}}
	code, err := c.Run(t.Context(), []string{"--help"})
	if err != nil || code != 0 || !strings.Contains(out.String(), "Usage: mytool shell [") {
		t.Fatalf("help returned %d, %v: %s", code, err, &out)
	}
}

func TestGuestArguments(t *testing.T) {
	o, err := parse([]string{"--cd", "/tmp", "--no-drives", "--no-host-commands", "-c", "echo \"$1\"", "bash", "--help"})
	if err != nil || o.dir != "/tmp" || !o.noDrives || !o.noHost || strings.Join(o.command, "|") != "/bin/bash|-c|echo \"$1\"|bash|--help" {
		t.Fatalf("parse: %#v %v", o, err)
	}
	o, err = parse([]string{"--distro", "rhel.erofs.zst", "true"})
	if err != nil || o.distro != "rhel.erofs.zst" || strings.Join(o.command, "|") != "true" {
		t.Fatalf("parse distro: %#v %v", o, err)
	}
	o, err = parse([]string{"--cpus", "4", "--memory", "6G", "--disk", "256G", "true"})
	if err != nil || o.cpus != 4 || o.memory != 6<<30 || o.disk != 256<<30 || strings.Join(o.command, "|") != "true" {
		t.Fatalf("parse resources: %#v %v", o, err)
	}
	for _, args := range [][]string{{"-c"}, {"--cd", "relative"}, {"--home"}, {"--exec"}, {"--distro"}, {"--distro", ""},
		{"--cpus"}, {"--cpus", "0"}, {"--cpus", "many"}, {"--memory", "6"}, {"--memory", "0G"}, {"--disk"}, {"--disk", "1T2"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
