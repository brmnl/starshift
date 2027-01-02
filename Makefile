# Checks and builds of starshift. CONTRIBUTING.md, section "Checks", lists
# what "make check" runs.

# golangci-lint is the released binary of this version, verified against the
# checksums in tools/golangci-lint-checksums.txt. To change the version,
# change it here and replace that file with the checksums of the new release.
GOLANGCI_LINT_VERSION := 2.16.0

GOLANGCI_LINT_ARCHIVE := golangci-lint-$(GOLANGCI_LINT_VERSION)-$(shell go env GOOS)-$(shell go env GOARCH)
GOLANGCI_LINT         := bin/golangci-lint-$(GOLANGCI_LINT_VERSION)

# cosign, with which the image pipeline of the ingress signs and verifies the
# image and the release pipeline signs and verifies checksums.txt (DST-004),
# is the released binary of this version for Linux, verified against
# the checksums in tools/cosign-checksums.txt, which are those of the
# checksum file of the release. To change the version, change it here and
# replace that file with the lines of the new release.
COSIGN_VERSION := 3.1.7

COSIGN_FILE := cosign-$(shell go env GOOS)-$(shell go env GOARCH)
COSIGN      := bin/cosign-$(COSIGN_VERSION)

# nFPM, with which "release dist" builds the .deb and .rpm packages of a
# release (DST-013, DST-042), is the released binary of this version for
# Linux on amd64 or arm64, verified against the checksums in
# tools/nfpm-checksums.txt, which are those of the checksum file of the
# release. To change the version, change it here and replace that file with
# the lines of the Linux archives of the new release.
NFPM_VERSION := 2.49.2

NFPM_ARCH    := $(patsubst amd64,x86_64,$(shell go env GOARCH))
NFPM_ARCHIVE := nfpm_$(NFPM_VERSION)_Linux_$(NFPM_ARCH).tar.gz
NFPM         := bin/nfpm-$(NFPM_VERSION)

# The other tools are pinned in tools/go.mod and run through "go tool".
TOOL := go tool -modfile=tools/go.mod

# Time for each fuzz test of "make fuzz".
FUZZTIME ?= 30s

# The Go modules that hold code: the command-line tool at the root, and in
# caddy/ the switch module for Caddy with the program of the ingress image.
# Each is checked alone, with the linter configuration of its own folder. No
# workspace file joins them: a requirement of Caddy must never choose the
# version of a dependency of the command-line tool.
MODULES := . caddy

# The local name of the image that "make ingress-image" builds.
INGRESS_IMAGE ?= starshift-ingress:local

# The platforms of the operator machine (docs/spec/17-distribution-and-
# compatibility.md, DST-020), in the terms of Go.
PLATFORMS := linux/amd64 linux/arm64 darwin/arm64

# The parts of "make check" other than the unit tests. CI runs them in the
# job "check", and the unit tests in the jobs "test" and "test-long", which
# run at the same time on each architecture.
CHECK_STATIC := fmt-check lint vuln modules speccheck cross

.PHONY: check check-static
check: $(CHECK_STATIC) test

check-static: $(CHECK_STATIC)

.PHONY: fmt-check
fmt-check: $(GOLANGCI_LINT)
	@set -e; for module in $(MODULES); do \
		echo "golangci-lint fmt --diff, in $$module"; \
		(cd $$module && $(CURDIR)/$(GOLANGCI_LINT) fmt --diff); \
	done

.PHONY: lint
lint: $(GOLANGCI_LINT)
	@set -e; for module in $(MODULES); do \
		echo "golangci-lint run, in $$module"; \
		(cd $$module && $(CURDIR)/$(GOLANGCI_LINT) run); \
	done

# A package may take up to 20 minutes, above the default limit of go test:
# the scenarios of internal/operation come close to that limit on a loaded
# machine.
TEST_FLAGS := -race -timeout 20m

# The packages of the module at the root whose unit tests take longest.
# "make test" runs every package of both modules; CI runs the same tests in
# two jobs: "make test-long" runs these packages, and "make test-rest" every
# other package of both modules.
TEST_LONG := ./internal/operation

.PHONY: test test-long test-rest
test:
	@set -e; for module in $(MODULES); do \
		echo "go -C $$module test $(TEST_FLAGS) ./..."; \
		go -C $$module test $(TEST_FLAGS) ./...; \
	done

test-long:
	go test $(TEST_FLAGS) $(TEST_LONG)

test-rest: PACKAGES = $(filter-out $(shell go list $(TEST_LONG)),$(shell go list ./...))
test-rest:
	@echo "go test $(TEST_FLAGS), every package of the module at the root except $(TEST_LONG)"
	@go test $(TEST_FLAGS) $(or $(PACKAGES),$(error no package found))
	@set -e; for module in $(filter-out .,$(MODULES)); do \
		echo "go -C $$module test $(TEST_FLAGS) ./..."; \
		go -C $$module test $(TEST_FLAGS) ./...; \
	done

.PHONY: vuln
vuln:
	@echo "govulncheck ./..."
	@$(TOOL) govulncheck ./...
	@echo "vulncheck -module caddy -accepted caddy/vulnerabilities-accepted.txt"
	@go run ./internal/tools/vulncheck -module caddy -accepted caddy/vulnerabilities-accepted.txt

.PHONY: modules
modules:
	@set -e; for module in $(MODULES) tools; do \
		echo "go -C $$module mod tidy -diff"; \
		go -C $$module mod tidy -diff; \
		echo "go -C $$module mod verify"; \
		go -C $$module mod verify; \
		echo "sumcheck -module $$module"; \
		go run ./internal/tools/sumcheck -module $$module; \
	done

.PHONY: speccheck
speccheck:
	go run ./internal/tools/speccheck

.PHONY: fmt
fmt: $(GOLANGCI_LINT)
	@set -e; for module in $(MODULES); do \
		(cd $$module && $(CURDIR)/$(GOLANGCI_LINT) fmt); \
	done

.PHONY: build
build:
	CGO_ENABLED=0 go build -trimpath -o bin/starshift ./cmd/starshift

# The program builds for every platform of PLATFORMS, and the packages
# with their tests, also those with the build tag "integration", compile
# for macOS, which "go vet" shows. The unit tests run on macOS in the job
# "macos" of CI.
.PHONY: cross
cross:
	@set -e; for platform in $(PLATFORMS); do \
		echo "go build for $$platform"; \
		CGO_ENABLED=0 GOOS=$${platform%/*} GOARCH=$${platform#*/} go build -trimpath -o /dev/null ./cmd/starshift; \
	done
	@echo "go vet for darwin/arm64, with and without the build tag integration"
	@GOOS=darwin GOARCH=arm64 go vet ./...
	@GOOS=darwin GOARCH=arm64 go vet -tags integration ./...
	@echo "go vet of the host suite for darwin/arm64"
	@GOOS=darwin GOARCH=arm64 go vet -tags integration,hostsuite ./internal/hostsuite

# The image of the ingress for the architecture of this machine, under a
# local name. Nothing is published. The measurement of the traffic switch
# with the mechanism "module" runs against this image. Needs Docker.
.PHONY: ingress-image
ingress-image:
	docker build --tag $(INGRESS_IMAGE) caddy

# The integration test of the ingress at the level of the command: it
# builds the image of the ingress and deploys a web application through it
# to test servers. The essential integration run builds no image and skips
# the test. Needs Docker.
.PHONY: integration-ingress
integration-ingress: ingress-image
	STARSHIFT_INGRESS_IMAGE=$(INGRESS_IMAGE) go test -race -tags integration -count=1 -timeout 30m -run '^TestIntegrationIngress$$' -v ./internal/cli

# Needs Docker.
.PHONY: integration
integration:
	go test -race -tags integration ./...

# The packages whose integration tests take long. "make integration" runs
# them, "make integration-essential" does not.
INTEGRATION_LONG := ./internal/script

# The integration tests of every package that holds a test file with the
# build tag "integration", except the packages of INTEGRATION_LONG: the tests
# that these files declare. The other tests of the packages need no Docker and
# run with "make test". Three groups run side by side: every second test of
# internal/cli, the others of that package, and the remaining packages. The
# tests of internal/cli cannot run in parallel in one process, because a test
# makes its project the working directory. No result is taken from the test
# cache. A package may take up to 15 minutes in its group, above the default
# limit of go test, because a loaded machine slows the tests down. CI runs
# this target on every pull request. Needs Docker.
INTEGRATION_GROUPS := integration-cli-odd integration-cli-even integration-others
.PHONY: integration-essential $(INTEGRATION_GROUPS)
integration-essential:
	@$(MAKE) --no-print-directory -j 3 $(INTEGRATION_GROUPS)

integration_files = $(shell grep -rl --include='*_test.go' '^//go:build .*integration' $(1))
integration_tests = $(shell sed -nE 's/^func (Test[A-Za-z0-9_]+)\(.*\*testing\.T\).*/\1/p' $(1) | sort -u $(2) | paste -sd '|' -)
integration_run = go test -race -tags integration -count=1 -timeout 15m -run '^($(or $(1),$(error no integration test found)))$$' $(2)

integration-cli-odd:
	$(call integration_run,$(call integration_tests,$(call integration_files,internal/cli),| sed -n 'p;n'),./internal/cli)

integration-cli-even:
	$(call integration_run,$(call integration_tests,$(call integration_files,internal/cli),| sed -n 'n;p'),./internal/cli)

integration-others: FILES = $(filter-out internal/cli/% $(patsubst ./%,%/%,$(INTEGRATION_LONG)),$(call integration_files,cmd internal))
integration-others:
	$(call integration_run,$(call integration_tests,$(FILES)),$(sort $(patsubst %/,./%,$(dir $(FILES)))))

# The integration tests of the packages of INTEGRATION_LONG. The nightly
# workflow runs this target. Needs Docker.
.PHONY: integration-long
integration-long:
	go test -race -tags integration -count=1 -timeout 40m $(INTEGRATION_LONG)

# The container suite (DST-019): the integration tests on test servers with
# the userspace of each Tier 1 distribution. DISTRIBUTION is debian-13,
# ubuntu-24.04 or ubuntu-26.04, ENGINE is minimum or newest, and NETWORK is
# ipv4, ipv6 (IPv6 only) or dual-stack; each can be "all", which is the
# default. The platforms run one after the other, and on each up to
# SUITE_PARALLEL tests run side by side. SUITE_LOGS names an existing folder
# for the output of each test. A test that is skipped fails the suite. Needs
# Docker and builds the image of the ingress.
DISTRIBUTION   ?= all
ENGINE         ?= all
NETWORK        ?= all
SUITE_PARALLEL ?= 3
SUITE_LOGS     ?=
.PHONY: container-suite
container-suite: ingress-image
	STARSHIFT_INGRESS_IMAGE="$(INGRESS_IMAGE)" go run ./internal/tools/containersuite -distribution "$(DISTRIBUTION)" -engine "$(ENGINE)" -network "$(NETWORK)" -parallel "$(SUITE_PARALLEL)" -logs "$(SUITE_LOGS)"

# The host suite (DST-019). It DESTROYS the Docker Engine of its server,
# which is a hosted runner or a disposable virtual machine, never a machine
# in use, and it refuses to start unless STARSHIFT_HOST_SUITE_DISPOSABLE is
# "yes". CONTRIBUTING.md, section "Checks", states how the server is
# prepared. .github/workflows/host-suite.yml runs this target.
.PHONY: host-suite
host-suite:
	go test -race -tags integration,hostsuite -count=1 -timeout 40m -run '^TestHostSuite$$' -v ./internal/hostsuite

# The complete matrix of interruptions: every kind of interruption at every
# step boundary, for the procedures of a server and for the operations across
# servers. The nightly workflow runs this target; "make check" runs a sample.
.PHONY: interruptions-full
interruptions-full:
	go test -race -count=1 -timeout 170m ./internal/deploy ./internal/operation -full

# Runs every fuzz test of every module for FUZZTIME.
.PHONY: fuzz
fuzz:
	@set -e; \
	for module in $(MODULES); do \
		for package in $$(go -C $$module list ./...); do \
			for name in $$(go -C $$module test -list '^Fuzz' "$$package" | grep '^Fuzz' || true); do \
				echo "fuzz $$package $$name"; \
				go -C $$module test -run '^$$' -fuzz "^$$name\$$" -fuzztime $(FUZZTIME) "$$package"; \
			done; \
		done; \
	done

# Fuzzes the configuration loader for the time that SEC-032 demands before a
# release: 1 hour of processor time. Four workers that run for 20 minutes use
# up to 80 minutes of it on a machine with at least four free processors.
LOADER_FUZZTIME ?= 20m
.PHONY: fuzz-loader
fuzz-loader:
	go test -run '^$$' -fuzz '^FuzzDecode$$' -parallel 4 -fuzztime $(LOADER_FUZZTIME) ./internal/config

# Static check of the workflow files. It uses shellcheck where it is installed.
.PHONY: workflows
workflows:
	$(TOOL) actionlint

.PHONY: tools
tools: $(GOLANGCI_LINT)

# cosign for the image pipeline of the ingress and the release pipeline, as
# bin/cosign. The job "verify" of .github/workflows/release.yml takes the
# binary of each platform of DST-001 from the same release, checked against
# the same file.
.PHONY: cosign
cosign: $(COSIGN)

$(COSIGN): tools/cosign-checksums.txt
	rm -rf bin/.download-cosign
	mkdir -p bin/.download-cosign
	curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
		--output bin/.download-cosign/$(COSIGN_FILE) \
		https://github.com/sigstore/cosign/releases/download/v$(COSIGN_VERSION)/$(COSIGN_FILE)
	cd bin/.download-cosign && sha256sum --check --strict --ignore-missing ../../tools/cosign-checksums.txt
	chmod 0755 bin/.download-cosign/$(COSIGN_FILE)
	mv bin/.download-cosign/$(COSIGN_FILE) $@
	rm -rf bin/.download-cosign
	ln -sf $(notdir $@) bin/cosign

# nFPM for the release pipeline, as bin/nfpm. It runs on Linux only.
.PHONY: nfpm
nfpm: $(NFPM)

$(NFPM): tools/nfpm-checksums.txt
	rm -rf bin/.download-nfpm
	mkdir -p bin/.download-nfpm
	curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
		--output bin/.download-nfpm/$(NFPM_ARCHIVE) \
		https://github.com/goreleaser/nfpm/releases/download/v$(NFPM_VERSION)/$(NFPM_ARCHIVE)
	cd bin/.download-nfpm && sha256sum --check --strict --ignore-missing ../../tools/nfpm-checksums.txt
	tar -xzf bin/.download-nfpm/$(NFPM_ARCHIVE) -C bin/.download-nfpm nfpm
	mv bin/.download-nfpm/nfpm $@
	touch $@
	rm -rf bin/.download-nfpm
	ln -sf $(notdir $@) bin/nfpm

$(GOLANGCI_LINT): tools/golangci-lint-checksums.txt
	rm -rf bin/.download
	mkdir -p bin/.download
	curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
		--output bin/.download/$(GOLANGCI_LINT_ARCHIVE).tar.gz \
		https://github.com/golangci/golangci-lint/releases/download/v$(GOLANGCI_LINT_VERSION)/$(GOLANGCI_LINT_ARCHIVE).tar.gz
	cd bin/.download && sha256sum --check --strict --ignore-missing ../../tools/golangci-lint-checksums.txt
	tar -xzf bin/.download/$(GOLANGCI_LINT_ARCHIVE).tar.gz -C bin/.download $(GOLANGCI_LINT_ARCHIVE)/golangci-lint
	mv bin/.download/$(GOLANGCI_LINT_ARCHIVE)/golangci-lint $@
	touch $@
	rm -rf bin/.download
	ln -sf $(notdir $@) bin/golangci-lint

.PHONY: clean
clean:
	rm -rf bin
