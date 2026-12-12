# E1 Bid Correctness Experiment

E1 provides evidence for atomic bid decisions under contention and for the
bid/close race. It records client-observed results and reconciles them against
the strongly consistent final auction and worker audit records.

## Preconditions

- API tasks use `STORE_BACKEND=dynamodb` and `EVENT_BACKEND=sqs`.
- At least two API tasks are healthy behind the ALB.
- The SQS worker writes audit items using the schema in
  `docs/infra-contract.md`. The checker accepts both the generalized
  `EVENT#<event_id>` prefix and the proposal's `BID#<event_id>` prefix; it
  reconciles by the stored `event_id`.
- AWS credentials can query the Auctions table.
- Client and API clocks use normal system time synchronization.

## Contention run

```bash
go run ./cmd/e1-runner \
  -base-url "http://<alb-dns-name>" \
  -scenario contention \
  -clients 200 \
  -bids-per-client 5 \
  -results-dir results/e1
```

The runner creates one auction, submits unique bid amounts in randomized order,
closes the auction, submits ten post-close probes, and writes:

```text
results/e1/<run-id>-contention/
├── manifest.json
└── client-operations.jsonl
```

## Close-race run

```bash
go run ./cmd/e1-runner \
  -base-url "http://<alb-dns-name>" \
  -scenario close-race \
  -close-delay 20ms \
  -clients 200 \
  -bids-per-client 5 \
  -results-dir results/e1
```

The close request races the active bid workload. A bid may succeed only with a
committed version lower than the close version. Completion time is not used to
infer commit order because an earlier commit can finish its HTTP response later.

## Three-source correctness check

After the SQS queue drains, run:

```bash
AWS_REGION=us-west-2 \
AUCTIONS_TABLE=<table-name> \
go run ./cmd/correctness-check \
  -results-dir results/e1/<run-id>-<scenario> \
  -audit-timeout 60s
```

The checker verifies:

1. Accepted bid prices strictly increase when ordered by returned auction
   version.
2. Every accepted response contains an event ID.
3. Final price and winner equal the last committed accepted bid.
4. Every accepted bid version is lower than the close version.
5. All post-close probes return `409 auction_closed`.
6. Every accepted bid/close event has exactly one matching audit item.
7. No unexpected audit item exists for that auction.

The checker writes `correctness-report.json` into the run directory and exits
nonzero on any mismatch. A missing audit event therefore exposes the documented
DynamoDB-to-SQS crash gap rather than hiding it.

For local development without a worker or DynamoDB audit records:

```bash
go run ./cmd/correctness-check \
  -results-dir results/e1/<run-id>-<scenario> \
  -skip-audit
```

Do not use `-skip-audit` for final experiment evidence.

## Required repetitions

Run each workload at least three times. Keep the raw JSONL logs, correctness
reports, Locust CSVs (if Locust is run in parallel), and relevant CloudWatch
screenshots. Report median and range rather than selecting only the best run.
