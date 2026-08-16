package proxy

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// TestFlightGroupPanicDoesNotBlockSubsequentCalls reproduces the reported
// symptom: after a flight's leader panics, a later request for the same key
// must not wait forever on a result that will never arrive.
func TestFlightGroupPanicDoesNotBlockSubsequentCalls(t *testing.T) {
	var g flightGroup
	const key = "resource"

	// A panicking leader must not leave an in-flight entry blocking later calls.
	var firstPanicked atomic.Bool
	func() {
		defer func() {
			if recover() != nil {
				firstPanicked.Store(true)
			}
		}()
		g.Do(key, func() (any, error) { panic("boom") })
	}()
	if !firstPanicked.Load() {
		t.Fatal("expected the panicking leader to re-throw its panic")
	}

	// A subsequent call for the same key must run a fresh fn and complete.
	var ranFresh atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.Do(key, func() (any, error) {
			ranFresh.Store(true)
			return "ok", nil
		})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("subsequent request blocked after a previous panic")
	}
	if !ranFresh.Load() {
		t.Fatal("expected a fresh execution after the panicked entry was cleared")
	}
}

// TestFlightGroupPanicUnblocksWaiters verifies that a caller already waiting
// on an in-flight call is released (with an error) when the leader panics,
// rather than blocking forever.
func TestFlightGroupPanicUnblocksWaiters(t *testing.T) {
	var g flightGroup
	const key = "resource"

	started := make(chan struct{})
	release := make(chan struct{})

	// Leader runs a fn that waits to be released and then panics.
	leaderDone := make(chan struct{})
	var leaderPanicked atomic.Bool
	go func() {
		defer close(leaderDone)
		defer func() {
			if recover() != nil {
				leaderPanicked.Store(true)
			}
		}()
		g.Do(key, func() (any, error) {
			close(started)
			<-release
			panic("boom")
		})
	}()
	<-started

	// Waiter attaches to the in-flight call and blocks on call.done.
	waiterDone := make(chan struct{})
	var waiterErr error
	go func() {
		defer close(waiterDone)
		_, waiterErr, _ = g.Do(key, func() (any, error) { return "should-not-run", nil })
	}()

	// Give the waiter time to attach to the in-flight call before the panic.
	time.Sleep(100 * time.Millisecond)
	close(release)

	select {
	case <-waiterDone:
	case <-time.After(2 * time.Second):
		t.Fatal("waiter blocked forever after the leader panicked")
	}
	if !errors.Is(waiterErr, errFlightPanic) {
		t.Fatalf("waiter err = %v, want errFlightPanic", waiterErr)
	}
	<-leaderDone
	if !leaderPanicked.Load() {
		t.Fatal("expected the leader to re-throw its panic")
	}
}
