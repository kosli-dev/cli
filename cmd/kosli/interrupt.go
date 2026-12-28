package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// interruptGrace is how long a command gets to return after the first
// interrupt before kosli ends itself.
var interruptGrace = 10 * time.Second

// interruptedError is the cause of a context cancelled by an interrupt.
type interruptedError struct {
	sig syscall.Signal
}

func (e *interruptedError) Error() string {
	return "interrupted by " + signalName(e.sig)
}

func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGTERM:
		return "SIGTERM"
	default:
		return sig.String()
	}
}

// interruptSignal returns the signal that cancelled ctx, if an interrupt did.
func interruptSignal(ctx context.Context) (syscall.Signal, bool) {
	if interrupted, ok := errors.AsType[*interruptedError](context.Cause(ctx)); ok {
		return interrupted.sig, true
	}
	return 0, false
}

// interruptExitCode is the exit code of a command ended by sig, as shells
// report it.
func interruptExitCode(sig syscall.Signal) int {
	return 128 + int(sig)
}

// interruptWatch cancels a command's context on the first interrupt and ends
// the process when the command does not return: interruptGrace later, or at
// once on a second interrupt.
type interruptWatch struct {
	cancel context.CancelCauseFunc
	errOut io.Writer
	exit   func(code int)

	mu    sync.Mutex
	first syscall.Signal
	count int
	// holds counts the build commands running. kosli does not end itself
	// while there is one.
	holds int
	timer *time.Timer
}

type interruptWatchKey struct{}

// interruptContext returns the context every command runs with: SIGINT or
// SIGTERM cancels it.
func interruptContext() context.Context {
	// Room for the second interrupt while the first is being handled.
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	return withInterrupts(context.Background(), signals, logger.ErrOut, os.Exit) //nolint:forbidigo // the root of every command's context
}

// withInterrupts returns a context that the first signal received on signals
// cancels, with the signal as its cause. The watch ends when signals is closed.
func withInterrupts(parent context.Context, signals <-chan os.Signal, errOut io.Writer, exit func(code int)) context.Context {
	ctx, cancel := context.WithCancelCause(parent)
	w := &interruptWatch{cancel: cancel, errOut: errOut, exit: exit}
	go func() {
		for sig := range signals {
			if s, ok := sig.(syscall.Signal); ok {
				w.interrupt(s)
			}
		}
	}()
	return context.WithValue(ctx, interruptWatchKey{}, w)
}

func (w *interruptWatch) interrupt(sig syscall.Signal) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.count++
	if w.count == 1 {
		w.first = sig
		w.cancel(&interruptedError{sig: sig})
	}
	w.endIfDue()
}

// endIfDue ends the process on a second interrupt, and starts the wait for
// the command to return on the first. The caller holds w.mu.
func (w *interruptWatch) endIfDue() {
	if w.holds > 0 || w.count == 0 {
		return
	}
	if w.count > 1 {
		w.end("interrupted again, stopping at once")
		return
	}
	if w.timer == nil {
		w.timer = time.AfterFunc(interruptGrace, func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			// A build started during the wait. Releasing its hold starts a new one.
			if w.holds > 0 {
				w.timer = nil
				return
			}
			w.end(fmt.Sprintf("the command did not stop within %s of %s", interruptGrace, signalName(w.first)))
		})
	}
}

// end ends the process. The caller holds w.mu.
func (w *interruptWatch) end(reason string) {
	_, _ = fmt.Fprintf(w.errOut, "Error: %s\n", reason)
	w.exit(interruptExitCode(w.first))
}

// holdInterruptExit keeps kosli from ending itself after an interrupt until
// the returned function is called. A build command needs it: the build gets
// the interrupt too, and kosli must outlive it to pass on its exit code.
func holdInterruptExit(ctx context.Context) (release func()) {
	w, ok := ctx.Value(interruptWatchKey{}).(*interruptWatch)
	if !ok {
		return func() {}
	}
	w.mu.Lock()
	w.holds++
	w.mu.Unlock()
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.holds--
		w.endIfDue()
	}
}
