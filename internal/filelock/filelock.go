// Package filelock is a cross-process exclusive lock on a file, held with
// flock(2). zen processes (the watch daemon, `zen work`, `zen review`,
// `zen repo add`) run concurrently, and an in-process mutex does not stop
// two of them changing the same repository or config file at once.
package filelock

import (
	"fmt"
	"os"
	"syscall"
)

// Lock is a held flock on one lock file.
type Lock struct {
	file *os.File
}

// Acquire blocks until no other process holds the flock on path, creating
// the file if needed. The file's contents are never used; only the lock is.
func Acquire(path string) (*Lock, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening lock %s: %w", path, err)
	}
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return &Lock{file: file}, nil
}

// Release unlocks and closes the lock. It is safe to call more than once.
func (l *Lock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	unlockErr := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	closeErr := l.file.Close()
	l.file = nil
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}
