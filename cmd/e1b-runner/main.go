// Command e1b-runner compares retry policies under bid contention and
// reconciles every run against final DynamoDB state and SQS audit records.
package main

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/audit"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/experiment"
)

const (
	policyNoRetry   = "no-retry"
	policyImmediate = "immediate"
	policyJitter    = "backoff-jitter"
)

type config struct {
	BaseURL      string
	Table        string
	Region       string
	ResultsDir   string
	Clients      int
	Repetitions  int
	MaxAttempts  int
	BackoffBase  time.Duration
	BackoffCap   time.Duration
	AuditTimeout time.Duration
	Seed         int64
}

type attemptRecord struct {
	RunID       string    `json:"run_id"`
	Policy      string    `json:"policy"`
	Repetition  int       `json:"repetition"`
	ClientID    string    `json:"client_id"`
	Attempt     int       `json:"attempt"`
	WaitMS      float64   `json:"wait_ms"`
	AmountCents int64     `json:"amount_cents"`
	StartedAt   time.Time `json:"started_at"`
	CompletedAt time.Time `json:"completed_at"`
	LatencyMS   float64   `json:"latency_ms"`
	HTTPStatus  int       `json:"http_status"`
	ErrorCode   string    `json:"error_code,omitempty"`
	Error       string    `json:"error,omitempty"`
	Success     bool      `json:"success"`
}

type runSummary struct {
	RunID              string                  `json:"run_id"`
	Policy             string                  `json:"policy"`
	Repetition         int                     `json:"repetition"`
	AuctionID          string                  `json:"auction_id"`
	Clients            int                     `json:"clients"`
	MaxAttempts        int                     `json:"max_attempts"`
	SuccessfulClients  int                     `json:"successful_clients"`
	SuccessRate        float64                 `json:"success_rate"`
	StarvedClients     int                     `json:"starved_clients"`
	BidAttempts        int                     `json:"bid_attempts"`
	RetryReads         int                     `json:"retry_reads"`
	Conflicts          int                     `json:"conflicts"`
	UnexpectedErrors   int                     `json:"unexpected_errors"`
	AttemptsPerSuccess float64                 `json:"attempts_per_success"`
	RequestsPerSuccess float64                 `json:"requests_per_success"`
	CompletionLatency  experiment.Distribution `json:"client_completion_latency_ms"`
	CorrectnessPassed  bool                    `json:"correctness_passed"`
	AcceptedBids       int                     `json:"accepted_bids"`
	AuditEvents        int                     `json:"audit_events"`
	FinalPriceCents    int64                   `json:"final_price_cents"`
	StartedAt          time.Time               `json:"started_at"`
	CompletedAt        time.Time               `json:"completed_at"`
}

type runState struct {
	mu          sync.Mutex
	operations  []evaluation.OperationRecord
	attempts    []attemptRecord
	completions []float64
}

func (s *runState) addOperation(record evaluation.OperationRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.operations = append(s.operations, record)
}

func (s *runState) addAttempt(record attemptRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts = append(s.attempts, record)
}

func (s *runState) addCompletion(value float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.completions = append(s.completions, value)
}

func main() {
	cfg := parseFlags()
	ctx := context.Background()
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Region))
	if err != nil {
		fatalf("load AWS configuration: %v", err)
	}
	ddb := awsdynamodb.NewFromConfig(awsCfg)
	if err := os.MkdirAll(cfg.ResultsDir, 0o755); err != nil {
		fatalf("create results directory: %v", err)
	}

	matrix := map[string]any{
		"experiment": "E1b Retry Policy Under Bid Contention", "base_url": cfg.BaseURL,
		"table": cfg.Table, "region": cfg.Region, "clients": cfg.Clients,
		"repetitions": cfg.Repetitions, "max_attempts": cfg.MaxAttempts,
		"backoff_base": cfg.BackoffBase.String(), "backoff_cap": cfg.BackoffCap.String(),
		"seed": cfg.Seed, "started_at": time.Now().UTC(),
	}
	if err := evaluation.WriteJSON(filepath.Join(cfg.ResultsDir, "matrix-manifest.json"), matrix); err != nil {
		fatalf("write manifest: %v", err)
	}

	policies := []string{policyNoRetry, policyImmediate, policyJitter}
	var summaries []runSummary
	for repetition := 1; repetition <= cfg.Repetitions; repetition++ {
		order := append([]string(nil), policies...)
		rand.New(rand.NewSource(cfg.Seed+int64(repetition))).Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		for _, policy := range order {
			summary, err := runOne(ctx, cfg, ddb, policy, repetition)
			if err != nil {
				fatalf("%s repetition %d: %v", policy, repetition, err)
			}
			summaries = append(summaries, summary)
			fmt.Printf("[e1b] %-16s r%d success=%d/%d attempts=%d amp=%.2f p95=%.1fms correctness=%v\n",
				policy, repetition, summary.SuccessfulClients, cfg.Clients, summary.BidAttempts,
				summary.RequestsPerSuccess, summary.CompletionLatency.P95, summary.CorrectnessPassed)
		}
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].Policy == summaries[j].Policy {
			return summaries[i].Repetition < summaries[j].Repetition
		}
		return summaries[i].Policy < summaries[j].Policy
	})
	if err := writeSummaryCSV(filepath.Join(cfg.ResultsDir, "runs.csv"), summaries); err != nil {
		fatalf("write runs.csv: %v", err)
	}
	if err := evaluation.WriteJSON(filepath.Join(cfg.ResultsDir, "runs.json"), summaries); err != nil {
		fatalf("write runs.json: %v", err)
	}
	fmt.Printf("E1B_RESULTS_DIR=%s\n", cfg.ResultsDir)
}

func parseFlags() config {
	var cfg config
	flag.StringVar(&cfg.BaseURL, "base-url", os.Getenv("BASE_URL"), "auction API base URL")
	flag.StringVar(&cfg.Table, "table", os.Getenv("AUCTIONS_TABLE"), "DynamoDB table")
	flag.StringVar(&cfg.Region, "region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	flag.StringVar(&cfg.ResultsDir, "results-dir", "results/e1b/latest", "matrix output directory")
	flag.IntVar(&cfg.Clients, "clients", 200, "concurrent logical clients")
	flag.IntVar(&cfg.Repetitions, "repetitions", 3, "runs per policy")
	flag.IntVar(&cfg.MaxAttempts, "max-attempts", 5, "maximum bid attempts per retrying client")
	flag.DurationVar(&cfg.BackoffBase, "backoff-base", 10*time.Millisecond, "initial full-jitter backoff ceiling")
	flag.DurationVar(&cfg.BackoffCap, "backoff-cap", 200*time.Millisecond, "maximum full-jitter backoff ceiling")
	flag.DurationVar(&cfg.AuditTimeout, "audit-timeout", 90*time.Second, "maximum wait for audit reconciliation")
	flag.Int64Var(&cfg.Seed, "seed", 6650, "deterministic random seed")
	flag.Parse()
	if cfg.BaseURL == "" || cfg.Table == "" {
		fatalf("-base-url/BASE_URL and -table/AUCTIONS_TABLE are required")
	}
	if cfg.Clients < 1 || cfg.Repetitions < 1 || cfg.MaxAttempts < 1 || cfg.BackoffBase < 0 || cfg.BackoffCap < cfg.BackoffBase {
		fatalf("invalid clients/repetitions/attempts/backoff configuration")
	}
	return cfg
}

func runOne(ctx context.Context, cfg config, ddb *awsdynamodb.Client, policy string, repetition int) (runSummary, error) {
	started := time.Now().UTC()
	runID := fmt.Sprintf("%s-%s-r%d", started.Format("20060102T150405.000000000Z"), policy, repetition)
	auctionID := "e1b-" + strings.NewReplacer(".", "-", ":", "-").Replace(runID)
	dir := filepath.Join(cfg.ResultsDir, policy, fmt.Sprintf("r%d", repetition))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return runSummary{}, err
	}
	api := experiment.NewAPIClient(cfg.BaseURL)
	state := &runState{}

	createAt := time.Now().UTC()
	create, err := api.CreateAuctionResult(ctx, auctionID, 1, time.Now().UTC().Add(15*time.Minute))
	state.addOperation(toOperation(runID, "retry-"+policy, "create", auctionID, "", 0, createAt, create, err))
	if err != nil || create.Status != http.StatusCreated {
		return runSummary{}, fmt.Errorf("create status=%d: %v", create.Status, err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for clientIndex := 0; clientIndex < cfg.Clients; clientIndex++ {
		clientIndex := clientIndex
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			clientStarted := time.Now()
			clientID := fmt.Sprintf("client-%03d", clientIndex)
			rng := rand.New(rand.NewSource(cfg.Seed + int64(repetition*100000+clientIndex)))
			amount := int64(1)
			attemptLimit := cfg.MaxAttempts
			if policy == policyNoRetry {
				attemptLimit = 1
			}
			for attempt := 1; attempt <= attemptLimit; attempt++ {
				wait := retryDelay(policy, attempt, cfg.BackoffBase, cfg.BackoffCap, rng)
				if wait > 0 {
					time.Sleep(wait)
				}
				if attempt > 1 {
					getAt := time.Now().UTC()
					current, getErr := api.GetAuction(ctx, auctionID)
					state.addOperation(toOperation(runID, "retry-"+policy, "retry_get", auctionID, clientID, 0, getAt, current, getErr))
					if getErr != nil || current.Status != http.StatusOK || current.Auction == nil {
						break
					}
					amount = current.Auction.CurrentPriceCents + current.Auction.MinIncrementCents
				}
				bidAt := time.Now().UTC()
				result, bidErr := api.PlaceBid(ctx, auctionID, clientID, amount)
				op := toOperation(runID, "retry-"+policy, "bid", auctionID, clientID, amount, bidAt, result, bidErr)
				state.addOperation(op)
				state.addAttempt(attemptRecord{RunID: runID, Policy: policy, Repetition: repetition, ClientID: clientID,
					Attempt: attempt, WaitMS: float64(wait.Microseconds()) / 1000, AmountCents: amount,
					StartedAt: op.StartedAt, CompletedAt: op.CompletedAt, LatencyMS: float64(op.CompletedAt.Sub(op.StartedAt).Microseconds()) / 1000,
					HTTPStatus: op.HTTPStatus, ErrorCode: op.ErrorCode, Error: op.Error, Success: op.HTTPStatus == http.StatusOK})
				if op.HTTPStatus == http.StatusOK {
					break
				}
				if op.HTTPStatus != http.StatusConflict || op.ErrorCode != "bid_too_low" {
					break
				}
			}
			state.addCompletion(float64(time.Since(clientStarted).Microseconds()) / 1000)
		}()
	}
	close(start)
	wg.Wait()

	closeAt := time.Now().UTC()
	closed, closeErr := api.Close(ctx, auctionID)
	state.addOperation(toOperation(runID, "retry-"+policy, "close", auctionID, "", 0, closeAt, closed, closeErr))
	if closeErr != nil || closed.Status != http.StatusOK {
		return runSummary{}, fmt.Errorf("close status=%d: %v", closed.Status, closeErr)
	}
	for probe := 0; probe < 3; probe++ {
		at := time.Now().UTC()
		result, probeErr := api.PlaceBid(ctx, auctionID, "post-close-probe", 1_000_000+int64(probe))
		state.addOperation(toOperation(runID, "retry-"+policy, "post_close_bid", auctionID, "post-close-probe", 1_000_000+int64(probe), at, result, probeErr))
	}
	finalResult, finalErr := api.GetAuction(ctx, auctionID)
	if finalErr != nil || finalResult.Status != http.StatusOK || finalResult.Auction == nil {
		return runSummary{}, fmt.Errorf("final GET status=%d: %v", finalResult.Status, finalErr)
	}
	state.addOperation(toOperation(runID, "retry-"+policy, "get_final", auctionID, "", 0, time.Now().UTC().Add(-finalResult.Latency), finalResult, finalErr))

	sort.Slice(state.operations, func(i, j int) bool { return state.operations[i].StartedAt.Before(state.operations[j].StartedAt) })
	sort.Slice(state.attempts, func(i, j int) bool { return state.attempts[i].StartedAt.Before(state.attempts[j].StartedAt) })
	manifest := evaluation.Manifest{RunID: runID, Scenario: "retry-" + policy, BaseURL: cfg.BaseURL, AuctionID: auctionID, Clients: cfg.Clients, BidsPerClient: cfg.MaxAttempts, StartedAt: started}
	if err := evaluation.WriteJSON(filepath.Join(dir, "manifest.json"), manifest); err != nil {
		return runSummary{}, err
	}
	if err := evaluation.WriteJSONL(filepath.Join(dir, "client-operations.jsonl"), state.operations); err != nil {
		return runSummary{}, err
	}
	if err := writeAttempts(filepath.Join(dir, "attempts.jsonl"), state.attempts); err != nil {
		return runSummary{}, err
	}

	expected := expectedEventCount(state.operations)
	items, err := waitForAudits(ctx, ddb, cfg.Table, auctionID, expected, cfg.AuditTimeout)
	if err != nil {
		return runSummary{}, err
	}
	audits := make([]evaluation.AuditRecord, 0, len(items))
	for _, item := range items {
		audits = append(audits, evaluation.AuditRecord{EventID: item.EventID, EventType: item.EventType, AuctionID: item.AuctionID, BidderID: item.BidderID, AmountCents: item.AmountCents})
	}
	check := evaluation.Check(state.operations, *finalResult.Auction, audits, true)
	if err := evaluation.WriteJSON(filepath.Join(dir, "correctness-report.json"), check); err != nil {
		return runSummary{}, err
	}

	summary := summarize(runID, policy, repetition, auctionID, cfg, started, time.Now().UTC(), state, check)
	if err := evaluation.WriteJSON(filepath.Join(dir, "retry-summary.json"), summary); err != nil {
		return runSummary{}, err
	}
	if !check.Passed {
		return summary, fmt.Errorf("correctness check failed: %v", check.Errors)
	}
	return summary, nil
}

func toOperation(runID, scenario, operation, auctionID, bidder string, amount int64, started time.Time, result experiment.Result, err error) evaluation.OperationRecord {
	record := evaluation.OperationRecord{RunID: runID, Scenario: scenario, Operation: operation, AuctionID: auctionID,
		BidderID: bidder, AmountCents: amount, StartedAt: started, CompletedAt: started.Add(result.Latency), HTTPStatus: result.Status,
		EventID: result.EventID, ErrorCode: result.ErrorCode, Auction: result.Auction}
	if err != nil {
		record.Error = err.Error()
	} else if result.Status >= 400 {
		record.Error = result.ErrorCode
	}
	return record
}

func retryDelay(policy string, attempt int, base, cap time.Duration, rng *rand.Rand) time.Duration {
	if attempt <= 1 || policy != policyJitter || base <= 0 {
		return 0
	}
	ceiling := base
	for step := 2; step < attempt && ceiling < cap; step++ {
		ceiling *= 2
	}
	if ceiling > cap {
		ceiling = cap
	}
	if ceiling <= 0 {
		return 0
	}
	return time.Duration(rng.Int63n(int64(ceiling) + 1))
}

func summarize(runID, policy string, repetition int, auctionID string, cfg config, started, completed time.Time, state *runState, check evaluation.CheckReport) runSummary {
	summary := runSummary{RunID: runID, Policy: policy, Repetition: repetition, AuctionID: auctionID, Clients: cfg.Clients,
		MaxAttempts: cfg.MaxAttempts, CorrectnessPassed: check.Passed, AcceptedBids: check.AcceptedBidCount,
		AuditEvents: check.AuditEventCount, FinalPriceCents: check.FinalPriceCents, StartedAt: started, CompletedAt: completed,
		CompletionLatency: experiment.Summarize(state.completions)}
	successful := map[string]bool{}
	for _, attempt := range state.attempts {
		summary.BidAttempts++
		if attempt.Success {
			successful[attempt.ClientID] = true
		}
		if attempt.HTTPStatus == http.StatusConflict && attempt.ErrorCode == "bid_too_low" {
			summary.Conflicts++
		}
		if attempt.HTTPStatus != http.StatusOK && !(attempt.HTTPStatus == http.StatusConflict && attempt.ErrorCode == "bid_too_low") {
			summary.UnexpectedErrors++
		}
	}
	for _, operation := range state.operations {
		if operation.Operation == "retry_get" {
			summary.RetryReads++
		}
	}
	summary.SuccessfulClients = len(successful)
	summary.StarvedClients = cfg.Clients - summary.SuccessfulClients
	summary.SuccessRate = float64(summary.SuccessfulClients) / float64(cfg.Clients)
	if summary.SuccessfulClients > 0 {
		summary.AttemptsPerSuccess = float64(summary.BidAttempts) / float64(summary.SuccessfulClients)
		summary.RequestsPerSuccess = float64(summary.BidAttempts+summary.RetryReads) / float64(summary.SuccessfulClients)
	}
	return summary
}

func expectedEventCount(records []evaluation.OperationRecord) int {
	ids := map[string]bool{}
	for _, record := range records {
		if record.EventID != "" && record.HTTPStatus >= 200 && record.HTTPStatus < 300 {
			ids[record.EventID] = true
		}
	}
	return len(ids)
}

func waitForAudits(ctx context.Context, client *awsdynamodb.Client, table, auctionID string, expected int, timeout time.Duration) ([]audit.Item, error) {
	deadline := time.Now().Add(timeout)
	for {
		items, err := audit.QueryAuction(ctx, client, table, auctionID)
		if err != nil {
			return nil, err
		}
		if len(items) >= expected {
			return items, nil
		}
		if time.Now().After(deadline) {
			return items, fmt.Errorf("only %d/%d audit events after %s", len(items), expected, timeout)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func writeAttempts(path string, attempts []attemptRecord) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := bufio.NewWriter(file)
	defer writer.Flush()
	encoder := json.NewEncoder(writer)
	for _, attempt := range attempts {
		if err := encoder.Encode(attempt); err != nil {
			return err
		}
	}
	return nil
}

func writeSummaryCSV(path string, summaries []runSummary) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	w := csv.NewWriter(file)
	defer w.Flush()
	_ = w.Write([]string{"policy", "repetition", "successful_clients", "success_rate", "bid_attempts", "retry_reads", "conflicts", "attempts_per_success", "requests_per_success", "completion_p50_ms", "completion_p95_ms", "completion_p99_ms", "correctness_passed"})
	for _, s := range summaries {
		_ = w.Write([]string{s.Policy, fmt.Sprint(s.Repetition), fmt.Sprint(s.SuccessfulClients), fmt.Sprintf("%.6f", s.SuccessRate), fmt.Sprint(s.BidAttempts), fmt.Sprint(s.RetryReads), fmt.Sprint(s.Conflicts), fmt.Sprintf("%.4f", s.AttemptsPerSuccess), fmt.Sprintf("%.4f", s.RequestsPerSuccess), fmt.Sprintf("%.3f", s.CompletionLatency.P50), fmt.Sprintf("%.3f", s.CompletionLatency.P95), fmt.Sprintf("%.3f", s.CompletionLatency.P99), fmt.Sprint(s.CorrectnessPassed)})
	}
	return w.Error()
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
func fatalf(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...); os.Exit(1) }
