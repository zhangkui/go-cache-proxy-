package proxy

import (
	"bytes"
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
func TestDoesNotCacheWhenNoStoreIsNotFirstDirective(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Cache-Control", "max-age=60, no-store")
		_, _ = w.Write([]byte("value"))
	}))
	defer upstream.Close()
	service := newProxy(t, upstream.URL)

	for index := 0; index < 2; index++ {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://proxy.local/items?id=8", nil)
		service.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || recorder.Body.String() != "value" {
			t.Fatalf("unexpected response: %d %q", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("X-Cache") != "MISS" {
			t.Fatalf("request %d X-Cache = %q, want MISS", index+1, recorder.Header().Get("X-Cache"))
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls.Load())
	}
}
func TestDoesNotCacheWhenNoStoreIsInRepeatedHeader(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Add("Cache-Control", "max-age=60")
		w.Header().Add("Cache-Control", "no-store")
		_, _ = w.Write([]byte("value"))
	}))
	defer upstream.Close()
	service := newProxy(t, upstream.URL)

	for index := 0; index < 2; index++ {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://proxy.local/items?id=9", nil)
		service.ServeHTTP(recorder, request)
		if recorder.Header().Get("X-Cache") != "MISS" {
			t.Fatalf("request %d X-Cache = %q, want MISS", index+1, recorder.Header().Get("X-Cache"))
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls = %d, want 2", calls.Load())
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
