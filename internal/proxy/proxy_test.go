package proxy

import (
	"bytes"
	"encoding/json"
	"io"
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

type panicOnceTransport struct {
	calls atomic.Int32
}

func (t *panicOnceTransport) RoundTrip(*http.Request) (*http.Response, error) {
	if t.calls.Add(1) == 1 {
		panic("upstream transport failed")
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewBufferString("recovered")),
	}, nil
}

func TestGetRecoversFlightAfterPanic(t *testing.T) {
	service := newProxy(t, "http://example.test")
	service.client = &http.Client{Transport: &panicOnceTransport{}}
	handler := NewHandler(service)

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "http://proxy.local/items?id=7", nil))
	if first.Code != http.StatusInternalServerError {
		t.Fatalf("first response = %d, want %d", first.Code, http.StatusInternalServerError)
	}

	second := httptest.NewRecorder()
	completed := make(chan struct{})
	go func() {
		handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "http://proxy.local/items?id=7", nil))
		close(completed)
	}()
	select {
	case <-completed:
	case <-time.After(time.Second):
		t.Fatal("subsequent request remained blocked after a panic")
	}
	if second.Code != http.StatusOK || second.Body.String() != "recovered" {
		t.Fatalf("second response = %d %q, want %d %q", second.Code, second.Body.String(), http.StatusOK, "recovered")
	}
}
