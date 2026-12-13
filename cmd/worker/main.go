// Command worker consumes auction events from SQS and writes one idempotent
// DynamoDB audit item per event. See internal/worker for the semantics.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/config"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/worker"
)

func main() {
	cfg, err := config.LoadWorker()
	if err != nil {
		slog.New(slog.NewJSONHandler(os.Stdout, nil)).Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	logger := newLogger(cfg.LogLevel)

	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
	if err != nil {
		logger.Error("load AWS configuration", "error", err)
		os.Exit(1)
	}

	w := worker.New(
		awssqs.NewFromConfig(awsCfg),
		awsdynamodb.NewFromConfig(awsCfg),
		worker.Options{
			QueueURL:                 cfg.EventsQueueURL,
			TableName:                cfg.AuctionsTable,
			Concurrency:              cfg.Concurrency,
			BatchSize:                cfg.BatchSize,
			WaitTimeSeconds:          cfg.WaitTimeSeconds,
			VisibilityTimeoutSeconds: cfg.VisibilityTimeoutSeconds,
			StatsInterval:            cfg.StatsInterval,
			FaultSkipDeleteRate:      cfg.FaultSkipDeleteRate,
		},
		logger.With("environment", cfg.Environment),
	)

	// ECS sends SIGTERM before stopping a task. Cancelling ctx stops new
	// receives; messages already received are finished before exit.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	w.Run(ctx)
}

func newLogger(levelName string) *slog.Logger {
	level := slog.LevelInfo
	switch levelName {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
}
