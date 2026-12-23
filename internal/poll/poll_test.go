package poll

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// testOptions has a Timeout that expires only when a test shortens it.
func testOptions() Options {
	return Options{
		Timeout: 2 * time.Second,
		Initial: time.Millisecond,
		Max:     2 * time.Millisecond,
	}
}

// sequence repeats the last state once the states run out.
func sequence(states ...string) (func() (string, bool, error), *int) {
	reads := 0
	return func() (string, bool, error) {
		state := states[min(reads, len(states)-1)]
		reads++
		return state, state != "pending", nil
	}, &reads
}

func TestUntilReturnsTheFirstValueThatIsDone(t *testing.T) {
	read, reads := sequence("pending", "pending", "valid")

	value, err := Until(context.Background(), testOptions(), read)

	require.NoError(t, err)
	require.Equal(t, "valid", value)
	require.Equal(t, 3, *reads)
}

func TestUntilStopsOnAFailedRead(t *testing.T) {
	failure := errors.New("read failed")
	reads := 0
	read := func() (string, bool, error) {
		reads++
		if reads == 2 {
			return "", false, failure
		}
		return "pending", false, nil
	}

	value, err := Until(context.Background(), testOptions(), read)

	require.ErrorIs(t, err, failure)
	require.Empty(t, value)
	require.Equal(t, 2, reads, "a failed read ends the wait rather than being polled through")
}

func TestUntilStopsWhenTheCallerGivesUp(t *testing.T) {
	read, reads := sequence("pending")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	value, err := Until(ctx, testOptions(), read)

	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, value)
	require.Equal(t, 0, *reads, "a cancelled wait reads nothing")
}

func TestUntilGivesUpWithTheTimeItWaitedAndNoValue(t *testing.T) {
	read, _ := sequence("pending")
	options := testOptions()
	options.Timeout = 20 * time.Millisecond

	value, err := Until(context.Background(), options, read)

	require.Empty(t, value, "a wait that expired must never carry a value")
	var expired *ExpiredError
	require.True(t, errors.As(err, &expired), "expected an expired error, got %T", err)
	// Rounded to the millisecond before it is reported, so allow that much.
	require.GreaterOrEqual(t, expired.Waited+time.Millisecond, options.Timeout)
	require.Equal(t, expired.Waited.Round(time.Millisecond), expired.Waited)
}

func TestNextIntervalDoublesUpToTheCeiling(t *testing.T) {
	const max = 5 * time.Second

	for _, test := range []struct {
		current time.Duration
		want    time.Duration
	}{
		{500 * time.Millisecond, time.Second},
		{time.Second, 2 * time.Second},
		{2 * time.Second, 4 * time.Second},
		{4 * time.Second, max},
		{max, max},
	} {
		require.Equal(t, test.want, nextInterval(test.current, max),
			"doubling %s", test.current)
	}
}

func TestOrFillsOnlyTheFieldsThatAreNotSet(t *testing.T) {
	defaults := Options{Timeout: 30 * time.Second, Initial: 500 * time.Millisecond, Max: 5 * time.Second}

	require.Equal(t, defaults, Options{}.Or(defaults))
	require.Equal(t,
		Options{Timeout: time.Second, Initial: 500 * time.Millisecond, Max: 5 * time.Second},
		Options{Timeout: time.Second}.Or(defaults))
	require.Equal(t,
		Options{Timeout: 30 * time.Second, Initial: 500 * time.Millisecond, Max: 5 * time.Second},
		Options{Timeout: -time.Second}.Or(defaults), "a negative field is not set")
}

// pendingReads is a read that is never done, and how long after start each
// call of it came.
func pendingReads(start time.Time) (func() (string, bool, error), *[]time.Duration) {
	readAt := &[]time.Duration{}
	return func() (string, bool, error) {
		*readAt = append(*readAt, time.Since(start))
		return "pending", false, nil
	}, readAt
}

// What became done during the last wait would otherwise be reported as pending.
func TestUntilReadsOnceMoreAsTheBudgetEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read, readAt := pendingReads(time.Now())
		options := Options{Timeout: 10 * time.Second, Initial: time.Second, Max: 4 * time.Second}

		_, err := Until(context.Background(), options, read)

		var expired *ExpiredError
		require.ErrorAs(t, err, &expired)
		require.Equal(t, 10*time.Second, expired.Waited)
		require.Equal(t, []time.Duration{0, time.Second, 3 * time.Second, 7 * time.Second, 10 * time.Second}, *readAt)
	})
}

func TestUntilWithNoBudgetReadsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read, readAt := pendingReads(time.Now())

		_, err := Until(context.Background(), Options{Initial: time.Second, Max: time.Second}, read)

		var expired *ExpiredError
		require.ErrorAs(t, err, &expired)
		require.Equal(t, []time.Duration{0}, *readAt)
	})
}

func TestUntilCancelledDuringAWaitReadsNothingMore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read, reads := sequence("pending")
		ctx, cancel := context.WithCancel(context.Background())
		options := Options{Timeout: time.Hour, Initial: time.Minute, Max: time.Minute}

		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, err = Until(ctx, options, read)
		}()
		synctest.Wait()
		require.Equal(t, 1, *reads)

		cancel()
		<-done

		require.ErrorIs(t, err, context.Canceled)
		require.Equal(t, 1, *reads, "a cancelled wait reads nothing more")
	})
}
