package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/audit"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

// fakeDynamo models the conditional PutItem: an item with an existing
// PK/SK fails with ConditionalCheckFailedException, like DynamoDB.
type fakeDynamo struct {
	mu    sync.Mutex
	items map[string]map[string]ddbtypes.AttributeValue
	err   error
	calls int
}

func newFakeDynamo() *fakeDynamo {
	return &fakeDynamo{items: map[string]map[string]ddbtypes.AttributeValue{}}
}

func (f *fakeDynamo) PutItem(_ context.Context, input *awsdynamodb.PutItemInput, _ ...func(*awsdynamodb.Options)) (*awsdynamodb.PutItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if aws.ToString(input.ConditionExpression) != "attribute_not_exists(PK) AND attribute_not_exists(SK)" {
		return nil, fmt.Errorf("unexpected condition %q", aws.ToString(input.ConditionExpression))
	}
	key := input.Item["PK"].(*ddbtypes.AttributeValueMemberS).Value + "|" + input.Item["SK"].(*ddbtypes.AttributeValueMemberS).Value
	if _, exists := f.items[key]; exists {
		return nil, &ddbtypes.ConditionalCheckFailedException{Message: aws.String("exists")}
	}
	f.items[key] = input.Item
	return &awsdynamodb.PutItemOutput{ConsumedCapacity: &ddbtypes.ConsumedCapacity{CapacityUnits: aws.Float64(1)}}, nil
}

func (f *fakeDynamo) auditItems(t *testing.T) []audit.Item {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var items []audit.Item
	for _, raw := range f.items {
		var item audit.Item
		if err := attributevalue.UnmarshalMap(raw, &item); err != nil {
			t.Fatalf("unmarshal audit item: %v", err)
		}
		items = append(items, item)
	}
	return items
}

// fakeSQS hands out queued messages and records deletes.
type fakeSQS struct {
	mu        sync.Mutex
	pending   []sqstypes.Message
	deleted   []string
	deleteErr error
}

func (f *fakeSQS) ReceiveMessage(ctx context.Context, input *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	if len(f.pending) > 0 {
		n := min(int(input.MaxNumberOfMessages), len(f.pending))
		batch := f.pending[:n]
		f.pending = f.pending[n:]
		f.mu.Unlock()
		return &awssqs.ReceiveMessageOutput{Messages: batch}, nil
	}
	f.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(2 * time.Millisecond):
		return &awssqs.ReceiveMessageOutput{}, nil
	}
}

func (f *fakeSQS) DeleteMessage(_ context.Context, input *awssqs.DeleteMessageInput, _ ...func(*awssqs.Options)) (*awssqs.DeleteMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	f.deleted = append(f.deleted, aws.ToString(input.ReceiptHandle))
	return &awssqs.DeleteMessageOutput{}, nil
}

func (f *fakeSQS) deletedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.deleted)
}

var testNow = time.Date(2026, 12, 12, 20, 0, 1, 0, time.UTC)

func bidEvent(id string) domain.Event {
	return domain.Event{
		EventID:     id,
		Type:        "BidAccepted",
		AuctionID:   "auction-1",
		BidderID:    "bidder-1",
		AmountCents: 1500,
		Timestamp:   testNow.Add(-250 * time.Millisecond),
	}
}

func message(t *testing.T, event any, receiveCount int, handle string) sqstypes.Message {
	t.Helper()
	var body string
	switch value := event.(type) {
	case string:
		body = value
	default:
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal event: %v", err)
		}
		body = string(encoded)
	}
	return sqstypes.Message{
		MessageId:     aws.String("msg-" + handle),
		ReceiptHandle: aws.String(handle),
		Body:          aws.String(body),
		Attributes: map[string]string{
			"ApproximateReceiveCount": strconv.Itoa(receiveCount),
		},
	}
}

func newTestWorker(sqsClient SQSClient, db DynamoClient, opts Options) *Worker {
	opts.QueueURL = "https://sqs.example/queue"
	opts.TableName = "auctions"
	opts.Now = func() time.Time { return testNow }
	return New(sqsClient, db, opts, nil)
}

func TestHandleWritesAuditItemAndDeletesMessage(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	w := newTestWorker(queue, db, Options{})

	if got := w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, "h1")); got != OutcomeWritten {
		t.Fatalf("outcome = %s, want written", got)
	}
	if queue.deletedCount() != 1 {
		t.Fatalf("deleted = %d, want 1", queue.deletedCount())
	}
	items := db.auditItems(t)
	if len(items) != 1 {
		t.Fatalf("audit items = %d, want 1", len(items))
	}
	want := audit.Item{
		PK: "AUCTION#auction-1", SK: "EVENT#event-1", EventID: "event-1", EventType: "BidAccepted",
		AuctionID: "auction-1", BidderID: "bidder-1", AmountCents: 1500,
		Timestamp:  "2026-12-12T20:00:00.75Z",
		RecordedAt: "2026-12-12T20:00:01Z", ReceiveCount: 1,
	}
	if items[0] != want {
		t.Fatalf("audit item = %+v\nwant %+v", items[0], want)
	}
	stats := w.Stats()
	if stats.Written != 1 || stats.WrittenCapacityUnits != 1 || stats.AvgFreshnessMS != 250 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestHandleCloseEventOmitsBidFields(t *testing.T) {
	t.Parallel()
	db := newFakeDynamo()
	w := newTestWorker(&fakeSQS{}, db, Options{})
	closeEvent := domain.Event{EventID: "close-1", Type: "AuctionClosed", AuctionID: "auction-1", Timestamp: testNow}

	if got := w.Handle(context.Background(), message(t, closeEvent, 1, "h1")); got != OutcomeWritten {
		t.Fatalf("outcome = %s", got)
	}
	for _, raw := range db.items {
		if _, ok := raw["amount_cents"]; ok {
			t.Fatal("close audit item has amount_cents")
		}
		if _, ok := raw["bidder_id"]; ok {
			t.Fatal("close audit item has bidder_id")
		}
	}
}

func TestDuplicateDeliveryIsAcknowledgedWithoutSecondRecord(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	w := newTestWorker(queue, db, Options{})

	w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, "h1"))
	if got := w.Handle(context.Background(), message(t, bidEvent("event-1"), 2, "h2")); got != OutcomeDuplicate {
		t.Fatalf("second outcome = %s, want duplicate", got)
	}
	if n := len(db.auditItems(t)); n != 1 {
		t.Fatalf("audit items = %d, want 1", n)
	}
	if queue.deletedCount() != 2 {
		t.Fatalf("deleted = %d, want both deliveries deleted", queue.deletedCount())
	}
	stats := w.Stats()
	if stats.Written != 1 || stats.Duplicates != 1 || stats.Redeliveries != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestConcurrentDuplicatesProduceExactlyOneRecord(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	w := newTestWorker(queue, db, Options{})

	const copies = 50
	var wg sync.WaitGroup
	for i := range copies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, fmt.Sprintf("h%d", i)))
		}()
	}
	wg.Wait()

	if n := len(db.auditItems(t)); n != 1 {
		t.Fatalf("audit items = %d, want 1", n)
	}
	stats := w.Stats()
	if stats.Written != 1 || stats.Duplicates != copies-1 || stats.Deleted != copies {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestInvalidMessagesAreLeftForDLQ(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]any{
		"not json":      "{not json",
		"missing id":    domain.Event{Type: "BidAccepted", AuctionID: "a", BidderID: "b", AmountCents: 1, Timestamp: testNow},
		"unknown type":  domain.Event{EventID: "e", Type: "BidRejected", AuctionID: "a", Timestamp: testNow},
		"bid no amount": domain.Event{EventID: "e", Type: "BidAccepted", AuctionID: "a", BidderID: "b", Timestamp: testNow},
		"no timestamp":  domain.Event{EventID: "e", Type: "AuctionClosed", AuctionID: "a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, queue := newFakeDynamo(), &fakeSQS{}
			w := newTestWorker(queue, db, Options{})
			if got := w.Handle(context.Background(), message(t, body, 1, "h1")); got != OutcomeInvalid {
				t.Fatalf("outcome = %s, want invalid", got)
			}
			if queue.deletedCount() != 0 || db.calls != 0 {
				t.Fatalf("deleted=%d dynamo calls=%d, want 0/0", queue.deletedCount(), db.calls)
			}
		})
	}
}

func TestWriteFailureLeavesMessageForRedelivery(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	db.err = &smithy.GenericAPIError{Code: "ProvisionedThroughputExceededException", Message: "slow down"}
	w := newTestWorker(queue, db, Options{})

	if got := w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, "h1")); got != OutcomeFailed {
		t.Fatalf("outcome = %s, want failed", got)
	}
	if queue.deletedCount() != 0 {
		t.Fatal("message deleted after failed write")
	}
	if stats := w.Stats(); stats.WriteErrors != 1 || stats.Throttled != 1 {
		t.Fatalf("stats = %+v", stats)
	}

	db.err = errors.New("network down")
	w.Handle(context.Background(), message(t, bidEvent("event-2"), 1, "h2"))
	if stats := w.Stats(); stats.WriteErrors != 2 || stats.Throttled != 1 {
		t.Fatalf("non-throttle error counted as throttle: %+v", stats)
	}
}

func TestDeleteFailureKeepsAuditRecord(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{deleteErr: errors.New("delete failed")}
	w := newTestWorker(queue, db, Options{})

	if got := w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, "h1")); got != OutcomeWritten {
		t.Fatalf("outcome = %s", got)
	}
	if stats := w.Stats(); stats.DeleteErrors != 1 || stats.Written != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestFaultInjectionSkipsDeleteOnlyOnFirstDelivery(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	w := newTestWorker(queue, db, Options{FaultSkipDeleteRate: 1, Random: func() float64 { return 0 }})

	w.Handle(context.Background(), message(t, bidEvent("event-1"), 1, "h1"))
	if queue.deletedCount() != 0 {
		t.Fatal("first delivery deleted despite fault injection")
	}
	// The redelivery after the visibility timeout is a duplicate and is
	// always deleted, so fault injection cannot push messages into the DLQ.
	if got := w.Handle(context.Background(), message(t, bidEvent("event-1"), 2, "h2")); got != OutcomeDuplicate {
		t.Fatalf("redelivery outcome = %s", got)
	}
	if queue.deletedCount() != 1 {
		t.Fatalf("deleted = %d, want 1", queue.deletedCount())
	}
	if stats := w.Stats(); stats.SkippedDeletes != 1 || stats.Written != 1 || stats.Duplicates != 1 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestRunProcessesQueueWithConcurrentConsumersAndStops(t *testing.T) {
	t.Parallel()
	db, queue := newFakeDynamo(), &fakeSQS{}
	const events = 200
	for i := range events {
		queue.pending = append(queue.pending, message(t, bidEvent(fmt.Sprintf("event-%d", i)), 1, fmt.Sprintf("h%d", i)))
	}
	// Ten duplicate deliveries mixed into the stream.
	for i := range 10 {
		queue.pending = append(queue.pending, message(t, bidEvent(fmt.Sprintf("event-%d", i)), 1, fmt.Sprintf("dup%d", i)))
	}
	w := newTestWorker(queue, db, Options{Concurrency: 8, BatchSize: 10, StatsInterval: time.Hour})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		w.Run(ctx)
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for queue.deletedCount() < events+10 {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: deleted %d of %d", queue.deletedCount(), events+10)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}

	if n := len(db.auditItems(t)); n != events {
		t.Fatalf("audit items = %d, want %d", n, events)
	}
	if stats := w.Stats(); stats.Written != events || stats.Duplicates != 10 {
		t.Fatalf("stats = %+v", stats)
	}
}
