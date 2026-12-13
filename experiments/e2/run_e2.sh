#!/usr/bin/env bash
# E2: throughput and latency scaling with 1 / 2 / 4 API tasks under a
# low-contention and a high-contention workload. See docs/e2-e4-experiments.md.
#
# Required:  BASE_URL         ALB URL, e.g. http://<alb-dns-name>
# On AWS:    CLUSTER          ECS cluster name   (terraform output ecs_cluster_name)
#            API_SERVICE      API service name   (terraform output api_service_name)
# Optional:  TASKS="1 2 4"  WORKLOADS="low high"  REPS=3
#            USERS=200  SPAWN_RATE=100  DURATION=3m  AUCTION_COUNT=1000
#            SKIP_SCALE=1     do not change the ECS desired count (local runs)
#            SETTLE_SECONDS=45  wait after scaling for ALB target registration
set -euo pipefail
cd "$(dirname "$0")/../.."

: "${BASE_URL:?BASE_URL is required}"
TASKS="${TASKS:-1 2 4}"
WORKLOADS="${WORKLOADS:-low high}"
REPS="${REPS:-3}"
USERS="${USERS:-200}"
SPAWN_RATE="${SPAWN_RATE:-100}"
DURATION="${DURATION:-3m}"
SKIP_SCALE="${SKIP_SCALE:-0}"
SETTLE_SECONDS="${SETTLE_SECONDS:-45}"
export AUCTION_COUNT="${AUCTION_COUNT:-1000}"

OUT="${RESULTS_DIR:-results/e2}/$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$OUT"
RUNS="$OUT/runs.csv"
echo "run_name,workload,tasks,rep,users,duration,started_at,ended_at" > "$RUNS"
cat > "$OUT/manifest.txt" <<MANIFEST
git_commit=$(git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
base_url=$BASE_URL
tasks=$TASKS
workloads=$WORKLOADS
reps=$REPS
users=$USERS
spawn_rate=$SPAWN_RATE
duration=$DURATION
auction_count=$AUCTION_COUNT
MANIFEST

scale_api() {
  local count="$1"
  if [[ "$SKIP_SCALE" == "1" ]]; then
    echo "[e2] SKIP_SCALE=1: assuming $count API task(s) are already running"
    return
  fi
  : "${CLUSTER:?CLUSTER is required unless SKIP_SCALE=1}"
  : "${API_SERVICE:?API_SERVICE is required unless SKIP_SCALE=1}"
  echo "[e2] scaling $API_SERVICE to $count task(s)"
  aws ecs update-service --cluster "$CLUSTER" --service "$API_SERVICE" \
    --desired-count "$count" >/dev/null
  aws ecs wait services-stable --cluster "$CLUSTER" --services "$API_SERVICE"
  sleep "$SETTLE_SECONDS"
}

user_class() {
  case "$1" in
    low) echo LowContentionUser ;;
    high) echo HighContentionUser ;;
    *) echo "unknown workload $1" >&2; exit 1 ;;
  esac
}

for tasks in $TASKS; do
  scale_api "$tasks"
  for rep in $(seq 1 "$REPS"); do
    for workload in $WORKLOADS; do
      name="${workload}-${tasks}tasks-r${rep}"
      export RUN_ID="$(date -u +%Y%m%dT%H%M%S)-${name}"
      started="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
      echo "[e2] run $name"
      locust -f loadtest/locustfile.py --host "$BASE_URL" --headless \
        -u "$USERS" -r "$SPAWN_RATE" -t "$DURATION" --stop-timeout 10 \
        --csv "$OUT/$name" --only-summary --loglevel WARNING \
        "$(user_class "$workload")" || echo "[e2] locust exited nonzero for $name (failures recorded)"
      ended="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
      echo "$name,$workload,$tasks,$rep,$USERS,$DURATION,$started,$ended" >> "$RUNS"
    done
  done
done

echo "[e2] all runs finished; results in $OUT"
python3 experiments/e2/analyze_e2.py "$OUT"

if [[ "$SKIP_SCALE" != "1" && -n "${AUCTIONS_TABLE:-}" ]]; then
  echo "[e2] waiting 3 minutes for CloudWatch metrics to settle"
  sleep 180
  mkdir -p "$OUT/metrics"
  tail -n +2 "$RUNS" | while IFS=, read -r name _ _ _ _ _ started ended; do
    go run ./cmd/cw-metrics -start "$started" -end "$ended" \
      -table "$AUCTIONS_TABLE" -cluster "$CLUSTER" -api-service "$API_SERVICE" \
      -out "$OUT/metrics/$name.json"
  done
  python3 experiments/e2/analyze_e2.py "$OUT"
fi
