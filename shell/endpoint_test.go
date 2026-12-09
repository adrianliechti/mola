package shell

import (
	"os"
	"path/filepath"
	"testing"
)

// The worker's endpoint holds the key that a session signs in with: only
// the user may read it, on every system.
func TestWorkerEndpointPrivate(t *testing.T) {
	path := endpointPath(t.TempDir())
	err := atomicFile(path, func(f *os.File) error {
		if err := restrictWorkerEndpoint(f); err != nil {
			return err
		}
		_, err := f.WriteString("{}\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{}\n" {
		t.Fatalf("endpoint %q, %v", data, err)
	}
	checkPrivate(t, path)
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("files beside the endpoint: %v", entries)
	}
}
