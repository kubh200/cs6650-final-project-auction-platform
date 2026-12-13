package experiment

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// QueueClient is the subset of the SQS client the experiment tools use.
type QueueClient interface {
	GetQueueAttributes(context.Context, *awssqs.GetQueueAttributesInput, ...func(*awssqs.Options)) (*awssqs.GetQueueAttributesOutput, error)
	SendMessage(context.Context, *awssqs.SendMessageInput, ...func(*awssqs.Options)) (*awssqs.SendMessageOutput, error)
}

// QueueDepth is one sample of SQS's approximate queue counters.
type QueueDepth struct {
	At       time.Time `json:"at"`
	Visible  int64     `json:"visible"`
	InFlight int64     `json:"in_flight"`
	Delayed  int64     `json:"delayed"`
}

// Total counts every message that still has to be processed.
func (d QueueDepth) Total() int64 { return d.Visible + d.InFlight + d.Delayed }

// Depth reads the queue's approximate message counts.
func Depth(ctx context.Context, client QueueClient, queueURL string) (QueueDepth, error) {
	output, err := client.GetQueueAttributes(ctx, &awssqs.GetQueueAttributesInput{
		QueueUrl: aws.String(queueURL),
		AttributeNames: []types.QueueAttributeName{
			types.QueueAttributeNameApproximateNumberOfMessages,
			types.QueueAttributeNameApproximateNumberOfMessagesNotVisible,
			types.QueueAttributeNameApproximateNumberOfMessagesDelayed,
		},
	})
	if err != nil {
		return QueueDepth{}, fmt.Errorf("get queue attributes: %w", err)
	}
	parse := func(name types.QueueAttributeName) int64 {
		value, _ := strconv.ParseInt(output.Attributes[string(name)], 10, 64)
		return value
	}
	return QueueDepth{
		At:       time.Now().UTC(),
		Visible:  parse(types.QueueAttributeNameApproximateNumberOfMessages),
		InFlight: parse(types.QueueAttributeNameApproximateNumberOfMessagesNotVisible),
		Delayed:  parse(types.QueueAttributeNameApproximateNumberOfMessagesDelayed),
	}, nil
}

// Sampler records queue depth at a fixed interval until its context ends.
type Sampler struct {
	mu      sync.Mutex
	samples []QueueDepth
	errors  int
}

func (s *Sampler) Run(ctx context.Context, client QueueClient, queueURL string, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		depth, err := Depth(ctx, client, queueURL)
		s.mu.Lock()
		if err != nil {
			s.errors++
		} else {
			s.samples = append(s.samples, depth)
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Sampler) Samples() []QueueDepth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]QueueDepth(nil), s.samples...)
}

// Latest returns the most recent sample, if any.
func (s *Sampler) Latest() (QueueDepth, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.samples) == 0 {
		return QueueDepth{}, false
	}
	return s.samples[len(s.samples)-1], true
}

// EmptySince returns the time of the first sample in the trailing run of
// samples with Total() == 0, when that run is at least `consecutive` long.
// SQS counters are approximate, so one zero reading is not trusted alone.
func EmptySince(samples []QueueDepth, consecutive int) (time.Time, bool) {
	run := 0
	for i := len(samples) - 1; i >= 0 && samples[i].Total() == 0; i-- {
		run++
	}
	if run < consecutive || run == 0 {
		return time.Time{}, false
	}
	return samples[len(samples)-run].At, true
}
