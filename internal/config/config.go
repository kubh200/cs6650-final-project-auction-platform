package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	Environment    string
	Port           int
	LogLevel       string
	StoreBackend   string
	EventBackend   string
	AWSRegion      string
	AuctionsTable  string
	EventsQueueURL string
}

func Load() (Config, error) {
	cfg := Config{
		Environment:    valueOrDefault("APP_ENV", "local"),
		LogLevel:       valueOrDefault("LOG_LEVEL", "info"),
		StoreBackend:   valueOrDefault("STORE_BACKEND", "memory"),
		EventBackend:   valueOrDefault("EVENT_BACKEND", "noop"),
		AWSRegion:      valueOrDefault("AWS_REGION", "us-west-2"),
		AuctionsTable:  os.Getenv("AUCTIONS_TABLE"),
		EventsQueueURL: os.Getenv("EVENTS_QUEUE_URL"),
	}

	port, err := strconv.Atoi(valueOrDefault("PORT", "8080"))
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("PORT must be an integer between 1 and 65535")
	}
	cfg.Port = port

	if cfg.StoreBackend != "memory" && cfg.StoreBackend != "dynamodb" {
		return Config{}, fmt.Errorf("STORE_BACKEND must be memory or dynamodb")
	}
	if cfg.EventBackend != "noop" && cfg.EventBackend != "sqs" {
		return Config{}, fmt.Errorf("EVENT_BACKEND must be noop or sqs")
	}
	if cfg.LogLevel != "debug" && cfg.LogLevel != "info" && cfg.LogLevel != "warn" && cfg.LogLevel != "error" {
		return Config{}, fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error")
	}
	if cfg.StoreBackend == "dynamodb" && cfg.AuctionsTable == "" {
		return Config{}, fmt.Errorf("AUCTIONS_TABLE is required for the dynamodb backend")
	}
	if cfg.EventBackend == "sqs" && cfg.EventsQueueURL == "" {
		return Config{}, fmt.Errorf("EVENTS_QUEUE_URL is required for the sqs backend")
	}
	return cfg, nil
}

func valueOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
