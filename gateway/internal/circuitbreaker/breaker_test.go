package circuitbreaker

import (
	"testing"
	"time"
)

func TestBreakerLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	b := New(2, 10*time.Second)
	b.nowFn = func() time.Time { return now }

	if !b.Allow() {
		t.Fatal("expected initial closed breaker to allow request")
	}
	b.RecordFailure()
	if b.State() != StateClosed {
		t.Fatalf("expected closed after 1 failure, got %s", b.State())
	}

	b.RecordFailure()
	if b.State() != StateOpen {
		t.Fatalf("expected open after 2 failures, got %s", b.State())
	}
	if b.Allow() {
		t.Fatal("expected open breaker to reject before cooldown")
	}
	if b.RetryAfter() != 10*time.Second {
		t.Fatalf("unexpected retry-after: %v", b.RetryAfter())
	}

	// Advance past cooldown -> half-open allows exactly one probe
	now = now.Add(10 * time.Second)
	if !b.Allow() {
		t.Fatal("expected half-open probe to be allowed")
	}
	if b.Allow() {
		t.Fatal("expected concurrent second request in half-open to be rejected")
	}

	// Failed probe re-opens the circuit
	b.RecordFailure()
	if b.State() != StateOpen {
		t.Fatalf("expected open after failed half-open probe, got %s", b.State())
	}

	// Advance again and succeed -> closed
	now = now.Add(11 * time.Second)
	if !b.Allow() {
		t.Fatal("expected second probe to be allowed")
	}
	b.RecordSuccess()
	if b.State() != StateClosed {
		t.Fatalf("expected closed after probe success, got %s", b.State())
	}
}
