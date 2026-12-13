#!/usr/bin/env bash
set -euo pipefail

: "${BASE_URL:?BASE_URL is required}"
: "${AUCTIONS_TABLE:?AUCTIONS_TABLE is required}"

AWS_REGION="${AWS_REGION:-us-west-2}"
CLIENTS="${CLIENTS:-200}"
REPETITIONS="${REPETITIONS:-3}"
MAX_ATTEMPTS="${MAX_ATTEMPTS:-5}"
BACKOFF_BASE="${BACKOFF_BASE:-10ms}"
BACKOFF_CAP="${BACKOFF_CAP:-200ms}"
SEED="${SEED:-6650}"
RESULTS_ROOT="${RESULTS_ROOT:-results/e1b}"
RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)"
OUTPUT_DIR="${RESULTS_ROOT}/${RUN_ID}"

go run ./cmd/e1b-runner \
  -base-url "${BASE_URL}" \
  -table "${AUCTIONS_TABLE}" \
  -region "${AWS_REGION}" \
  -clients "${CLIENTS}" \
  -repetitions "${REPETITIONS}" \
  -max-attempts "${MAX_ATTEMPTS}" \
  -backoff-base "${BACKOFF_BASE}" \
  -backoff-cap "${BACKOFF_CAP}" \
  -seed "${SEED}" \
  -results-dir "${OUTPUT_DIR}"

python3 experiments/e1b/analyze_e1b.py "${OUTPUT_DIR}"
echo "E1B_COMPLETE=${OUTPUT_DIR}"
