package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestARNSuffix(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:elasticloadbalancing:us-west-2:123:loadbalancer/app/example/abc"
	if got := arnSuffix(arn, "loadbalancer/"); got != "app/example/abc" {
		t.Fatalf("arnSuffix() = %q", got)
	}
}

func TestHasReplacement(t *testing.T) {
	t.Parallel()
	if hasReplacement([]string{"a", "b"}, []string{"a", "b"}) {
		t.Fatal("unchanged task set reported a replacement")
	}
	if !hasReplacement([]string{"a", "b"}, []string{"b", "c"}) {
		t.Fatal("new task was not recognized as a replacement")
	}
}

func TestBuildSummarySeparatesFailurePhases(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	failure := started.Add(10 * time.Second)
	replacement := failure.Add(20 * time.Second)
	recovered := failure.Add(40 * time.Second)
	completed := recovered.Add(10 * time.Second)
	report := buildSummary("run", config{Label: "rep-1"}, []string{"a", "b"}, "a", started, failure, replacement, recovered, completed, 1, 1, []requestRecord{
		{At: failure.Add(-time.Second), Status: 200, LatencyMS: 10},
		{At: failure.Add(time.Second), Status: 503, LatencyMS: 100},
		{At: recovered.Add(time.Second), Status: 200, LatencyMS: 20},
		{At: recovered.Add(2 * time.Second), Error: "timeout", LatencyMS: 10000},
	})
	if report.FullRecoveryMS != 40000 || report.ReplacementSeenMS != 20000 {
		t.Fatalf("unexpected recovery timings: %+v", report)
	}
	if report.HTTP2xx != 2 || report.HTTP5xx != 1 || report.NetworkErrors != 1 {
		t.Fatalf("unexpected request counts: %+v", report)
	}
	if report.BeforeFailure.Count != 1 || report.DuringRecovery.Count != 1 || report.AfterRecovery.Count != 2 {
		t.Fatalf("unexpected phase distributions: %+v", report)
	}
}

func TestStartLoadOmitsNormalShutdownCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	records := &recorder{}
	startLoad(ctx, &wg, config{BaseURL: server.URL, RPS: 100, Workers: 1}, []string{"auction"}, records)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("load request did not start")
	}
	cancel()
	wg.Wait()
	if got := len(records.snapshot()); got != 0 {
		t.Fatalf("recorded %d client shutdown cancellations, want 0", got)
	}
}
