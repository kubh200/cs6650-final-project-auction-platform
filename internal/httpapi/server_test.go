package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/store"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/store/memory"
)

func TestAuctionLifecycleHTTPContract(t *testing.T) {
	t.Parallel()

	server := New(memory.New(), store.NoopPublisher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	handler := server.Handler()

	createBody := map[string]any{
		"auction_id":           "auction-http",
		"seller_id":            "seller-http",
		"starting_price_cents": 1000,
		"min_increment_cents":  100,
		"end_time":             time.Now().UTC().Add(time.Hour),
	}
	create := performJSON(t, handler, http.MethodPost, "/auctions", createBody)
	if create.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", create.Code, create.Body.String())
	}

	tooLow := performJSON(t, handler, http.MethodPost, "/auctions/auction-http/bids", map[string]any{
		"bidder_id":    "bidder-low",
		"amount_cents": 1050,
	})
	if tooLow.Code != http.StatusConflict {
		t.Fatalf("low bid status = %d, body = %s", tooLow.Code, tooLow.Body.String())
	}

	accepted := performJSON(t, handler, http.MethodPost, "/auctions/auction-http/bids", map[string]any{
		"bidder_id":    "bidder-winner",
		"amount_cents": 1200,
	})
	if accepted.Code != http.StatusOK {
		t.Fatalf("accepted bid status = %d, body = %s", accepted.Code, accepted.Body.String())
	}
	if accepted.Header().Get("X-Event-ID") == "" {
		t.Fatal("accepted bid response has no X-Event-ID")
	}
	var auction domain.Auction
	if err := json.NewDecoder(accepted.Body).Decode(&auction); err != nil {
		t.Fatalf("decode accepted bid response: %v", err)
	}
	if auction.CurrentPriceCents != 1200 || auction.CurrentWinnerID != "bidder-winner" {
		t.Fatalf("unexpected accepted state: %+v", auction)
	}

	closed := performJSON(t, handler, http.MethodPost, "/auctions/auction-http/close", map[string]any{})
	if closed.Code != http.StatusOK {
		t.Fatalf("close status = %d, body = %s", closed.Code, closed.Body.String())
	}
	if closed.Header().Get("X-Event-ID") == "" {
		t.Fatal("first close response has no X-Event-ID")
	}
	idempotentClose := performJSON(t, handler, http.MethodPost, "/auctions/auction-http/close", map[string]any{})
	if idempotentClose.Code != http.StatusOK {
		t.Fatalf("idempotent close status = %d, body = %s", idempotentClose.Code, idempotentClose.Body.String())
	}
	if idempotentClose.Header().Get("X-Event-ID") != "" {
		t.Fatal("idempotent close unexpectedly created a new event ID")
	}

	late := performJSON(t, handler, http.MethodPost, "/auctions/auction-http/bids", map[string]any{
		"bidder_id":    "bidder-late",
		"amount_cents": 2000,
	})
	if late.Code != http.StatusConflict {
		t.Fatalf("late bid status = %d, body = %s", late.Code, late.Body.String())
	}
}

func TestHealthDoesNotDependOnPersistence(t *testing.T) {
	t.Parallel()

	server := New(memory.New(), store.NoopPublisher{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d", response.Code)
	}
}

func performJSON(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(encoded))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
