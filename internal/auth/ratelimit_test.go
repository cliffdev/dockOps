package auth

import (
	"testing"
	"time"
)

func TestRateLimiterAllowsWithinWindow(t *testing.T) {
	l := NewRateLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("acct:1.2.3.4:mail@x") {
			t.Fatalf("attempt %d should be allowed", i+1)
		}
	}
	if l.Allow("acct:1.2.3.4:mail@x") {
		t.Error("4th attempt in the same window must be rejected")
	}
}

func TestRateLimiterIsolatesKeys(t *testing.T) {
	l := NewRateLimiter(2, time.Minute)
	if !l.Allow("acct:1.1.1.1:a@x") {
		t.Fatal("first key should pass")
	}
	if !l.Allow("acct:1.1.1.1:a@x") {
		t.Fatal("second key should pass")
	}
	if !l.Allow("acct:2.2.2.2:b@x") {
		t.Error("different account from the same IP must not share the counter")
	}
}

func TestRateLimiterWindowReset(t *testing.T) {
	l := NewRateLimiter(1, 50*time.Millisecond)
	if !l.Allow("k") {
		t.Fatal("first attempt should pass")
	}
	if l.Allow("k") {
		t.Fatal("second attempt should be rejected within the window")
	}
	time.Sleep(60 * time.Millisecond) // window elapsed
	if !l.Allow("k") {
		t.Error("attempt after window reset must pass")
	}
}

func TestRateLimiterPeriod(t *testing.T) {
	l := NewRateLimiter(5, 30*time.Second)
	if l.Period() != 30*time.Second {
		t.Errorf("Period() = %v, want 30s", l.Period())
	}
}
