package sqs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

type fakeClient struct {
	input *awssqs.SendMessageInput
}

func (f *fakeClient) SendMessage(_ context.Context, input *awssqs.SendMessageInput, _ ...func(*awssqs.Options)) (*awssqs.SendMessageOutput, error) {
	f.input = input
	return &awssqs.SendMessageOutput{MessageId: aws.String("message-1")}, nil
}

func TestPublisherSendsStableEventJSON(t *testing.T) {
	t.Parallel()

	client := &fakeClient{}
	event := domain.Event{
		EventID:     "event-1",
		Type:        "BidAccepted",
		AuctionID:   "auction-1",
		BidderID:    "bidder-1",
		AmountCents: 1200,
		Timestamp:   time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC),
	}
	if err := NewPublisher(client, "https://sqs.example/queue").Publish(context.Background(), event); err != nil {
		t.Fatalf("Publish() error = %v", err)
	}
	if got := aws.ToString(client.input.QueueUrl); got != "https://sqs.example/queue" {
		t.Fatalf("queue URL = %q", got)
	}
	var got domain.Event
	if err := json.Unmarshal([]byte(aws.ToString(client.input.MessageBody)), &got); err != nil {
		t.Fatalf("decode message: %v", err)
	}
	if got != event {
		t.Fatalf("event = %+v, want %+v", got, event)
	}
}
