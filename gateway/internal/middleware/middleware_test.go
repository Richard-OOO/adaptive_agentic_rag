package middleware

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/config"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/ratelimit"
)

func testConfig() *config.Config {
	return &config.Config{
		InternalSecret: "gw-secret-123",
		RequireAuth:    true,
		AllowedOrigins: []string{"http://localhost:3000"},
		APIKeys: map[string]config.Identity{
			"user-key":  {UserID: "alice", Role: "user"},
			"admin-key": {UserID: "root", Role: "admin"},
		},
	}
}

func TestAuthAntiSpoofingAndRBAC(t *testing.T) {
	cfg := testConfig()
	reg := metrics.NewRegistry()

	var seenUser, seenRole, seenSecret string
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUser = r.Header.Get("X-User-Id")
		seenRole = r.Header.Get("X-User-Role")
		seenSecret = r.Header.Get("X-Gateway-Secret")
		w.WriteHeader(http.StatusOK)
	})

	handler := RecoverAndLog(slog.New(slog.NewTextHandler(io.Discard, nil)), reg)(
		Auth(cfg, reg)(backend),
	)

	// 1. Unauthenticated request rejected even with spoofed headers
	req := httptest.NewRequest(http.MethodPost, "/chat", nil)
	req.Header.Set("X-User-Id", "attacker")
	req.Header.Set("X-User-Role", "admin")
	req.Header.Set("X-Gateway-Secret", "forged")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rr.Code)
	}

	// 2. Regular user attempting admin route -> 403
	req2 := httptest.NewRequest(http.MethodDelete, "/milvus/collection", nil)
	req2.Header.Set("Authorization", "Bearer user-key")
	req2.Header.Set("X-User-Role", "admin")
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", rr2.Code)
	}

	// 3. Regular user on /chat -> spoofed headers overwritten with verified identity
	req3 := httptest.NewRequest(http.MethodPost, "/chat", nil)
	req3.Header.Set("X-API-Key", "user-key")
	req3.Header.Set("X-User-Id", "bob")
	req3.Header.Set("X-User-Role", "admin")
	rr3 := httptest.NewRecorder()
	handler.ServeHTTP(rr3, req3)
	if rr3.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr3.Code)
	}
	if seenUser != "alice" || seenRole != "user" || seenSecret != "gw-secret-123" {
		t.Fatalf("unexpected forwarded headers: user=%q role=%q secret=%q", seenUser, seenRole, seenSecret)
	}

	// 4. Admin key on /mongo/list -> 200
	req4 := httptest.NewRequest(http.MethodGet, "/mongo/list", nil)
	req4.Header.Set("Authorization", "Bearer admin-key")
	rr4 := httptest.NewRecorder()
	handler.ServeHTTP(rr4, req4)
	if rr4.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d", rr4.Code)
	}
}

func TestRateLimitMiddleware429(t *testing.T) {
	cfg := testConfig()
	reg := metrics.NewRegistry()
	lim := ratelimit.NewMemoryLimiter(1, 1)

	handler := Auth(cfg, reg)(
		RateLimit(lim, reg)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})),
	)

	req1 := httptest.NewRequest(http.MethodPost, "/chat", nil)
	req1.Header.Set("X-API-Key", "user-key")
	rr1 := httptest.NewRecorder()
	handler.ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("expected first request 200, got %d", rr1.Code)
	}

	req2 := httptest.NewRequest(http.MethodPost, "/chat", nil)
	req2.Header.Set("X-API-Key", "user-key")
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusTooManyRequests {
		t.Fatalf("expected second request 429, got %d", rr2.Code)
	}
	if rr2.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}
}
