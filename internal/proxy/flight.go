package proxy

import "sync"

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
	call.value, call.err = fn()
	close(call.done)
	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()
	return call.value, call.err, false
}
