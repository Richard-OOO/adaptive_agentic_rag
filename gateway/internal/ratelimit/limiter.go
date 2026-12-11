package ratelimit

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Decision describes the outcome of a rate-limit check.
type Decision struct {
	Allowed    bool
	Remaining  int
	Limit      int
	RetryAfter time.Duration
}

// Limiter enforces per-key request rate limits.
type Limiter interface {
	Allow(ctx context.Context, key string) Decision
}

type bucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// MemoryLimiter implements an in-memory per-key token bucket rate limiter.
type MemoryLimiter struct {
	mu      sync.Mutex
	rps     float64
	burst   int
	buckets map[string]*bucket
	lastGC  time.Time
	nowFn   func() time.Time
}

// NewMemoryLimiter constructs an in-memory token bucket limiter.
func NewMemoryLimiter(rps float64, burst int) *MemoryLimiter {
	if rps <= 0 {
		rps = 10
	}
	if burst <= 0 {
		burst = 20
	}
	return &MemoryLimiter{
		rps:     rps,
		burst:   burst,
		buckets: make(map[string]*bucket),
		lastGC:  time.Now(),
		nowFn:   time.Now,
	}
}

// Allow consumes one token for key if available.
func (m *MemoryLimiter) Allow(_ context.Context, key string) Decision {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	if now.Sub(m.lastGC) >= 5*time.Minute {
		for k, b := range m.buckets {
			if now.Sub(b.lastSeen) >= 10*time.Minute {
				delete(m.buckets, k)
			}
		}
		m.lastGC = now
	}

	b, ok := m.buckets[key]
	if !ok {
		b = &bucket{
			tokens:     float64(m.burst),
			lastRefill: now,
			lastSeen:   now,
		}
		m.buckets[key] = b
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(float64(m.burst), b.tokens+elapsed*m.rps)
		b.lastRefill = now
	}
	b.lastSeen = now

	if b.tokens >= 1.0 {
		b.tokens -= 1.0
		return Decision{
			Allowed:   true,
			Remaining: int(math.Floor(b.tokens)),
			Limit:     m.burst,
		}
	}

	waitSec := (1.0 - b.tokens) / m.rps
	retry := time.Duration(math.Ceil(waitSec * float64(time.Second)))
	if retry < time.Second {
		retry = time.Second
	}
	return Decision{
		Allowed:    false,
		Remaining:  0,
		Limit:      m.burst,
		RetryAfter: retry,
	}
}

const tokenBucketLua = `
local key = KEYS[1]
local capacity = tonumber(ARGV[1])
local rate = tonumber(ARGV[2])
local now_ms = tonumber(ARGV[3])
local ttl_ms = tonumber(ARGV[4])
local data = redis.call("HMGET", key, "tokens", "ts")
local tokens = tonumber(data[1])
local last_ts = tonumber(data[2])
if tokens == nil then
  tokens = capacity
  last_ts = now_ms
else
  local elapsed = math.max(0, now_ms - last_ts) / 1000.0
  tokens = math.min(capacity, tokens + elapsed * rate)
  last_ts = now_ms
end
local allowed = 0
if tokens >= 1.0 then
  tokens = tokens - 1.0
  allowed = 1
end
redis.call("HMSET", key, "tokens", tokens, "ts", last_ts)
redis.call("PEXPIRE", key, ttl_ms)
return {allowed, math.floor(tokens)}
`

// RedisLimiter enforces distributed token-bucket limits via Redis Lua scripts,
// automatically falling back to MemoryLimiter when Redis is unavailable.
type RedisLimiter struct {
	addr       string
	password   string
	rps        float64
	burst      int
	fallback   *MemoryLimiter
	onFallback func()

	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
}

// NewRedisLimiter creates a Redis-backed limiter with in-memory fallback.
func NewRedisLimiter(addr, password string, rps float64, burst int, onFallback func()) *RedisLimiter {
	if rps <= 0 {
		rps = 10
	}
	if burst <= 0 {
		burst = 20
	}
	return &RedisLimiter{
		addr:       addr,
		password:   password,
		rps:        rps,
		burst:      burst,
		fallback:   NewMemoryLimiter(rps, burst),
		onFallback: onFallback,
	}
}

// Allow checks Redis token bucket and falls back to MemoryLimiter on network/Redis error.
func (r *RedisLimiter) Allow(ctx context.Context, key string) Decision {
	dec, err := r.allowRedis(ctx, key)
	if err != nil {
		if r.onFallback != nil {
			r.onFallback()
		}
		return r.fallback.Allow(ctx, key)
	}
	return dec
}

// Close closes any cached Redis TCP connection.
func (r *RedisLimiter) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conn != nil {
		err := r.conn.Close()
		r.conn = nil
		r.reader = nil
		return err
	}
	return nil
}

func (r *RedisLimiter) allowRedis(ctx context.Context, key string) (Decision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.ensureConnLocked(ctx); err != nil {
		return Decision{}, err
	}

	deadline := time.Now().Add(250 * time.Millisecond)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = r.conn.SetDeadline(deadline)

	nowMs := time.Now().UnixMilli()
	ttlMs := int64(math.Ceil((float64(r.burst)/r.rps)*1000.0)*2 + 60000)

	err := writeRESPArray(
		r.conn,
		"EVAL",
		tokenBucketLua,
		"1",
		"gw:rl:"+key,
		strconv.Itoa(r.burst),
		strconv.FormatFloat(r.rps, 'f', 4, 64),
		strconv.FormatInt(nowMs, 10),
		strconv.FormatInt(ttlMs, 10),
	)
	if err != nil {
		r.resetConnLocked()
		return Decision{}, err
	}

	vals, err := readRESPIntArray(r.reader)
	if err != nil {
		r.resetConnLocked()
		return Decision{}, err
	}
	if len(vals) < 2 {
		return Decision{}, errors.New("unexpected redis reply length")
	}

	allowed := vals[0] == 1
	remaining := int(vals[1])
	var retry time.Duration
	if !allowed {
		retry = time.Duration(math.Ceil(1.0/r.rps)) * time.Second
		if retry < time.Second {
			retry = time.Second
		}
	}
	return Decision{
		Allowed:    allowed,
		Remaining:  remaining,
		Limit:      r.burst,
		RetryAfter: retry,
	}, nil
}

func (r *RedisLimiter) ensureConnLocked(ctx context.Context) error {
	if r.conn != nil {
		return nil
	}
	dialer := net.Dialer{Timeout: 250 * time.Millisecond}
	conn, err := dialer.DialContext(ctx, "tcp", r.addr)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(conn)
	if r.password != "" {
		_ = conn.SetDeadline(time.Now().Add(250 * time.Millisecond))
		if err := writeRESPArray(conn, "AUTH", r.password); err != nil {
			_ = conn.Close()
			return err
		}
		if _, err := readRESPReply(reader); err != nil {
			_ = conn.Close()
			return err
		}
	}
	r.conn = conn
	r.reader = reader
	return nil
}

func (r *RedisLimiter) resetConnLocked() {
	if r.conn != nil {
		_ = r.conn.Close()
		r.conn = nil
		r.reader = nil
	}
}

func writeRESPArray(w io.Writer, args ...string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, arg := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(arg), arg)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func readRESPReply(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if line == "" {
		return "", errors.New("empty resp reply")
	}
	if line[0] == '-' {
		return "", errors.New(line[1:])
	}
	return line, nil
}

func readRESPIntArray(r *bufio.Reader) ([]int64, error) {
	line, err := readRESPReply(r)
	if err != nil {
		return nil, err
	}
	if line[0] != '*' {
		return nil, fmt.Errorf("expected array reply, got %q", line)
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil || n < 0 {
		return nil, fmt.Errorf("invalid array length: %q", line)
	}
	out := make([]int64, 0, n)
	for range n {
		elem, err := readRESPReply(r)
		if err != nil {
			return nil, err
		}
		if elem[0] != ':' {
			return nil, fmt.Errorf("expected integer element, got %q", elem)
		}
		v, err := strconv.ParseInt(elem[1:], 10, 64)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}
