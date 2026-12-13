# CS 6650 Distributed Auction Platform

A small distributed auction backend designed to demonstrate correctness under
concurrent bidding, horizontal API scaling, asynchronous event processing, and
failure recovery on AWS.

## Current baseline

The repository currently contains:

- the four proposed HTTP endpoints and `GET /health`
- a concurrency-safe in-memory store for local development and tests
- a production DynamoDB adapter using atomic conditional writes
- an API-side SQS event publisher
- correctness tests for concurrent bids and bid/close behavior
- E1 contention/close-race runner and a three-source correctness checker
- a Docker image for the API
- API, infrastructure, integration, deployment, and teardown contracts

The default local configuration uses the in-memory store and no-op publisher.
The final ECS task must set `STORE_BACKEND=dynamodb` and `EVENT_BACKEND=sqs`.
The SQS worker is a separate binary (`cmd/worker`, image `Dockerfile.worker`).
It writes one idempotent audit item per event; see `docs/worker.md`.

Experiments E2-E5 (scaling, worker backlog, duplicate handling, task recovery) use the Locust
workloads in `loadtest/` and the runners in `cmd/e3-runner`, `cmd/e4-runner`
`cmd/e5-runner`, and `experiments/e2/`; see `docs/e2-e4-experiments.md` and
`docs/e5-experiment.md`. To run everything
against local DynamoDB and SQS emulators, see `local/README.md`.

## Submission materials

- [Experiments evidence index](submission/experiments/README.md)
- [Five-page experiments report](submission/experiments/experiment-report.pdf)
- [Per-run raw evidence](submission/experiments/raw)
- [Compact result summaries](submission/experiments/summaries)
- [Report charts](submission/experiments/charts)

The formal AWS evidence contains 51 recorded trials across E1, E1b, and E2-E5. Each experimental
configuration has three independent repetitions; the evidence index identifies
the request logs, correctness reports, queue samples, ECS/ALB timelines, and
CloudWatch exports used by the report.

## Run locally

Requirements: Go 1.24 or newer.

```bash
make test
make run
```

The API listens on `0.0.0.0:8080` by default.

```bash
curl http://localhost:8080/health
```

Create an auction:

```bash
curl -X POST http://localhost:8080/auctions \
  -H 'Content-Type: application/json' \
  -d '{
    "auction_id": "demo-auction",
    "seller_id": "seller-1",
    "starting_price_cents": 1000,
    "min_increment_cents": 100,
    "end_time": "2027-01-01T00:00:00Z"
  }'
```

Submit a bid:

```bash
curl -X POST http://localhost:8080/auctions/demo-auction/bids \
  -H 'Content-Type: application/json' \
  -d '{"bidder_id":"bidder-1","amount_cents":1200}'
```

## Project documents

- [API contract](docs/api-contract.md)
- [Infrastructure contract](docs/infra-contract.md)
- [Integration checklist](docs/integration-checklist.md)
- [E1 experiment guide](docs/e1-experiment.md)
- [E1b retry-policy experiment](docs/e1b-retry-experiment.md)
- [E5 failure-recovery experiment](docs/e5-experiment.md)
- [Deployment runbook](docs/runbooks/deploy.md)
- [Teardown runbook](docs/runbooks/teardown.md)

## Development boundary

`internal/httpapi` depends only on the interfaces in `internal/store`. Runtime
configuration selects memory/DynamoDB and no-op/SQS without changing handlers.
