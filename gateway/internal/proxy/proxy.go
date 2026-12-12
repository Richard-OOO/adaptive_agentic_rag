package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/circuitbreaker"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
)

// GatewayProxy forwards requests to the Python RAG backend with circuit breaking,
// SSE streaming support, aggregated health checks, and OpenAI compatibility.
type GatewayProxy struct {
	upstream       *url.URL
	rp             *httputil.ReverseProxy
	httpClient     *http.Client
	breaker        *circuitbreaker.Breaker
	reg            *metrics.Registry
	timeout        time.Duration
	internalSecret string
}

// New constructs a GatewayProxy targeting upstream.
func New(
	upstream *url.URL,
	breaker *circuitbreaker.Breaker,
	reg *metrics.Registry,
	timeout time.Duration,
	internalSecret string,
) *GatewayProxy {
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	p := &GatewayProxy{
		upstream:       upstream,
		breaker:        breaker,
		reg:            reg,
		timeout:        timeout,
		internalSecret: internalSecret,
		httpClient: &http.Client{
			Transport: &http.Transport{
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 32,
				IdleConnTimeout:     90 * time.Second,
			},
		},
	}

	rp := httputil.NewSingleHostReverseProxy(upstream)
	rp.FlushInterval = -1 // Flush SSE chunks immediately
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = upstream.Host
	}
	rp.ModifyResponse = func(resp *http.Response) error {
		if resp.StatusCode >= 500 {
			p.breaker.RecordFailure()
			p.reg.IncUpstreamError()
		} else {
			p.breaker.RecordSuccess()
		}
		return nil
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "upstream unavailable", r.Header.Get("X-Request-Id"))
	}
	p.rp = rp
	return p
}

// ServeHTTP proxies standard and SSE requests through the circuit breaker.
func (p *GatewayProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.breaker.Allow() {
		p.reg.IncCircuitReject()
		setRetryAfter(w, p.breaker.RetryAfter())
		writeErrorJSON(w, http.StatusServiceUnavailable, "circuit breaker open", r.Header.Get("X-Request-Id"))
		return
	}

	// Do not apply the unary request timeout to SSE streams.
	if r.URL.Path != "/chat/stream" {
		ctx, cancel := context.WithTimeout(r.Context(), p.timeout)
		defer cancel()
		r = r.WithContext(ctx)
	}

	p.rp.ServeHTTP(w, r)
}

// HealthHandler reports gateway health and upstream probe status.
func (p *GatewayProxy) HealthHandler(requireReady bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()

		upstreamStatus := "ok"
		upstreamCode := http.StatusOK
		target := *p.upstream
		target.Path = "/health"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			upstreamStatus = "invalid_url"
			upstreamCode = http.StatusBadGateway
		} else {
			resp, err := p.httpClient.Do(req)
			if err != nil {
				upstreamStatus = "unreachable"
				upstreamCode = http.StatusServiceUnavailable
			} else {
				_ = resp.Body.Close()
				if resp.StatusCode >= 500 {
					upstreamStatus = fmt.Sprintf("http_%d", resp.StatusCode)
					upstreamCode = http.StatusServiceUnavailable
				}
			}
		}

		cbState := p.breaker.State().String()
		status := "ok"
		httpStatus := http.StatusOK
		if upstreamCode != http.StatusOK || cbState == "open" {
			status = "degraded"
			if requireReady {
				httpStatus = http.StatusServiceUnavailable
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(httpStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":          status,
			"gateway":         "ok",
			"circuit_breaker": cbState,
			"upstream":        upstreamStatus,
		})
	}
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatRequest struct {
	Model    string          `json:"model"`
	Messages []openAIMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	User     string          `json:"user"`
}

type ragChatResponse struct {
	Answer         string           `json:"answer"`
	RetrievalGrade string           `json:"retrieval_grade"`
	Documents      []map[string]any `json:"documents"`
}

// OpenAIChatCompletions exposes an OpenAI-compatible POST /v1/chat/completions endpoint
// backed by the Python RAG /chat and /chat/stream APIs.
func (p *GatewayProxy) OpenAIChatCompletions(w http.ResponseWriter, r *http.Request) {
	reqID := r.Header.Get("X-Request-Id")
	if r.Method != http.MethodPost {
		writeErrorJSON(w, http.StatusMethodNotAllowed, "method not allowed", reqID)
		return
	}

	var oaiReq openAIChatRequest
	if err := json.NewDecoder(r.Body).Decode(&oaiReq); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "invalid JSON request body", reqID)
		return
	}

	question := lastUserContent(oaiReq.Messages)
	if question == "" {
		writeErrorJSON(w, http.StatusBadRequest, "messages must contain a non-empty user message", reqID)
		return
	}

	if !p.breaker.Allow() {
		p.reg.IncCircuitReject()
		setRetryAfter(w, p.breaker.RetryAfter())
		writeErrorJSON(w, http.StatusServiceUnavailable, "circuit breaker open", reqID)
		return
	}

	userID := strings.TrimSpace(r.Header.Get("X-User-Id"))
	if userID == "" {
		userID = strings.TrimSpace(oaiReq.User)
	}
	if userID == "" {
		userID = "default_user"
	}
	sessionID := strings.TrimSpace(r.Header.Get("X-Session-Id"))
	if sessionID == "" {
		sessionID = "openai-" + userID
	}

	payloadBytes, err := json.Marshal(map[string]string{
		"question":   question,
		"user_id":    userID,
		"session_id": sessionID,
	})
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "failed to encode request", reqID)
		return
	}

	modelName := oaiReq.Model
	if modelName == "" {
		modelName = "adaptive-agentic-rag"
	}

	target := *p.upstream
	if oaiReq.Stream {
		target.Path = "/chat/stream"
		p.handleOpenAIStream(w, r, target.String(), payloadBytes, modelName, reqID)
		return
	}
	target.Path = "/chat"
	p.handleOpenAIUnary(w, r, target.String(), payloadBytes, modelName, reqID)
}

func (p *GatewayProxy) handleOpenAIUnary(
	w http.ResponseWriter,
	r *http.Request,
	targetURL string,
	payloadBytes []byte,
	modelName string,
	reqID string,
) {
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout)
	defer cancel()

	upReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "failed to create upstream request", reqID)
		return
	}
	p.copyForwardHeaders(upReq, r)

	resp, err := p.httpClient.Do(upReq)
	if err != nil {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "upstream unavailable", reqID)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "failed to read upstream response", reqID)
		return
	}

	if resp.StatusCode >= 500 {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "upstream error", reqID)
		return
	}
	p.breaker.RecordSuccess()

	if resp.StatusCode >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	var ragResp ragChatResponse
	if err := json.Unmarshal(body, &ragResp); err != nil {
		writeErrorJSON(w, http.StatusBadGateway, "invalid upstream JSON", reqID)
		return
	}

	out := map[string]any{
		"id":      "chatcmpl-" + randomID(),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   modelName,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]string{
					"role":    "assistant",
					"content": ragResp.Answer,
				},
				"finish_reason": "stop",
			},
		},
		"rag_metadata": map[string]any{
			"retrieval_grade": ragResp.RetrievalGrade,
			"documents":       ragResp.Documents,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

func (p *GatewayProxy) handleOpenAIStream(
	w http.ResponseWriter,
	r *http.Request,
	targetURL string,
	payloadBytes []byte,
	modelName string,
	reqID string,
) {
	upReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, bytes.NewReader(payloadBytes))
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "failed to create upstream request", reqID)
		return
	}
	p.copyForwardHeaders(upReq, r)

	resp, err := p.httpClient.Do(upReq)
	if err != nil {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "upstream unavailable", reqID)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 500 {
		p.breaker.RecordFailure()
		p.reg.IncUpstreamError()
		writeErrorJSON(w, http.StatusBadGateway, "upstream error", reqID)
		return
	}
	p.breaker.RecordSuccess()

	if resp.StatusCode >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	compID := "chatcmpl-" + randomID()
	created := time.Now().Unix()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var eventName string
	var sentContent bool

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			eventName = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		rawData := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if eventName == "delta" {
			var chunk struct {
				Content string `json:"content"`
			}
			if json.Unmarshal([]byte(rawData), &chunk) == nil && chunk.Content != "" {
				sentContent = true
				writeOpenAIChunk(w, compID, modelName, created, map[string]string{"content": chunk.Content}, nil)
				if canFlush {
					flusher.Flush()
				}
			}
		} else if eventName == "done" {
			if !sentContent {
				var donePayload struct {
					Answer string `json:"answer"`
				}
				if json.Unmarshal([]byte(rawData), &donePayload) == nil && donePayload.Answer != "" {
					writeOpenAIChunk(w, compID, modelName, created, map[string]string{"content": donePayload.Answer}, nil)
				}
			}
			stop := "stop"
			writeOpenAIChunk(w, compID, modelName, created, map[string]string{}, &stop)
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			if canFlush {
				flusher.Flush()
			}
			return
		}
	}

	stop := "stop"
	writeOpenAIChunk(w, compID, modelName, created, map[string]string{}, &stop)
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if canFlush {
		flusher.Flush()
	}
}

func (p *GatewayProxy) copyForwardHeaders(dst *http.Request, src *http.Request) {
	dst.Header.Set("Content-Type", "application/json")
	for _, h := range []string{"X-Request-Id", "X-User-Id", "X-User-Role"} {
		if v := src.Header.Get(h); v != "" {
			dst.Header.Set(h, v)
		}
	}
	if p.internalSecret != "" {
		dst.Header.Set("X-Gateway-Secret", p.internalSecret)
	}
}

func writeOpenAIChunk(
	w io.Writer,
	id string,
	model string,
	created int64,
	delta map[string]string,
	finishReason *string,
) {
	payload := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{
			{
				"index":         0,
				"delta":         delta,
				"finish_reason": finishReason,
			},
		},
	}
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

func lastUserContent(msgs []openAIMessage) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if strings.EqualFold(msgs[i].Role, "user") {
			if trimmed := strings.TrimSpace(msgs[i].Content); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func setRetryAfter(w http.ResponseWriter, d time.Duration) {
	secs := int(d.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

func writeErrorJSON(w http.ResponseWriter, status int, detail, reqID string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":     "error",
		"detail":     detail,
		"request_id": reqID,
	})
}

func randomID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}
