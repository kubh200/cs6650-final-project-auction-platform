package domain

import (
	"errors"
	"math"
	"time"
)

type Status string

const (
	StatusOpen   Status = "OPEN"
	StatusClosed Status = "CLOSED"
)

var (
	ErrNotFound  = errors.New("auction not found")
	ErrDuplicate = errors.New("auction already exists")
	ErrClosed    = errors.New("auction is closed")
	ErrEnded     = errors.New("auction has ended")
	ErrTooLow    = errors.New("bid is below the next minimum bid")
	ErrInvalid   = errors.New("invalid auction operation")
)

// Auction stores monetary values as integer cents. Floating-point currency is
// deliberately excluded from the API and persistence contract.
type Auction struct {
	ID                  string    `json:"auction_id"`
	SellerID            string    `json:"seller_id"`
	Status              Status    `json:"status"`
	CurrentPriceCents   int64     `json:"current_price_cents"`
	CurrentWinnerID     string    `json:"current_winner_id,omitempty"`
	MinIncrementCents   int64     `json:"min_increment_cents"`
	NextMinimumBidCents int64     `json:"next_minimum_bid_cents"`
	EndTime             time.Time `json:"end_time"`
	Version             int64     `json:"version"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type Event struct {
	EventID     string    `json:"event_id"`
	Type        string    `json:"type"`
	AuctionID   string    `json:"auction_id"`
	BidderID    string    `json:"bidder_id,omitempty"`
	AmountCents int64     `json:"amount_cents,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

type BidCommand struct {
	EventID     string
	AuctionID   string
	BidderID    string
	AmountCents int64
	Now         time.Time
}

type BidOutcome struct {
	Auction Auction
	Event   Event
}

type CloseCommand struct {
	EventID   string
	AuctionID string
	Now       time.Time
}

type CloseOutcome struct {
	Auction Auction
	// Event is nil when the auction was already closed. This makes close
	// idempotent without publishing duplicate close events.
	Event *Event
}

func (a Auction) ValidateForCreate(now time.Time) error {
	if a.ID == "" || a.SellerID == "" || a.Status != StatusOpen {
		return ErrInvalid
	}
	if a.CurrentPriceCents < 0 || a.MinIncrementCents <= 0 {
		return ErrInvalid
	}
	if !a.EndTime.After(now) {
		return ErrInvalid
	}
	if a.CurrentPriceCents > math.MaxInt64-a.MinIncrementCents {
		return ErrInvalid
	}
	if a.NextMinimumBidCents != a.CurrentPriceCents+a.MinIncrementCents {
		return ErrInvalid
	}
	return nil
}
