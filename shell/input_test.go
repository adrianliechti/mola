package shell

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a buffer that one goroutine writes and another reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The copy of a session's input ends when the session does, though it
// waits in a read of a pipe that has nothing to read: a poll on macOS and
// Linux, a cancelled read on Windows. The input stays the caller's, open,
// and nothing more of it is read.
func TestCopyFileInputCancel(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithCancel(t.Context())
	var got syncBuffer
	done := make(chan error, 1)
	go func() { done <- copyFileInput(ctx, &got, r) }()
	if _, err := w.Write([]byte("typed")); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); got.String() != "typed" && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if got.String() != "typed" {
		t.Fatalf("copied %q", got.String())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the copy still waits for input after its session ended")
	}
	if _, err := w.Write([]byte("later")); err != nil {
		t.Fatal(err)
	}
	later := make([]byte, 5)
	if _, err := io.ReadFull(r, later); err != nil || string(later) != "later" {
		t.Fatalf("the input after the copy: %q, %v", later, err)
	}
	if got.String() != "typed" {
		t.Errorf("copied %q after the session ended", got.String())
	}
}

// Input from a pipe or a file is copied to its end.
func TestCopyFileInputEnd(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	go func() {
		w.Write(bytes.Repeat([]byte("piped "), 20000))
		w.Close()
	}()
	var got syncBuffer
	if err := copyFileInput(t.Context(), &got, r); err != nil || got.String() != string(bytes.Repeat([]byte("piped "), 20000)) {
		t.Errorf("from a pipe: %d bytes, %v", len(got.String()), err)
	}
	path := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(path, []byte("from a file"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var fromFile syncBuffer
	if err := copyFileInput(t.Context(), &fromFile, f); err != nil || fromFile.String() != "from a file" {
		t.Errorf("from a file: %q, %v", fromFile.String(), err)
	}
}
