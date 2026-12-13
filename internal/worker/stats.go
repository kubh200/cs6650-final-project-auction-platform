package worker

import "sync/atomic"

// Stats holds cumulative counters. They are logged periodically as
// "worker stats" so experiments E3 and E4 can read them from CloudWatch Logs.
type Stats struct {
	received       atomic.Int64
	redeliveries   atomic.Int64
	written        atomic.Int64
	duplicates     atomic.Int64
	invalid        atomic.Int64
	writeErrors    atomic.Int64
	throttled      atomic.Int64
	deleted        atomic.Int64
	deleteErrors   atomic.Int64
	skippedDeletes atomic.Int64
	receiveErrors  atomic.Int64

	writeLatencyMicros     atomic.Int64
	duplicateLatencyMicros atomic.Int64
	writtenCapacityMilli   atomic.Int64
	freshnessSumMillis     atomic.Int64
	freshnessMaxMillis     atomic.Int64
}

// Snapshot is a point-in-time copy of Stats with derived averages.
type Snapshot struct {
	Received       int64 `json:"received"`
	Redeliveries   int64 `json:"redeliveries"`
	Written        int64 `json:"written"`
	Duplicates     int64 `json:"duplicates"`
	Invalid        int64 `json:"invalid"`
	WriteErrors    int64 `json:"write_errors"`
	Throttled      int64 `json:"throttled"`
	Deleted        int64 `json:"deleted"`
	DeleteErrors   int64 `json:"delete_errors"`
	SkippedDeletes int64 `json:"skipped_deletes"`
	ReceiveErrors  int64 `json:"receive_errors"`

	AvgWriteLatencyMS     float64 `json:"avg_write_latency_ms"`
	AvgDuplicateLatencyMS float64 `json:"avg_duplicate_latency_ms"`
	WrittenCapacityUnits  float64 `json:"written_capacity_units"`
	AvgFreshnessMS        float64 `json:"avg_freshness_ms"`
	MaxFreshnessMS        int64   `json:"max_freshness_ms"`
}

func (s *Stats) Snapshot() Snapshot {
	snap := Snapshot{
		Received:             s.received.Load(),
		Redeliveries:         s.redeliveries.Load(),
		Written:              s.written.Load(),
		Duplicates:           s.duplicates.Load(),
		Invalid:              s.invalid.Load(),
		WriteErrors:          s.writeErrors.Load(),
		Throttled:            s.throttled.Load(),
		Deleted:              s.deleted.Load(),
		DeleteErrors:         s.deleteErrors.Load(),
		SkippedDeletes:       s.skippedDeletes.Load(),
		ReceiveErrors:        s.receiveErrors.Load(),
		WrittenCapacityUnits: float64(s.writtenCapacityMilli.Load()) / 1000,
		MaxFreshnessMS:       s.freshnessMaxMillis.Load(),
	}
	if snap.Written > 0 {
		snap.AvgWriteLatencyMS = float64(s.writeLatencyMicros.Load()) / 1000 / float64(snap.Written)
		snap.AvgFreshnessMS = float64(s.freshnessSumMillis.Load()) / float64(snap.Written)
	}
	if snap.Duplicates > 0 {
		snap.AvgDuplicateLatencyMS = float64(s.duplicateLatencyMicros.Load()) / 1000 / float64(snap.Duplicates)
	}
	return snap
}

func (s *Stats) recordMaxFreshness(millis int64) {
	for {
		current := s.freshnessMaxMillis.Load()
		if millis <= current || s.freshnessMaxMillis.CompareAndSwap(current, millis) {
			return
		}
	}
}
