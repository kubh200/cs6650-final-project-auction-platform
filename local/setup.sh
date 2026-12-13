#!/usr/bin/env bash
# Starts the local DynamoDB/SQS emulators and creates the auctions table.
set -euo pipefail
cd "$(dirname "$0")"
source ./env.sh

docker compose up -d

for _ in $(seq 1 30); do
  if aws dynamodb list-tables --endpoint-url "$AWS_ENDPOINT_URL_DYNAMODB" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

if ! aws dynamodb describe-table --table-name "$AUCTIONS_TABLE" \
  --endpoint-url "$AWS_ENDPOINT_URL_DYNAMODB" >/dev/null 2>&1; then
  aws dynamodb create-table \
    --table-name "$AUCTIONS_TABLE" \
    --attribute-definitions AttributeName=PK,AttributeType=S AttributeName=SK,AttributeType=S \
    --key-schema AttributeName=PK,KeyType=HASH AttributeName=SK,KeyType=RANGE \
    --billing-mode PAY_PER_REQUEST \
    --endpoint-url "$AWS_ENDPOINT_URL_DYNAMODB" >/dev/null
fi

echo "Local stack ready: table=$AUCTIONS_TABLE queue=$EVENTS_QUEUE_URL"
