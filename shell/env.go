package shell

import (
	"os"
	"regexp"
	"strings"

	"github.com/adrianliechti/roomette"
)

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// hostEnv passes the host's locale to every session and proxy settings
// only to guests that can use the host's network.
// The proxy servers are Roomette's account of them: environ's, else the
// system's, with one on the host's loopback reached at the host's address.
func hostEnv(environ []string, policy roomette.NetworkPolicy) []string {
	var env []string
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if value != "" && envName.MatchString(name) &&
			(name == "LANG" || name == "LANGUAGE" || strings.HasPrefix(name, "LC_")) {
			env = append(env, kv)
		}
	}
	if policy == roomette.NetworkDefault {
		env = append(env, roomette.Proxies(environ)...)
	}
	return env
}

func (g guestSettings) sessionEnv() []string { return hostEnv(os.Environ(), g.NetworkPolicy) }
