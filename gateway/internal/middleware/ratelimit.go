package middleware

import (
	"math"
	"net/http"
	"strconv"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/ratelimit"
)

// RateLimit enforces per-user (or per-IP) rate limits on non-infra endpoints.
func RateLimit(lim ratelimit.Limiter, reg *metrics.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPublicPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			key := "ip:" + clientIP(r)
			if id, ok := IdentityFromContext(r.Context()); ok && id.UserID != "" {
				key = "user:" + id.UserID
			}

			dec := lim.Allow(r.Context(), key)
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(dec.Limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(dec.Remaining))

			if !dec.Allowed {
				reg.IncRateLimited()
				secs := int(math.Ceil(dec.RetryAfter.Seconds()))
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(secs))
				writeJSONError(w, http.StatusTooManyRequests, "rate limit exceeded", r.Header.Get("X-Request-Id"))
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
