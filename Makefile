.PHONY: fmt test run build integration e1 e1-check docker-build

fmt:
	gofmt -w $$(find cmd internal -name '*.go')

test:
	go test ./...

run:
	go run ./cmd/api

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -o bin/api ./cmd/api

integration:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	BASE_URL=$(BASE_URL) go run ./cmd/integration-check

e1:
	@test -n "$(BASE_URL)" || (echo "BASE_URL is required" && exit 1)
	go run ./cmd/e1-runner -base-url $(BASE_URL) -scenario $(or $(SCENARIO),contention)

e1-check:
	@test -n "$(RESULTS_DIR)" || (echo "RESULTS_DIR is required" && exit 1)
	go run ./cmd/correctness-check -results-dir $(RESULTS_DIR)

docker-build:
	docker build -t auction-api:local .
