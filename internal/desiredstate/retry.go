package desiredstate

import (
	"context"
	"time"
)

// Index retry intervals: the first wait after a failure, and the longest.
const (
	indexRetryFirst = 5 * time.Second
	indexRetryMax   = 2 * time.Minute
)

// EnsureIndexesInBackground creates the store's indexes, repeating a failed
// attempt with a growing wait until one succeeds or ctx ends. Without the
// index every list scans the whole collection, so a MongoDB that is down at
// startup must still get it once it is back. failed is called after each
// failed attempt and done after the successful one; both may be nil.
func EnsureIndexesInBackground(ctx context.Context, ensure func(context.Context) error, timeout time.Duration, failed func(error), done func()) {
	retryUntil(ctx, ensure, timeout, indexRetryFirst, indexRetryMax, failed, done)
}

func retryUntil(ctx context.Context, attempt func(context.Context) error, timeout, first, maxWait time.Duration, failed func(error), done func()) {
	wait := first
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		err := attempt(attemptCtx)
		cancel()
		if err == nil {
			if done != nil {
				done()
			}
			return
		}
		if ctx.Err() != nil {
			return
		}
		if failed != nil {
			failed(err)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		wait = min(2*wait, maxWait)
	}
}
