//go:build !(darwin || linux || freebsd || openbsd || netbsd || dragonfly || windows)

package cloudsync

// tryCacheLock is a no-op where file locking is unavailable. Writes stay
// atomic, but concurrent passes can still overwrite each other.
func tryCacheLock(string) (unlock func(), ok bool, err error) {
	return func() {}, true, nil
}
