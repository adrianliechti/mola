package cli

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/mola/shell"
	"github.com/adrianliechti/roomette"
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
	for _, tc := range []struct{ args, want []string }{
		{nil, nil},
		{[]string{"-c", "echo \"$1\"", "bash", "--help"}, []string{"/bin/bash", "-c", "echo \"$1\"", "bash", "--help"}},
		{[]string{"-c", "", "bash", "--exec", ""}, []string{"/bin/bash", "-c", "", "bash", "--exec", ""}},
		{[]string{"--", "-c", "script", "--"}, []string{"-c", "script", "--"}},
		{[]string{"--", "-"}, []string{"-"}},
		{[]string{"--exec=-", "--help"}, []string{"-", "--help"}},
		{[]string{"-e", "echo", "--", "--help", ""}, []string{"echo", "--", "--help", ""}},
		{[]string{"--exec", "--help", "-c", "hello world"}, []string{"--help", "-c", "hello world"}},
		{[]string{"printf", "--cpus", "--cd", "--", ""}, []string{"printf", "--cpus", "--cd", "--", ""}},
	} {
		var c Command
		launcher := []string{"--cd", "/tmp", "--no-drives", "--no-host-commands"}
		command, err := c.parse(append(launcher, tc.args...), io.Discard)
		if err != nil || c.Config.Dir != "/tmp" || !c.Config.DisableDrives || !c.Config.DisableHostCommands || !slices.Equal(command, tc.want) {
			t.Errorf("%q: %q, %v, config %+v", tc.args, command, err, c.Config)
		}
	}
}

func TestSettings(t *testing.T) {
	var c Command
	args, err := c.parse([]string{"--cpus", "04", "--memory", "6G", "--disk", "256G", "true"}, io.Discard)
	if err != nil || c.Config.CPUs != 4 || c.Config.Memory != 6<<30 || c.Config.DiskSize != 256<<30 || !slices.Equal(args, []string{"true"}) {
		t.Fatalf("resources: %+v, %v", c.Config, err)
	}
	for mode, want := range map[string]roomette.NetworkPolicy{"host": roomette.NetworkDefault, "public-only": roomette.NetworkPublicOnly, "isolated": roomette.NetworkIsolated} {
		args, err := c.parse([]string{"--network", mode, "echo", "--network"}, io.Discard)
		if err != nil || c.Config.NetworkPolicy != want || !slices.Equal(args, []string{"echo", "--network"}) {
			t.Errorf("network %s: %+v, %v", mode, c.Config, err)
		}
	}
}

func TestEmbeddedDefaults(t *testing.T) {
	t.Setenv("MOLA_MEMORY", "invalid")
	c := Command{Config: shell.Config{DisableDrives: true, DisableHostCommands: true, HomeDir: "chosen", NetworkPolicy: roomette.NetworkIsolated, CPUs: 3, Memory: 4 << 30, DiskSize: 16 << 30}}
	args, err := c.parse([]string{"--no-host-commands=false", "--no-drives=false", "echo"}, io.Discard)
	cfg := c.Config
	if err != nil || !slices.Equal(args, []string{"echo"}) || !cfg.DisableHostCommands || !cfg.DisableDrives || cfg.HomeDir != "chosen" || cfg.NetworkPolicy != roomette.NetworkIsolated || cfg.CPUs != 3 || cfg.Memory != 4<<30 || cfg.DiskSize != 16<<30 {
		t.Fatalf("lost caller settings: %+v, %v", cfg, err)
	}
}

func TestLauncherErrors(t *testing.T) {
	c := Command{Name: "tool shell", Config: shell.Config{Stdout: io.Discard}}
	for _, args := range [][]string{{"--network"}, {"--network", "bad"}, {"-c"}, {"--cd", "relative"}, {"--home"}, {"--home="}, {"--exec"},
		{"--cpus"}, {"--cpus", "0"}, {"--cpus", "many"}, {"--memory", "6"}, {"--memory", "0G"}, {"--disk"}, {"--disk", "1T2"},
		{"--cpus", "bad", "--cpus", "4"}, {"--network", "unknown", "--network", "host"}, {"--e", "cmd"}, {"--unknown"}, {"-"}} {
		if code, err := c.Run(t.Context(), args); code != 2 || err == nil || !strings.Contains(err.Error(), "tool shell") {
			t.Errorf("%q: code %d, err %v", args, code, err)
		}
	}
	_, w := io.Pipe()
	w.Close()
	c.Config.Stdout = w
	if code, err := c.Run(t.Context(), []string{"--help"}); code != 1 || !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("help writer: code %d, err %v", code, err)
	}
}
