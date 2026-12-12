package dynamodb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

type fakeClient struct {
	putItem    func(*awsdynamodb.PutItemInput) (*awsdynamodb.PutItemOutput, error)
	getItem    func(*awsdynamodb.GetItemInput) (*awsdynamodb.GetItemOutput, error)
	updateItem func(*awsdynamodb.UpdateItemInput) (*awsdynamodb.UpdateItemOutput, error)
}

func (f fakeClient) PutItem(_ context.Context, input *awsdynamodb.PutItemInput, _ ...func(*awsdynamodb.Options)) (*awsdynamodb.PutItemOutput, error) {
	return f.putItem(input)
}

func (f fakeClient) GetItem(_ context.Context, input *awsdynamodb.GetItemInput, _ ...func(*awsdynamodb.Options)) (*awsdynamodb.GetItemOutput, error) {
	return f.getItem(input)
}

func (f fakeClient) UpdateItem(_ context.Context, input *awsdynamodb.UpdateItemInput, _ ...func(*awsdynamodb.Options)) (*awsdynamodb.UpdateItemOutput, error) {
	return f.updateItem(input)
}

func TestPlaceBidUsesSingleAtomicConditionalUpdate(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Millisecond)
	auction := ddbTestAuction(now)
	auction.CurrentPriceCents = 1200
	auction.CurrentWinnerID = "bidder-1"
	auction.NextMinimumBidCents = 1300
	auction.Version = 2
	auction.UpdatedAt = now
	attributes, err := attributevalue.MarshalMap(toItem(auction))
	if err != nil {
		t.Fatalf("marshal output: %v", err)
	}

	client := fakeClient{updateItem: func(input *awsdynamodb.UpdateItemInput) (*awsdynamodb.UpdateItemOutput, error) {
		condition := aws.ToString(input.ConditionExpression)
		for _, required := range []string{"#status = :open", "next_minimum_bid_cents <= :amount", "end_time_epoch_ms > :now_ms", "min_increment_cents <= :remaining"} {
			if !strings.Contains(condition, required) {
				t.Errorf("condition %q does not contain %q", condition, required)
			}
		}
		update := aws.ToString(input.UpdateExpression)
		if !strings.Contains(update, "next_minimum_bid_cents = :amount + min_increment_cents") {
			t.Errorf("update does not atomically calculate next minimum: %q", update)
		}
		if input.ReturnValuesOnConditionCheckFailure != types.ReturnValuesOnConditionCheckFailureAllOld {
			t.Errorf("ReturnValuesOnConditionCheckFailure = %q", input.ReturnValuesOnConditionCheckFailure)
		}
		return &awsdynamodb.UpdateItemOutput{Attributes: attributes}, nil
	}}

	result, err := New(client, "auctions").PlaceBid(context.Background(), domain.BidCommand{
		EventID:     "event-1",
		AuctionID:   auction.ID,
		BidderID:    "bidder-1",
		AmountCents: 1200,
		Now:         now,
	})
	if err != nil {
		t.Fatalf("PlaceBid() error = %v", err)
	}
	if result.Auction.CurrentPriceCents != 1200 || result.Event.EventID != "event-1" {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestPlaceBidMapsConditionalFailureWithoutSecondRead(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Millisecond)
	auction := ddbTestAuction(now)
	auction.NextMinimumBidCents = 1500
	item, err := attributevalue.MarshalMap(toItem(auction))
	if err != nil {
		t.Fatalf("marshal item: %v", err)
	}

	client := fakeClient{
		updateItem: func(*awsdynamodb.UpdateItemInput) (*awsdynamodb.UpdateItemOutput, error) {
			return nil, &types.ConditionalCheckFailedException{
				Message: aws.String("condition failed"),
				Item:    item,
			}
		},
		getItem: func(*awsdynamodb.GetItemInput) (*awsdynamodb.GetItemOutput, error) {
			t.Fatal("conditional failure unexpectedly performed a second read")
			return nil, nil
		},
	}

	_, err = New(client, "auctions").PlaceBid(context.Background(), domain.BidCommand{
		AuctionID:   auction.ID,
		BidderID:    "bidder",
		AmountCents: 1400,
		Now:         now,
	})
	if !errors.Is(err, domain.ErrTooLow) {
		t.Fatalf("PlaceBid() error = %v, want ErrTooLow", err)
	}
}

func TestCloseConditionalFailureIsIdempotent(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Millisecond)
	auction := ddbTestAuction(now)
	auction.Status = domain.StatusClosed
	item, err := attributevalue.MarshalMap(toItem(auction))
	if err != nil {
		t.Fatalf("marshal item: %v", err)
	}
	client := fakeClient{updateItem: func(*awsdynamodb.UpdateItemInput) (*awsdynamodb.UpdateItemOutput, error) {
		return nil, &types.ConditionalCheckFailedException{Message: aws.String("condition failed"), Item: item}
	}}

	result, err := New(client, "auctions").Close(context.Background(), domain.CloseCommand{
		AuctionID: auction.ID,
		EventID:   "close-again",
		Now:       now,
	})
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if result.Event != nil || result.Auction.Status != domain.StatusClosed {
		t.Fatalf("unexpected idempotent close result: %+v", result)
	}
}

func ddbTestAuction(now time.Time) domain.Auction {
	return domain.Auction{
		ID:                  "auction-1",
		SellerID:            "seller-1",
		Status:              domain.StatusOpen,
		CurrentPriceCents:   1000,
		MinIncrementCents:   100,
		NextMinimumBidCents: 1100,
		EndTime:             now.Add(time.Hour),
		Version:             1,
		CreatedAt:           now.Add(-time.Minute),
		UpdatedAt:           now.Add(-time.Minute),
	}
}
