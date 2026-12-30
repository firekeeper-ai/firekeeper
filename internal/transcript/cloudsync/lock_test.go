package cloudsync

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockCacheExclusive(t *testing.T) {
	dir := t.TempDir()
	id := "bc-00000000-0000-4000-8000-000000000001"
	unlock, err := LockCache(context.Background(), dir, id)
	if err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		_, err := LockCache(ctx, dir, id)
		close(held)
		done <- err
	}()
	<-held
	if err := <-done; err == nil {
		t.Fatal("second locker acquired the cache lock while it was held")
	}
	unlock()
	unlock2, err := LockCache(context.Background(), dir, id)
	if err != nil {
		t.Fatal(err)
	}
	unlock2()
	if _, err := os.Stat(filepath.Join(dir, "."+id+".lock")); err != nil {
		t.Fatal(err)
	}
}

func TestLockCacheRejectsUnsafeID(t *testing.T) {
	if _, err := LockCache(context.Background(), t.TempDir(), "../x"); err == nil {
		t.Fatal("unsafe id was locked")
	}
	if _, err := LockCache(context.Background(), "", "ok"); err == nil {
		t.Fatal("empty directory was locked")
	}
}
