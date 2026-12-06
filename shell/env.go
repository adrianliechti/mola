package shell

import (
	"os"
	"regexp"
	"strings"

	"github.com/adrianliechti/roomette"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// hostEnv returns the host's locale and proxy servers for a guest session.
// The proxy servers are Roomette's account of them: environ's, else the
// system's, with one on the host's loopback reached at the host's address.
func hostEnv(environ []string) []string {
	var env []string
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if value != "" && envName.MatchString(name) &&
			(name == "LANG" || name == "LANGUAGE" || strings.HasPrefix(name, "LC_")) {
			env = append(env, kv)
		}
	}
	return append(env, roomette.Proxies(environ)...)
}

func sessionEnv() []string { return hostEnv(os.Environ()) }
