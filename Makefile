SHELL := /bin/sh
GO ?= go
export PATH := /usr/local/go/bin:$(PATH)
export GOTOOLCHAIN := local

ARM ?= starter
CAND ?=

ifeq ($(ARM),candidate)
EVAL_ARGS := -repo "$(CURDIR)" -arm candidate -cand "$(CAND)"
else
EVAL_ARGS := -repo "$(CURDIR)" -arm "$(ARM)"
endif

.PHONY: build test gen bench eval fmt clean

build:
	cd environment && $(GO) build ./...

test:
	cd environment && $(GO) vet ./... && $(GO) test ./... -count=1

gen:
	cd environment && $(GO) run ./cmd/genregistry -seeds ../bench/seeds.json -out ../bench/instances

bench: gen
	cd environment && $(GO) run ./cmd/benchrun -out ../bench/bench-current.json ../bench/instances/sat-*.json ../bench/instances/unsat-*.json

# ARM=starter       -> functional tests pass, performance gate fails (expected, exit 1)
# ARM=reference     -> full reference solution, exit 0 when everything passes
# ARM=candidate CAND=/path/to/solution.patch -> candidate patch against the starter
eval:
	cd tools/eval && $(GO) run . $(EVAL_ARGS)

fmt:
	cd environment && gofmt -l internal/solve cmd internal/registry internal/verify

clean:
	rm -rf .eval bench/instances bench/bench-current.json
