//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package cloudsync

import (
	"errors"
	"os"
	"syscall"
)

// tryCacheLock takes an exclusive flock on path without blocking. It reports
// false with no error when another process holds the lock.
func tryCacheLock(path string) (unlock func(), ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, errors.New("open cache lock")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, errors.New("lock cache file")
	}
	return func() { f.Close() }, true, nil
}
