package dynamodb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

const metadataSortKey = "META"

type Client interface {
	PutItem(context.Context, *awsdynamodb.PutItemInput, ...func(*awsdynamodb.Options)) (*awsdynamodb.PutItemOutput, error)
	GetItem(context.Context, *awsdynamodb.GetItemInput, ...func(*awsdynamodb.Options)) (*awsdynamodb.GetItemOutput, error)
	UpdateItem(context.Context, *awsdynamodb.UpdateItemInput, ...func(*awsdynamodb.Options)) (*awsdynamodb.UpdateItemOutput, error)
}

type Store struct {
	client    Client
	tableName string
}

func New(client Client, tableName string) *Store {
	return &Store{client: client, tableName: tableName}
}

type auctionItem struct {
	PK                  string `dynamodbav:"PK"`
	SK                  string `dynamodbav:"SK"`
	AuctionID           string `dynamodbav:"auction_id"`
	SellerID            string `dynamodbav:"seller_id"`
	Status              string `dynamodbav:"status"`
	CurrentPriceCents   int64  `dynamodbav:"current_price_cents"`
	CurrentWinnerID     string `dynamodbav:"current_winner_id,omitempty"`
	MinIncrementCents   int64  `dynamodbav:"min_increment_cents"`
	NextMinimumBidCents int64  `dynamodbav:"next_minimum_bid_cents"`
	EndTimeEpochMS      int64  `dynamodbav:"end_time_epoch_ms"`
	Version             int64  `dynamodbav:"version"`
	CreatedAt           string `dynamodbav:"created_at"`
	UpdatedAt           string `dynamodbav:"updated_at"`
}

func (s *Store) Create(ctx context.Context, auction domain.Auction) (domain.Auction, error) {
	item, err := attributevalue.MarshalMap(toItem(auction))
	if err != nil {
		return domain.Auction{}, fmt.Errorf("marshal auction: %w", err)
	}
	_, err = s.client.PutItem(ctx, &awsdynamodb.PutItemInput{
		TableName:           aws.String(s.tableName),
		Item:                item,
		ConditionExpression: aws.String("attribute_not_exists(PK) AND attribute_not_exists(SK)"),
	})
	if err != nil {
		var conditionFailure *types.ConditionalCheckFailedException
		if errors.As(err, &conditionFailure) {
			return domain.Auction{}, domain.ErrDuplicate
		}
		return domain.Auction{}, fmt.Errorf("put auction: %w", err)
	}
	return auction, nil
}

func (s *Store) Get(ctx context.Context, auctionID string) (domain.Auction, error) {
	output, err := s.client.GetItem(ctx, &awsdynamodb.GetItemInput{
		TableName:      aws.String(s.tableName),
		Key:            auctionKey(auctionID),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return domain.Auction{}, fmt.Errorf("get auction: %w", err)
	}
	if len(output.Item) == 0 {
		return domain.Auction{}, domain.ErrNotFound
	}
	return decodeAuction(output.Item)
}

func (s *Store) PlaceBid(ctx context.Context, cmd domain.BidCommand) (domain.BidOutcome, error) {
	if cmd.AuctionID == "" || cmd.BidderID == "" || cmd.AmountCents < 0 {
		return domain.BidOutcome{}, domain.ErrInvalid
	}
	now := cmd.Now.UTC()
	output, err := s.client.UpdateItem(ctx, &awsdynamodb.UpdateItemInput{
		TableName: aws.String(s.tableName),
		Key:       auctionKey(cmd.AuctionID),
		ConditionExpression: aws.String(
			"attribute_exists(PK) AND #status = :open " +
				"AND next_minimum_bid_cents <= :amount AND end_time_epoch_ms > :now_ms " +
				"AND min_increment_cents <= :remaining",
		),
		UpdateExpression: aws.String(
			"SET current_price_cents = :amount, current_winner_id = :bidder, " +
				"next_minimum_bid_cents = :amount + min_increment_cents, " +
				"#version = #version + :one, updated_at = :updated_at",
		),
		ExpressionAttributeNames: map[string]string{
			"#status":  "status",
			"#version": "version",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":open":       &types.AttributeValueMemberS{Value: string(domain.StatusOpen)},
			":amount":     number(cmd.AmountCents),
			":bidder":     &types.AttributeValueMemberS{Value: cmd.BidderID},
			":now_ms":     number(now.UnixMilli()),
			":one":        number(1),
			":remaining":  number(math.MaxInt64 - cmd.AmountCents),
			":updated_at": &types.AttributeValueMemberS{Value: now.Format(time.RFC3339Nano)},
		},
		ReturnValues:                        types.ReturnValueAllNew,
		ReturnValuesOnConditionCheckFailure: types.ReturnValuesOnConditionCheckFailureAllOld,
	})
	if err != nil {
		var conditionFailure *types.ConditionalCheckFailedException
		if errors.As(err, &conditionFailure) {
			return domain.BidOutcome{}, classifyBidFailure(conditionFailure.Item, cmd)
		}
		return domain.BidOutcome{}, fmt.Errorf("update auction bid: %w", err)
	}

	auction, err := decodeAuction(output.Attributes)
	if err != nil {
		return domain.BidOutcome{}, err
	}
	event := domain.Event{
		EventID:     cmd.EventID,
		Type:        "BidAccepted",
		AuctionID:   cmd.AuctionID,
		BidderID:    cmd.BidderID,
		AmountCents: cmd.AmountCents,
		Timestamp:   now,
	}
	return domain.BidOutcome{Auction: auction, Event: event}, nil
}

func (s *Store) Close(ctx context.Context, cmd domain.CloseCommand) (domain.CloseOutcome, error) {
	if cmd.AuctionID == "" {
		return domain.CloseOutcome{}, domain.ErrInvalid
	}
	now := cmd.Now.UTC()
	output, err := s.client.UpdateItem(ctx, &awsdynamodb.UpdateItemInput{
		TableName: aws.String(s.tableName),
		Key:       auctionKey(cmd.AuctionID),
		ConditionExpression: aws.String(
			"attribute_exists(PK) AND #status = :open",
		),
		UpdateExpression: aws.String(
			"SET #status = :closed, #version = #version + :one, updated_at = :updated_at",
		),
		ExpressionAttributeNames: map[string]string{
			"#status":  "status",
			"#version": "version",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":open":       &types.AttributeValueMemberS{Value: string(domain.StatusOpen)},
			":closed":     &types.AttributeValueMemberS{Value: string(domain.StatusClosed)},
			":one":        number(1),
			":updated_at": &types.AttributeValueMemberS{Value: now.Format(time.RFC3339Nano)},
		},
		ReturnValues:                        types.ReturnValueAllNew,
		ReturnValuesOnConditionCheckFailure: types.ReturnValuesOnConditionCheckFailureAllOld,
	})
	if err != nil {
		var conditionFailure *types.ConditionalCheckFailedException
		if errors.As(err, &conditionFailure) {
			if len(conditionFailure.Item) == 0 {
				return domain.CloseOutcome{}, domain.ErrNotFound
			}
			auction, decodeErr := decodeAuction(conditionFailure.Item)
			if decodeErr != nil {
				return domain.CloseOutcome{}, decodeErr
			}
			if auction.Status == domain.StatusClosed {
				return domain.CloseOutcome{Auction: auction}, nil
			}
			return domain.CloseOutcome{}, domain.ErrInvalid
		}
		return domain.CloseOutcome{}, fmt.Errorf("close auction: %w", err)
	}

	auction, err := decodeAuction(output.Attributes)
	if err != nil {
		return domain.CloseOutcome{}, err
	}
	event := &domain.Event{
		EventID:   cmd.EventID,
		Type:      "AuctionClosed",
		AuctionID: cmd.AuctionID,
		Timestamp: now,
	}
	return domain.CloseOutcome{Auction: auction, Event: event}, nil
}

func classifyBidFailure(item map[string]types.AttributeValue, cmd domain.BidCommand) error {
	if len(item) == 0 {
		return domain.ErrNotFound
	}
	auction, err := decodeAuction(item)
	if err != nil {
		return err
	}
	if auction.Status != domain.StatusOpen {
		return domain.ErrClosed
	}
	if !cmd.Now.Before(auction.EndTime) {
		return domain.ErrEnded
	}
	if cmd.AmountCents < auction.NextMinimumBidCents {
		return domain.ErrTooLow
	}
	return domain.ErrInvalid
}

func auctionKey(auctionID string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: "AUCTION#" + auctionID},
		"SK": &types.AttributeValueMemberS{Value: metadataSortKey},
	}
}

func number(value int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(value, 10)}
}

func toItem(auction domain.Auction) auctionItem {
	return auctionItem{
		PK:                  "AUCTION#" + auction.ID,
		SK:                  metadataSortKey,
		AuctionID:           auction.ID,
		SellerID:            auction.SellerID,
		Status:              string(auction.Status),
		CurrentPriceCents:   auction.CurrentPriceCents,
		CurrentWinnerID:     auction.CurrentWinnerID,
		MinIncrementCents:   auction.MinIncrementCents,
		NextMinimumBidCents: auction.NextMinimumBidCents,
		EndTimeEpochMS:      auction.EndTime.UnixMilli(),
		Version:             auction.Version,
		CreatedAt:           auction.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:           auction.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func decodeAuction(item map[string]types.AttributeValue) (domain.Auction, error) {
	var stored auctionItem
	if err := attributevalue.UnmarshalMap(item, &stored); err != nil {
		return domain.Auction{}, fmt.Errorf("unmarshal auction: %w", err)
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stored.CreatedAt)
	if err != nil {
		return domain.Auction{}, fmt.Errorf("parse created_at: %w", err)
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, stored.UpdatedAt)
	if err != nil {
		return domain.Auction{}, fmt.Errorf("parse updated_at: %w", err)
	}
	return domain.Auction{
		ID:                  stored.AuctionID,
		SellerID:            stored.SellerID,
		Status:              domain.Status(stored.Status),
		CurrentPriceCents:   stored.CurrentPriceCents,
		CurrentWinnerID:     stored.CurrentWinnerID,
		MinIncrementCents:   stored.MinIncrementCents,
		NextMinimumBidCents: stored.NextMinimumBidCents,
		EndTime:             time.UnixMilli(stored.EndTimeEpochMS).UTC(),
		Version:             stored.Version,
		CreatedAt:           createdAt.UTC(),
		UpdatedAt:           updatedAt.UTC(),
	}, nil
}
