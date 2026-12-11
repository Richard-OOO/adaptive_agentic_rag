package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type routeKey struct {
	Method string
	Route  string
	Status int
}

// Registry tracks gateway HTTP, rate-limit, auth, and circuit-breaker metrics.
type Registry struct {
	activeRequests        atomic.Int64
	requestsTotal         atomic.Uint64
	authFailuresTotal     atomic.Uint64
	rateLimitedTotal      atomic.Uint64
	rateLimitFallback     atomic.Uint64
	upstreamErrorsTotal   atomic.Uint64
	circuitRejectsTotal   atomic.Uint64
	durationMicroseconds  atomic.Uint64

	mu         sync.RWMutex
	routeCount map[routeKey]uint64
}

// NewRegistry creates a new Prometheus-compatible metrics Registry.
func NewRegistry() *Registry {
	return &Registry{
		routeCount: make(map[routeKey]uint64),
	}
}

func (r *Registry) IncActive() { r.activeRequests.Add(1) }
func (r *Registry) DecActive() { r.activeRequests.Add(-1) }

func (r *Registry) RecordRequest(method, route string, status int, d time.Duration) {
	r.requestsTotal.Add(1)
	if d > 0 {
		r.durationMicroseconds.Add(uint64(d.Microseconds()))
	}
	k := routeKey{Method: method, Route: normalizeRoute(route), Status: status}
	r.mu.Lock()
	r.routeCount[k]++
	r.mu.Unlock()
}

func (r *Registry) IncAuthFailure()       { r.authFailuresTotal.Add(1) }
func (r *Registry) IncRateLimited()       { r.rateLimitedTotal.Add(1) }
func (r *Registry) IncRateLimitFallback() { r.rateLimitFallback.Add(1) }
func (r *Registry) IncUpstreamError()     { r.upstreamErrorsTotal.Add(1) }
func (r *Registry) IncCircuitReject()     { r.circuitRejectsTotal.Add(1) }

// Handler serves Prometheus text exposition format on /metrics.
func (r *Registry) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		var b strings.Builder
		b.WriteString("# HELP gateway_active_requests In-flight HTTP requests.\n")
		b.WriteString("# TYPE gateway_active_requests gauge\n")
		fmt.Fprintf(&b, "gateway_active_requests %d\n", r.activeRequests.Load())

		b.WriteString("# HELP gateway_requests_total Total HTTP requests handled by the gateway.\n")
		b.WriteString("# TYPE gateway_requests_total counter\n")
		fmt.Fprintf(&b, "gateway_requests_total %d\n", r.requestsTotal.Load())

		b.WriteString("# HELP gateway_request_duration_seconds_sum Cumulative request duration in seconds.\n")
		b.WriteString("# TYPE gateway_request_duration_seconds_sum counter\n")
		fmt.Fprintf(&b, "gateway_request_duration_seconds_sum %.6f\n", float64(r.durationMicroseconds.Load())/1e6)

		b.WriteString("# HELP gateway_auth_failures_total Total rejected auth/RBAC requests.\n")
		b.WriteString("# TYPE gateway_auth_failures_total counter\n")
		fmt.Fprintf(&b, "gateway_auth_failures_total %d\n", r.authFailuresTotal.Load())

		b.WriteString("# HELP gateway_rate_limited_total Total HTTP 429 rate-limited responses.\n")
		b.WriteString("# TYPE gateway_rate_limited_total counter\n")
		fmt.Fprintf(&b, "gateway_rate_limited_total %d\n", r.rateLimitedTotal.Load())

		b.WriteString("# HELP gateway_rate_limit_fallback_total Rate limit checks served via in-memory fallback.\n")
		b.WriteString("# TYPE gateway_rate_limit_fallback_total counter\n")
		fmt.Fprintf(&b, "gateway_rate_limit_fallback_total %d\n", r.rateLimitFallback.Load())

		b.WriteString("# HELP gateway_upstream_errors_total Upstream transport or 5xx errors.\n")
		b.WriteString("# TYPE gateway_upstream_errors_total counter\n")
		fmt.Fprintf(&b, "gateway_upstream_errors_total %d\n", r.upstreamErrorsTotal.Load())

		b.WriteString("# HELP gateway_circuit_rejects_total Requests rejected by open circuit breaker.\n")
		b.WriteString("# TYPE gateway_circuit_rejects_total counter\n")
		fmt.Fprintf(&b, "gateway_circuit_rejects_total %d\n", r.circuitRejectsTotal.Load())

		r.mu.RLock()
		keys := make([]routeKey, 0, len(r.routeCount))
		for k := range r.routeCount {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].Route != keys[j].Route {
				return keys[i].Route < keys[j].Route
			}
			if keys[i].Method != keys[j].Method {
				return keys[i].Method < keys[j].Method
			}
			return keys[i].Status < keys[j].Status
		})
		if len(keys) > 0 {
			b.WriteString("# HELP gateway_http_requests_by_route_total Requests grouped by method, route, and status.\n")
			b.WriteString("# TYPE gateway_http_requests_by_route_total counter\n")
			for _, k := range keys {
				fmt.Fprintf(&b, "gateway_http_requests_by_route_total{method=%q,route=%q,status=\"%d\"} %d\n",
					k.Method, k.Route, k.Status, r.routeCount[k])
			}
		}
		r.mu.RUnlock()

		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(b.String()))
	}
}

func normalizeRoute(path string) string {
	switch {
	case strings.HasPrefix(path, "/mongo/get/"):
		return "/mongo/get/:id"
	case strings.HasPrefix(path, "/mongo/key/"):
		return "/mongo/key/:key"
	case path == "/chat", path == "/chat/stream", path == "/v1/chat/completions",
		path == "/ingest/docx", path == "/ingest/upload",
		path == "/milvus/query", path == "/milvus/count", path == "/milvus/collection",
		path == "/mongo/list", path == "/health", path == "/ready", path == "/metrics":
		return path
	default:
		return "/other"
	}
}
