package store

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked is returned by TryLock when another holder owns the lock.
var ErrLocked = errors.New("lock is held by another process")

// Lock is an exclusive advisory flock on a lock file. The kernel releases it
// automatically when the holding process exits. Callers must follow the lock
// order project.lock → run.lock → branch.lock and never nest config.lock.
type Lock struct {
	f *os.File
}

// AcquireLock blocks until it holds an exclusive lock on path, creating the
// file and its parent directories if needed.
func AcquireLock(path string) (*Lock, error) {
	return lock(path, syscall.LOCK_EX)
}

// TryLock acquires an exclusive lock on path without blocking, returning
// ErrLocked if it is already held.
func TryLock(path string) (*Lock, error) {
	return lock(path, syscall.LOCK_EX|syscall.LOCK_NB)
}

func lock(path string, how int) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, &os.PathError{Op: "flock", Path: path, Err: err}
	}
	return &Lock{f: f}, nil
}

// Release unlocks and closes the lock file. It is safe to call more than once.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	if cerr := l.f.Close(); err == nil {
		err = cerr
	}
	l.f = nil
	return err
}
