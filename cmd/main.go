package main

import (
	"flag"
	"log"
	"net/http"
	"net/url"
	"time"

	"go-cache-proxy/internal/proxy"
)

func main() {
	listenAddress := flag.String("listen", ":8080", "address to listen on")
	upstreamValue := flag.String("upstream", "", "absolute upstream base URL")
	capacity := flag.Int("capacity", 256, "maximum cached responses")
	defaultTTL := flag.Duration("default-ttl", 30*time.Second, "TTL when upstream has no max-age")
	flag.Parse()
	if *upstreamValue == "" {
		log.Fatal("-upstream is required")
	}
	upstream, err := url.Parse(*upstreamValue)
	if err != nil {
		log.Fatalf("invalid upstream URL: %v", err)
	}
	service, err := proxy.New(proxy.Config{Upstream: upstream, Capacity: *capacity, DefaultTTL: *defaultTTL})
	if err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	server := &http.Server{Addr: *listenAddress, Handler: proxy.NewHandler(service), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("go-cache-proxy listening on %s and forwarding to %s", *listenAddress, upstream)
	log.Fatal(server.ListenAndServe())
}
