package contextlock

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestMutexSerializesConcurrentCallers(t *testing.T) {
	var lock Mutex
	var group sync.WaitGroup
	count := 0
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < 50; j++ {
				if err := lock.LockContext(context.Background()); err != nil {
					t.Error(err)
					return
				}
				count++
				lock.Unlock()
			}
		}()
	}
	group.Wait()
	if count != 400 {
		t.Fatalf("count=%d", count)
	}
}

func TestCancelledWaiterDoesNotAcquireOrPoisonMutex(t *testing.T) {
	var lock Mutex
	lock.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := lock.LockContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
	lock.Unlock()
	if err := lock.LockContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	lock.Unlock()
	if err := lock.LockContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expired context acquired an unlocked mutex")
	}
}
