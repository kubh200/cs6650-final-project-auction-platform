package main

import (
	"math/rand"
	"testing"
	"time"
)

func TestRetryDelay(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	if got := retryDelay(policyNoRetry, 2, 10*time.Millisecond, 200*time.Millisecond, rng); got != 0 {
		t.Fatalf("no-retry delay=%s", got)
	}
	if got := retryDelay(policyImmediate, 5, 10*time.Millisecond, 200*time.Millisecond, rng); got != 0 {
		t.Fatalf("immediate delay=%s", got)
	}
	for attempt, ceiling := range map[int]time.Duration{2: 10 * time.Millisecond, 3: 20 * time.Millisecond, 4: 40 * time.Millisecond, 5: 80 * time.Millisecond} {
		got := retryDelay(policyJitter, attempt, 10*time.Millisecond, 200*time.Millisecond, rng)
		if got < 0 || got > ceiling {
			t.Fatalf("attempt %d delay=%s outside [0,%s]", attempt, got, ceiling)
		}
	}
}

func TestRetryDelayHonorsCap(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 100; i++ {
		if got := retryDelay(policyJitter, 20, 10*time.Millisecond, 50*time.Millisecond, rng); got > 50*time.Millisecond {
			t.Fatalf("delay exceeds cap: %s", got)
		}
	}
}
