package desiredstate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestRetryUntilSucceeds(t *testing.T) {
	attempts, failures, done := 0, 0, false
	retryUntil(t.Context(), func(context.Context) error {
		if attempts++; attempts < 3 {
			return errors.New("down")
		}
		return nil
	}, time.Second, time.Millisecond, 2*time.Millisecond, func(error) { failures++ }, func() { done = true })
	assert.Equal(t, 3, attempts)
	assert.Equal(t, 2, failures)
	assert.True(t, done)
}

func TestRetryUntilStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		retryUntil(ctx, func(context.Context) error { return errors.New("down") }, time.Second, time.Hour, time.Hour, nil, nil)
	}()
	cancel()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not stop")
	}
}
