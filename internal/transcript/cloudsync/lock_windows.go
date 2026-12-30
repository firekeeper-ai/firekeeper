//go:build windows

package cloudsync

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryCacheLock takes an exclusive LockFileEx lock on path without blocking.
// It reports false with no error when another process holds the lock.
func tryCacheLock(path string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, errors.New("open cache lock")
	}
	overlapped := new(windows.Overlapped)
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, overlapped)
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, errors.New("lock cache file")
	}
	return func() { f.Close() }, true, nil
}
