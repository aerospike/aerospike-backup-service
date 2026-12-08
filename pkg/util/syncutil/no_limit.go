package syncutil

import "context"

// NoLimit is a Limiter that never blocks.
type NoLimit struct{}

var _ Limiter = NoLimit{}

// Acquire returns at once.
func (NoLimit) Acquire(context.Context, int64) error { return nil }

// Release does nothing.
func (NoLimit) Release(int64) {}

// TryAcquire always succeeds.
func (NoLimit) TryAcquire(int64) bool { return true }
