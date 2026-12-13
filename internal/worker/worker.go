// Package worker consumes auction events from SQS and records each one as an
// idempotent DynamoDB audit item.
//
// SQS standard queues deliver at least once, so the same event can arrive
// more than once. The worker makes that safe with a conditional PutItem: the
// first delivery creates the audit item, and any later delivery fails the
// condition and is acknowledged as a duplicate. A message is deleted only
// after its audit item is written or identified as a duplicate; on any other
// failure it is left on the queue for redelivery and, eventually, the DLQ.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strconv"
	"sync"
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

// SQSClient is the subset of the SQS client the worker uses.
type SQSClient interface {
	ReceiveMessage(context.Context, *awssqs.ReceiveMessageInput, ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error)
	DeleteMessage(context.Context, *awssqs.DeleteMessageInput, ...func(*awssqs.Options)) (*awssqs.DeleteMessageOutput, error)
}

// DynamoClient is the subset of the DynamoDB client the worker uses. The
// worker's IAM role only grants dynamodb:PutItem.
type DynamoClient interface {
	PutItem(context.Context, *awsdynamodb.PutItemInput, ...func(*awsdynamodb.Options)) (*awsdynamodb.PutItemOutput, error)
}

// Outcome is the result of handling one SQS message.
type Outcome string

const (
	// OutcomeWritten means a new audit item was created.
	OutcomeWritten Outcome = "written"
	// OutcomeDuplicate means the audit item already existed.
	OutcomeDuplicate Outcome = "duplicate"
	// OutcomeInvalid means the body was not a valid event. The message is
	// not deleted so that the redrive policy moves it to the DLQ.
	OutcomeInvalid Outcome = "invalid"
	// OutcomeFailed means the audit write failed. The message is not
	// deleted and SQS will redeliver it.
	OutcomeFailed Outcome = "failed"
)

type Options struct {
	QueueURL                 string
	TableName                string
	Concurrency              int
	BatchSize                int32
	WaitTimeSeconds          int32
	VisibilityTimeoutSeconds int32
	StatsInterval            time.Duration
	// HandleTimeout bounds the DynamoDB write and SQS delete of one message.
	HandleTimeout time.Duration
	// FaultSkipDeleteRate is the probability of leaving a successfully
	// written message undeleted on its first delivery (experiment E4).
	FaultSkipDeleteRate float64

	Now    func() time.Time
	Random func() float64
}

type Worker struct {
	sqs    SQSClient
	db     DynamoClient
	opts   Options
	logger *slog.Logger
	stats  *Stats
}

func New(sqsClient SQSClient, dbClient DynamoClient, opts Options, logger *slog.Logger) *Worker {
	if opts.Concurrency < 1 {
		opts.Concurrency = 1
	}
	if opts.BatchSize < 1 || opts.BatchSize > 10 {
		opts.BatchSize = 10
	}
	if opts.StatsInterval <= 0 {
		opts.StatsInterval = 10 * time.Second
	}
	if opts.HandleTimeout <= 0 {
		opts.HandleTimeout = 10 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Random == nil {
		opts.Random = rand.Float64
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Worker{sqs: sqsClient, db: dbClient, opts: opts, logger: logger, stats: &Stats{}}
}

// Stats returns a snapshot of the cumulative counters.
func (w *Worker) Stats() Snapshot { return w.stats.Snapshot() }

// Run starts Concurrency consumers and blocks until ctx is cancelled and every
// consumer has finished its current long poll and the messages it received.
func (w *Worker) Run(ctx context.Context) {
	w.logger.Info("worker started",
		"concurrency", w.opts.Concurrency,
		"batch_size", w.opts.BatchSize,
		"wait_time_seconds", w.opts.WaitTimeSeconds,
		"visibility_timeout_seconds", w.opts.VisibilityTimeoutSeconds,
		"fault_skip_delete_rate", w.opts.FaultSkipDeleteRate,
	)

	statsDone := make(chan struct{})
	go func() {
		defer close(statsDone)
		ticker := time.NewTicker(w.opts.StatsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w.logger.Info("worker stats", "stats", w.Stats())
			}
		}
	}()

	var wg sync.WaitGroup
	for id := range w.opts.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.consume(ctx, id)
		}()
	}
	wg.Wait()
	<-statsDone
	w.logger.Info("worker stopped", "stats", w.Stats())
}

func (w *Worker) consume(ctx context.Context, consumerID int) {
	input := &awssqs.ReceiveMessageInput{
		QueueUrl:            aws.String(w.opts.QueueURL),
		MaxNumberOfMessages: w.opts.BatchSize,
		WaitTimeSeconds:     w.opts.WaitTimeSeconds,
		MessageSystemAttributeNames: []sqstypes.MessageSystemAttributeName{
			sqstypes.MessageSystemAttributeNameApproximateReceiveCount,
			sqstypes.MessageSystemAttributeNameSentTimestamp,
		},
	}
	if w.opts.VisibilityTimeoutSeconds > 0 {
		input.VisibilityTimeout = w.opts.VisibilityTimeoutSeconds
	}

	// A long poll is not cancelled on shutdown. If the client abandoned an
	// in-flight ReceiveMessage, SQS could still hand it messages, which would
	// then stay invisible until the visibility timeout expired. Instead each
	// poll runs to completion (at most WaitTimeSeconds) and its messages are
	// processed before the consumer exits. Keep the ECS stopTimeout above
	// WaitTimeSeconds plus processing time (the 30s default is enough).
	receiveTimeout := time.Duration(w.opts.WaitTimeSeconds)*time.Second + 10*time.Second

	failures := 0
	for ctx.Err() == nil {
		receiveCtx, cancelReceive := context.WithTimeout(context.WithoutCancel(ctx), receiveTimeout)
		output, err := w.sqs.ReceiveMessage(receiveCtx, input)
		cancelReceive()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			failures++
			w.stats.receiveErrors.Add(1)
			backoff := min(time.Duration(1<<min(failures, 6))*100*time.Millisecond, 5*time.Second)
			w.logger.Warn("receive failed", "consumer", consumerID, "error", err, "backoff", backoff.String())
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			continue
		}
		failures = 0
		for _, message := range output.Messages {
			// Messages already received are finished during shutdown so a
			// written audit item is also acknowledged when possible.
			handleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.opts.HandleTimeout)
			w.Handle(handleCtx, message)
			cancel()
		}
	}
}

// Handle processes one SQS message: validate, write the audit item
// conditionally, and delete the message when that is safe.
func (w *Worker) Handle(ctx context.Context, message sqstypes.Message) Outcome {
	w.stats.received.Add(1)
	messageID := aws.ToString(message.MessageId)
	receiveCount := receiveCountOf(message)
	if receiveCount > 1 {
		w.stats.redeliveries.Add(1)
	}

	event, err := decodeEvent(aws.ToString(message.Body))
	if err != nil {
		w.stats.invalid.Add(1)
		w.logger.Warn("invalid event left for DLQ",
			"message_id", messageID, "receive_count", receiveCount, "error", err)
		return OutcomeInvalid
	}

	outcome := w.writeAudit(ctx, event, receiveCount)
	logger := w.logger.With("event_id", event.EventID, "auction_id", event.AuctionID,
		"message_id", messageID, "receive_count", receiveCount, "outcome", string(outcome))
	if outcome == OutcomeFailed {
		return outcome
	}
	logger.Debug("audit processed")

	if outcome == OutcomeWritten && receiveCount == 1 && w.opts.FaultSkipDeleteRate > 0 &&
		w.opts.Random() < w.opts.FaultSkipDeleteRate {
		w.stats.skippedDeletes.Add(1)
		logger.Info("fault injection: delete skipped to force redelivery")
		return outcome
	}

	if _, err := w.sqs.DeleteMessage(ctx, &awssqs.DeleteMessageInput{
		QueueUrl:      aws.String(w.opts.QueueURL),
		ReceiptHandle: message.ReceiptHandle,
	}); err != nil {
		// The audit item is durable, so a redelivery becomes a duplicate.
		w.stats.deleteErrors.Add(1)
		logger.Warn("delete failed; message will be redelivered", "error", err)
		return outcome
	}
	w.stats.deleted.Add(1)
	return outcome
}

func (w *Worker) writeAudit(ctx context.Context, event domain.Event, receiveCount int) Outcome {
	recordedAt := w.opts.Now().UTC()
	item, err := attributevalue.MarshalMap(audit.FromEvent(event, recordedAt, receiveCount))
	if err != nil {
		w.stats.writeErrors.Add(1)
		w.logger.Error("marshal audit item", "event_id", event.EventID, "error", err)
		return OutcomeFailed
	}

	started := time.Now()
	output, err := w.db.PutItem(ctx, &awsdynamodb.PutItemInput{
		TableName:              aws.String(w.opts.TableName),
		Item:                   item,
		ConditionExpression:    aws.String("attribute_not_exists(PK) AND attribute_not_exists(SK)"),
		ReturnConsumedCapacity: ddbtypes.ReturnConsumedCapacityTotal,
	})
	latency := time.Since(started)

	if err != nil {
		var conditionFailure *ddbtypes.ConditionalCheckFailedException
		if errors.As(err, &conditionFailure) {
			w.stats.duplicates.Add(1)
			w.stats.duplicateLatencyMicros.Add(latency.Microseconds())
			return OutcomeDuplicate
		}
		w.stats.writeErrors.Add(1)
		if isThrottle(err) {
			w.stats.throttled.Add(1)
		}
		w.logger.Error("audit write failed; message will be redelivered",
			"event_id", event.EventID, "receive_count", receiveCount, "throttled", isThrottle(err), "error", err)
		return OutcomeFailed
	}

	w.stats.written.Add(1)
	w.stats.writeLatencyMicros.Add(latency.Microseconds())
	if output.ConsumedCapacity != nil && output.ConsumedCapacity.CapacityUnits != nil {
		w.stats.writtenCapacityMilli.Add(int64(*output.ConsumedCapacity.CapacityUnits * 1000))
	}
	freshness := recordedAt.Sub(event.Timestamp).Milliseconds()
	w.stats.freshnessSumMillis.Add(freshness)
	w.stats.recordMaxFreshness(freshness)
	return OutcomeWritten
}

func decodeEvent(body string) (domain.Event, error) {
	var event domain.Event
	if err := json.Unmarshal([]byte(body), &event); err != nil {
		return domain.Event{}, fmt.Errorf("decode event JSON: %w", err)
	}
	if err := audit.Validate(event); err != nil {
		return domain.Event{}, err
	}
	return event, nil
}

func receiveCountOf(message sqstypes.Message) int {
	count, err := strconv.Atoi(message.Attributes[string(sqstypes.MessageSystemAttributeNameApproximateReceiveCount)])
	if err != nil || count < 1 {
		return 1
	}
	return count
}

func isThrottle(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case "ProvisionedThroughputExceededException", "ThrottlingException", "RequestLimitExceeded":
		return true
	}
	return false
}
