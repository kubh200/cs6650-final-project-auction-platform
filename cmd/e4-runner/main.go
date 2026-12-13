// Command e4-runner checks duplicate handling under at-least-once delivery
// (E4).
//
//  1. Creates an auction, places N accepted bids and closes it, producing
//     N+1 unique events, and waits until each has an audit record.
//  2. Re-sends a random sample of those exact events K times each straight
//     to SQS.
//  3. Optionally sends malformed "poison" messages, which the worker must
//     leave on the queue so the redrive policy moves them to the DLQ.
//  4. Waits for the queue to drain and verifies that the audit records still
//     equal the unique events and that the DLQ grew by exactly the poison
//     count.
//
// To also force visibility-timeout redelivery, run the worker with
// WORKER_FAULT_SKIP_DELETE_RATE > 0 during this experiment: it then leaves
// that fraction of first deliveries undeleted, and SQS redelivers them after
// the visibility timeout.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/audit"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/experiment"
)

type report struct {
	RunID     string `json:"run_id"`
	Label     string `json:"label"`
	AuctionID string `json:"auction_id"`
	Passed    bool   `json:"passed"`

	UniqueEvents        int     `json:"unique_events"`
	SampledEvents       int     `json:"sampled_events"`
	CopiesPerEvent      int     `json:"copies_per_event"`
	DuplicatesSent      int     `json:"duplicates_sent"`
	PoisonSent          int     `json:"poison_sent"`
	FaultSkipDeleteRate float64 `json:"fault_skip_delete_rate"`

	AuditRecords          int      `json:"audit_records"`
	AuditEqualsUnique     bool     `json:"audit_equals_unique"`
	MissingEvents         []string `json:"missing_events,omitempty"`
	UnexpectedEvents      []string `json:"unexpected_events,omitempty"`
	RecordsFromRedelivery int      `json:"records_written_on_redelivery"`

	DLQBefore int64 `json:"dlq_before"`
	DLQAfter  int64 `json:"dlq_after"`
	DLQDelta  int64 `json:"dlq_delta"`

	PhaseStart   time.Time          `json:"phase_start"`
	InjectStart  time.Time          `json:"inject_start"`
	DrainedAt    time.Time          `json:"drained_at,omitempty"`
	DrainAfterMS int64              `json:"drain_after_injection_ms"`
	TimedOut     bool               `json:"timed_out"`
	CloudWatch   map[string]float64 `json:"cloudwatch,omitempty"`
	Errors       []string           `json:"errors,omitempty"`
}

func main() {
	baseURL := flag.String("base-url", envOrDefault("BASE_URL", "http://127.0.0.1:8080"), "auction API base URL")
	queueURL := flag.String("queue-url", os.Getenv("EVENTS_QUEUE_URL"), "events queue URL")
	dlqURL := flag.String("dlq-url", os.Getenv("EVENTS_DLQ_URL"), "dead-letter queue URL (enables DLQ checks)")
	table := flag.String("table", os.Getenv("AUCTIONS_TABLE"), "DynamoDB table")
	region := flag.String("region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	label := flag.String("label", "unlabeled", "label for this run, e.g. k3-fault0.2")
	events := flag.Int("events", 100, "accepted bids to generate (unique events = events + 1 close)")
	sample := flag.Int("sample", 20, "events to re-send")
	copies := flag.Int("copies", 3, "extra copies sent per sampled event (K)")
	poison := flag.Int("poison", 0, "malformed messages to send (should end up in the DLQ)")
	faultRate := flag.Float64("fault-rate", 0, "WORKER_FAULT_SKIP_DELETE_RATE the worker runs with (recorded only)")
	drainTimeout := flag.Duration("drain-timeout", 10*time.Minute, "maximum wait for the queue and DLQ to settle")
	emptySamples := flag.Int("empty-samples", 3, "consecutive empty queue samples that count as drained")
	resultsRoot := flag.String("results-dir", "results/e4", "root results directory")
	seed := flag.Uint64("seed", uint64(time.Now().UnixNano()), "random seed for sampling")
	allowNonEmpty := flag.Bool("allow-nonempty-queue", false, "start even if the queue already has messages")
	cwWait := flag.Duration("cloudwatch-wait", 0, "if > 0, wait this long and then collect CloudWatch metrics (e.g. 4m)")
	flag.Parse()

	if *queueURL == "" || *table == "" {
		fatalf("-queue-url and -table (or EVENTS_QUEUE_URL and AUCTIONS_TABLE) are required")
	}
	if *events < 1 || *sample < 0 || *sample > *events+1 || *copies < 0 || *poison < 0 {
		fatalf("invalid -events/-sample/-copies/-poison")
	}
	if *poison > 0 && *dlqURL == "" {
		fatalf("-poison needs -dlq-url to verify the DLQ")
	}

	ctx := context.Background()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(*region))
	if err != nil {
		fatalf("load AWS configuration: %v", err)
	}
	sqsClient := awssqs.NewFromConfig(awsCfg)
	ddbClient := awsdynamodb.NewFromConfig(awsCfg)
	api := experiment.NewAPIClient(*baseURL)

	if depth, err := experiment.Depth(ctx, sqsClient, *queueURL); err != nil {
		fatalf("%v", err)
	} else if depth.Total() > 0 && !*allowNonEmpty {
		fatalf("queue already holds %d messages; wait for it to drain or pass -allow-nonempty-queue", depth.Total())
	}

	runID := time.Now().UTC().Format("20060102T150405Z")
	r := report{
		RunID: runID, Label: *label, AuctionID: "e4-" + runID,
		SampledEvents: *sample, CopiesPerEvent: *copies, PoisonSent: *poison,
		FaultSkipDeleteRate: *faultRate, PhaseStart: time.Now().UTC(),
	}
	resultsDir := filepath.Join(*resultsRoot, runID+"-"+*label)
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		fatalf("create results directory: %v", err)
	}
	if *dlqURL != "" {
		depth, err := experiment.Depth(ctx, sqsClient, *dlqURL)
		if err != nil {
			fatalf("read DLQ: %v", err)
		}
		r.DLQBefore = depth.Total()
	}

	// Phase 1: unique events through the real API path.
	fmt.Printf("[e4] generating %d bids + 1 close on %s\n", *events, r.AuctionID)
	expected, err := generateEvents(ctx, api, r.AuctionID, *events)
	if err != nil {
		fatalf("%v", err)
	}
	r.UniqueEvents = len(expected)
	items, err := experiment.WaitForAudits(ctx, ddbClient, *table, []string{r.AuctionID}, len(expected), 2*time.Minute, time.Second)
	if err != nil {
		fatalf("read audits: %v", err)
	}
	if len(items) < len(expected) {
		fatalf("only %d of %d events were audited before injection; is the worker running?", len(items), len(expected))
	}

	// Phase 2: exact duplicates and poison messages straight to SQS.
	samplerCtx, stopSampler := context.WithCancel(ctx)
	sampler := &experiment.Sampler{}
	samplerDone := make(chan struct{})
	go func() {
		sampler.Run(samplerCtx, sqsClient, *queueURL, time.Second)
		close(samplerDone)
	}()

	r.InjectStart = time.Now().UTC()
	rng := rand.New(rand.NewPCG(*seed, *seed))
	for _, index := range rng.Perm(len(items))[:*sample] {
		event, err := items[index].Event()
		if err != nil {
			fatalf("rebuild event: %v", err)
		}
		body, _ := json.Marshal(event)
		for range *copies {
			if err := send(ctx, sqsClient, *queueURL, string(body)); err != nil {
				fatalf("send duplicate: %v", err)
			}
			r.DuplicatesSent++
		}
	}
	for i := range *poison {
		body := fmt.Sprintf(`{"event_id":"poison-%s-%d","type":"NotAnEvent","auction_id":%q}`, runID, i, r.AuctionID)
		if err := send(ctx, sqsClient, *queueURL, body); err != nil {
			fatalf("send poison: %v", err)
		}
	}
	fmt.Printf("[e4] sent %d duplicates (%d events x %d) and %d poison messages\n", r.DuplicatesSent, *sample, *copies, *poison)

	// Phase 3: wait until the queue is empty and poison has reached the DLQ.
	deadline := time.Now().Add(*drainTimeout)
	lastPrint := time.Time{}
	for {
		emptyAt, empty := experiment.EmptySince(sampler.Samples(), *emptySamples)
		dlqDone := true
		if *dlqURL != "" {
			depth, err := experiment.Depth(ctx, sqsClient, *dlqURL)
			if err == nil {
				r.DLQAfter = depth.Total()
			}
			dlqDone = r.DLQAfter-r.DLQBefore >= int64(*poison)
		}
		if empty && dlqDone {
			r.DrainedAt = emptyAt
			r.DrainAfterMS = emptyAt.Sub(r.InjectStart).Milliseconds()
			break
		}
		if time.Now().After(deadline) {
			r.TimedOut = true
			break
		}
		if time.Since(lastPrint) > 10*time.Second {
			depth, _ := sampler.Latest()
			fmt.Printf("[e4]   queue visible=%d in_flight=%d dlq=%d (poison needs maxReceiveCount x visibility timeout)\n",
				depth.Visible, depth.InFlight, r.DLQAfter)
			lastPrint = time.Now()
		}
		time.Sleep(time.Second)
	}
	stopSampler()
	<-samplerDone
	r.DLQDelta = r.DLQAfter - r.DLQBefore

	// Phase 4: reconcile.
	final, err := audit.QueryAuction(ctx, ddbClient, *table, r.AuctionID)
	if err != nil {
		fatalf("read final audits: %v", err)
	}
	reconcile(&r, expected, final, *dlqURL != "")

	if *cwWait > 0 {
		fmt.Printf("[e4] waiting %s for CloudWatch\n", *cwWait)
		time.Sleep(*cwWait)
		metricsReport, err := experiment.CollectMetrics(ctx, cloudwatch.NewFromConfig(awsCfg),
			experiment.StandardMetrics(experiment.MetricTargets{Table: *table, QueueURL: *queueURL, DLQURL: *dlqURL}),
			r.PhaseStart.Add(-time.Minute), time.Now().Add(-*cwWait).Add(time.Minute), 60)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[e4] CloudWatch collection failed: %v\n", err)
		} else {
			_ = evaluation.WriteJSON(filepath.Join(resultsDir, "cloudwatch.json"), metricsReport)
			r.CloudWatch = map[string]float64{}
			for label, metric := range metricsReport.Metrics {
				r.CloudWatch[label] = metric.Value
			}
		}
	}

	if err := evaluation.WriteJSON(filepath.Join(resultsDir, "e4-report.json"), r); err != nil {
		fatalf("write report: %v", err)
	}
	fmt.Printf(`
E4 %s: passed=%v
  unique events      %d
  duplicates sent    %d (%d events x %d copies), poison sent %d
  audit records      %d (equals unique events: %v), written on a redelivery: %d
  DLQ                before=%d after=%d delta=%d
  drained            %dms after injection (timed out: %v)
  results            %s
`, r.Label, r.Passed, r.UniqueEvents, r.DuplicatesSent, r.SampledEvents, r.CopiesPerEvent, r.PoisonSent,
		r.AuditRecords, r.AuditEqualsUnique, r.RecordsFromRedelivery,
		r.DLQBefore, r.DLQAfter, r.DLQDelta, r.DrainAfterMS, r.TimedOut, resultsDir)
	for _, problem := range r.Errors {
		fmt.Println("  ERROR", problem)
	}
	if !r.Passed {
		os.Exit(1)
	}
}

// generateEvents places sequential accepted bids and closes the auction,
// returning the event IDs the API reported.
func generateEvents(ctx context.Context, api *experiment.APIClient, auctionID string, bids int) (map[string]bool, error) {
	if err := api.CreateAuction(ctx, auctionID, 1, time.Now().Add(time.Hour)); err != nil {
		return nil, err
	}
	expected := make(map[string]bool, bids+1)
	for amount := 1; amount <= bids; amount++ {
		result, err := api.PlaceBid(ctx, auctionID, fmt.Sprintf("bidder-%d", amount%10), int64(amount))
		if err != nil || result.Status != http.StatusOK || result.EventID == "" {
			return nil, fmt.Errorf("bid %d: status=%d code=%s err=%v", amount, result.Status, result.ErrorCode, err)
		}
		expected[result.EventID] = true
	}
	result, err := api.Close(ctx, auctionID)
	if err != nil || result.Status != http.StatusOK || result.EventID == "" {
		return nil, fmt.Errorf("close: status=%d code=%s err=%v", result.Status, result.ErrorCode, err)
	}
	expected[result.EventID] = true
	return expected, nil
}

func reconcile(r *report, expected map[string]bool, items []audit.Item, checkDLQ bool) {
	r.AuditRecords = len(items)
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.EventID] {
			r.Errors = append(r.Errors, "duplicate audit record for "+item.EventID)
		}
		seen[item.EventID] = true
		if !expected[item.EventID] {
			r.UnexpectedEvents = append(r.UnexpectedEvents, item.EventID)
		}
		if item.ReceiveCount > 1 {
			r.RecordsFromRedelivery++
		}
	}
	for eventID := range expected {
		if !seen[eventID] {
			r.MissingEvents = append(r.MissingEvents, eventID)
		}
	}
	r.AuditEqualsUnique = r.AuditRecords == r.UniqueEvents && len(r.MissingEvents) == 0 && len(r.UnexpectedEvents) == 0
	if !r.AuditEqualsUnique {
		r.Errors = append(r.Errors, fmt.Sprintf("audit records %d != unique events %d (missing %d, unexpected %d)",
			r.AuditRecords, r.UniqueEvents, len(r.MissingEvents), len(r.UnexpectedEvents)))
	}
	if r.TimedOut {
		r.Errors = append(r.Errors, "queue or DLQ did not settle before -drain-timeout")
	}
	if checkDLQ && r.DLQDelta != int64(r.PoisonSent) {
		r.Errors = append(r.Errors, fmt.Sprintf("DLQ grew by %d, expected %d (poison only)", r.DLQDelta, r.PoisonSent))
	}
	r.Passed = len(r.Errors) == 0
}

func send(ctx context.Context, client experiment.QueueClient, queueURL, body string) error {
	_, err := client.SendMessage(ctx, &awssqs.SendMessageInput{QueueUrl: aws.String(queueURL), MessageBody: aws.String(body)})
	return err
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "e4-runner: "+format+"\n", args...)
	os.Exit(1)
}
