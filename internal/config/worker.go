package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// WorkerConfig configures the SQS audit worker. It is separate from the API
// Config because the worker always uses DynamoDB and SQS and has its own
// concurrency and fault-injection settings.
type WorkerConfig struct {
	Environment    string
	LogLevel       string
	AWSRegion      string
	AuctionsTable  string
	EventsQueueURL string

	// Concurrency is the number of independent long-polling consumers.
	Concurrency int
	// BatchSize is MaxNumberOfMessages per ReceiveMessage call (1-10).
	BatchSize int32
	// WaitTimeSeconds is the SQS long-poll duration (0-20).
	WaitTimeSeconds int32
	// VisibilityTimeoutSeconds overrides the queue default when > 0.
	VisibilityTimeoutSeconds int32
	// StatsInterval controls how often cumulative counters are logged.
	StatsInterval time.Duration

	// FaultSkipDeleteRate is for experiment E4 only. With this probability
	// the worker writes the audit item but does not delete a message on its
	// first delivery, forcing an SQS visibility-timeout redelivery.
	FaultSkipDeleteRate float64
}

func LoadWorker() (WorkerConfig, error) {
	cfg := WorkerConfig{
		Environment:    valueOrDefault("APP_ENV", "local"),
		LogLevel:       valueOrDefault("LOG_LEVEL", "info"),
		AWSRegion:      valueOrDefault("AWS_REGION", "us-west-2"),
		AuctionsTable:  os.Getenv("AUCTIONS_TABLE"),
		EventsQueueURL: os.Getenv("EVENTS_QUEUE_URL"),
	}
	if cfg.LogLevel != "debug" && cfg.LogLevel != "info" && cfg.LogLevel != "warn" && cfg.LogLevel != "error" {
		return WorkerConfig{}, fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error")
	}
	if cfg.AuctionsTable == "" {
		return WorkerConfig{}, fmt.Errorf("AUCTIONS_TABLE is required")
	}
	if cfg.EventsQueueURL == "" {
		return WorkerConfig{}, fmt.Errorf("EVENTS_QUEUE_URL is required")
	}

	concurrency, err := intInRange("WORKER_CONCURRENCY", 4, 1, 256)
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg.Concurrency = concurrency

	batch, err := intInRange("WORKER_BATCH_SIZE", 10, 1, 10)
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg.BatchSize = int32(batch)

	wait, err := intInRange("WORKER_WAIT_TIME_SECONDS", 20, 0, 20)
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg.WaitTimeSeconds = int32(wait)

	visibility, err := intInRange("WORKER_VISIBILITY_TIMEOUT_SECONDS", 0, 0, 43200)
	if err != nil {
		return WorkerConfig{}, err
	}
	cfg.VisibilityTimeoutSeconds = int32(visibility)

	interval, err := time.ParseDuration(valueOrDefault("WORKER_STATS_INTERVAL", "10s"))
	if err != nil || interval <= 0 {
		return WorkerConfig{}, fmt.Errorf("WORKER_STATS_INTERVAL must be a positive duration such as 10s")
	}
	cfg.StatsInterval = interval

	rate, err := strconv.ParseFloat(valueOrDefault("WORKER_FAULT_SKIP_DELETE_RATE", "0"), 64)
	if err != nil || rate < 0 || rate > 1 {
		return WorkerConfig{}, fmt.Errorf("WORKER_FAULT_SKIP_DELETE_RATE must be between 0 and 1")
	}
	cfg.FaultSkipDeleteRate = rate

	return cfg, nil
}

func intInRange(key string, fallback, low, high int) (int, error) {
	value, err := strconv.Atoi(valueOrDefault(key, strconv.Itoa(fallback)))
	if err != nil || value < low || value > high {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", key, low, high)
	}
	return value, nil
}
