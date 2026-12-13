package audit

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

func TestItemRoundTripsToEvent(t *testing.T) {
	t.Parallel()
	event := domain.Event{
		EventID: "event-1", Type: TypeBidAccepted, AuctionID: "auction-1",
		BidderID: "bidder-1", AmountCents: 1500,
		Timestamp: time.Date(2026, 12, 12, 20, 0, 0, 123456789, time.UTC),
	}
	item := FromEvent(event, event.Timestamp.Add(40*time.Millisecond), 1)
	got, err := item.Event()
	if err != nil {
		t.Fatalf("Event() error = %v", err)
	}
	if got != event {
		t.Fatalf("event = %+v, want %+v", got, event)
	}
	if freshness, _ := item.Freshness(); freshness != 40*time.Millisecond {
		t.Fatalf("freshness = %s", freshness)
	}
}

type pagedQuerier struct {
	pages [][]Item
	calls int
}

func (p *pagedQuerier) Query(_ context.Context, input *awsdynamodb.QueryInput, _ ...func(*awsdynamodb.Options)) (*awsdynamodb.QueryOutput, error) {
	if !aws.ToBool(input.ConsistentRead) {
		panic("audit reads must be strongly consistent")
	}
	page := p.pages[p.calls]
	p.calls++
	output := &awsdynamodb.QueryOutput{}
	for _, item := range page {
		raw, err := attributevalue.MarshalMap(item)
		if err != nil {
			return nil, err
		}
		output.Items = append(output.Items, raw)
	}
	if p.calls < len(p.pages) {
		output.LastEvaluatedKey = map[string]types.AttributeValue{"PK": &types.AttributeValueMemberS{Value: "next"}}
	}
	return output, nil
}

func TestQueryAuctionFollowsPagination(t *testing.T) {
	t.Parallel()
	client := &pagedQuerier{pages: [][]Item{
		{{PK: "AUCTION#a", SK: "EVENT#1", EventID: "1"}},
		{{PK: "AUCTION#a", SK: "EVENT#2", EventID: "2"}},
	}}
	items, err := QueryAuction(context.Background(), client, "table", "a")
	if err != nil {
		t.Fatalf("QueryAuction() error = %v", err)
	}
	if len(items) != 2 || client.calls != 2 {
		t.Fatalf("items=%d calls=%d, want 2/2", len(items), client.calls)
	}
}
