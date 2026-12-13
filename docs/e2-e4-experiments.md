# Experiments E2-E4

| | Question | Tool |
| --- | --- | --- |
| E2 | How do throughput and tail latency scale from 1 to 2 to 4 API tasks, and does the bottleneck shift to one hot DynamoDB item under contention? | `loadtest/locustfile.py`, `experiments/e2/` |
| E3 | How does worker concurrency affect SQS backlog, drain time, audit freshness, and DynamoDB throttling under a fixed burst? | `cmd/e3-runner` |
| E4 | Do duplicate and redelivered events still produce exactly one audit record, and what does idempotency cost? | `cmd/e4-runner` + worker fault injection |

`cmd/cw-metrics` collects the CloudWatch side (DynamoDB, ECS, SQS) for any
time window.

## Before any deployed run

- Complete the smoke test in `docs/integration-checklist.md`; E1 must pass.
- Record the git commit, image tags, the API task count, the worker task count
  and `WORKER_CONCURRENCY`.
- Export the Terraform outputs:

```bash
export BASE_URL="http://$(terraform -chdir=infra/terraform output -raw alb_dns_name)"
export AUCTIONS_TABLE=$(terraform -chdir=infra/terraform output -raw auctions_table_name)
export EVENTS_QUEUE_URL=$(terraform -chdir=infra/terraform output -raw events_queue_url)
export EVENTS_DLQ_URL=$(terraform -chdir=infra/terraform output -raw events_dlq_url)
export CLUSTER=$(terraform -chdir=infra/terraform output -raw ecs_cluster_name)
export API_SERVICE=$(terraform -chdir=infra/terraform output -raw api_service_name)
export WORKER_SERVICE=$(terraform -chdir=infra/terraform output -raw worker_service_name)
export AWS_REGION=us-west-2
```

- Run Locust from a machine close to the ALB, ideally an EC2 instance in the
  same region. A laptop's uplink can become the bottleneck before 4 API tasks
  do. If one Locust process reaches 100% CPU, use distributed mode (below).

## E2: throughput and latency scaling

Workloads (`loadtest/locustfile.py`):

- **low**: `LowContentionUser` bids on a random auction out of
  `AUCTION_COUNT` (default 1000). Almost every bid is accepted, so load
  spreads over many DynamoDB partitions.
- **high**: `HighContentionUser` sends every bid to one auction. Every write
  is a conditional update on the same item, and most bids lose the race
  (`409 bid_too_low`).

Bid amounts come from a microsecond clock, so they keep increasing without
coordination between users. A `409 bid_too_low` counts as a correct response,
not an error; the error rate counts only 5xx, timeouts and unexpected
responses. Accepted and rejected bids are tallied as `OUTCOME` rows.

Run the full matrix (1/2/4 tasks × low/high × 3 repetitions):

```bash
USERS=200 DURATION=3m REPS=3 make e2 BASE_URL=$BASE_URL
```

The script scales the API service with `aws ecs update-service`, waits for
it to become stable, runs each workload, and writes `results/e2/<timestamp>/`:

| File | Content |
| --- | --- |
| `runs.csv` | each run's name, workload, task count, repetition and UTC window |
| `<run>_stats.csv`, `<run>_stats_history.csv` | raw Locust output |
| `runs-summary.csv` | RPS, p50/p95/p99, error rate and accept ratio per run |
| `e2-summary.csv`, `e2-summary.md` | median (range) per workload and task count, plus scaling efficiency `T(n) / (n·T(1))` |
| `e2-throughput.png`, `e2-latency.png`, `e2-scaling-efficiency.png` | charts for the report |
| `metrics/<run>.json` | DynamoDB conditional failures and throttles, UpdateItem latency, API CPU |

Pick a `USERS` value that keeps 1 task busy without errors. Then keep it
fixed for every task count. Otherwise the scaling comparison is not fair.

What to look for: low contention should scale close to linearly until a
client, ALB or DynamoDB limit appears. High contention should flatten out:
adding API tasks adds conditional-check failures on the hot item, not
accepted bids, so the bottleneck moves from API CPU to one DynamoDB item.

Distributed Locust, if one process cannot generate enough load:

```bash
export RUN_ID=e2-manual-1   # must match on master and workers
locust -f loadtest/locustfile.py --master --headless -u 400 -r 100 -t 3m \
  --expect-workers 4 --csv results/e2/manual/low-4tasks-r1 --host $BASE_URL LowContentionUser
locust -f loadtest/locustfile.py --worker --master-host <master-ip>   # x4
```

## E3: worker concurrency and SQS backlog

Run the same fixed burst for each worker setting. Set `WORKER_CONCURRENCY`
on the worker task (Terraform variable), redeploy, and wait until the queue
is empty. Then run:

```bash
make e3 BASE_URL=$BASE_URL LABEL=concurrency-1
# redeploy with WORKER_CONCURRENCY=8
make e3 BASE_URL=$BASE_URL LABEL=concurrency-8
```

To include CloudWatch metrics in the summary, call the runner directly:

```bash
go run ./cmd/e3-runner -base-url $BASE_URL -label concurrency-8 \
  -clients 64 -bids 6400 -cloudwatch-wait 4m
```

The burst gives each client its own auction and bids 1, 2, 3, ... cents, so
every bid is accepted and the event count is exactly `-bids`. The runner
samples queue depth every second, waits until every event has an audit item
and the queue reads empty three samples in a row, and writes
`results/e3/<run>/`:

| Metric (`summary.json`) | Meaning |
| --- | --- |
| `peak_queue_visible`, `peak_queue_in_flight` | peak backlog (sampled every second) |
| `drain_time_after_burst_ms` | last audit write minus end of burst |
| `queue_empty_after_burst_ms` | first of three empty samples minus end of burst |
| `audit_freshness` | p50/p95/p99/max of `recorded_at - timestamp` |
| `cloudwatch.sqs_oldest_age_max_seconds` | SQS `ApproximateAgeOfOldestMessage` (1-minute resolution) |
| `cloudwatch.ddb_throttled_requests_putitem`, `ddb_write_throttle_events` | DynamoDB throttling caused by audit writes |
| `cloudwatch.ecs_worker_cpu` | worker CPU, which ties freshness to cost |

The maximum audit freshness is a per-event, higher-resolution stand-in for the
age of the oldest message. Repeat each setting at least three times and
report the median and range. Also try a burst large enough to cause a backlog
with 8 consumers.

Local result as a sanity check (not evidence): with 3,200 bids, 1 consumer
drained 8.8s after the burst with p95 freshness of 3.2s, while 4 consumers
drained in 1.0s with p95 of 1.2s.

## E4: duplicate handling

Three sources of duplicates, used together:

1. **Re-sent events**: the runner re-sends `-sample` already-audited events
   `-copies` (K) times each, byte-for-byte, straight to SQS.
2. **Forced visibility-timeout redelivery**: deploy the worker with
   `WORKER_FAULT_SKIP_DELETE_RATE=0.2`. It writes the audit item but skips
   the delete on 20% of first deliveries, as if it crashed between the write
   and the delete, so SQS redelivers those messages after the visibility
   timeout. Redeliveries are always deleted, so this cannot push good
   messages into the DLQ.
3. **Poison messages** (`-poison`): malformed events that the worker must
   leave alone, so they move to the DLQ after `maxReceiveCount` deliveries.

```bash
# worker deployed with WORKER_FAULT_SKIP_DELETE_RATE=0.2
go run ./cmd/e4-runner -base-url $BASE_URL -label k3-fault0.2 \
  -events 200 -sample 50 -copies 3 -poison 5 -fault-rate 0.2 -cloudwatch-wait 4m
```

The run passes when audit records equal unique events (none missing, none
unexpected, none duplicated), the queue drains, and the DLQ grows by exactly
the poison count. It writes `results/e4/<run>/e4-report.json`. Expect the
drain to take at least `maxReceiveCount × visibility timeout`, because the
poison messages need that long to reach the DLQ.

**Cost of idempotency.** Every delivery, duplicate or not, costs one
conditional `PutItem`, and DynamoDB charges a write unit even when the
condition fails. Report:

- From the worker's `worker stats` log line: `duplicates` and `redeliveries`,
  and `avg_duplicate_latency_ms` against `avg_write_latency_ms`.
- From CloudWatch: `ddb_conditional_check_failed` (it should be close to the
  duplicates handled), `ddb_consumed_wcu`, and `sqs_received` against
  `sqs_sent`. The difference is the redelivery overhead.

Without the conditional write, each of those duplicates would have been a
second audit record, which E1's checker would flag.

Set `WORKER_FAULT_SKIP_DELETE_RATE` back to `0` after E4.

## Running locally

Everything above also runs against local DynamoDB and SQS emulators. See
`local/README.md`. Local numbers only check that the tools work. They are not
experiment evidence.
