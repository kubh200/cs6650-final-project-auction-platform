package memory

import (
	"context"
	"math"
	"sync"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

// Store provides process-local atomicity for tests and local development. It
// must never be used as the final distributed persistence implementation.
type Store struct {
	mu       sync.RWMutex
	auctions map[string]domain.Auction
}

func New() *Store {
	return &Store{auctions: make(map[string]domain.Auction)}
}

func (s *Store) Create(_ context.Context, auction domain.Auction) (domain.Auction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.auctions[auction.ID]; exists {
		return domain.Auction{}, domain.ErrDuplicate
	}
	s.auctions[auction.ID] = auction
	return auction, nil
}

func (s *Store) Get(_ context.Context, id string) (domain.Auction, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	auction, exists := s.auctions[id]
	if !exists {
		return domain.Auction{}, domain.ErrNotFound
	}
	return auction, nil
}

func (s *Store) PlaceBid(_ context.Context, cmd domain.BidCommand) (domain.BidOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	auction, exists := s.auctions[cmd.AuctionID]
	if !exists {
		return domain.BidOutcome{}, domain.ErrNotFound
	}
	if auction.Status != domain.StatusOpen {
		return domain.BidOutcome{}, domain.ErrClosed
	}
	if !cmd.Now.Before(auction.EndTime) {
		return domain.BidOutcome{}, domain.ErrEnded
	}
	if cmd.BidderID == "" || cmd.AmountCents < auction.NextMinimumBidCents {
		return domain.BidOutcome{}, domain.ErrTooLow
	}
	if cmd.AmountCents > math.MaxInt64-auction.MinIncrementCents {
		return domain.BidOutcome{}, domain.ErrInvalid
	}

	auction.CurrentPriceCents = cmd.AmountCents
	auction.CurrentWinnerID = cmd.BidderID
	auction.NextMinimumBidCents = cmd.AmountCents + auction.MinIncrementCents
	auction.Version++
	auction.UpdatedAt = cmd.Now.UTC()
	s.auctions[cmd.AuctionID] = auction

	event := domain.Event{
		EventID:     cmd.EventID,
		Type:        "BidAccepted",
		AuctionID:   cmd.AuctionID,
		BidderID:    cmd.BidderID,
		AmountCents: cmd.AmountCents,
		Timestamp:   cmd.Now.UTC(),
	}
	return domain.BidOutcome{Auction: auction, Event: event}, nil
}

func (s *Store) Close(_ context.Context, cmd domain.CloseCommand) (domain.CloseOutcome, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	auction, exists := s.auctions[cmd.AuctionID]
	if !exists {
		return domain.CloseOutcome{}, domain.ErrNotFound
	}
	if auction.Status == domain.StatusClosed {
		return domain.CloseOutcome{Auction: auction}, nil
	}

	auction.Status = domain.StatusClosed
	auction.Version++
	auction.UpdatedAt = cmd.Now.UTC()
	s.auctions[cmd.AuctionID] = auction

	event := &domain.Event{
		EventID:   cmd.EventID,
		Type:      "AuctionClosed",
		AuctionID: cmd.AuctionID,
		Timestamp: cmd.Now.UTC(),
	}
	return domain.CloseOutcome{Auction: auction, Event: event}, nil
}
