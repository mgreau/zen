package filelock

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestAcquireExcludes checks that a second Acquire on the same path waits
// for the first to be released. Each Acquire opens its own file descriptor,
// and flock locks are per open file description, so this exercises the same
// exclusion two processes get.
func TestAcquireExcludes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}

	acquired := make(chan *Lock)
	go func() {
		second, err := Acquire(path)
		if err != nil {
			t.Error(err)
		}
		acquired <- second
	}()

	select {
	case <-acquired:
		t.Fatal("second Acquire returned while the first lock was held")
	case <-time.After(100 * time.Millisecond):
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	select {
	case second := <-acquired:
		second.Release()
	case <-time.After(5 * time.Second):
		t.Fatal("second Acquire did not return after Release")
	}
}

func TestAcquireSerializesCriticalSections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	counter := filepath.Join(t.TempDir(), "n")
	if err := os.WriteFile(counter, []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, err := Acquire(path)
			if err != nil {
				t.Error(err)
				return
			}
			defer l.Release()
			b, _ := os.ReadFile(counter)
			time.Sleep(5 * time.Millisecond)
			os.WriteFile(counter, append(b, 'x'), 0o600)
		}()
	}
	wg.Wait()
	if b, _ := os.ReadFile(counter); len(b) != 8 {
		t.Errorf("counter = %d, want 8 (a read-modify-write was lost)", len(b))
	}
}

func TestReleaseTwice(t *testing.T) {
	l, err := Acquire(filepath.Join(t.TempDir(), "x.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Errorf("second Release = %v, want nil", err)
	}
}
