package config

import "testing"

func setWorkerEnv(t *testing.T, values map[string]string) {
	t.Helper()
	for _, key := range []string{
		"APP_ENV", "LOG_LEVEL", "AWS_REGION", "AUCTIONS_TABLE", "EVENTS_QUEUE_URL",
		"WORKER_CONCURRENCY", "WORKER_BATCH_SIZE", "WORKER_WAIT_TIME_SECONDS",
		"WORKER_VISIBILITY_TIMEOUT_SECONDS", "WORKER_STATS_INTERVAL", "WORKER_FAULT_SKIP_DELETE_RATE",
	} {
		t.Setenv(key, values[key])
	}
}

func TestLoadWorkerDefaults(t *testing.T) {
	setWorkerEnv(t, map[string]string{"AUCTIONS_TABLE": "auctions", "EVENTS_QUEUE_URL": "https://sqs/q"})

	cfg, err := LoadWorker()
	if err != nil {
		t.Fatalf("LoadWorker() error = %v", err)
	}
	if cfg.Concurrency != 4 || cfg.BatchSize != 10 || cfg.WaitTimeSeconds != 20 ||
		cfg.VisibilityTimeoutSeconds != 0 || cfg.FaultSkipDeleteRate != 0 || cfg.StatsInterval.String() != "10s" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadWorkerRequiresResources(t *testing.T) {
	setWorkerEnv(t, map[string]string{"EVENTS_QUEUE_URL": "https://sqs/q"})
	if _, err := LoadWorker(); err == nil {
		t.Fatal("LoadWorker() succeeded without AUCTIONS_TABLE")
	}
	setWorkerEnv(t, map[string]string{"AUCTIONS_TABLE": "auctions"})
	if _, err := LoadWorker(); err == nil {
		t.Fatal("LoadWorker() succeeded without EVENTS_QUEUE_URL")
	}
}

func TestLoadWorkerRejectsOutOfRangeValues(t *testing.T) {
	for key, value := range map[string]string{
		"WORKER_CONCURRENCY":            "0",
		"WORKER_BATCH_SIZE":             "11",
		"WORKER_WAIT_TIME_SECONDS":      "21",
		"WORKER_STATS_INTERVAL":         "soon",
		"WORKER_FAULT_SKIP_DELETE_RATE": "1.5",
	} {
		setWorkerEnv(t, map[string]string{"AUCTIONS_TABLE": "auctions", "EVENTS_QUEUE_URL": "https://sqs/q", key: value})
		if _, err := LoadWorker(); err == nil {
			t.Fatalf("LoadWorker() accepted %s=%s", key, value)
		}
	}
}
