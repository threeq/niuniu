// Command e2e-uiproxy is a test-only reverse proxy that exposes a container's
// loopback-bound Niuniu UI/API to the E2E tester container.
//
// The personal-edition server intentionally binds the full control plane to
// loopback (127.0.0.1) unless auth is enabled. Docker port publishing cannot
// reach a loopback listener, and binding the server to 0.0.0.0 would expose the
// full API/PTY to the LAN. This proxy keeps the production default intact and
// only forwards requests whose source IP is explicitly allowlisted (the tester
// container), so the peer instance container cannot use it.
package main

import (
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
)

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	listen := env("E2E_UI_PROXY_LISTEN", "0.0.0.0:8080")
	targetRaw := env("E2E_UI_PROXY_TARGET", "http://127.0.0.1:3000")
	allowRaw := env("E2E_UI_PROXY_ALLOW", "")
	if allowRaw == "" {
		log.Fatal("e2e-uiproxy: E2E_UI_PROXY_ALLOW is required (comma-separated source IPs)")
	}
	allowed := map[string]bool{}
	for _, part := range strings.Split(allowRaw, ",") {
		if ip := strings.TrimSpace(part); ip != "" {
			allowed[ip] = true
		}
	}
	target, err := url.Parse(targetRaw)
	if err != nil {
		log.Fatalf("e2e-uiproxy: invalid target %q: %v", targetRaw, err)
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	// Keep the incoming Host header so the SPA's same-origin WebSocket origin
	// check (Origin host == Host) succeeds through the proxy.
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		host := r.Host
		director(r)
		r.Host = host
		// The upstream server is loopback-only; strip spoofable forwarding
		// headers so callers cannot influence upstream client-IP handling.
		r.Header.Del("X-Forwarded-For")
		r.Header.Del("X-Forwarded-Host")
		r.Header.Del("X-Forwarded-Proto")
		r.Header.Del("X-Real-IP")
		r.Header.Del("Forwarded")
		r.Header.Del("X-Niuniu-Internal-Token")
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("e2e-uiproxy: upstream error %s %s: %v", r.Method, r.URL.Path, err)
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, splitErr := net.SplitHostPort(r.RemoteAddr)
		if splitErr != nil {
			host = r.RemoteAddr
		}
		if !allowed[host] {
			http.Error(w, "forbidden: test UI proxy only accepts the allowlisted tester", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	})

	log.Printf("e2e-uiproxy listening on %s -> %s (allow %v)", listen, targetRaw, allowRaw)
	if err := http.ListenAndServe(listen, handler); err != nil {
		log.Fatalf("e2e-uiproxy: %v", err)
	}
}
