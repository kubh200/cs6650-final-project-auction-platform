package experiment

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

func TestSummarizeNearestRank(t *testing.T) {
	t.Parallel()
	values := make([]float64, 100)
	for i := range values {
		values[100-1-i] = float64(i + 1) // 100..1, unsorted on purpose
	}
	got := Summarize(values)
	if got.Count != 100 || got.P50 != 50 || got.P95 != 95 || got.P99 != 99 || got.Max != 100 || got.Mean != 50.5 {
		t.Fatalf("Summarize() = %+v", got)
	}
	if empty := Summarize(nil); empty.Count != 0 {
		t.Fatalf("Summarize(nil) = %+v", empty)
	}
}

func TestEmptySinceNeedsConsecutiveZeroSamples(t *testing.T) {
	t.Parallel()
	at := func(s int) time.Time { return time.Unix(int64(s), 0) }
	samples := []QueueDepth{
		{At: at(0), Visible: 10},
		{At: at(1)},
		{At: at(2), InFlight: 1},
		{At: at(3)},
		{At: at(4)},
	}
	if _, ok := EmptySince(samples, 3); ok {
		t.Fatal("EmptySince accepted only two trailing zeros")
	}
	samples = append(samples, QueueDepth{At: at(5)})
	got, ok := EmptySince(samples, 3)
	if !ok || !got.Equal(at(3)) {
		t.Fatalf("EmptySince = %v, %v; want %v", got, ok, at(3))
	}
}

func TestQueueName(t *testing.T) {
	t.Parallel()
	if got := QueueName("https://sqs.us-west-2.amazonaws.com/123456789012/auction-events"); got != "auction-events" {
		t.Fatalf("QueueName = %q", got)
	}
}

type fakeMetrics struct {
	input *cloudwatch.GetMetricDataInput
}

func (f *fakeMetrics) GetMetricData(_ context.Context, input *cloudwatch.GetMetricDataInput, _ ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error) {
	f.input = input
	t0 := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	var results []cwtypes.MetricDataResult
	for _, query := range input.MetricDataQueries {
		results = append(results, cwtypes.MetricDataResult{
			Id:         query.Id,
			Timestamps: []time.Time{t0, t0.Add(time.Minute)},
			Values:     []float64{2, 6},
		})
	}
	return &cloudwatch.GetMetricDataOutput{MetricDataResults: results}, nil
}

func TestCollectMetricsReducesByStat(t *testing.T) {
	t.Parallel()
	client := &fakeMetrics{}
	metrics := []Metric{
		{Label: "sum", Namespace: "N", Name: "A", Stat: "Sum"},
		{Label: "max", Namespace: "N", Name: "B", Stat: "Maximum"},
		{Label: "avg", Namespace: "N", Name: "C", Stat: "Average"},
	}
	start := time.Date(2026, 12, 12, 20, 0, 30, 0, time.UTC)
	report, err := CollectMetrics(context.Background(), client, metrics, start, start.Add(time.Minute), 60)
	if err != nil {
		t.Fatalf("CollectMetrics() error = %v", err)
	}
	if report.Metrics["sum"].Value != 8 || report.Metrics["max"].Value != 6 || report.Metrics["avg"].Value != 4 {
		t.Fatalf("metrics = %+v", report.Metrics)
	}
	if got := aws.ToTime(client.input.StartTime); !got.Equal(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)) {
		t.Fatalf("start not aligned to period: %v", got)
	}
}
