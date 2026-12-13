// Package experiment holds helpers shared by the E3 and E4 experiment
// runners: an auction API client, SQS queue sampling, CloudWatch metric
// collection, and latency summaries.
package experiment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

// APIClient calls the auction HTTP API.
type APIClient struct {
	baseURL string
	http    *http.Client
}

func NewAPIClient(baseURL string) *APIClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 512
	transport.MaxIdleConnsPerHost = 512
	return &APIClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 15 * time.Second, Transport: transport},
	}
}

// Result is one API response.
type Result struct {
	Status    int
	EventID   string
	ErrorCode string
	Auction   *domain.Auction
	Latency   time.Duration
}

func (c *APIClient) CreateAuction(ctx context.Context, auctionID string, minIncrementCents int64, endTime time.Time) error {
	result, err := c.CreateAuctionResult(ctx, auctionID, minIncrementCents, endTime)
	if err != nil {
		return err
	}
	if result.Status != http.StatusCreated {
		return fmt.Errorf("create auction %s: HTTP %d %s", auctionID, result.Status, result.ErrorCode)
	}
	return nil
}

// CreateAuctionResult creates an auction while preserving the response details
// needed by correctness experiment logs.
func (c *APIClient) CreateAuctionResult(ctx context.Context, auctionID string, minIncrementCents int64, endTime time.Time) (Result, error) {
	return c.do(ctx, http.MethodPost, "/auctions", map[string]any{
		"auction_id":           auctionID,
		"seller_id":            "experiment-runner",
		"starting_price_cents": int64(0),
		"min_increment_cents":  minIncrementCents,
		"end_time":             endTime.UTC(),
	})
}

func (c *APIClient) PlaceBid(ctx context.Context, auctionID, bidderID string, amountCents int64) (Result, error) {
	return c.do(ctx, http.MethodPost, "/auctions/"+auctionID+"/bids", map[string]any{
		"bidder_id":    bidderID,
		"amount_cents": amountCents,
	})
}

func (c *APIClient) Close(ctx context.Context, auctionID string) (Result, error) {
	return c.do(ctx, http.MethodPost, "/auctions/"+auctionID+"/close", nil)
}

// GetAuction returns the current auction state.
func (c *APIClient) GetAuction(ctx context.Context, auctionID string) (Result, error) {
	return c.do(ctx, http.MethodGet, "/auctions/"+auctionID, nil)
}

func (c *APIClient) do(ctx context.Context, method, path string, body any) (Result, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return Result{}, err
		}
		reader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return Result{}, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	started := time.Now()
	response, err := c.http.Do(request)
	if err != nil {
		return Result{Latency: time.Since(started)}, err
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	result := Result{Status: response.StatusCode, EventID: response.Header.Get("X-Event-ID"), Latency: time.Since(started)}
	if err != nil {
		return result, err
	}

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		var auction domain.Auction
		if json.Unmarshal(payload, &auction) == nil {
			result.Auction = &auction
		}
	} else {
		var errorBody struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(payload, &errorBody)
		result.ErrorCode = errorBody.Error.Code
	}
	return result, nil
}
