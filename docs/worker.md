# SQS Audit Worker

`cmd/worker` consumes auction events from the SQS events queue and writes one
DynamoDB audit item per event. It is a separate ECS service from the API.

## Processing contract

For each message:

1. Decode the body as the event JSON in `docs/infra-contract.md` and validate
   it (`event_id`, `auction_id`, `timestamp`, a known `type`; `BidAccepted`
   also needs `bidder_id` and a positive `amount_cents`).
2. `PutItem` the audit item with
   `attribute_not_exists(PK) AND attribute_not_exists(SK)`.
3. Decide what to do with the message:

| Result | Meaning | Message |
| --- | --- | --- |
| `written` | first time this event is seen | deleted |
| `duplicate` | condition failed: already audited | deleted (idempotent no-op) |
| `invalid` | malformed or unknown event | **left** so the redrive policy moves it to the DLQ |
| `failed` | DynamoDB error or throttle after SDK retries | **left** so SQS redelivers it after the visibility timeout |

A message is deleted only after its audit item exists, so a crash at any point
causes a redelivery, never a lost audit record. A redelivery after a successful
write is a `duplicate`. That makes at-least-once delivery produce exactly one
audit record per event.

## Audit item

```text
PK            AUCTION#<auction_id>
SK            EVENT#<event_id>
event_id, event_type, auction_id
bidder_id, amount_cents      BidAccepted only
timestamp                    when the API committed the change (from the event)
recorded_at                  when the worker wrote the item
receive_count                SQS ApproximateReceiveCount of the writing delivery
```

`recorded_at - timestamp` is the audit freshness measured in E3.
`cmd/correctness-check` (E1) reads `event_id`, `event_type`, `auction_id`,
`bidder_id` and `amount_cents`.

## Configuration

| Variable | Default | Notes |
| --- | --- | --- |
| `AWS_REGION` | `us-west-2` | |
| `AUCTIONS_TABLE` | required | same table as the API |
| `EVENTS_QUEUE_URL` | required | |
| `WORKER_CONCURRENCY` | `4` | independent long-polling consumers per task (E3 varies this) |
| `WORKER_BATCH_SIZE` | `10` | `MaxNumberOfMessages` per receive (1-10) |
| `WORKER_WAIT_TIME_SECONDS` | `20` | long-poll duration (0-20) |
| `WORKER_VISIBILITY_TIMEOUT_SECONDS` | `0` | `0` uses the queue's default |
| `WORKER_STATS_INTERVAL` | `10s` | how often the counters are logged |
| `WORKER_FAULT_SKIP_DELETE_RATE` | `0` | **E4 only.** Fraction of successfully written first deliveries left undeleted to force a visibility-timeout redelivery. Keep `0` otherwise. |
| `LOG_LEVEL` | `info` | `debug` logs every message |

## Deployment notes (for Terraform)

- Image: `Dockerfile.worker` (`make docker-build-worker`), pushed to
  `worker_ecr_repository_url`. It runs as a non-root user and has no port or
  health check. ECS restarts the task if the process exits.
- Task role: `dynamodb:PutItem` on the table; `sqs:ReceiveMessage`,
  `sqs:DeleteMessage`, `sqs:ChangeMessageVisibility`,
  `sqs:GetQueueAttributes` on the events queue. These match
  `docs/infra-contract.md`.
- Queue: standard queue with a DLQ and a redrive policy. A visibility timeout
  of 30s and `maxReceiveCount` of 5 are reasonable defaults.
- Shutdown: on SIGTERM the worker stops starting new long polls, lets the
  current poll finish (up to 20s), and processes the messages it already
  received. Keep the ECS `stopTimeout` at the 30s default or higher. Abandoning
  an in-flight long poll instead would let SQS hand messages to a dead
  connection, where they would stay invisible for a full visibility timeout.

## Observability

Every `WORKER_STATS_INTERVAL` the worker logs one cumulative JSON line:

```json
{"msg":"worker stats","stats":{"received":190,"redeliveries":28,"written":101,
 "duplicates":83,"invalid":6,"write_errors":0,"throttled":0,"deleted":161,
 "delete_errors":0,"skipped_deletes":23,"receive_errors":0,
 "avg_write_latency_ms":0.77,"avg_duplicate_latency_ms":1.32,
 "written_capacity_units":101,"avg_freshness_ms":100.7,"max_freshness_ms":10038}}
```

CloudWatch Logs Insights query for the latest values per task:

```text
fields @timestamp, @logStream, stats.received, stats.written, stats.duplicates,
       stats.invalid, stats.throttled, stats.avg_freshness_ms
| filter msg = "worker stats"
| sort @timestamp desc
| limit 20
```

The counters are cumulative per task and reset when the task restarts. For a
run, take the difference between the last line before and the last line after.
