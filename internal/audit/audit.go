// Package audit defines the DynamoDB audit/deduplication item written by the
// SQS worker (see docs/infra-contract.md) and helpers for reading it back.
package audit

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

const (
	PartitionKeyPrefix = "AUCTION#"
	SortKeyPrefix      = "EVENT#"

	TypeBidAccepted   = "BidAccepted"
	TypeAuctionClosed = "AuctionClosed"
)

// Item is one audit record. PK/SK make it unique per event, which is what
// turns at-least-once SQS delivery into exactly-one audit record.
type Item struct {
	PK          string `dynamodbav:"PK"`
	SK          string `dynamodbav:"SK"`
	EventID     string `dynamodbav:"event_id"`
	EventType   string `dynamodbav:"event_type"`
	AuctionID   string `dynamodbav:"auction_id"`
	BidderID    string `dynamodbav:"bidder_id,omitempty"`
	AmountCents int64  `dynamodbav:"amount_cents,omitempty"`
	// Timestamp is when the API committed the state change.
	Timestamp string `dynamodbav:"timestamp"`
	// RecordedAt is when the worker wrote this item. RecordedAt - Timestamp
	// is the audit freshness measured in experiment E3.
	RecordedAt string `dynamodbav:"recorded_at"`
	// ReceiveCount is the SQS ApproximateReceiveCount of the delivery that
	// wrote this item (1 = first delivery).
	ReceiveCount int `dynamodbav:"receive_count,omitempty"`
}

// Key returns the primary key of the audit item for one event.
func Key(auctionID, eventID string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: PartitionKeyPrefix + auctionID},
		"SK": &types.AttributeValueMemberS{Value: SortKeyPrefix + eventID},
	}
}

// Validate checks the fields the worker needs to build a correct audit item.
func Validate(event domain.Event) error {
	if event.EventID == "" {
		return fmt.Errorf("event_id is required")
	}
	if event.AuctionID == "" {
		return fmt.Errorf("auction_id is required")
	}
	if event.Timestamp.IsZero() {
		return fmt.Errorf("timestamp is required")
	}
	switch event.Type {
	case TypeBidAccepted:
		if event.BidderID == "" || event.AmountCents <= 0 {
			return fmt.Errorf("BidAccepted requires bidder_id and a positive amount_cents")
		}
	case TypeAuctionClosed:
	default:
		return fmt.Errorf("unsupported event type %q", event.Type)
	}
	return nil
}

// FromEvent builds the audit item for an event.
func FromEvent(event domain.Event, recordedAt time.Time, receiveCount int) Item {
	return Item{
		PK:           PartitionKeyPrefix + event.AuctionID,
		SK:           SortKeyPrefix + event.EventID,
		EventID:      event.EventID,
		EventType:    event.Type,
		AuctionID:    event.AuctionID,
		BidderID:     event.BidderID,
		AmountCents:  event.AmountCents,
		Timestamp:    event.Timestamp.UTC().Format(time.RFC3339Nano),
		RecordedAt:   recordedAt.UTC().Format(time.RFC3339Nano),
		ReceiveCount: receiveCount,
	}
}

// Event rebuilds the original SQS event body from a stored item. E4 uses
// this to re-send exact duplicates of events that were already processed.
func (i Item) Event() (domain.Event, error) {
	timestamp, err := time.Parse(time.RFC3339Nano, i.Timestamp)
	if err != nil {
		return domain.Event{}, fmt.Errorf("parse timestamp: %w", err)
	}
	return domain.Event{
		EventID:     i.EventID,
		Type:        i.EventType,
		AuctionID:   i.AuctionID,
		BidderID:    i.BidderID,
		AmountCents: i.AmountCents,
		Timestamp:   timestamp,
	}, nil
}

// Freshness is RecordedAt - Timestamp: how long the event took to become a
// durable audit record after the API committed it.
func (i Item) Freshness() (time.Duration, error) {
	committed, err := time.Parse(time.RFC3339Nano, i.Timestamp)
	if err != nil {
		return 0, fmt.Errorf("parse timestamp: %w", err)
	}
	recorded, err := time.Parse(time.RFC3339Nano, i.RecordedAt)
	if err != nil {
		return 0, fmt.Errorf("parse recorded_at: %w", err)
	}
	return recorded.Sub(committed), nil
}

// Querier is the subset of the DynamoDB client used by the reader.
type Querier interface {
	Query(context.Context, *awsdynamodb.QueryInput, ...func(*awsdynamodb.Options)) (*awsdynamodb.QueryOutput, error)
}

// QueryAuction returns every audit item for one auction with a strongly
// consistent read. The auction's META item is skipped.
func QueryAuction(ctx context.Context, client Querier, tableName, auctionID string) ([]Item, error) {
	input := &awsdynamodb.QueryInput{
		TableName:              aws.String(tableName),
		ConsistentRead:         aws.Bool(true),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :prefix)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk":     &types.AttributeValueMemberS{Value: PartitionKeyPrefix + auctionID},
			":prefix": &types.AttributeValueMemberS{Value: SortKeyPrefix},
		},
	}
	var items []Item
	for {
		output, err := client.Query(ctx, input)
		if err != nil {
			return nil, err
		}
		for _, raw := range output.Items {
			var item Item
			if err := attributevalue.UnmarshalMap(raw, &item); err != nil {
				return nil, fmt.Errorf("decode audit item: %w", err)
			}
			if strings.HasPrefix(item.SK, SortKeyPrefix) {
				items = append(items, item)
			}
		}
		if len(output.LastEvaluatedKey) == 0 {
			return items, nil
		}
		input.ExclusiveStartKey = output.LastEvaluatedKey
	}
}
