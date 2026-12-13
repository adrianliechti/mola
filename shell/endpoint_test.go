package shell

import (
	"bytes"
	"os"
	"testing"
)

// The worker's endpoint holds the key that a session signs in with: only
// the user may read it, on every system.
func TestWorkerEndpointPrivate(t *testing.T) {
	state := t.TempDir()
	path := endpointPath(state)
	// An older worker may have exited without removing its endpoint.
	if err := os.WriteFile(path, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	ep, _, err := workerIdentity(12345)
	if err != nil {
		t.Fatal(err)
	}
	remove, err := publishWorkerEndpoint(path, ep)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = remove() })
	checkPrivate(t, path)
	got, err := readWorkerEndpoint(state)
	if err != nil || got.Port != ep.Port || !bytes.Equal(got.HostKey, ep.HostKey) || !bytes.Equal(got.ClientSeed, ep.ClientSeed) {
		t.Fatalf("could not read the published endpoint: %v", err)
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 {
		t.Errorf("files after removing the endpoint: %v, %v", entries, err)
	}
}
