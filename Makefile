.PHONY: help build compile clean clean-cache deps fmt lint vet vet_all docker ldflags ensure_golangci-lint check_dirty add_test_tag build_release ensure_network test_setup test_shard_prepare test_shards_check test_shards_junit test_integration test_integration_full test_integration_ci test_integration_single licenses upgrade-deps helm-lint helm-test helm-docs docs release suggest-version-ai
.DEFAULT: help
.DEFAULT_GOAL := help
.DELETE_ON_ERROR:

export CGO_ENABLED=0
export GO111MODULE=on

LDFLAGS    := -w -s
BIN        := kosli
GO_VERSION := $(shell awk '/^go /{print $$2}' go.mod)
VET_PLATFORMS ?= linux darwin windows

GIT_COMMIT = $(shell git rev-parse HEAD)
GIT_SHA    = $(shell git rev-parse --short HEAD)
GIT_TAG    = $(shell git describe --tags --abbrev=0 --exact-match 2>/dev/null)
GIT_DIRTY  = $(shell test -n "`git status --porcelain`" && echo "dirty" || echo "clean")

# Pinned in tools/go.mod, outside the CLI's dependency graph.
GOTESTSUM  = go tool -modfile=tools/go.mod gotestsum

# Fake CI env vars so that tests don't emit "Repo information will not be reported" warnings.
# These are only used when running tests locally (real CI already sets them).
FAKE_CI_ENV = GITHUB_RUN_NUMBER=1 GITHUB_SERVER_URL=https://github.com GITHUB_REPOSITORY=kosli-dev/cli GITHUB_REPOSITORY_ID=123456

# VERSION is the version the binary reports. Unset, we fall back to the tag at
# HEAD so a local `make build` in a checked-out release still reports it; passed
# on the command line it wins outright, which is how CI stamps the version it
# resolved for the build (#1133). Only a command-line assignment counts, so an
# ambient VERSION cannot stamp a release: `origin` yields multi-word strings
# ("command line", "environment override"), so filter-out, not filter.
ifneq ($(filter-out command line override,$(origin VERSION)),)
	BINARY_VERSION = $(GIT_TAG)
else
	BINARY_VERSION = $(VERSION)
endif

# Only set Version if we have one; otherwise the binary keeps its "dev" default
ifneq ($(BINARY_VERSION),)
	LDFLAGS += -X github.com/kosli-dev/cli/internal/version.version=${BINARY_VERSION}
endif

# With a version, report it alone; without one, "dev" plus the short sha.
VERSION_METADATA = $(GIT_SHA)
ifneq ($(BINARY_VERSION),)
	VERSION_METADATA =
endif

LDFLAGS += -X github.com/kosli-dev/cli/internal/version.metadata=${VERSION_METADATA}
LDFLAGS += -X github.com/kosli-dev/cli/internal/version.gitCommit=${GIT_COMMIT}
LDFLAGS += -X github.com/kosli-dev/cli/internal/version.gitTreeState=${GIT_DIRTY}
LDFLAGS += -extldflags "-static"

help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n\nTargets:\n"} \
	  /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-21s\033[0m %s\n", $$1, $$2 } \
	  /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

ldflags: ## Print ldflags
	@echo $(LDFLAGS)

fmt: ## Reformat package sources
# Mirrors the gofmt rewrite rule in .golangci.yml so fmt can fix what lint rejects.
# gofmt is used directly because golangci-lint is not available everywhere `make build` runs.
	@gofmt -l -w -r 'interface{} -> any' $$(go list -f '{{.Dir}}' ./...)

ensure_golangci-lint:
	@if command -v brew >/dev/null 2>&1; then \
		if brew ls --versions golangci-lint >/dev/null 2>&1; then \
			HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade golangci-lint; \
		else \
			HOMEBREW_NO_AUTO_UPDATE=1 brew install golangci-lint; \
		fi; \
	elif command -v golangci-lint >/dev/null 2>&1; then \
		echo "Homebrew not found; using the golangci-lint already on PATH."; \
	else \
		echo "golangci-lint not found, and Homebrew is unavailable to install it."; \
		echo "Install a build that matches this repo's Go version with:"; \
		echo "  GOTOOLCHAIN=go$(GO_VERSION) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest"; \
		exit 1; \
	fi

lint: deps vet ensure_golangci-lint ## Run linting
	@golangci-lint run --color always -v ./...

vet: fmt ## Run Go vet
	@go vet ./...

vet_all: ## Run Go vet for each of VET_PLATFORMS (default: linux darwin windows)
	@status=0; for goos in $(VET_PLATFORMS); do \
		echo "go vet GOOS=$$goos"; \
		GOOS=$$goos go vet ./... || status=1; \
	done; exit $$status

deps: ## Install depdendencies. Runs `go get` internally.
	@GOFLAGS="" go mod download
	@GOFLAGS="" go mod tidy

build: deps vet ## Tidy modules, format, vet and build the binary
# A sub-make, not a prerequisite, so `make -j` cannot compile while deps and vet rewrite files.
	@$(MAKE) --no-print-directory compile

compile: ## Build the binary only (the Docker image build uses this)
	@go build -o $(BIN) -ldflags '$(LDFLAGS)' ./cmd/kosli/

check_dirty:
	@git diff-index --quiet HEAD --  || echo "Cannot test release with dirty git repo"
	@git diff-index --quiet HEAD --

add_test_tag:
	@git tag -d v0.0.99 2> /dev/null || true
	@git tag v0.0.99

build_release: check_dirty add_test_tag
	rm -rf dist/
	goreleaser release --skip=publish,changelog --verbose
	bash scripts/npm-publish.sh 0.0.99 --dry-run
	@git checkout -- npm/ 2> /dev/null || true
	@git tag -d v0.0.99 2> /dev/null || true

clean: ## Clean build artefacts
	rm -rf $(BIN) dist/

clean-cache: ## Clean Golang mod cache
	go clean -modcache

ensure_network:
	docker network inspect cli_net > /dev/null || docker network create --driver bridge cli_net

clear_local_image_ref:
	rm /tmp/server-image.txt

test_setup:
# cat and exit if error
	@test -f /tmp/server-image.txt || ./hack/get-server-image.sh /tmp/server-image.txt
	export KOSLI_SERVER_IMAGE=$$(cat /tmp/server-image.txt) && ./bin/reset-or-start-server.sh

test_setup_restart_server:
# cat and exit if error
	@test -f /tmp/server-image.txt || ./hack/get-server-image.sh /tmp/server-image.txt
	export KOSLI_SERVER_IMAGE=$$(cat /tmp/server-image.txt) && ./bin/reset-or-start-server.sh force

setup_test_to_use_local_image:
	@echo merkely-test > /tmp/server-image.txt
	@KOSLI_SERVER_IMAGE=merkely-test docker compose down -v
	@echo "Run make build in the server repo you want to use"
	@echo "Then run make test_integration"
	@echo "To look at the logs from local kosli server run: make follow_integration_test_server"

setup_test_to_use_staging_server_image:
	@rm -f /tmp/server-image.txt
	@KOSLI_SERVER_IMAGE=placeholder docker compose down -v
	@echo "Now run make test_integration"
	@echo "To look at the logs from kosli server run: make follow_integration_test_server"

test_integration: deps vet ensure_network test_setup ## Run tests except the too slow ones
	@[ -e ~/.kosli.yml ] && mv ~/.kosli.yml ~/.kosli-renamed.yml || true
	@export KOSLI_TESTS=true $(FAKE_CI_ENV) && $(GOTESTSUM) -- --short -p=8 -coverprofile=cover.out ./...
	@go tool cover -func=cover.out | grep total:
	@go tool cover -html=cover.out
	@[ -e ~/.kosli-renamed.yml ] && mv ~/.kosli-renamed.yml ~/.kosli.yml || true


test_integration_full: deps vet ensure_network test_setup ## Run all tests
	@[ -e ~/.kosli.yml ] && mv ~/.kosli.yml ~/.kosli-renamed.yml || true
	@mkdir -p junit-test-results
	@export KOSLI_TESTS=true $(FAKE_CI_ENV) && $(GOTESTSUM) --junitfile junit-test-results/junit.xml -- -p=8 -coverprofile=cover.out ./...
	@go tool cover -func=cover.out
	@[ -e ~/.kosli-renamed.yml ] && mv ~/.kosli-renamed.yml ~/.kosli.yml || true


# CI splits the tests into shards, a job for each. cmd/kosli's tests take most of
# the time, and cannot run in parallel in one process: each command they run sets
# the package variable global. SHARD is a share of them, such as 1/4, or
# "packages" for every other package.
SHARD_DIR = test-shard
ifeq ($(SHARD),packages)
SHARD_ARGS = $$(go list ./... | grep -v '/cmd/kosli$$')
else
SHARD_ARGS = -run "$$(cat $(SHARD_DIR)/pattern)" ./cmd/kosli
endif

# Compiles the shard's tests. The packages shard compiles and lists every test, for
# test_shards_check.
test_shard_prepare:
	@rm -rf $(SHARD_DIR) && mkdir $(SHARD_DIR)
ifeq ($(SHARD),packages)
	@./hack/list-tests.sh ./... > $(SHARD_DIR)/tests.tsv
else
	@./hack/list-tests.sh ./cmd/kosli > $(SHARD_DIR)/kosli-tests.tsv
	@cut -f 2 $(SHARD_DIR)/kosli-tests.tsv | ./hack/test-shard-pattern.sh "$(SHARD)" > $(SHARD_DIR)/pattern
endif

# For CI only: it leaves ~/.kosli.yml in place and needs GNU make 4 for
# --output-sync. The Lint job checks go.mod, formatting and vet, so deps and
# vet are left out, and the tests compile while the server starts.
test_integration_ci: ensure_network
	@$(MAKE) --no-print-directory -j2 --output-sync=target test_setup test_shard_prepare
# -count=1: the restored build cache also holds test results, and Go cannot see
# that the server image or an external API changed, so it would replay them.
# results.json holds no test output, which can have a secret in it: CI publishes
# the file, and masks secrets only in logs.
	@export KOSLI_TESTS=true $(FAKE_CI_ENV) && $(GOTESTSUM) --jsonfile-timing-events $(SHARD_DIR)/results.json -- -count=1 -p=8 -coverprofile=$(SHARD_DIR)/cover.out $(SHARD_ARGS)

# SHARDS_DIR has the test-shard directory of every shard.
SHARDS_DIR = test-shards

test_shards_check: ## Check that the CI shards ran every test once
	@./hack/check-every-test-ran.sh $(SHARDS_DIR)/*/tests.tsv $(SHARDS_DIR)/*/results.json

# Succeeds when a test failed too: the failure is in the file, and failed its shard.
# The file, which is attached to the Kosli attestation, names a failed test but not
# why it failed: that is only in its shard's log, as results.json has no output.
test_shards_junit: ## Combine the results of the CI shards into one JUnit file
	@mkdir -p junit-test-results
	@$(GOTESTSUM) --junitfile junit-test-results/junit.xml --raw-command -- cat $(SHARDS_DIR)/*/results.json

test_integration_restart_server: test_setup_restart_server
	@[ -e ~/.kosli.yml ] && mv ~/.kosli.yml ~/.kosli-renamed.yml || true
	@export KOSLI_TESTS=true $(FAKE_CI_ENV) && $(GOTESTSUM) -- --short -p=8 -coverprofile=cover.out ./...
	@go tool cover -html=cover.out
	@[ -e ~/.kosli-renamed.yml ] && mv ~/.kosli-renamed.yml ~/.kosli.yml || true

test_integration_single: test_setup
	@export KOSLI_TESTS=true $(FAKE_CI_ENV) && $(GOTESTSUM) -- -p=1 ./... -run "${TARGET}"

# -count=1 on both: a replayed result would never reach the real service.
test_contract_aws: ## Run AWS contract tests against real AWS (requires AWS creds)
	@echo "Running AWS contract tests against real AWS..."
	@echo "Requires AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY to be set"
	@$(GOTESTSUM) -- -v -count=1 -p=1 -run "LambdaContract_RealAWS|S3Contract_RealAWS|AWSTestSuite/TestGetLambdaPackageData|AWSTestSuite/TestGetEcsReports|AWSTestSuite/TestGetS3Data" ./internal/aws/

test_contract_github: ## Run GitHub contract tests against real GitHub API (requires KOSLI_GITHUB_TOKEN)
	@echo "Running GitHub contract tests against real GitHub API..."
	@echo "Requires KOSLI_GITHUB_TOKEN to be set"
	@$(GOTESTSUM) -- -v -count=1 -p=1 -run "GitHubContract_RealGitHub" ./internal/github/

test_contract: test_contract_aws test_contract_github ## Run all contract tests against real external services


logs_integration_test_server:
	@docker logs cli_kosli_server ${CONTAINER} 2>&1

follow_integration_test_server:
	@docker logs cli_kosli_server -f ${CONTAINER} 2>&1

enter_integration_test_server:
	@docker exec -it --workdir / cli_kosli_server bash

# The image never reads git tags itself, so pass the tag at HEAD in.
docker: ## Build CLI Docker image
	@docker build -t kosli-cli --build-arg VERSION="$(GIT_TAG)" .

licenses: ## Update licenses
	@rm -rf licenses || true
	@go install github.com/google/go-licenses@latest
	@go-licenses save ./... --save_path="licenses/" || true
	$(eval DATA := $(shell go-licenses csv ./...))
	@echo $(DATA) | tr " " "\n" > licenses/licenses.csv

upgrade-deps: ## Update Go dependencies
	@go get -u ./...

helm-lint: ## Lint Helm chart
	@cd charts/k8s-reporter && helm lint . \
		--set reporterConfig.kosliOrg=placeholder \
		--set 'reporterConfig.environments[0].name=placeholder'

helm-test: ## Test Helm chart rendering (requires helm and yq)
	@./scripts/test-helm-chart.sh

helm-docs: helm-lint ## Update Helm docs
	@cd charts/k8s-reporter &&  docker run --rm --volume "$(PWD):/helm-docs" jnorwood/helm-docs:latest --template-files README.md.gotmpl,_templates.gotmpl --output-file README.md

docs: build ## Generate CLI reference docs (use CMD="attest snyk" for one command)
	@mkdir -p client_reference
	@./kosli docs --dir client_reference $(CMD)
	@echo "Docs written to client_reference/"

# Suggest next semver and changelog using Claude.
# Writes changelog to dist/release_notes.md, used as the annotated tag's body.
# Requires: jq, curl, op (1Password CLI). API key from 1Password via op.
# Usage: make suggest-version-ai [BASE_REF=v1.2.3]
suggest-version-ai: ## Suggest next version using AI
	@command -v jq >/dev/null 2>&1 || (echo "Install jq (e.g. brew install jq)" && exit 1)
	@command -v curl >/dev/null 2>&1 || (echo "Install curl (e.g. brew install curl)" && exit 1)
	@bin/suggest-version-ai.sh $(BASE_REF) -o dist/release_notes.md

# Release: without tag → suggest version + changelog, then interactive edit & confirm, then tag and push.
# With tag → escape hatch: create annotated tag (body = dist/release_notes.md if present), push. No AI, no prompt.
# Release notes are carried in the tag message so GitHub Actions can pass them to GoReleaser.
release: ## Cut a new release and push next tag
	@current=$$(git branch --show-current 2>/dev/null || git rev-parse --abbrev-ref HEAD); \
	if [ "$$current" != "main" ]; then echo "ERROR: release must be run from main branch (current: $$current)"; exit 1; fi; \
	if [ -z "$(tag)" ]; then \
	  command -v jq >/dev/null 2>&1 || (echo "Install jq (e.g. brew install jq)" && exit 1); \
	  command -v curl >/dev/null 2>&1 || (echo "Install curl (e.g. brew install curl)" && exit 1); \
	  bin/suggest-version-ai.sh -o dist/release_notes.md; \
	  if [ ! -f dist/suggested_version ]; then \
	    echo "Suggestion failed or no previous tag. Use: make release tag=vX.Y.Z"; exit 1; \
	  fi; \
	  bin/release-interactive.sh; \
	else \
	  git remote update; \
	  git status -uno | grep --silent "Your branch is up to date" || (echo "ERROR: your branch is NOT up to date with remote" && exit 1); \
	  ([ -f dist/release_notes.md ] && git tag -a $(tag) --cleanup=verbatim -F dist/release_notes.md) || git tag -a $(tag) -m"$(tag)"; \
	  git push origin $(tag); \
	fi
