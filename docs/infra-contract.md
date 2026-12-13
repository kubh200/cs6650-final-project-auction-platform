# API and Infrastructure Contract

This document is the handoff boundary between application code and Terraform.
Names may be parameterized, but the runtime behavior must remain stable.

## Container contract

| Item | Contract |
| --- | --- |
| Container port | `8080` by default; configurable with `PORT` |
| Bind address | All interfaces (`:8080`), not localhost only |
| ALB health check | `GET /health`, expected `200` |
| Logs | Structured JSON to stdout/stderr |
| Shutdown | Handle SIGTERM with a 10-second graceful shutdown |
| State | No durable state on the ECS task filesystem |
| Credentials | ECS task role only; never static AWS keys |

## Runtime environment variables

| Variable | Required | Example | Source |
| --- | --- | --- | --- |
| `APP_ENV` | Yes | `dev` | ECS task definition |
| `PORT` | Yes | `8080` | ECS task definition |
| `LOG_LEVEL` | Yes | `info` | ECS task definition |
| `AWS_REGION` | Yes | `us-west-2` | ECS/AWS runtime |
| `STORE_BACKEND` | Yes | `dynamodb` | ECS task definition |
| `AUCTIONS_TABLE` | With DynamoDB | `auction-dev` | Terraform output |
| `EVENT_BACKEND` | Yes | `sqs` | ECS task definition |
| `EVENTS_QUEUE_URL` | With SQS | queue URL | Terraform output |

The API implements all four values. ECS deployment must use `dynamodb` and
`sqs`; `memory` and `noop` are for local development only.

## DynamoDB item contract

One table uses string partition and sort keys:

```text
PK = AUCTION#<auction_id>
SK = META
```

The auction item stores:

```text
auction_id
seller_id
status
current_price_cents
current_winner_id
min_increment_cents
next_minimum_bid_cents
end_time_epoch_ms
version
created_at
updated_at
```

Audit/deduplication item:

```text
PK = AUCTION#<auction_id>
SK = EVENT#<event_id>
event_id
event_type
auction_id
bidder_id (when applicable)
amount_cents (when applicable)
timestamp
recorded_at (worker write time; used for E3 audit freshness)
receive_count (SQS receive count of the delivery that wrote it)
```

The worker writes an audit item with:

```text
attribute_not_exists(PK) AND attribute_not_exists(SK)
```

A duplicate SQS delivery that fails this condition is acknowledged as an
idempotent no-op.

## Atomic bid contract

Do not use `current_price + min_increment <= :bid` in a DynamoDB condition;
condition expressions do not support that attribute arithmetic. Store
`next_minimum_bid_cents` and perform one `UpdateItem`.

Conceptual condition:

```text
attribute_exists(PK)
AND #status = :open
AND next_minimum_bid_cents <= :amount
AND end_time_epoch_ms > :now
AND min_increment_cents <= :remaining_int64
```

Conceptual update:

```text
SET current_price_cents = :amount,
    current_winner_id = :bidder,
    next_minimum_bid_cents = :amount + min_increment_cents,
    version = version + :one,
    updated_at = :now
```

Update-expression arithmetic is supported and reads `min_increment_cents` from
the item state before the update, so the API does not need a separate read. The
last condition prevents the calculated next minimum from exceeding the API's
signed 64-bit cents representation. The increment is immutable after auction
creation. Use
`ReturnValuesOnConditionCheckFailure=ALL_OLD` so a rejected request can be
mapped to a stable API error without a second read.

## Atomic close contract

First attempt one conditional update with `#status = :open`. If it succeeds,
return the new state and publish one `AuctionClosed` event. If the condition
fails, use the returned old item:

- missing item: `404`
- already closed: return final state with `200`, publish no event

## SQS event contract

```json
{
  "event_id": "opaque-unique-id",
  "type": "BidAccepted",
  "auction_id": "auction-123",
  "bidder_id": "bidder-42",
  "amount_cents": 1500,
  "timestamp": "2026-12-12T18:01:00Z"
}
```

`type` is `BidAccepted` or `AuctionClosed`. Use an SQS standard queue, a DLQ,
long polling, and a redrive policy. The worker deletes a message only after the
audit item is written or identified as a duplicate.

## Known write/publish gap

The first implementation updates DynamoDB and then sends to SQS. A process
crash between those operations can lose an audit event. This is an explicitly
documented project limitation. Do not add distributed transactions or a complex
outbox during the baseline phase. A future version can write an outbox item in
a DynamoDB transaction and deliver it through DynamoDB Streams.

## IAM boundary

Keep the ECS execution role separate from application task roles.

API task role:

```text
dynamodb:GetItem
dynamodb:PutItem
dynamodb:UpdateItem
sqs:SendMessage
```

Worker task role:

```text
dynamodb:PutItem
sqs:ReceiveMessage
sqs:DeleteMessage
sqs:ChangeMessageVisibility
sqs:GetQueueAttributes
```

Policies should reference the specific table and queue ARNs, not `*`.

## Required Terraform outputs

```text
alb_dns_name
api_ecr_repository_url
worker_ecr_repository_url
ecs_cluster_name
api_service_name
worker_service_name
auctions_table_name
events_queue_url
events_dlq_url
```

These outputs are the supported interface for deployment scripts and tests.
