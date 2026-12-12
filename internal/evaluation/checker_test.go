package evaluation

import (
	"testing"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

func TestCheckReconcilesClientFinalStateAndAudit(t *testing.T) {
	t.Parallel()

	created := domain.Auction{ID: "auction-1", Status: domain.StatusOpen, CurrentPriceCents: 0, Version: 1}
	accepted := domain.Auction{ID: "auction-1", Status: domain.StatusOpen, CurrentPriceCents: 100, CurrentWinnerID: "bidder-1", Version: 2}
	closed := domain.Auction{ID: "auction-1", Status: domain.StatusClosed, CurrentPriceCents: 100, CurrentWinnerID: "bidder-1", Version: 3}
	records := []OperationRecord{
		{Operation: "create", AuctionID: "auction-1", HTTPStatus: 201, Auction: &created},
		{Operation: "bid", AuctionID: "auction-1", BidderID: "bidder-1", AmountCents: 100, HTTPStatus: 200, EventID: "bid-event", Auction: &accepted},
		{Operation: "close", AuctionID: "auction-1", HTTPStatus: 200, EventID: "close-event", Auction: &closed},
		{Operation: "post_close_bid", AuctionID: "auction-1", HTTPStatus: 409, ErrorCode: "auction_closed"},
	}
	audits := []AuditRecord{
		{EventID: "bid-event", EventType: "BidAccepted", AuctionID: "auction-1", BidderID: "bidder-1", AmountCents: 100},
		{EventID: "close-event", EventType: "AuctionClosed", AuctionID: "auction-1"},
	}
	report := Check(records, closed, audits, true)
	if !report.Passed {
		t.Fatalf("Check() errors = %v", report.Errors)
	}
}

func TestCheckDetectsMissingAuditAndWrongFinalPrice(t *testing.T) {
	t.Parallel()

	created := domain.Auction{ID: "auction-1", Status: domain.StatusOpen, Version: 1}
	accepted := domain.Auction{ID: "auction-1", Status: domain.StatusOpen, CurrentPriceCents: 100, CurrentWinnerID: "bidder-1", Version: 2}
	wrongFinal := domain.Auction{ID: "auction-1", Status: domain.StatusClosed, CurrentPriceCents: 50, CurrentWinnerID: "wrong", Version: 3}
	records := []OperationRecord{
		{Operation: "create", AuctionID: "auction-1", HTTPStatus: 201, Auction: &created},
		{Operation: "bid", AuctionID: "auction-1", BidderID: "bidder-1", AmountCents: 100, HTTPStatus: 200, EventID: "missing", Auction: &accepted},
	}
	report := Check(records, wrongFinal, nil, true)
	if report.Passed || len(report.Errors) < 2 {
		t.Fatalf("Check() did not detect inconsistencies: %+v", report)
	}
}
