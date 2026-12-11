package ratelimit

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryLimiterBurstAndRefill(t *testing.T) {
	now := time.Unix(1000, 0)
	lim := NewMemoryLimiter(2.0, 3)
	lim.nowFn = func() time.Time { return now }

	for i := range 3 {
		d := lim.Allow(context.Background(), "user:alice")
		if !d.Allowed {
			t.Fatalf("expected request %d within burst to be allowed", i)
		}
	}

	denied := lim.Allow(context.Background(), "user:alice")
	if denied.Allowed {
		t.Fatal("expected 4th request to be rate-limited")
	}
	if denied.RetryAfter <= 0 {
		t.Fatalf("expected positive RetryAfter, got %v", denied.RetryAfter)
	}

	// Independent key still allowed
	if !lim.Allow(context.Background(), "user:bob").Allowed {
		t.Fatal("expected separate key to have its own bucket")
	}

	// Refill 1 token after 0.5s at 2 rps
	now = now.Add(500 * time.Millisecond)
	if !lim.Allow(context.Background(), "user:alice").Allowed {
		t.Fatal("expected token refill after 500ms")
	}
}

func TestRedisLimiterWithMockServerAndFallback(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var authSeen atomic.Bool
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if !strings.HasPrefix(line, "*") {
				continue
			}
			var count int
			if line == "*2\r\n" {
				count = 2
			} else {
				count = 7
			}
			var cmd string
			for i := range count {
				_, _ = r.ReadString('\n') // $len
				val, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if i == 0 {
					cmd = strings.TrimSpace(val)
				}
			}
			if cmd == "AUTH" {
				authSeen.Store(true)
				_, _ = conn.Write([]byte("+OK\r\n"))
			} else if cmd == "EVAL" {
				_, _ = conn.Write([]byte("*2\r\n:1\r\n:19\r\n"))
			}
		}
	}()

	var fallbacks atomic.Int32
	lim := NewRedisLimiter(ln.Addr().String(), "secret", 10, 20, func() {
		fallbacks.Add(1)
	})
	defer lim.Close()

	dec := lim.Allow(context.Background(), "user:alice")
	if !dec.Allowed || dec.Remaining != 19 {
		t.Fatalf("unexpected redis decision: %+v", dec)
	}
	if !authSeen.Load() {
		t.Fatal("expected AUTH command to be sent")
	}
	if fallbacks.Load() != 0 {
		t.Fatalf("expected 0 fallbacks, got %d", fallbacks.Load())
	}

	// Shut down server -> should fall back gracefully to in-memory limiter
	_ = ln.Close()
	_ = lim.Close()

	dec2 := lim.Allow(context.Background(), "user:alice")
	if !dec2.Allowed {
		t.Fatal("expected fallback in-memory limiter to allow first request")
	}
	if fallbacks.Load() == 0 {
		t.Fatal("expected fallback callback to be invoked")
	}
}
