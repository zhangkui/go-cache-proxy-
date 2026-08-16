package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go-cache-proxy/internal/cache"
)

type Config struct {
	Upstream   *url.URL
	Capacity   int
	DefaultTTL time.Duration
	Client     *http.Client
}

type Proxy struct {
	upstream   *url.URL
	cache      *cache.Cache
	defaultTTL time.Duration
	client     *http.Client
	requests   flightGroup
}

func New(config Config) (*Proxy, error) {
	if config.Upstream == nil || config.Upstream.Scheme == "" || config.Upstream.Host == "" {
		return nil, errors.New("upstream must be an absolute URL")
	}
	if config.DefaultTTL <= 0 {
		return nil, errors.New("default TTL must be positive")
	}
	if config.Client == nil {
		config.Client = http.DefaultClient
	}
	return &Proxy{upstream: config.Upstream, cache: cache.New(config.Capacity), defaultTTL: config.DefaultTTL, client: config.Client}, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		p.health(w, r)
		return
	case "/stats":
		p.stats(w, r)
		return
	case "/cache/clear":
		p.clear(w, r)
		return
	case "/warm":
		p.warmHandler(w, r)
		return
	}
	if r.Method != http.MethodGet {
		p.forward(w, r)
		return
	}
	p.get(w, r)
}

func (p *Proxy) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
func (p *Proxy) stats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, p.cache.Stats())
}
func (p *Proxy) clear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"cleared": p.cache.Clear()})
}

type warmResult struct {
	URL    string `json:"url"`
	Cached bool   `json:"cached"`
	Error  string `json:"error,omitempty"`
}

func (p *Proxy) warmHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	defer r.Body.Close()
	var input struct {
		URLs []string `json:"urls"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input) != nil || len(input.URLs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "urls is required"})
		return
	}
	results := make([]warmResult, 0, len(input.URLs))
	for _, raw := range input.URLs {
		results = append(results, p.warm(r.Context(), raw))
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
func (p *Proxy) warm(ctx context.Context, raw string) warmResult {
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(parsed.Path, "/") {
		return warmResult{URL: raw, Error: "URL must be an absolute path"}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://cache.local"+parsed.RequestURI(), nil)
	if err != nil {
		return warmResult{URL: raw, Error: "unable to create request"}
	}
	entry, cacheable, err := p.fetch(request)
	if err != nil {
		return warmResult{URL: raw, Error: "upstream request failed"}
	}
	if cacheable {
		p.cache.Set(p.key(request), entry)
	}
	return warmResult{URL: raw, Cached: cacheable}
}

type result struct {
	entry  cache.Entry
	cached bool
}

func (p *Proxy) get(w http.ResponseWriter, r *http.Request) {
	key := p.key(r)
	if entry, ok := p.cache.Get(key, time.Now()); ok {
		writeEntry(w, entry, "HIT")
		return
	}
	value, err, _ := p.requests.Do(key, func() (any, error) {
		if entry, ok := p.cache.Get(key, time.Now()); ok {
			return result{entry: entry, cached: true}, nil
		}
		entry, cacheable, fetchErr := p.fetch(r)
		if fetchErr != nil {
			return nil, fetchErr
		}
		if cacheable {
			p.cache.Set(key, entry)
		}
		return result{entry: entry}, nil
	})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream request failed"})
		return
	}
	response := value.(result)
	state := "MISS"
	if response.cached {
		state = "HIT"
	}
	writeEntry(w, response.entry, state)
}
func (p *Proxy) forward(w http.ResponseWriter, r *http.Request) {
	entry, _, err := p.fetch(r)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "upstream request failed"})
		return
	}
	writeEntry(w, entry, "BYPASS")
}
func (p *Proxy) fetch(incoming *http.Request) (cache.Entry, bool, error) {
	target := p.upstream.ResolveReference(&url.URL{Path: incoming.URL.Path, RawQuery: incoming.URL.RawQuery})
	upstreamRequest, err := http.NewRequestWithContext(context.Background(), incoming.Method, target.String(), incoming.Body)
	if err != nil {
		return cache.Entry{}, false, err
	}
	copyHeaders(upstreamRequest.Header, incoming.Header)
	response, err := p.client.Do(upstreamRequest)
	if err != nil {
		return cache.Entry{}, false, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return cache.Entry{}, false, err
	}
	entry := cache.Entry{StatusCode: response.StatusCode, Header: cloneHeader(response.Header), Body: body, ExpiresAt: time.Now().Add(p.ttl(response.Header))}
	return entry, response.StatusCode >= 200 && response.StatusCode < 300 && p.cacheable(response.Header), nil
}
func (p *Proxy) ttl(header http.Header) time.Duration {
	for _, directive := range cacheControlDirectives(header) {
		if strings.HasPrefix(directive, "max-age=") {
			if value, err := time.ParseDuration(strings.TrimPrefix(directive, "max-age=") + "s"); err == nil && value >= 0 {
				return value
			}
		}
	}
	return p.defaultTTL
}
func (p *Proxy) cacheable(header http.Header) bool {
	for _, directive := range cacheControlDirectives(header) {
		if directive == "no-store" {
			return false
		}
	}
	return true
}
func cacheControlDirectives(header http.Header) []string {
	var directives []string
	for _, value := range header.Values("Cache-Control") {
		for _, directive := range strings.Split(value, ",") {
			directive = strings.TrimSpace(strings.ToLower(directive))
			if directive != "" {
				directives = append(directives, directive)
			}
		}
	}
	return directives
}
func (p *Proxy) key(r *http.Request) string { return r.URL.EscapedPath() + "?" + r.URL.RawQuery }
func writeEntry(w http.ResponseWriter, entry cache.Entry, state string) {
	for k, v := range entry.Header {
		if forwardHeader(k) {
			w.Header()[k] = append([]string(nil), v...)
		}
	}
	w.Header().Set("X-Cache", state)
	w.WriteHeader(entry.StatusCode)
	_, _ = w.Write(entry.Body)
}
func forwardHeader(key string) bool {
	switch strings.ToLower(key) {
	case "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
		return false
	}
	return true
}
func copyHeaders(destination, source http.Header) {
	for k, v := range source {
		if forwardHeader(k) {
			destination[k] = append([]string(nil), v...)
		}
	}
}
func cloneHeader(header http.Header) map[string][]string {
	clone := make(map[string][]string, len(header))
	for k, v := range header {
		clone[k] = append([]string(nil), v...)
	}
	return clone
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func methodNotAllowed(w http.ResponseWriter, allowed string) {
	w.Header().Set("Allow", allowed)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}
func NewHandler(p *Proxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recover() != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			}
		}()
		p.ServeHTTP(w, r)
	})
}
