.PHONY: fmt test run build integration e1 e1-check e1b docker-build \
	run-worker build-worker docker-build-worker local-up local-down e2 e3 e4 e5

fmt:
	gofmt -w $$(find cmd internal -name '*.go')

test:
	go test ./...

run:
	go run ./cmd/api

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/api ./cmd/api

run-worker:
	go run ./cmd/worker

build-worker:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/worker ./cmd/worker

integration:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	BASE_URL=$(BASE_URL) go run ./cmd/integration-check

e1:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	go run ./cmd/e1-runner -base-url $(BASE_URL) -scenario $(or $(SCENARIO),contention)

e1-check:
	@test -n "$(RESULTS_DIR)" || (echo "RESULTS_DIR is required" && exit 1)
	go run ./cmd/correctness-check -results-dir $(RESULTS_DIR)

e1b:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	@test -n "$(AUCTIONS_TABLE)" || (echo "AUCTIONS_TABLE is required" && exit 1)
	BASE_URL=$(BASE_URL) AUCTIONS_TABLE=$(AUCTIONS_TABLE) ./experiments/e1b/run_e1b.sh

docker-build:
	docker build -t auction-api:local .

docker-build-worker:
	docker build -f Dockerfile.worker -t auction-worker:local .

# Local DynamoDB + SQS emulators (see local/README.md).
local-up:
	./local/setup.sh

local-down:
	docker compose -f local/docker-compose.yml down

# Experiments E2-E4 (see docs/e2-e4-experiments.md).
e2:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	BASE_URL=$(BASE_URL) ./experiments/e2/run_e2.sh

e3:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	go run ./cmd/e3-runner -base-url $(BASE_URL) -label $(or $(LABEL),unlabeled)

e4:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	go run ./cmd/e4-runner -base-url $(BASE_URL)

e5:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	@test -n "$(TARGET_GROUP_ARN)" || (echo "TARGET_GROUP_ARN is required" && exit 1)
	@test -n "$(ALB_ARN)" || (echo "ALB_ARN is required" && exit 1)
	GIT_COMMIT=$$(git rev-parse HEAD) go run ./cmd/e5-runner \
		-base-url $(BASE_URL) \
		-target-group-arn $(TARGET_GROUP_ARN) \
		-load-balancer-arn $(ALB_ARN) \
		-label $(or $(LABEL),failure-recovery)
