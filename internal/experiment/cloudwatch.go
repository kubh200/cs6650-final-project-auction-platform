package experiment

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// MetricsClient is the subset of the CloudWatch client used here.
type MetricsClient interface {
	GetMetricData(context.Context, *cloudwatch.GetMetricDataInput, ...func(*cloudwatch.Options)) (*cloudwatch.GetMetricDataOutput, error)
}

// Metric names one CloudWatch series and how to reduce it to one number.
type Metric struct {
	Label      string
	Namespace  string
	Name       string
	Dimensions map[string]string
	// Stat is Sum, Maximum, or Average. The reduced value is the sum of the
	// datapoints, their maximum, or their mean, respectively.
	Stat string
}

type Point struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type MetricResult struct {
	Namespace string  `json:"namespace"`
	Name      string  `json:"name"`
	Stat      string  `json:"stat"`
	Value     float64 `json:"value"`
	Points    []Point `json:"points"`
}

type MetricsReport struct {
	Start         time.Time               `json:"start"`
	End           time.Time               `json:"end"`
	PeriodSeconds int32                   `json:"period_seconds"`
	Metrics       map[string]MetricResult `json:"metrics"`
}

// MetricTargets names the resources whose metrics should be collected.
// Empty fields are skipped.
type MetricTargets struct {
	Table         string
	Cluster       string
	APIService    string
	WorkerService string
	QueueURL      string
	DLQURL        string
}

// StandardMetrics returns the metrics used by E2-E4 for the given targets.
func StandardMetrics(t MetricTargets) []Metric {
	var metrics []Metric
	if t.Table != "" {
		table := map[string]string{"TableName": t.Table}
		withOp := func(op string) map[string]string { return map[string]string{"TableName": t.Table, "Operation": op} }
		metrics = append(metrics,
			Metric{"ddb_conditional_check_failed", "AWS/DynamoDB", "ConditionalCheckFailedRequests", table, "Sum"},
			Metric{"ddb_write_throttle_events", "AWS/DynamoDB", "WriteThrottleEvents", table, "Sum"},
			Metric{"ddb_consumed_wcu", "AWS/DynamoDB", "ConsumedWriteCapacityUnits", table, "Sum"},
			Metric{"ddb_throttled_requests_updateitem", "AWS/DynamoDB", "ThrottledRequests", withOp("UpdateItem"), "Sum"},
			Metric{"ddb_throttled_requests_putitem", "AWS/DynamoDB", "ThrottledRequests", withOp("PutItem"), "Sum"},
			Metric{"ddb_updateitem_latency", "AWS/DynamoDB", "SuccessfulRequestLatency", withOp("UpdateItem"), "Average"},
			Metric{"ddb_putitem_latency", "AWS/DynamoDB", "SuccessfulRequestLatency", withOp("PutItem"), "Average"},
		)
	}
	if t.Cluster != "" && t.APIService != "" {
		service := map[string]string{"ClusterName": t.Cluster, "ServiceName": t.APIService}
		metrics = append(metrics,
			Metric{"ecs_api_cpu", "AWS/ECS", "CPUUtilization", service, "Average"},
			Metric{"ecs_api_cpu_max", "AWS/ECS", "CPUUtilization", service, "Maximum"},
		)
	}
	if t.Cluster != "" && t.WorkerService != "" {
		service := map[string]string{"ClusterName": t.Cluster, "ServiceName": t.WorkerService}
		metrics = append(metrics,
			Metric{"ecs_worker_cpu", "AWS/ECS", "CPUUtilization", service, "Average"},
			Metric{"ecs_worker_cpu_max", "AWS/ECS", "CPUUtilization", service, "Maximum"},
		)
	}
	if t.QueueURL != "" {
		queue := map[string]string{"QueueName": QueueName(t.QueueURL)}
		metrics = append(metrics,
			Metric{"sqs_visible_max", "AWS/SQS", "ApproximateNumberOfMessagesVisible", queue, "Maximum"},
			Metric{"sqs_oldest_age_max_seconds", "AWS/SQS", "ApproximateAgeOfOldestMessage", queue, "Maximum"},
			Metric{"sqs_sent", "AWS/SQS", "NumberOfMessagesSent", queue, "Sum"},
			Metric{"sqs_received", "AWS/SQS", "NumberOfMessagesReceived", queue, "Sum"},
			Metric{"sqs_deleted", "AWS/SQS", "NumberOfMessagesDeleted", queue, "Sum"},
		)
	}
	if t.DLQURL != "" {
		dlq := map[string]string{"QueueName": QueueName(t.DLQURL)}
		metrics = append(metrics,
			Metric{"dlq_visible_max", "AWS/SQS", "ApproximateNumberOfMessagesVisible", dlq, "Maximum"},
		)
	}
	return metrics
}

// QueueName extracts the queue name, which CloudWatch uses as the
// dimension, from a queue URL.
func QueueName(queueURL string) string {
	return queueURL[strings.LastIndex(queueURL, "/")+1:]
}

// CollectMetrics fetches the metrics over [start, end], widened to whole
// periods, and reduces each to a single value.
func CollectMetrics(ctx context.Context, client MetricsClient, metrics []Metric, start, end time.Time, period int32) (MetricsReport, error) {
	if period <= 0 {
		period = 60
	}
	step := time.Duration(period) * time.Second
	start = start.UTC().Truncate(step)
	end = end.UTC().Truncate(step).Add(step)
	report := MetricsReport{Start: start, End: end, PeriodSeconds: period, Metrics: map[string]MetricResult{}}
	if len(metrics) == 0 {
		return report, nil
	}

	queries := make([]cwtypes.MetricDataQuery, 0, len(metrics))
	byID := map[string]Metric{}
	for i, metric := range metrics {
		id := fmt.Sprintf("m%d", i)
		byID[id] = metric
		dimensions := make([]cwtypes.Dimension, 0, len(metric.Dimensions))
		for name, value := range metric.Dimensions {
			dimensions = append(dimensions, cwtypes.Dimension{Name: aws.String(name), Value: aws.String(value)})
		}
		queries = append(queries, cwtypes.MetricDataQuery{
			Id:    aws.String(id),
			Label: aws.String(metric.Label),
			MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{
					Namespace:  aws.String(metric.Namespace),
					MetricName: aws.String(metric.Name),
					Dimensions: dimensions,
				},
				Period: aws.Int32(period),
				Stat:   aws.String(metric.Stat),
			},
		})
	}

	points := map[string][]Point{}
	input := &cloudwatch.GetMetricDataInput{
		StartTime:         aws.Time(start),
		EndTime:           aws.Time(end),
		MetricDataQueries: queries,
		ScanBy:            cwtypes.ScanByTimestampAscending,
	}
	for {
		output, err := client.GetMetricData(ctx, input)
		if err != nil {
			return MetricsReport{}, fmt.Errorf("get metric data: %w", err)
		}
		for _, result := range output.MetricDataResults {
			id := aws.ToString(result.Id)
			for i := range result.Values {
				points[id] = append(points[id], Point{At: result.Timestamps[i], Value: result.Values[i]})
			}
		}
		if output.NextToken == nil {
			break
		}
		input.NextToken = output.NextToken
	}

	for id, metric := range byID {
		series := points[id]
		report.Metrics[metric.Label] = MetricResult{
			Namespace: metric.Namespace,
			Name:      metric.Name,
			Stat:      metric.Stat,
			Value:     reduce(metric.Stat, series),
			Points:    series,
		}
	}
	return report, nil
}

func reduce(stat string, series []Point) float64 {
	if len(series) == 0 {
		return 0
	}
	value := 0.0
	switch stat {
	case "Maximum":
		value = series[0].Value
		for _, p := range series {
			value = max(value, p.Value)
		}
	case "Average":
		for _, p := range series {
			value += p.Value
		}
		value /= float64(len(series))
	default:
		for _, p := range series {
			value += p.Value
		}
	}
	return value
}
