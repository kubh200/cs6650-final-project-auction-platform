package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/store"
)

const maxRequestBodyBytes = 1 << 20

type Server struct {
	store     store.Store
	publisher store.EventPublisher
	logger    *slog.Logger
	now       func() time.Time
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func New(st store.Store, publisher store.EventPublisher, logger *slog.Logger) *Server {
	return &Server{
		store:     st,
		publisher: publisher,
		logger:    logger,
		now:       time.Now,
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("POST /auctions", s.createAuction)
	mux.HandleFunc("GET /auctions/{auction_id}", s.getAuction)
	mux.HandleFunc("POST /auctions/{auction_id}/bids", s.placeBid)
	mux.HandleFunc("POST /auctions/{auction_id}/close", s.closeAuction)
	return s.accessLog(mux)
}

type createAuctionRequest struct {
	AuctionID          string    `json:"auction_id"`
	SellerID           string    `json:"seller_id"`
	StartingPriceCents int64     `json:"starting_price_cents"`
	MinIncrementCents  int64     `json:"min_increment_cents"`
	EndTime            time.Time `json:"end_time"`
}

type bidRequest struct {
	BidderID    string `json:"bidder_id"`
	AmountCents int64  `json:"amount_cents"`
}

type errorEnvelope struct {
	Error apiError `json:"error"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) createAuction(w http.ResponseWriter, r *http.Request) {
	var request createAuctionRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	now := s.now().UTC()
	if strings.TrimSpace(request.AuctionID) == "" {
		request.AuctionID = newID()
	}
	auction := domain.Auction{
		ID:                  request.AuctionID,
		SellerID:            strings.TrimSpace(request.SellerID),
		Status:              domain.StatusOpen,
		CurrentPriceCents:   request.StartingPriceCents,
		MinIncrementCents:   request.MinIncrementCents,
		NextMinimumBidCents: request.StartingPriceCents + request.MinIncrementCents,
		EndTime:             request.EndTime.UTC(),
		Version:             1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := auction.ValidateForCreate(now); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_auction", "seller_id, non-negative starting price, positive increment, and a future end_time are required")
		return
	}

	created, err := s.store.Create(r.Context(), auction)
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) getAuction(w http.ResponseWriter, r *http.Request) {
	auction, err := s.store.Get(r.Context(), r.PathValue("auction_id"))
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, auction)
}

func (s *Server) placeBid(w http.ResponseWriter, r *http.Request) {
	var request bidRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if strings.TrimSpace(request.BidderID) == "" || request.AmountCents < 0 {
		writeError(w, http.StatusBadRequest, "invalid_bid", "bidder_id and a non-negative amount_cents are required")
		return
	}

	outcome, err := s.store.PlaceBid(r.Context(), domain.BidCommand{
		EventID:     newID(),
		AuctionID:   r.PathValue("auction_id"),
		BidderID:    strings.TrimSpace(request.BidderID),
		AmountCents: request.AmountCents,
		Now:         s.now().UTC(),
	})
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	s.logger.Info("bid accepted",
		"event_id", outcome.Event.EventID,
		"auction_id", outcome.Event.AuctionID,
		"bidder_id", outcome.Event.BidderID,
		"amount_cents", outcome.Event.AmountCents,
	)
	s.publishBestEffort(r.Context(), outcome.Event)
	w.Header().Set("X-Event-ID", outcome.Event.EventID)
	writeJSON(w, http.StatusOK, outcome.Auction)
}

func (s *Server) closeAuction(w http.ResponseWriter, r *http.Request) {
	outcome, err := s.store.Close(r.Context(), domain.CloseCommand{
		EventID:   newID(),
		AuctionID: r.PathValue("auction_id"),
		Now:       s.now().UTC(),
	})
	if err != nil {
		s.writeDomainError(w, err)
		return
	}
	if outcome.Event != nil {
		s.logger.Info("auction closed",
			"event_id", outcome.Event.EventID,
			"auction_id", outcome.Event.AuctionID,
		)
		s.publishBestEffort(r.Context(), *outcome.Event)
		w.Header().Set("X-Event-ID", outcome.Event.EventID)
	}
	writeJSON(w, http.StatusOK, outcome.Auction)
}

func (s *Server) publishBestEffort(ctx context.Context, event domain.Event) {
	publishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.publisher.Publish(publishContext, event); err != nil {
		// The state mutation has already committed. Returning a failure here
		// would encourage a misleading client retry, so the API logs the audit
		// delivery failure. The documented future fix is a transactional outbox.
		s.logger.Error("event publish failed",
			"event_id", event.EventID,
			"auction_id", event.AuctionID,
			"event_type", event.Type,
			"error", err,
		)
	}
}

func (s *Server) writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, domain.ErrDuplicate):
		writeError(w, http.StatusConflict, "already_exists", err.Error())
	case errors.Is(err, domain.ErrClosed):
		writeError(w, http.StatusConflict, "auction_closed", err.Error())
	case errors.Is(err, domain.ErrEnded):
		writeError(w, http.StatusConflict, "auction_ended", err.Error())
	case errors.Is(err, domain.ErrTooLow):
		writeError(w, http.StatusConflict, "bid_too_low", err.Error())
	default:
		s.logger.Error("request failed", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		requestID := newID()
		w.Header().Set("X-Request-ID", requestID)
		wrapped := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)
		s.logger.Info("request",
			"request_id", requestID,
			"method", r.Method,
			"path", r.URL.Path,
			"auction_id", r.PathValue("auction_id"),
			"status", wrapped.status,
			"latency_ms", time.Since(started).Milliseconds(),
		)
	})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain exactly one JSON object")
	}
	return nil
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorEnvelope{Error: apiError{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func newID() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		panic(fmt.Sprintf("generate random ID: %v", err))
	}
	return hex.EncodeToString(bytes)
}
