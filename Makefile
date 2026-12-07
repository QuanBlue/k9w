# k9w build, test and dev tasks. Run `make help` for the list.
SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help

# Tools run at pinned versions through `go run`; no global install needed.
# renovate: datasource=go depName=honnef.co/go/tools
STATICCHECK := go run honnef.co/go/tools/cmd/staticcheck@v0.8.2
# renovate: datasource=go depName=golang.org/x/vuln
GOVULNCHECK := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0

# Version metadata. The date comes from the commit (or SOURCE_DATE_EPOCH), never the wall clock.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
EPOCH   ?= $(or $(SOURCE_DATE_EPOCH),$(shell git log -1 --format=%ct 2>/dev/null),0)
DATE    ?= $(shell date -u -d @$(EPOCH) +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r $(EPOCH) +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

IMAGE          ?= k9w:dev
IMAGE_MAX_SIZE ?= 26214400

DEV_LISTEN       := 127.0.0.1:8080
DEV_EXTERNAL_URL := http://localhost:5173
# Extra serve flags for `make dev`. The shell is on for local development;
# `make dev DEV_FLAGS=` runs with every feature at its safe default.
DEV_FLAGS        ?= --feature-exec

.PHONY: help build web dev test cover test-go test-web lint lint-go lint-web size vuln e2e bench image icons kustomize clean dist cross

help: ## List targets
	@awk 'BEGIN{FS=":.*## "} /^[a-zA-Z_-]+:.*## /{printf "  %-10s %s\n",$$1,$$2}' $(MAKEFILE_LIST)

web: ## Install frontend deps (npm ci) and build web/dist
	cd web && npm ci && K9W_VERSION="$(VERSION)" npm run build

build: web ## Build the static binary with the frontend embedded: bin/k9w
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/k9w ./cmd/k9w
	@ls -l bin/k9w

dist: web ## Release archives of the k9w program (6 platforms) and SHA256SUMS in dist/
	VERSION="$(VERSION)" LDFLAGS="$(LDFLAGS)" EPOCH="$(EPOCH)" bash hack/dist.sh

cross: ## Check that k9w compiles for every release platform
	bash hack/dist.sh --check

dev: ## Run the Go server (dev mode) and Vite together; Ctrl-C stops both
	@test -d web/node_modules || (cd web && npm ci)
	@mkdir -p bin
	go build -o bin/k9w-dev ./cmd/k9w
	@pids=""; \
	trap 'kill $$pids 2>/dev/null || true; wait 2>/dev/null || true' INT TERM EXIT; \
	./bin/k9w-dev serve --dev-kubeconfig --listen $(DEV_LISTEN) --external-url $(DEV_EXTERNAL_URL) $(DEV_FLAGS) & pids="$$!"; \
	(cd web && exec npm run dev) & pids="$$pids $$!"; \
	echo "k9w dev: UI $(DEV_EXTERNAL_URL), API $(DEV_LISTEN)"; \
	wait -n $$pids || true

test: test-go test-web ## Run Go (race) and frontend tests

test-go:
	go test -race ./...

test-web:
	cd web && npm test

cover: ## Unit-test coverage: Go (coverage.out) and frontend (web/coverage)
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1
	cd web && npm run coverage

lint: lint-go lint-web ## gofmt check, go vet, staticcheck, tsc --noEmit

lint-go:
	@out="$$(gofmt -l $$(git ls-files '*.go'))"; \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	$(STATICCHECK) ./...

lint-web:
	cd web && npm run typecheck

size: ## Fail if the initial JS bundle exceeds 150 KB gzipped
	cd web && npm run size

vuln: ## govulncheck and npm audit (production deps)
	$(GOVULNCHECK) ./...
	cd web && npm audit --omit=dev

e2e: build ## Browser e2e against a kind cluster (E2E_KUBECONFIG); see hack/e2e/README.md
	bash hack/e2e/run.sh

bench: build ## Large-cluster benchmark on a kwok cluster (BENCH="small medium large"); see docs/benchmark.md
	bash hack/bench/bench.sh $(BENCH)

image: ## Build the container image (IMAGE=k9w:dev), check it is under 25 MB
	docker build \
		--build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg DATE=$(DATE) \
		-t $(IMAGE) .
	./hack/check-image-size.sh $(IMAGE) $(IMAGE_MAX_SIZE)

icons: ## Regenerate favicons from assets/logo.svg (needs ImageMagick)
	./hack/gen-icons.sh

kustomize: ## Generate deploy/kustomize/base/install.yaml from the Helm chart (M2)
	@test -f deploy/helm/k9w/Chart.yaml || { echo "error: deploy/helm/k9w/Chart.yaml not found; the chart arrives in M2" >&2; exit 1; }
	@command -v helm >/dev/null || { echo "error: helm not found" >&2; exit 1; }
	@# Blank lines dropped: Helm 3 and 4 differ only there.
	helm template k9w deploy/helm/k9w -n k9w -f deploy/kustomize/values.yaml | sed '/^$$/d' > deploy/kustomize/base/install.yaml.tmp
	mv deploy/kustomize/base/install.yaml.tmp deploy/kustomize/base/install.yaml

clean: ## Remove build output
	rm -rf bin dist coverage.out coverage.html
