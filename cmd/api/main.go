package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/config"
	eventsqs "github.com/kubh200/cs6650-final-project-auction-platform/internal/events/sqs"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/httpapi"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/store"
	storeddb "github.com/kubh200/cs6650-final-project-auction-platform/internal/store/dynamodb"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/store/memory"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}
	logger := newLogger(cfg.LogLevel)

	var awsCfg aws.Config
	if cfg.StoreBackend == "dynamodb" || cfg.EventBackend == "sqs" {
		awsCfg, err = awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.AWSRegion))
		if err != nil {
			logger.Error("load AWS configuration", "error", err)
			os.Exit(1)
		}
	}

	var persistence store.Store
	switch cfg.StoreBackend {
	case "memory":
		persistence = memory.New()
	case "dynamodb":
		persistence = storeddb.New(awsdynamodb.NewFromConfig(awsCfg), cfg.AuctionsTable)
	}

	var publisher store.EventPublisher
	switch cfg.EventBackend {
	case "noop":
		publisher = store.NoopPublisher{}
	case "sqs":
		publisher = eventsqs.NewPublisher(awssqs.NewFromConfig(awsCfg), cfg.EventsQueueURL)
	}

	api := httpapi.New(persistence, publisher, logger)
	server := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	shutdownSignal, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		<-shutdownSignal.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownContext); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
		}
	}()

	logger.Info("API listening",
		"port", cfg.Port,
		"environment", cfg.Environment,
		"store_backend", cfg.StoreBackend,
		"event_backend", cfg.EventBackend,
	)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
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
