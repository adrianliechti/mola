package shell

import (
	"slices"
	"strings"
	"testing"

	"github.com/adrianliechti/roomette"
)

func TestHostEnv(t *testing.T) {
	environ := []string{
		"LANG=de_CH.UTF-8", "LC_CTYPE=UTF-8", "LANGUAGE=de:en", "LC_EMPTY=",
		"http_proxy=http://127.0.0.1:3128", "no_proxy=.internal",
		"PATH=/opt/homebrew/bin", "HOME=/Users/someone", "=C:=C:\\", "LC_BAD-NAME=x",
	}
	got := hostEnv(environ, roomette.NetworkDefault)
	want := []string{
		"LANG=de_CH.UTF-8", "LC_CTYPE=UTF-8", "LANGUAGE=de:en",
		"http_proxy=http://" + roomette.HostIP + ":3128", "HTTP_PROXY=http://" + roomette.HostIP + ":3128",
	}
	if len(got) != 7 || !slices.Equal(got[:5], want) || !strings.HasPrefix(got[5], "no_proxy=.internal,localhost,") {
		t.Errorf("hostEnv:\n got %q\nwant %q and no_proxy", got, want)
	}
	for _, policy := range []roomette.NetworkPolicy{roomette.NetworkIsolated, roomette.NetworkPublicOnly} {
		if got := hostEnv(environ, policy); !slices.Equal(got, want[:3]) {
			t.Errorf("policy %d passed %q", policy, got)
		}
	}
	if got := hostEnv([]string{"TERM=xterm", "SSH_AUTH_SOCK=/tmp/agent"}, roomette.NetworkDefault); len(got) != 0 && !strings.HasPrefix(got[0], "http") {
		t.Errorf("unrelated variables passed: %q", got)
	}
}
