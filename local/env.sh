# Source this file to point the API, worker, and tools at the local stack:
#   source local/env.sh
# The keys are placeholders accepted by the local emulators, not real
# credentials. Do not source this file when targeting AWS.
export AWS_REGION=us-west-2
export AWS_ACCESS_KEY_ID=local
export AWS_SECRET_ACCESS_KEY=local
export AWS_ENDPOINT_URL_DYNAMODB=http://localhost:8000
export AWS_ENDPOINT_URL_SQS=http://localhost:9324
export AUCTIONS_TABLE=auctions-local
export EVENTS_QUEUE_URL=http://localhost:9324/000000000000/auction-events
export EVENTS_DLQ_URL=http://localhost:9324/000000000000/auction-events-dlq
export STORE_BACKEND=dynamodb
export EVENT_BACKEND=sqs
