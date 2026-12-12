// Command integration-check verifies the public API contract against a live
// local or deployed endpoint. It intentionally uses only the standard library.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

type checker struct {
	baseURL string
	client  *http.Client
}

func main() {
	baseURL := strings.TrimRight(os.Getenv("BASE_URL"), "/")
	if baseURL == "" {
		fmt.Fprintln(os.Stderr, "BASE_URL is required, for example http://localhost:8080")
		os.Exit(2)
	}

	c := checker{
		baseURL: baseURL,
		client:  &http.Client{Timeout: 10 * time.Second},
	}
	if err := c.run(); err != nil {
		fmt.Fprintf(os.Stderr, "integration check failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("integration check passed")
}

func (c checker) run() error {
	if status, _, err := c.request(http.MethodGet, "/health", nil); err != nil || status != http.StatusOK {
		return fmt.Errorf("health: status=%d err=%v", status, err)
	}

	auctionID := fmt.Sprintf("smoke-%d", time.Now().UnixNano())
	created := map[string]any{
		"auction_id":           auctionID,
		"seller_id":            "integration-check",
		"starting_price_cents": int64(1000),
		"min_increment_cents":  int64(100),
		"end_time":             time.Now().UTC().Add(15 * time.Minute),
	}
	if status, _, err := c.request(http.MethodPost, "/auctions", created); err != nil || status != http.StatusCreated {
		return fmt.Errorf("create: status=%d err=%v", status, err)
	}

	if status, _, err := c.request(http.MethodPost, "/auctions/"+auctionID+"/bids", map[string]any{
		"bidder_id": "winner", "amount_cents": int64(1200),
	}); err != nil || status != http.StatusOK {
		return fmt.Errorf("valid bid: status=%d err=%v", status, err)
	}

	if status, _, err := c.request(http.MethodPost, "/auctions/"+auctionID+"/bids", map[string]any{
		"bidder_id": "too-low", "amount_cents": int64(1250),
	}); err != nil || status != http.StatusConflict {
		return fmt.Errorf("low bid: status=%d err=%v", status, err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		if status, _, err := c.request(http.MethodPost, "/auctions/"+auctionID+"/close", nil); err != nil || status != http.StatusOK {
			return fmt.Errorf("close attempt %d: status=%d err=%v", attempt, status, err)
		}
	}

	if status, _, err := c.request(http.MethodPost, "/auctions/"+auctionID+"/bids", map[string]any{
		"bidder_id": "late", "amount_cents": int64(2000),
	}); err != nil || status != http.StatusConflict {
		return fmt.Errorf("bid after close: status=%d err=%v", status, err)
	}

	status, body, err := c.request(http.MethodGet, "/auctions/"+auctionID, nil)
	if err != nil || status != http.StatusOK {
		return fmt.Errorf("final get: status=%d err=%v", status, err)
	}
	var auction domain.Auction
	if err := json.Unmarshal(body, &auction); err != nil {
		return fmt.Errorf("decode final auction: %w", err)
	}
	if auction.Status != domain.StatusClosed || auction.CurrentPriceCents != 1200 || auction.CurrentWinnerID != "winner" {
		return fmt.Errorf("unexpected final state: %+v", auction)
	}
	return nil
}

func (c checker) request(method, path string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return 0, nil, err
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, responseBody, err
}
