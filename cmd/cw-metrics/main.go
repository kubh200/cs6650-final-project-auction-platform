// Command cw-metrics fetches the CloudWatch metrics used by experiments
// E2-E4 for one time window and writes them as JSON.
//
// CloudWatch publishes most of these metrics at one-minute resolution with a
// delay of a few minutes, so run it at least 3 minutes after the window ends.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/experiment"
)

func main() {
	start := flag.String("start", "", "window start, RFC 3339 (required)")
	end := flag.String("end", "", "window end, RFC 3339 (required)")
	region := flag.String("region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	period := flag.Int("period", 60, "CloudWatch period in seconds")
	out := flag.String("out", "", "output JSON file (default: stdout)")
	targets := experiment.MetricTargets{}
	flag.StringVar(&targets.Table, "table", os.Getenv("AUCTIONS_TABLE"), "DynamoDB table name")
	flag.StringVar(&targets.Cluster, "cluster", os.Getenv("CLUSTER"), "ECS cluster name")
	flag.StringVar(&targets.APIService, "api-service", os.Getenv("API_SERVICE"), "ECS API service name")
	flag.StringVar(&targets.WorkerService, "worker-service", os.Getenv("WORKER_SERVICE"), "ECS worker service name")
	flag.StringVar(&targets.QueueURL, "queue-url", os.Getenv("EVENTS_QUEUE_URL"), "events queue URL")
	flag.StringVar(&targets.DLQURL, "dlq-url", os.Getenv("EVENTS_DLQ_URL"), "dead-letter queue URL")
	flag.Parse()

	startTime, err := time.Parse(time.RFC3339, *start)
	if err != nil {
		fatalf("-start must be RFC 3339: %v", err)
	}
	endTime, err := time.Parse(time.RFC3339, *end)
	if err != nil {
		fatalf("-end must be RFC 3339: %v", err)
	}

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(*region))
	if err != nil {
		fatalf("load AWS configuration: %v", err)
	}
	report, err := experiment.CollectMetrics(context.Background(), cloudwatch.NewFromConfig(cfg),
		experiment.StandardMetrics(targets), startTime, endTime, int32(*period))
	if err != nil {
		fatalf("%v", err)
	}

	if *out != "" {
		if err := evaluation.WriteJSON(*out, report); err != nil {
			fatalf("write %s: %v", *out, err)
		}
		labels := make([]string, 0, len(report.Metrics))
		for label := range report.Metrics {
			labels = append(labels, label)
		}
		sort.Strings(labels)
		for _, label := range labels {
			fmt.Printf("%-36s %12.2f\n", label, report.Metrics[label].Value)
		}
		return
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(report)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "cw-metrics: "+format+"\n", args...)
	os.Exit(1)
}
