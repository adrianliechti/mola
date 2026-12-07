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
	for _, args := range [][]string{{"-c"}, {"--cd", "relative"}, {"--home"}, {"--exec"}} {
		if _, err := parse(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
