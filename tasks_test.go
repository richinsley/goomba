package goomba

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunBounded(t *testing.T) {
	errA, errB := errors.New("a"), errors.New("b")
	var inflight, peak atomic.Int64
	err := runBounded(context.Background(), 20, 3, func(ctx context.Context, i int) error {
		n := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		switch i {
		case 2:
			// Fails late, but has the lowest index of the real failures.
			time.Sleep(50 * time.Millisecond)
			return errB
		case 1:
			<-ctx.Done()
			return ctx.Err()
		case 0:
			time.Sleep(10 * time.Millisecond)
			return errA
		}
		return nil
	})
	if !errors.Is(err, errA) {
		t.Errorf("err = %v, want a", err)
	}
	if peak.Load() > 3 {
		t.Errorf("%d in flight", peak.Load())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	if err := runBounded(ctx, 5, 2, func(ctx context.Context, i int) error { ran = true; return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	_ = ran
	if err := runBounded(context.Background(), 0, 0, nil); err != nil {
		t.Error(err)
	}
}
