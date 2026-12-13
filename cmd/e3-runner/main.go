// Command e3-runner measures worker concurrency against SQS backlog (E3).
//
// It sends a fixed burst of bids through the API, samples the queue depth
// every second while the worker drains it, and then reads every audit item
// to measure drain time and audit freshness (recorded_at - commit time).
// Run it once per worker setting (e.g. WORKER_CONCURRENCY=1 and =8) with
// the same flags and compare the summaries.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/audit"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/experiment"
)

type config struct {
	BaseURL        string        `json:"base_url"`
	QueueURL       string        `json:"queue_url"`
	Table          string        `json:"table"`
	Label          string        `json:"label"`
	Clients        int           `json:"clients"`
	Bids           int           `json:"bids"`
	SampleInterval time.Duration `json:"sample_interval_ns"`
	DrainTimeout   time.Duration `json:"drain_timeout_ns"`
	EmptySamples   int           `json:"empty_samples"`
}

type summary struct {
	RunID string `json:"run_id"`
	Label string `json:"label"`

	BurstStart      time.Time               `json:"burst_start"`
	BurstEnd        time.Time               `json:"burst_end"`
	BurstDurationMS int64                   `json:"burst_duration_ms"`
	BidsSent        int                     `json:"bids_sent"`
	BidsAccepted    int64                   `json:"bids_accepted"`
	BidsRejected    int64                   `json:"bids_rejected"`
	BidErrors       int64                   `json:"bid_errors"`
	AcceptedPerSec  float64                 `json:"accepted_per_second"`
	APILatency      experiment.Distribution `json:"api_latency"`

	PeakVisible     int64     `json:"peak_queue_visible"`
	PeakInFlight    int64     `json:"peak_queue_in_flight"`
	PeakTotal       int64     `json:"peak_queue_total"`
	PeakAt          time.Time `json:"peak_at"`
	QueueEmptyAt    time.Time `json:"queue_empty_at,omitempty"`
	QueueEmptyAfter int64     `json:"queue_empty_after_burst_ms"`

	AuditRecords     int                     `json:"audit_records"`
	AuditComplete    bool                    `json:"audit_complete"`
	LastRecordedAt   time.Time               `json:"last_recorded_at"`
	DrainAfterBurst  int64                   `json:"drain_time_after_burst_ms"`
	ProcessingWindow int64                   `json:"processing_window_ms"`
	Freshness        experiment.Distribution `json:"audit_freshness"`

	CloudWatch map[string]float64 `json:"cloudwatch,omitempty"`
}

func main() {
	cfg := config{}
	flag.StringVar(&cfg.BaseURL, "base-url", envOrDefault("BASE_URL", "http://127.0.0.1:8080"), "auction API base URL")
	flag.StringVar(&cfg.QueueURL, "queue-url", os.Getenv("EVENTS_QUEUE_URL"), "events queue URL")
	flag.StringVar(&cfg.Table, "table", os.Getenv("AUCTIONS_TABLE"), "DynamoDB table")
	flag.StringVar(&cfg.Label, "label", "unlabeled", "worker setting under test, e.g. concurrency-1")
	flag.IntVar(&cfg.Clients, "clients", 64, "concurrent API clients; each bids on its own auction")
	flag.IntVar(&cfg.Bids, "bids", 6400, "total bids in the burst (all are accepted)")
	flag.DurationVar(&cfg.SampleInterval, "sample-interval", time.Second, "queue depth sampling interval")
	flag.DurationVar(&cfg.DrainTimeout, "drain-timeout", 15*time.Minute, "maximum wait for the queue to drain")
	flag.IntVar(&cfg.EmptySamples, "empty-samples", 3, "consecutive empty samples that count as drained")
	region := flag.String("region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	resultsRoot := flag.String("results-dir", "results/e3", "root results directory")
	allowNonEmpty := flag.Bool("allow-nonempty-queue", false, "start even if the queue already has messages")
	cwWait := flag.Duration("cloudwatch-wait", 0, "if > 0, wait this long and then collect CloudWatch metrics (e.g. 4m)")
	metricTargets := experiment.MetricTargets{
		Cluster:       os.Getenv("CLUSTER"),
		WorkerService: os.Getenv("WORKER_SERVICE"),
		DLQURL:        os.Getenv("EVENTS_DLQ_URL"),
	}
	flag.Parse()

	if cfg.QueueURL == "" || cfg.Table == "" {
		fatalf("-queue-url and -table (or EVENTS_QUEUE_URL and AUCTIONS_TABLE) are required")
	}
	if cfg.Clients < 1 || cfg.Bids < cfg.Clients {
		fatalf("need clients >= 1 and bids >= clients")
	}

	ctx := context.Background()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(*region))
	if err != nil {
		fatalf("load AWS configuration: %v", err)
	}
	sqsClient := awssqs.NewFromConfig(awsCfg)
	ddbClient := awsdynamodb.NewFromConfig(awsCfg)
	api := experiment.NewAPIClient(cfg.BaseURL)

	before, err := experiment.Depth(ctx, sqsClient, cfg.QueueURL)
	if err != nil {
		fatalf("%v", err)
	}
	if before.Total() > 0 && !*allowNonEmpty {
		fatalf("queue already holds %d messages; wait for it to drain or pass -allow-nonempty-queue", before.Total())
	}

	runID := time.Now().UTC().Format("20060102T150405Z") + "-" + sanitize(cfg.Label)
	resultsDir := filepath.Join(*resultsRoot, runID)
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		fatalf("create results directory: %v", err)
	}
	if err := evaluation.WriteJSON(filepath.Join(resultsDir, "config.json"), cfg); err != nil {
		fatalf("write config: %v", err)
	}

	auctionIDs := make([]string, cfg.Clients)
	for i := range auctionIDs {
		auctionIDs[i] = fmt.Sprintf("e3-%s-%03d", runID, i)
	}
	fmt.Printf("[e3] creating %d auctions\n", len(auctionIDs))
	if err := createAuctions(ctx, api, auctionIDs); err != nil {
		fatalf("%v", err)
	}

	samplerCtx, stopSampler := context.WithCancel(ctx)
	sampler := &experiment.Sampler{}
	samplerDone := make(chan struct{})
	go func() {
		sampler.Run(samplerCtx, sqsClient, cfg.QueueURL, cfg.SampleInterval)
		close(samplerDone)
	}()

	fmt.Printf("[e3] burst: %d bids from %d clients (label=%s)\n", cfg.Bids, cfg.Clients, cfg.Label)
	s := summary{RunID: runID, Label: cfg.Label, BidsSent: cfg.Bids}
	latencies := burst(ctx, api, auctionIDs, cfg.Bids, &s)
	s.APILatency = experiment.Summarize(latencies)
	fmt.Printf("[e3] burst done in %dms: accepted=%d rejected=%d errors=%d\n",
		s.BurstDurationMS, s.BidsAccepted, s.BidsRejected, s.BidErrors)

	fmt.Println("[e3] waiting for the worker to drain the queue")
	items := waitForDrain(ctx, ddbClient, sampler, cfg, auctionIDs, int(s.BidsAccepted))
	stopSampler()
	<-samplerDone

	samples := sampler.Samples()
	summarize(&s, samples, items, cfg.EmptySamples)
	writeSamples(filepath.Join(resultsDir, "queue-samples.jsonl"), samples)

	if *cwWait > 0 {
		fmt.Printf("[e3] waiting %s for CloudWatch\n", *cwWait)
		time.Sleep(*cwWait)
		metricTargets.Table = cfg.Table
		metricTargets.QueueURL = cfg.QueueURL
		end := s.LastRecordedAt
		if end.IsZero() {
			end = time.Now()
		}
		report, err := experiment.CollectMetrics(ctx, cloudwatch.NewFromConfig(awsCfg),
			experiment.StandardMetrics(metricTargets), s.BurstStart.Add(-time.Minute), end.Add(time.Minute), 60)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[e3] CloudWatch collection failed: %v\n", err)
		} else {
			_ = evaluation.WriteJSON(filepath.Join(resultsDir, "cloudwatch.json"), report)
			s.CloudWatch = map[string]float64{}
			for label, metric := range report.Metrics {
				s.CloudWatch[label] = metric.Value
			}
		}
	}

	if err := evaluation.WriteJSON(filepath.Join(resultsDir, "summary.json"), s); err != nil {
		fatalf("write summary: %v", err)
	}
	printSummary(s, resultsDir)
	if !s.AuditComplete {
		os.Exit(1)
	}
}

func createAuctions(ctx context.Context, api *experiment.APIClient, auctionIDs []string) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(auctionIDs))
	slots := make(chan struct{}, 32)
	for _, id := range auctionIDs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			if err := api.CreateAuction(ctx, id, 1, time.Now().Add(2*time.Hour)); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	return <-errs
}

// burst has each client bid 1, 2, 3, ... cents on its own auction. With one
// sequential bidder per auction every bid is accepted, so the burst produces
// exactly `bids` events regardless of API timing.
func burst(ctx context.Context, api *experiment.APIClient, auctionIDs []string, bids int, s *summary) []float64 {
	var (
		accepted, rejected, failed atomic.Int64
		mu                         sync.Mutex
		latencies                  = make([]float64, 0, bids)
		wg                         sync.WaitGroup
	)
	clients := len(auctionIDs)
	s.BurstStart = time.Now().UTC()
	for i, auctionID := range auctionIDs {
		count := bids / clients
		if i < bids%clients {
			count++
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			local := make([]float64, 0, count)
			for amount := 1; amount <= count; amount++ {
				result, err := api.PlaceBid(ctx, auctionID, fmt.Sprintf("bidder-%03d", i), int64(amount))
				local = append(local, float64(result.Latency.Microseconds())/1000)
				switch {
				case err != nil || result.Status >= 500:
					failed.Add(1)
				case result.Status == http.StatusOK:
					accepted.Add(1)
				default:
					rejected.Add(1)
				}
			}
			mu.Lock()
			latencies = append(latencies, local...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	s.BurstEnd = time.Now().UTC()
	s.BurstDurationMS = s.BurstEnd.Sub(s.BurstStart).Milliseconds()
	s.BidsAccepted, s.BidsRejected, s.BidErrors = accepted.Load(), rejected.Load(), failed.Load()
	if seconds := s.BurstEnd.Sub(s.BurstStart).Seconds(); seconds > 0 {
		s.AcceptedPerSec = float64(s.BidsAccepted) / seconds
	}
	return latencies
}

func waitForDrain(ctx context.Context, db audit.Querier, sampler *experiment.Sampler, cfg config, auctionIDs []string, expected int) []audit.Item {
	deadline := time.Now().Add(cfg.DrainTimeout)
	var items []audit.Item
	lastPrint := time.Time{}
	for {
		_, empty := experiment.EmptySince(sampler.Samples(), cfg.EmptySamples)
		if len(items) < expected {
			found, err := experiment.QueryAuctions(ctx, db, cfg.Table, auctionIDs)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[e3] audit query failed: %v\n", err)
			} else {
				items = found
			}
		}
		if len(items) >= expected && empty {
			return items
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "[e3] drain timeout: %d of %d audit records\n", len(items), expected)
			return items
		}
		if time.Since(lastPrint) > 10*time.Second {
			depth, _ := sampler.Latest()
			fmt.Printf("[e3]   queue visible=%d in_flight=%d audits=%d/%d\n", depth.Visible, depth.InFlight, len(items), expected)
			lastPrint = time.Now()
		}
		time.Sleep(2 * time.Second)
	}
}

func summarize(s *summary, samples []experiment.QueueDepth, items []audit.Item, emptySamples int) {
	for _, sample := range samples {
		s.PeakVisible = max(s.PeakVisible, sample.Visible)
		s.PeakInFlight = max(s.PeakInFlight, sample.InFlight)
		if sample.Total() > s.PeakTotal {
			s.PeakTotal, s.PeakAt = sample.Total(), sample.At
		}
	}
	if emptyAt, ok := experiment.EmptySince(samples, emptySamples); ok {
		s.QueueEmptyAt = emptyAt
		s.QueueEmptyAfter = emptyAt.Sub(s.BurstEnd).Milliseconds()
	}

	s.AuditRecords = len(items)
	s.AuditComplete = int64(len(items)) == s.BidsAccepted
	freshness := make([]float64, 0, len(items))
	for _, item := range items {
		if d, err := item.Freshness(); err == nil {
			freshness = append(freshness, float64(d.Microseconds())/1000)
		}
		if recorded, err := time.Parse(time.RFC3339Nano, item.RecordedAt); err == nil && recorded.After(s.LastRecordedAt) {
			s.LastRecordedAt = recorded
		}
	}
	s.Freshness = experiment.Summarize(freshness)
	if !s.LastRecordedAt.IsZero() {
		s.DrainAfterBurst = s.LastRecordedAt.Sub(s.BurstEnd).Milliseconds()
		s.ProcessingWindow = s.LastRecordedAt.Sub(s.BurstStart).Milliseconds()
	}
}

func writeSamples(path string, samples []experiment.QueueDepth) {
	file, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[e3] write samples: %v\n", err)
		return
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, sample := range samples {
		_ = encoder.Encode(sample)
	}
}

func printSummary(s summary, dir string) {
	fmt.Printf(`
E3 %s
  burst            %d accepted in %dms (%.0f/s), %d errors
  API latency      p50=%.1fms p95=%.1fms p99=%.1fms
  peak queue       visible=%d in_flight=%d total=%d
  drain            last audit %dms after burst end; queue empty %dms after burst end
  audit records    %d / %d (complete=%v)
  audit freshness  p50=%.0fms p95=%.0fms p99=%.0fms max=%.0fms
  results          %s
`, s.Label, s.BidsAccepted, s.BurstDurationMS, s.AcceptedPerSec, s.BidErrors,
		s.APILatency.P50, s.APILatency.P95, s.APILatency.P99,
		s.PeakVisible, s.PeakInFlight, s.PeakTotal,
		s.DrainAfterBurst, s.QueueEmptyAfter,
		s.AuditRecords, s.BidsAccepted, s.AuditComplete,
		s.Freshness.P50, s.Freshness.P95, s.Freshness.P99, s.Freshness.Max, dir)
	if len(s.CloudWatch) > 0 {
		fmt.Printf("  CloudWatch       oldest-message age max=%.0fs, DynamoDB PutItem throttles=%.0f, write throttle events=%.0f\n",
			s.CloudWatch["sqs_oldest_age_max_seconds"], s.CloudWatch["ddb_throttled_requests_putitem"], s.CloudWatch["ddb_write_throttle_events"])
	}
}

func sanitize(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, value)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "e3-runner: "+format+"\n", args...)
	os.Exit(1)
}
