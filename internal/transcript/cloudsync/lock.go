package cloudsync

import (
	"context"
	"errors"
	"path/filepath"
	"time"
)

// lockPollInterval is how often a waiting cache lock is retried.
const lockPollInterval = 50 * time.Millisecond

// LockCache waits until it holds an exclusive lock for one cached session.
// Backfill and the daemon share the cache, and a transcript is replaced as a
// whole, so two writers of the same session must not overlap. The kernel
// drops the lock if the process exits.
func LockCache(ctx context.Context, dir, id string) (unlock func(), err error) {
	if dir == "" || !SafeID(id) {
		return nil, errors.New("lock cache file")
	}
	path := filepath.Join(dir, "."+id+".lock")
	for {
		unlock, ok, err := tryCacheLock(path)
		if err != nil {
			return nil, err
		}
		if ok {
			return unlock, nil
		}
		timer := time.NewTimer(lockPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
