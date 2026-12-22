package images

import (
	"context"
	"sync"
	"sync/atomic"
)

// flight shares the work of concurrent calls with the same key. Unlike
// x/sync/singleflight, the work does not depend on the first caller: it is
// cancelled once every caller has gone.
type flight[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

type call[T any] struct {
	f       *flight[T]
	key     string
	charged atomic.Int64 // what the work counts against the size limit so far
	cancel  context.CancelFunc
	waiters int
	done    chan struct{}
	val     T
	err     error
}

func (f *flight[T]) do(ctx context.Context, key string, work func(context.Context) (T, error)) (T, error) {
	return f.join(ctx, key, func(ctx context.Context, _ *atomic.Int64) (T, error) { return work(ctx) }).wait(ctx)
}

// join starts the work or joins it. Each join needs one wait.
func (f *flight[T]) join(ctx context.Context, key string, work func(context.Context, *atomic.Int64) (T, error)) *call[T] {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls[key]
	if c == nil {
		wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		c = &call[T]{f: f, key: key, cancel: cancel, done: make(chan struct{})}
		if f.calls == nil {
			f.calls = map[string]*call[T]{}
		}
		f.calls[key] = c
		go func() {
			c.val, c.err = work(wctx, &c.charged)
			f.forget(c)
			cancel()
			close(c.done)
		}()
	}
	c.waiters++
	return c
}

func (f *flight[T]) forget(c *call[T]) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls[c.key] == c {
		delete(f.calls, c.key)
	}
}

func (c *call[T]) wait(ctx context.Context) (T, error) {
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
	}
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	if c.waiters--; c.waiters == 0 {
		c.cancel()
		if c.f.calls[c.key] == c { // a new caller must not join cancelled work
			delete(c.f.calls, c.key)
		}
	}
	var zero T
	return zero, ctx.Err()
}
