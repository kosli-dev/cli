// Package poll repeats a read, backing off, until it reports done.
package poll

import (
	"context"
	"fmt"
	"time"
)

// Options must have Initial and Max positive. Timeout bounds the polling, not a
// read in flight, so one slow read can overrun it. With a Timeout that is not
// positive there is one read and no wait.
type Options struct {
	Timeout time.Duration
	Initial time.Duration
	Max     time.Duration
}

// Or fills each field that is not positive from defaults.
func (o Options) Or(defaults Options) Options {
	if o.Timeout <= 0 {
		o.Timeout = defaults.Timeout
	}
	if o.Initial <= 0 {
		o.Initial = defaults.Initial
	}
	if o.Max <= 0 {
		o.Max = defaults.Max
	}
	return o
}

// ExpiredError says the budget ran out before the read reported done.
type ExpiredError struct {
	Waited time.Duration
}

func (e *ExpiredError) Error() string {
	return fmt.Sprintf("still pending after %s", e.Waited)
}

// Until calls read until it reports done, read fails, ctx ends, or the budget
// expires. The last wait is cut to what is left of the budget, so the last read
// is made as the budget ends. It returns a value only when read reported it
// done. Cancelling ctx cannot abort a read in flight.
func Until[T any](ctx context.Context, options Options, read func() (T, bool, error)) (T, error) {
	var zero T
	// Measured, because a slow read can overrun the budget.
	started := time.Now()
	interval := options.Initial

	for {
		// Checked first, so a cancelled caller sends no read.
		if err := ctx.Err(); err != nil {
			return zero, err
		}

		value, done, err := read()
		if err != nil {
			// The HTTP client has already retried transient errors.
			return zero, err
		}
		if done {
			return value, nil
		}

		waited := time.Since(started)
		if waited >= options.Timeout {
			return zero, &ExpiredError{Waited: waited.Round(time.Millisecond)}
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-time.After(min(interval, options.Timeout-waited)):
		}
		interval = nextInterval(interval, options.Max)
	}
}

func nextInterval(current, max time.Duration) time.Duration {
	if doubled := current * 2; doubled < max {
		return doubled
	}
	return max
}
