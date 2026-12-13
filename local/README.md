# Local DynamoDB + SQS

Runs the API, worker and experiment tools end to end without AWS, using
DynamoDB Local and ElasticMQ (an SQS-compatible server) in Docker.

```bash
make local-up                 # start emulators and create the table
source local/env.sh           # point the AWS SDK at the emulators

make run &                    # API on :8080 with STORE_BACKEND=dynamodb, EVENT_BACKEND=sqs
make run-worker &             # worker

make e1 BASE_URL=http://localhost:8080
make e1-check RESULTS_DIR=results/e1/<run-id>-contention

go run ./cmd/e3-runner -base-url http://localhost:8080 -label local -clients 32 -bids 3200
go run ./cmd/e4-runner -base-url http://localhost:8080 -label local -poison 2

make local-down
```

`env.sh` sets `AWS_ENDPOINT_URL_DYNAMODB` and `AWS_ENDPOINT_URL_SQS`, which the
AWS SDK reads automatically, plus placeholder credentials the emulators
accept. Do not source it when targeting AWS.

The local queue has a 10s visibility timeout and moves a message to
`auction-events-dlq` after 3 receives (`local/elasticmq.conf`), so E4
redeliveries and poison messages settle in about 30s. ElasticMQ's web UI is
at http://localhost:9325.

CloudWatch metrics (`-cloudwatch-wait`, `cmd/cw-metrics`) only exist on AWS.
