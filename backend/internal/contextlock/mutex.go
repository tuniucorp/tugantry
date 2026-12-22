// Package contextlock provides a cancellable process-local mutex.
package contextlock

import (
	"context"
	"sync"
)

// Mutex must not be copied after use. Its zero value is unlocked.
type Mutex struct {
	once sync.Once
	gate chan struct{}
}

func (m *Mutex) LockContext(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.once.Do(func() { m.gate = make(chan struct{}, 1) })
	select {
	case m.gate <- struct{}{}:
		// Cancellation and acquisition may become ready together.
		if err := ctx.Err(); err != nil {
			m.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Mutex) Lock()   { _ = m.LockContext(context.Background()) }
func (m *Mutex) Unlock() { <-m.gate }
