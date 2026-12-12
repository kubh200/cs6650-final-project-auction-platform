package memory

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

func TestConcurrentBidsLeaveHighestValidBid(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	st := New()
	auction := testAuction(now)
	if _, err := st.Create(context.Background(), auction); err != nil {
		t.Fatalf("create auction: %v", err)
	}

	const bidders = 200
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	waitGroup.Add(bidders)
	for amount := int64(1); amount <= bidders; amount++ {
		amount := amount
		go func() {
			defer waitGroup.Done()
			<-start
			_, err := st.PlaceBid(context.Background(), domain.BidCommand{
				EventID:     fmt.Sprintf("event-%d", amount),
				AuctionID:   auction.ID,
				BidderID:    fmt.Sprintf("bidder-%d", amount),
				AmountCents: amount,
				Now:         now.Add(time.Second),
			})
			if err != nil && !errors.Is(err, domain.ErrTooLow) {
				t.Errorf("bid %d returned unexpected error: %v", amount, err)
			}
		}()
	}
	close(start)
	waitGroup.Wait()

	got, err := st.Get(context.Background(), auction.ID)
	if err != nil {
		t.Fatalf("get auction: %v", err)
	}
	if got.CurrentPriceCents != bidders {
		t.Fatalf("current price = %d, want %d", got.CurrentPriceCents, bidders)
	}
	if got.CurrentWinnerID != fmt.Sprintf("bidder-%d", bidders) {
		t.Fatalf("winner = %q, want bidder-%d", got.CurrentWinnerID, bidders)
	}
}

func TestCloseIsIdempotentAndRejectsLaterBid(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	st := New()
	auction := testAuction(now)
	if _, err := st.Create(context.Background(), auction); err != nil {
		t.Fatalf("create auction: %v", err)
	}

	first, err := st.Close(context.Background(), domain.CloseCommand{
		EventID:   "close-1",
		AuctionID: auction.ID,
		Now:       now.Add(time.Second),
	})
	if err != nil {
		t.Fatalf("first close: %v", err)
	}
	if first.Event == nil || first.Auction.Status != domain.StatusClosed {
		t.Fatalf("first close did not transition the auction: %+v", first)
	}

	second, err := st.Close(context.Background(), domain.CloseCommand{
		EventID:   "close-2",
		AuctionID: auction.ID,
		Now:       now.Add(2 * time.Second),
	})
	if err != nil {
		t.Fatalf("second close: %v", err)
	}
	if second.Event != nil {
		t.Fatal("idempotent close unexpectedly created another event")
	}

	_, err = st.PlaceBid(context.Background(), domain.BidCommand{
		EventID:     "late-bid",
		AuctionID:   auction.ID,
		BidderID:    "late-bidder",
		AmountCents: 100,
		Now:         now.Add(3 * time.Second),
	})
	if !errors.Is(err, domain.ErrClosed) {
		t.Fatalf("bid after close error = %v, want ErrClosed", err)
	}
}

func TestBidCloseRaceMaintainsAClosedConsistentState(t *testing.T) {
	t.Parallel()

	for iteration := 0; iteration < 200; iteration++ {
		now := time.Now().UTC()
		st := New()
		auction := testAuction(now)
		if _, err := st.Create(context.Background(), auction); err != nil {
			t.Fatalf("iteration %d create: %v", iteration, err)
		}

		start := make(chan struct{})
		bidResult := make(chan error, 1)
		closeResult := make(chan error, 1)
		go func() {
			<-start
			_, err := st.PlaceBid(context.Background(), domain.BidCommand{
				EventID:     "race-bid",
				AuctionID:   auction.ID,
				BidderID:    "race-bidder",
				AmountCents: 100,
				Now:         now.Add(time.Second),
			})
			bidResult <- err
		}()
		go func() {
			<-start
			_, err := st.Close(context.Background(), domain.CloseCommand{
				EventID:   "race-close",
				AuctionID: auction.ID,
				Now:       now.Add(time.Second),
			})
			closeResult <- err
		}()
		close(start)

		bidErr := <-bidResult
		if bidErr != nil && !errors.Is(bidErr, domain.ErrClosed) {
			t.Fatalf("iteration %d bid error: %v", iteration, bidErr)
		}
		if err := <-closeResult; err != nil {
			t.Fatalf("iteration %d close error: %v", iteration, err)
		}
		final, err := st.Get(context.Background(), auction.ID)
		if err != nil {
			t.Fatalf("iteration %d get: %v", iteration, err)
		}
		if final.Status != domain.StatusClosed {
			t.Fatalf("iteration %d final status = %s", iteration, final.Status)
		}
		if bidErr == nil && (final.CurrentPriceCents != 100 || final.CurrentWinnerID != "race-bidder") {
			t.Fatalf("iteration %d accepted bid missing from final state: %+v", iteration, final)
		}
		if bidErr != nil && final.CurrentPriceCents != 0 {
			t.Fatalf("iteration %d rejected bid changed price: %+v", iteration, final)
		}
	}
}

func testAuction(now time.Time) domain.Auction {
	return domain.Auction{
		ID:                  "auction-1",
		SellerID:            "seller-1",
		Status:              domain.StatusOpen,
		CurrentPriceCents:   0,
		MinIncrementCents:   1,
		NextMinimumBidCents: 1,
		EndTime:             now.Add(time.Hour),
		Version:             1,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
}
