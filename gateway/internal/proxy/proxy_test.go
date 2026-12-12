package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/circuitbreaker"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
)

func newTestProxy(t *testing.T, handler http.HandlerFunc, cbThreshold int) (*GatewayProxy, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}
	cb := circuitbreaker.New(cbThreshold, 10*time.Second)
	reg := metrics.NewRegistry()
	return New(u, cb, reg, 5*time.Second, "gw-secret"), srv
}

func TestProxyCircuitBreakerOpensOn5xx(t *testing.T) {
	p, _ := newTestProxy(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}, 2)

	for i := range 2 {
		req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"question":"hi"}`))
		rr := httptest.NewRecorder()
		p.ServeHTTP(rr, req)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("call %d: expected 500, got %d", i, rr.Code)
		}
	}

	// 3rd call must be short-circuited with 503
	req3 := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"question":"hi"}`))
	rr3 := httptest.NewRecorder()
	p.ServeHTTP(rr3, req3)
	if rr3.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when circuit open, got %d", rr3.Code)
	}
}

func TestOpenAIChatCompletionsUnaryAndStream(t *testing.T) {
	p, _ := newTestProxy(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Gateway-Secret") != "gw-secret" {
			t.Fatalf("missing gateway secret header")
		}
		if r.URL.Path == "/chat" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"answer":"Wundt founded the first psychology lab in 1879.","retrieval_grade":"yes","documents":[]}`)
			return
		}
		if r.URL.Path == "/chat/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: status\ndata: {\"node\":\"router\"}\n\n")
			_, _ = io.WriteString(w, "event: delta\ndata: {\"content\":\"Hello from SSE\"}\n\n")
			_, _ = io.WriteString(w, "event: done\ndata: {\"answer\":\"Hello from SSE\",\"retrieval_grade\":\"yes\",\"documents\":[]}\n\n")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}, 5)

	// Unary
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "qwen-rag",
		"messages": [{"role": "user", "content": "Who founded the first psychology lab?"}]
	}`))
	req.Header.Set("X-User-Id", "alice")
	rr := httptest.NewRecorder()
	p.OpenAIChatCompletions(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if parsed["object"] != "chat.completion" {
		t.Fatalf("unexpected object: %v", parsed["object"])
	}

	// Streaming
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "qwen-rag",
		"stream": true,
		"messages": [{"role": "user", "content": "Stream test"}]
	}`))
	req2.Header.Set("X-User-Id", "alice")
	rr2 := httptest.NewRecorder()
	p.OpenAIChatCompletions(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("expected 200 stream, got %d", rr2.Code)
	}
	body := rr2.Body.String()
	if !strings.Contains(body, "Hello from SSE") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("unexpected stream output: %s", body)
	}
}

func TestReadyReportsDegradedWhenUpstreamDown(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:1")
	cb := circuitbreaker.New(3, 5*time.Second)
	reg := metrics.NewRegistry()
	p := New(u, cb, reg, 2*time.Second, "")

	req := httptest.NewRequest(http.MethodGet, "/ready", nil)
	rr := httptest.NewRecorder()
	p.HealthHandler(true)(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on /ready when upstream unreachable, got %d", rr.Code)
	}
}
