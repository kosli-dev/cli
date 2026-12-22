package main

import (
	"bytes"
	"context"
	"os"
	"slices"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// interruptRecorder stands in for the process: it records the exit codes
// kosli would have ended with.
type interruptRecorder struct {
	signals chan os.Signal
	errOut  bytes.Buffer
	mu      sync.Mutex
	codes   []int
}

func (r *interruptRecorder) exit(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.codes = append(r.codes, code)
}

func (r *interruptRecorder) exitCodes() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.codes)
}

// startInterrupts returns a context watched for the recorder's signals. The
// watch ends with the test.
func startInterrupts(t *testing.T) (context.Context, *interruptRecorder) {
	t.Helper()
	r := &interruptRecorder{signals: make(chan os.Signal)}
	ctx := withInterrupts(context.Background(), r.signals, &r.errOut, r.exit)
	t.Cleanup(func() { close(r.signals) })
	return ctx, r
}

func (r *interruptRecorder) send(sig os.Signal) {
	r.signals <- sig
	synctest.Wait()
}

func TestFirstInterruptCancelsTheContextWithTheSignalAsItsCause(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(signalName(sig), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, r := startInterrupts(t)
				require.NoError(t, ctx.Err())
				_, interrupted := interruptSignal(ctx)
				require.False(t, interrupted)

				r.send(sig)

				require.ErrorIs(t, ctx.Err(), context.Canceled)
				got, interrupted := interruptSignal(ctx)
				require.True(t, interrupted)
				require.Equal(t, sig, got)
				require.Empty(t, r.exitCodes())
			})
		})
	}
}

func TestInterruptedCommandIsEndedWhenItDoesNotReturnInTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, r := startInterrupts(t)
		r.send(syscall.SIGTERM)

		time.Sleep(interruptGrace - time.Millisecond)
		synctest.Wait()
		require.Empty(t, r.exitCodes())

		time.Sleep(time.Millisecond)
		synctest.Wait()
		require.Equal(t, []int{143}, r.exitCodes())
		require.Equal(t, "Error: the command did not stop within 10s of SIGTERM\n", r.errOut.String())
	})
}

func TestSecondInterruptEndsKosliAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, r := startInterrupts(t)
		r.send(syscall.SIGINT)
		r.send(syscall.SIGTERM)

		require.Equal(t, []int{130}, r.exitCodes())
		require.Equal(t, "Error: interrupted again, stopping at once\n", r.errOut.String())
	})
}

func TestInterruptsDoNotEndKosliWhileABuildRuns(t *testing.T) {
	t.Run("the wait starts when the build has ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, r := startInterrupts(t)
			buildEnded := holdInterruptExit(ctx)
			r.send(syscall.SIGTERM)
			require.ErrorIs(t, ctx.Err(), context.Canceled)

			time.Sleep(3 * interruptGrace)
			synctest.Wait()
			require.Empty(t, r.exitCodes())

			buildEnded()
			time.Sleep(interruptGrace - time.Millisecond)
			synctest.Wait()
			require.Empty(t, r.exitCodes())

			time.Sleep(time.Millisecond)
			synctest.Wait()
			require.Equal(t, []int{143}, r.exitCodes())
		})
	})

	t.Run("a second interrupt acts when the build has ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, r := startInterrupts(t)
			buildEnded := holdInterruptExit(ctx)
			r.send(syscall.SIGINT)
			r.send(syscall.SIGINT)
			require.Empty(t, r.exitCodes())

			buildEnded()
			require.Equal(t, []int{130}, r.exitCodes())
		})
	})

	t.Run("a build that starts after the interrupt is not cut short by the wait already running", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, r := startInterrupts(t)
			r.send(syscall.SIGTERM)
			time.Sleep(interruptGrace / 2)
			buildEnded := holdInterruptExit(ctx)

			time.Sleep(3 * interruptGrace)
			synctest.Wait()
			require.Empty(t, r.exitCodes())

			buildEnded()
			time.Sleep(interruptGrace - time.Millisecond)
			synctest.Wait()
			require.Empty(t, r.exitCodes())

			time.Sleep(time.Millisecond)
			synctest.Wait()
			require.Equal(t, []int{143}, r.exitCodes())
		})
	})

	t.Run("a context that is not watched has nothing to hold", func(t *testing.T) {
		holdInterruptExit(context.Background())()
	})
}
