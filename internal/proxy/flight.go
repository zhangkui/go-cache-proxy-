package proxy

import (
	"errors"
	"sync"
)

// errFlightPanic is surfaced to callers that waited on a flight whose leader
// panicked. The leader re-throws the panic so its own stack can recover; a
// waiting caller cannot re-throw, so it observes this error instead of
// blocking forever on a call whose result was never produced.
var errFlightPanic = errors.New("flight call panicked")

type flightCall struct {
	done  chan struct{}
	value any
	err   error
}
type flightGroup struct {
	mu    sync.Mutex
	calls map[string]*flightCall
}

func (g *flightGroup) Do(key string, fn func() (any, error)) (any, error, bool) {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall)
	}
	if call, ok := g.calls[key]; ok {
		g.mu.Unlock()
		<-call.done
		return call.value, call.err, true
	}
	call := &flightCall{done: make(chan struct{})}
	g.calls[key] = call
	g.mu.Unlock()

	g.doCall(call, key, fn)
	return call.value, call.err, false
}

// doCall runs fn for the leader of a flight. If fn panics, the panic is
// captured so the in-flight entry is still torn down — done is closed (so
// waiters stop blocking) and the key is removed (so later requests start a
// fresh flight instead of waiting on a result that will never arrive). The
// original panic is then re-thrown for the leader's own handler to recover.
func (g *flightGroup) doCall(call *flightCall, key string, fn func() (any, error)) {
	panicked := false
	var panicValue any
	func() {
		defer func() {
			if r := recover(); r != nil {
				panicked = true
				panicValue = r
			}
		}()
		call.value, call.err = fn()
	}()
	if panicked {
		call.value = nil
		call.err = errFlightPanic
	}
	close(call.done)
	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	if panicked {
		panic(panicValue)
	}
}
