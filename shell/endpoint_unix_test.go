//go:build !windows

package shell

import (
	"os"
	"testing"
)

// checkPrivate checks that only the file's owner may read or write it.
func checkPrivate(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Errorf("mode of %s: %v, %v; want 0600", path, info.Mode().Perm(), err)
	}
}
