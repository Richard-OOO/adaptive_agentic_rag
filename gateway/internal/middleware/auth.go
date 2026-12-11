package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/config"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
)

type ctxKey string

const identityCtxKey ctxKey = "gateway_identity"

// IdentityFromContext retrieves the authenticated Identity if present.
func IdentityFromContext(ctx context.Context) (config.Identity, bool) {
	id, ok := ctx.Value(identityCtxKey).(config.Identity)
	return id, ok
}

// Auth validates API keys, strips spoofable identity headers, and enforces RBAC.
func Auth(cfg *config.Config, reg *metrics.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqID := r.Header.Get("X-Request-Id")

			// Always strip internal identity headers from external requests (anti-spoofing).
			r.Header.Del("X-User-Id")
			r.Header.Del("X-User-Role")
			r.Header.Del("X-Gateway-Secret")
			r.Header.Del("X-Admin-Token")

			if isPublicPath(r.URL.Path) {
				if cfg.InternalSecret != "" {
					r.Header.Set("X-Gateway-Secret", cfg.InternalSecret)
				}
				next.ServeHTTP(w, r)
				return
			}

			token := extractToken(r)
			var identity config.Identity

			if cfg.RequireAuth {
				if token == "" {
					reg.IncAuthFailure()
					writeJSONError(w, http.StatusUnauthorized, "missing API key", reqID)
					return
				}
				matched, ok := cfg.LookupKey(token)
				if !ok {
					reg.IncAuthFailure()
					writeJSONError(w, http.StatusUnauthorized, "invalid API key", reqID)
					return
				}
				identity = matched
			} else if token != "" {
				if matched, ok := cfg.LookupKey(token); ok {
					identity = matched
				}
			}

			if identity.UserID == "" {
				identity = config.Identity{UserID: "anonymous", Role: "user"}
			}

			if isAdminPath(r.URL.Path) && identity.Role != "admin" {
				reg.IncAuthFailure()
				writeJSONError(w, http.StatusForbidden, "admin role required", reqID)
				return
			}

			r.Header.Set("X-User-Id", identity.UserID)
			r.Header.Set("X-User-Role", identity.Role)
			if cfg.InternalSecret != "" {
				r.Header.Set("X-Gateway-Secret", cfg.InternalSecret)
			}

			ctx := context.WithValue(r.Context(), identityCtxKey, identity)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func extractToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

func isPublicPath(path string) bool {
	return path == "/health" || path == "/ready" || path == "/metrics"
}

func isAdminPath(path string) bool {
	return path == "/milvus/collection" || strings.HasPrefix(path, "/mongo/")
}
