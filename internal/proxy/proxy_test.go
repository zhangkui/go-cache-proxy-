package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func newProxy(t *testing.T, upstream string) *Proxy {
	t.Helper()
	parsed, err := url.Parse(upstream)
	if err != nil {
		t.Fatal(err)
	}
	service, err := New(Config{Upstream: parsed, Capacity: 2, DefaultTTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return service
}
func TestGetCachesUpstreamResponse(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Cache-Control", "max-age=60")
		_, _ = w.Write([]byte("value"))
	}))
	defer upstream.Close()
	service := newProxy(t, upstream.URL)
	for index := 0; index < 2; index++ {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://proxy.local/items?id=7", nil)
		service.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || recorder.Body.String() != "value" {
			t.Fatalf("unexpected response: %d %q", recorder.Code, recorder.Body.String())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls.Load())
	}
}
func TestWarmPopulatesCache(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); _, _ = w.Write([]byte("ready")) }))
	defer upstream.Close()
	service := newProxy(t, upstream.URL)
	payload, _ := json.Marshal(map[string][]string{"urls": {"/ready"}})
	warm := httptest.NewRequest(http.MethodPost, "http://proxy.local/warm", bytes.NewReader(payload))
	response := httptest.NewRecorder()
	service.ServeHTTP(response, warm)
	if response.Code != http.StatusOK {
		t.Fatalf("warm response = %d", response.Code)
	}
	request := httptest.NewRequest(http.MethodGet, "http://proxy.local/ready", nil)
	response = httptest.NewRecorder()
	service.ServeHTTP(response, request)
	if response.Header().Get("X-Cache") != "HIT" || calls.Load() != 1 {
		t.Fatalf("expected warmed response, status=%q calls=%d", response.Header().Get("X-Cache"), calls.Load())
	}
}
func TestManagementMethodRestrictions(t *testing.T) {
	service := newProxy(t, "http://example.test")
	response := httptest.NewRecorder()
	service.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "http://proxy.local/healthz", nil))
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("unexpected method response: %d", response.Code)
	}
}

func TestClientCancellationCancelsUpstreamRequest(t *testing.T) {
	upstreamStarted := make(chan struct{})
	upstreamCanceled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(upstreamStarted)
		<-r.Context().Done()
		close(upstreamCanceled)
	}))
	defer upstream.Close()

	service := newProxy(t, upstream.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodPost, "http://proxy.local/items", nil).WithContext(ctx)
	response := httptest.NewRecorder()
	completed := make(chan struct{})
	go func() {
		service.ServeHTTP(response, request)
		close(completed)
	}()

	select {
	case <-upstreamStarted:
	case <-time.After(time.Second):
		t.Fatal("upstream request did not start")
	}
	cancel()

	select {
	case <-upstreamCanceled:
	case <-time.After(time.Second):
		t.Fatal("upstream request was not canceled")
	}
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("proxy request did not complete after cancellation")
	}
}
