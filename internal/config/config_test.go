package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	for _, key := range []string{
		"APP_ENV", "PORT", "LOG_LEVEL", "STORE_BACKEND", "EVENT_BACKEND",
		"AWS_REGION", "AUCTIONS_TABLE", "EVENTS_QUEUE_URL",
	} {
		t.Setenv(key, "")
	}

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Port != 8080 || cfg.StoreBackend != "memory" || cfg.EventBackend != "noop" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadRequiresAWSResourceNames(t *testing.T) {
	t.Setenv("STORE_BACKEND", "dynamodb")
	t.Setenv("AUCTIONS_TABLE", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() succeeded without AUCTIONS_TABLE")
	}

	t.Setenv("STORE_BACKEND", "memory")
	t.Setenv("EVENT_BACKEND", "sqs")
	t.Setenv("EVENTS_QUEUE_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("Load() succeeded without EVENTS_QUEUE_URL")
	}
}
