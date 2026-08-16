package cache

import (
	"net/http"
	"testing"
	"time"
)

func entry(body string, expiry time.Time) Entry {
	return Entry{StatusCode: http.StatusOK, Header: map[string][]string{"Content-Type": {"text/plain"}}, Body: []byte(body), ExpiresAt: expiry}
}
func TestGetExpiresAndCopiesResponse(t *testing.T) {
	now := time.Now()
	store := New(2)
	store.Set("one", entry("first", now.Add(time.Minute)))
	got, ok := store.Get("one", now)
	if !ok || string(got.Body) != "first" {
		t.Fatalf("unexpected entry: %#v, %v", got, ok)
	}
	got.Body[0] = 'X'
	got.Header["Content-Type"][0] = "modified"
	again, ok := store.Get("one", now)
	if !ok || string(again.Body) != "first" {
		t.Fatal("stored body was modified through returned value")
	}
	if again.Header["Content-Type"][0] != "text/plain" {
		t.Fatalf("stored header was modified through returned value: got %q", again.Header["Content-Type"][0])
	}
	store.Set("expired", entry("old", now.Add(-time.Second)))
	if _, ok := store.Get("expired", now); ok {
		t.Fatal("expired entry was returned")
	}
}
func TestLeastRecentlyUsedEviction(t *testing.T) {
	now := time.Now()
	store := New(2)
	store.Set("one", entry("1", now.Add(time.Minute)))
	store.Set("two", entry("2", now.Add(time.Minute)))
	_, _ = store.Get("one", now)
	store.Set("three", entry("3", now.Add(time.Minute)))
	if _, ok := store.Get("two", now); ok {
		t.Fatal("least recently used item remained")
	}
	stats := store.Stats()
	if stats.Evictions != 1 || stats.Entries != 2 {
		t.Fatalf("unexpected statistics: %#v", stats)
	}
}
