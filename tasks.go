package goomba

import (
	"context"
	"errors"
	"sync"
)

// progressPanic holds a value a Progress callback panicked with.
type progressPanic struct{ value any }

// errAborted is the cancellation cause runBounded gives the tasks still
// running after one failed.
var errAborted = errors.New("aborted after another task failed")

// runBounded runs fn(ctx, i) for every i in [0, n), at most limit at a time.
// The first failure cancels the context of the others and stops launching
// new ones. It returns ctx's error if ctx was cancelled, and otherwise the
// error of the lowest i that failed for a reason of its own (not the
// cancellation), so that the error reported does not depend on timing.
func runBounded(ctx context.Context, n, limit int, fn func(ctx context.Context, i int) error) error {
	inner, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	errs := make([]error, n)
	sem := make(chan struct{}, max(limit, 1))
	var wg sync.WaitGroup
launch:
	for i := range n {
		select {
		case sem <- struct{}{}:
		case <-inner.Done():
			break launch
		}
		if inner.Err() != nil {
			<-sem
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if err := fn(inner, i); err != nil {
				errs[i] = err
				cancel(errAborted)
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	var first error
	for _, err := range errs {
		if err == nil {
			continue
		}
		if first == nil {
			first = err
		}
		if !errors.Is(err, context.Canceled) && !errors.Is(err, errAborted) {
			return err
		}
	}
	return first
}
