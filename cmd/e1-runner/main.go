// Command e1-runner generates concurrent bids for the E1 correctness
// experiment and records every client-observed result as JSON Lines.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
)

type runner struct {
	baseURL   string
	client    *http.Client
	runID     string
	scenario  string
	auctionID string

	mu      sync.Mutex
	records []evaluation.OperationRecord
}

type errorResponse struct {
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func main() {
	baseURL := flag.String("base-url", envOrDefault("BASE_URL", "http://127.0.0.1:8080"), "auction API base URL")
	clients := flag.Int("clients", envInt("E1_CLIENTS", 50), "number of concurrent clients")
	bidsPerClient := flag.Int("bids-per-client", envInt("E1_BIDS_PER_CLIENT", 4), "bids submitted by each client")
	scenario := flag.String("scenario", envOrDefault("E1_SCENARIO", "contention"), "contention or close-race")
	closeDelay := flag.Duration("close-delay", envDuration("E1_CLOSE_DELAY", 20*time.Millisecond), "delay before close in close-race mode")
	resultsRoot := flag.String("results-dir", envOrDefault("RESULTS_DIR", "results/e1"), "root results directory")
	flag.Parse()

	if *clients < 1 || *bidsPerClient < 1 {
		fatalf("clients and bids-per-client must be positive")
	}
	if *scenario != "contention" && *scenario != "close-race" {
		fatalf("scenario must be contention or close-race")
	}

	startedAt := time.Now().UTC()
	runID := startedAt.Format("20060102T150405.000000000Z")
	auctionID := "e1-" + strings.ReplaceAll(runID, ".", "-") + "-" + *scenario
	resultsDir := filepath.Join(*resultsRoot, runID+"-"+*scenario)
	if err := os.MkdirAll(resultsDir, 0o755); err != nil {
		fatalf("create results directory: %v", err)
	}

	r := &runner{
		baseURL:   strings.TrimRight(*baseURL, "/"),
		client:    &http.Client{Timeout: 15 * time.Second},
		runID:     runID,
		scenario:  *scenario,
		auctionID: auctionID,
	}
	manifest := evaluation.Manifest{
		RunID:         runID,
		Scenario:      *scenario,
		BaseURL:       r.baseURL,
		AuctionID:     auctionID,
		Clients:       *clients,
		BidsPerClient: *bidsPerClient,
		StartedAt:     startedAt,
	}
	if err := evaluation.WriteJSON(filepath.Join(resultsDir, "manifest.json"), manifest); err != nil {
		fatalf("write manifest: %v", err)
	}

	if err := r.run(*clients, *bidsPerClient, *closeDelay); err != nil {
		fatalf("run E1: %v", err)
	}
	sort.Slice(r.records, func(i, j int) bool { return r.records[i].StartedAt.Before(r.records[j].StartedAt) })
	if err := evaluation.WriteJSONL(filepath.Join(resultsDir, "client-operations.jsonl"), r.records); err != nil {
		fatalf("write client log: %v", err)
	}

	accepted := 0
	conflicts := 0
	for _, record := range r.records {
		if record.Operation == "bid" && record.HTTPStatus == http.StatusOK {
			accepted++
		}
		if record.HTTPStatus == http.StatusConflict {
			conflicts++
		}
	}
	fmt.Printf("E1 run complete: scenario=%s accepted_bids=%d conflicts=%d results=%s\n", *scenario, accepted, conflicts, resultsDir)
}

func (r *runner) run(clients, bidsPerClient int, closeDelay time.Duration) error {
	create := r.do("create", http.MethodPost, "/auctions", "", 0, map[string]any{
		"auction_id":           r.auctionID,
		"seller_id":            "e1-runner",
		"starting_price_cents": int64(0),
		"min_increment_cents":  int64(1),
		"end_time":             time.Now().UTC().Add(15 * time.Minute),
	})
	r.record(create)
	if create.HTTPStatus != http.StatusCreated {
		return fmt.Errorf("create status=%d error=%s", create.HTTPStatus, create.Error)
	}

	totalBids := clients * bidsPerClient
	amounts := make([]int64, totalBids)
	for index := range amounts {
		amounts[index] = int64(index + 1)
	}
	rand.New(rand.NewSource(time.Now().UnixNano())).Shuffle(len(amounts), func(i, j int) {
		amounts[i], amounts[j] = amounts[j], amounts[i]
	})

	jobs := make(chan int64)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for worker := 0; worker < clients; worker++ {
		worker := worker
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for amount := range jobs {
				bidder := fmt.Sprintf("client-%03d", worker)
				r.record(r.do("bid", http.MethodPost, "/auctions/"+r.auctionID+"/bids", bidder, amount, map[string]any{
					"bidder_id": bidder, "amount_cents": amount,
				}))
			}
		}()
	}

	var closeRecord evaluation.OperationRecord
	var closeWait sync.WaitGroup
	if r.scenario == "close-race" {
		closeWait.Add(1)
		go func() {
			defer closeWait.Done()
			<-start
			time.Sleep(closeDelay)
			closeRecord = r.do("close", http.MethodPost, "/auctions/"+r.auctionID+"/close", "", 0, nil)
			r.record(closeRecord)
		}()
	}

	close(start)
	for _, amount := range amounts {
		jobs <- amount
	}
	close(jobs)
	workers.Wait()
	if r.scenario == "contention" {
		closeRecord = r.do("close", http.MethodPost, "/auctions/"+r.auctionID+"/close", "", 0, nil)
		r.record(closeRecord)
	} else {
		closeWait.Wait()
	}
	if closeRecord.HTTPStatus != http.StatusOK {
		return fmt.Errorf("close status=%d error=%s", closeRecord.HTTPStatus, closeRecord.Error)
	}

	for probe := 0; probe < 10; probe++ {
		amount := int64(totalBids + probe + 1000)
		r.record(r.do("post_close_bid", http.MethodPost, "/auctions/"+r.auctionID+"/bids", "post-close-probe", amount, map[string]any{
			"bidder_id": "post-close-probe", "amount_cents": amount,
		}))
	}
	final := r.do("get_final", http.MethodGet, "/auctions/"+r.auctionID, "", 0, nil)
	r.record(final)
	if final.HTTPStatus != http.StatusOK {
		return fmt.Errorf("final get status=%d error=%s", final.HTTPStatus, final.Error)
	}
	return nil
}

func (r *runner) do(operation, method, path, bidderID string, amount int64, payload any) evaluation.OperationRecord {
	record := evaluation.OperationRecord{
		RunID:       r.runID,
		Scenario:    r.scenario,
		Operation:   operation,
		AuctionID:   r.auctionID,
		BidderID:    bidderID,
		AmountCents: amount,
		StartedAt:   time.Now().UTC(),
	}
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			record.Error = err.Error()
			record.CompletedAt = time.Now().UTC()
			return record
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, r.baseURL+path, body)
	if err != nil {
		record.Error = err.Error()
		record.CompletedAt = time.Now().UTC()
		return record
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := r.client.Do(request)
	if err != nil {
		record.Error = err.Error()
		record.CompletedAt = time.Now().UTC()
		return record
	}
	defer response.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	record.CompletedAt = time.Now().UTC()
	record.HTTPStatus = response.StatusCode
	record.EventID = response.Header.Get("X-Event-ID")
	if readErr != nil {
		record.Error = readErr.Error()
		return record
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		var auction domain.Auction
		if operation != "health" {
			if err := json.Unmarshal(responseBody, &auction); err != nil {
				record.Error = "decode auction response: " + err.Error()
			} else {
				record.Auction = &auction
			}
		}
	} else {
		var failure errorResponse
		if err := json.Unmarshal(responseBody, &failure); err == nil {
			record.ErrorCode = failure.Error.Code
		}
		record.Error = strings.TrimSpace(string(responseBody))
	}
	return record
}

func (r *runner) record(record evaluation.OperationRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, record)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		fatalf("%s must be an integer", key)
	}
	return parsed
}

func envDuration(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		fatalf("%s must be a duration such as 20ms", key)
	}
	return parsed
}

func fatalf(format string, arguments ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", arguments...)
	os.Exit(1)
}
