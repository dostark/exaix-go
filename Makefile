# Shared Go gates for exaix-go. The pre-commit hook and CI both call this file.
GO ?= go
# TARGETS are the release targets that make ci builds. make check builds BUILD_TARGETS only.
TARGETS := linux/amd64 linux/arm64 darwin/arm64 windows/amd64
BUILD_TARGETS ?= linux/amd64
# RACE=1 runs the tests with the race detector. make ci sets it; run make check RACE=1 before a merge.
RACE ?=
HOOKS := $(shell git rev-parse --path-format=absolute --git-path hooks 2>/dev/null)
VULN_DB ?= https://vuln.go.dev
# CHECK_STAMP holds the key of the last tree that passed check. The key covers the index tree,
# the Go version and the untracked files, so any change to them runs check again.
CHECK_STAMP := $(shell git rev-parse --path-format=absolute --git-path exaix-check-pass 2>/dev/null)
CHECK_KEY = { git write-tree && $(GO) version && git ls-files -o --exclude-standard && \
  git ls-files -o --exclude-standard | git hash-object --stdin-paths; } | git hash-object --stdin

.PHONY: check check-step check-cached ci ci-gates ci-test build-all check-index fmt agentsdoc layercheck vet tidy lint lint-version vuln test test-memory test-cli-match test-cli-rest build hooks scenarios audit-bloat

STEP_STATIC_TARGETS := check-index fmt agentsdoc layercheck vet tidy lint
CHECK_TARGETS := $(STEP_STATIC_TARGETS) test build
# CLI_SPLIT divides the cmd/exaix tests between two processes. One process runs the names that match
# and the other skips them, so each test runs exactly once. Balance the halves by run time.
CLI_SPLIT := ^Test[B-O]
# MEMORY_TEST skips under the race detector, so test-memory runs it without the detector.
MEMORY_TEST := TestExecutionToolsStayInsideWorkerMemory

# The stamp is written on its own recipe line: make runs a line that names $(MAKE) even under -n,
# and a dry run must never record a pass.
check:
	@set -eu; \
	for target in $(CHECK_TARGETS); do \
	  $(MAKE) --no-print-directory "$$target"; \
	done
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ]; then key="$$($(CHECK_KEY))"; printf '%s\n' "$$key" > "$(CHECK_STAMP)"; fi

# check-step runs the static gates and compiles all packages (use make check before committing).
check-step: $(STEP_STATIC_TARGETS)
	@GOWORK=off $(GO) test ./internal/...
	@GOWORK=off CGO_ENABLED=0 $(GO) build ./...

# check-cached skips check when the stamp matches the staged tree. The pre-commit hook calls it.
check-cached:
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ] && [ -s "$(CHECK_STAMP)" ] && git diff --quiet && \
	  key="$$($(CHECK_KEY))" && [ "$$key" = "$$(cat "$(CHECK_STAMP)")" ]; then \
	  echo "make check passed on this tree. Skipping the rerun."; \
	else \
	  $(MAKE) --no-print-directory check; \
	fi

# ci adds the vulnerability scan, the race detector and the release targets to the check list.
ci: vuln
	$(MAKE) check RACE=1 BUILD_TARGETS="$(TARGETS)"

# ci-gates and ci-test are the two halves of the ci list. The workflow runs them as parallel jobs.
ci-gates: vuln $(STEP_STATIC_TARGETS) build-all

ci-test:
	$(MAKE) test RACE=1

build-all:
	$(MAKE) build BUILD_TARGETS="$(TARGETS)"

check-index:
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ]; then : > "$(CHECK_STAMP)"; fi; \
	if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then \
	  git diff --quiet || { echo "Unstaged tracked changes are present. Stage or revert them before check."; exit 1; }; \
	fi

fmt:
	@GOWORK=off $(GO) run ./tools/lint fmt --diff

vet:
	@GOWORK=off $(GO) vet ./...

tidy:
	@set -eu; \
	GOWORK=off $(GO) mod tidy -diff; \
	GOWORK=off $(GO) mod verify

agentsdoc:
	@GOWORK=off $(GO) run ./tools/agentsdoc

layercheck:
	@GOWORK=off $(GO) run ./tools/layercheck

lint: lint-version
	@GOWORK=off $(GO) run ./tools/lint run

lint-version:
	@GOWORK=off $(GO) run ./tools/lint version

vuln:
	@set -eu; \
	$(GO) tool govulncheck -db "$(VULN_DB)" -version; \
	$(GO) tool govulncheck -db "$(VULN_DB)" ./...

# scenarios runs the standalone E2E scenario suite. make test runs the same test inside check.
scenarios:
	@GOWORK=off $(GO) test ./cmd/exaix -run '^TestE2EScenarios$$' -count=1

GO_TEST = GOWORK=off CGO_ENABLED=1 $(GO) test -timeout 20m $(if $(filter 1,$(RACE)),-race,)

# test runs the cmd/exaix tests in two processes, because many of them set the process environment
# and cannot run in parallel in one process. The other packages run first and compile the shared code.
# With RACE=1 the memory test skips in the suite, so test-memory runs it at the end.
test:
	@set -eu; rc=0; \
	packages="$$(GOWORK=off $(GO) list ./...)"; \
	$(GO_TEST) $$(printf '%s\n' "$$packages" | grep -v '/cmd/exaix$$') || rc=1; \
	$(MAKE) --no-print-directory -j2 test-cli-match test-cli-rest || rc=1; \
	$(if $(filter 1,$(RACE)),$(MAKE) --no-print-directory test-memory || rc=1;) \
	exit "$$rc"

# test-memory compiles without cgo, as the release build does. It needs the pass line of the test, because
# go test also succeeds when the test skips or when no test has the name.
test-memory:
	@rc=0; out="$$(GOWORK=off CGO_ENABLED=0 $(GO) test -timeout 20m -run '^$(MEMORY_TEST)$$' -v ./cmd/exaix 2>&1)" || rc=1; \
	printf '%s\n' "$$out"; \
	printf '%s\n' "$$out" | grep -q '^--- PASS: $(MEMORY_TEST) ' || { echo "$(MEMORY_TEST) did not pass."; rc=1; }; \
	exit "$$rc"

# Each half prints its output at its end, so the two outputs do not mix.
test-cli-match:
	@rc=0; out="$$($(GO_TEST) -run '$(CLI_SPLIT)' ./cmd/exaix 2>&1)" || rc=1; printf '%s\n' "$$out"; exit "$$rc"

test-cli-rest:
	@rc=0; out="$$($(GO_TEST) -skip '$(CLI_SPLIT)' ./cmd/exaix 2>&1)" || rc=1; printf '%s\n' "$$out"; exit "$$rc"

build:
	@set -eu; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	GOWORK=off CGO_ENABLED=0 $(GO) build ./...; \
	for target in $(BUILD_TARGETS); do \
	  os="$${target%/*}"; arch="$${target#*/}"; \
	  echo "build $$os/$$arch"; \
	  GOWORK=off CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" $(GO) build -o "$$tmp/exaix-$$os-$$arch" ./cmd/exaix; \
	done

hooks:
	@set -eu; \
	mkdir -p "$(HOOKS)"; \
	printf '#!/bin/sh\nset -eu\nroot="$$(git rev-parse --show-toplevel)"\nexec make -C "$$root" check-cached\n' > "$(HOOKS)/pre-commit"; \
	chmod +x "$(HOOKS)/pre-commit"; \
	printf '#!/bin/sh\nset -eu\nroot="$$(git rev-parse --show-toplevel)"\ncd "$$root"\ncount="$$(git diff --cached --name-only | wc -l | tr -d " ")"\nexec %s run ./tools/commitmsg -files "$$count" "$$1"\n' "$(GO)" > "$(HOOKS)/commit-msg"; \
	chmod +x "$(HOOKS)/commit-msg"

# audit-bloat prints lightweight overengineering & design-drag health signals (manual-only; never in check or hooks).
audit-bloat:
	@set -eu; \
	prod_loc="$$(find cmd internal tools -name '*.go' -not -name '*_test.go' -print0 | xargs -0 cat | wc -l)"; \
	test_loc="$$(find cmd internal tools -name '*_test.go' -print0 | xargs -0 cat | wc -l)"; \
	l1_ifaces="$$(grep -rn '^type [A-Z][A-Za-z0-9_]* interface' internal/core/l1 --include='*.go' --exclude='*_test.go' | wc -l)"; \
	daemon_ifaces="$$(grep -rn '^type [A-Z][A-Za-z0-9_]* interface' internal/daemon --include='*.go' --exclude='*_test.go' | wc -l)"; \
	all_ifaces="$$(grep -rn '^type [A-Z][A-Za-z0-9_]* interface' cmd internal --include='*.go' --exclude='*_test.go' | wc -l)"; \
	port_smells="$$(grep -rnE 'unicode/utf16|@std/yaml|src/shared/schemas/|@exaix/schemas/' cmd internal --include='*.go' --exclude='*_test.go' | wc -l || true)"; \
	ephemeral_tests="$$(find cmd internal tools -name '*phase*_test.go' | wc -l)"; \
	banner_comments="$$(grep -rnE '^[[:space:]]*//[[:space:]]*[=\-_~*─━═]{4,}' cmd internal --include='*.go' --exclude='*_test.go' | wc -l || true)"; \
	printf 'Go LOC: prod=%s test=%s\n' "$$prod_loc" "$$test_loc"; \
	printf 'Exported interfaces: total=%s (l1=%s daemon=%s)\n' "$$all_ifaces" "$$l1_ifaces" "$$daemon_ifaces"; \
	printf 'Slop signals: port_markers=%s ephemeral_test_files=%s decorative_banners=%s\n' "$$port_smells" "$$ephemeral_tests" "$$banner_comments"; \
	printf 'Largest prod Go files (LOC, excl. generated *_gen.go & config_admin_settings.go):\n'; \
	find cmd internal -name '*.go' -not -name '*_test.go' -not -name '*_gen.go' -not -name 'config_admin_settings.go' -exec wc -l {} + | \
	  grep -v ' total$$' | sort -rn | head -n 10 | awk '{printf "  %4d  %s\n", $$1, $$2}'; \
	printf 'Largest Config/Startup structs (field count):\n'; \
	awk '/^type ([A-Z][A-Za-z0-9_]*(Config|Startup)|Startup) struct \{$$/{name=$$2; file=FILENAME; n=0; in_s=1; next} \
	  in_s && /^\}$$/{printf "  %3d  %s (%s)\n", n, name, file; in_s=0; next} \
	  in_s && /^[[:space:]]+[A-Za-z_]/ && !/^[[:space:]]*\/\//{n++}' \
	  $$(find cmd internal -name '*.go' -not -name '*_test.go' | sort) | sort -rn | head -n 8; \
	if command -v deadcode >/dev/null 2>&1; then \
	  dead_n="$$(GOWORK=off deadcode ./cmd/... 2>/dev/null | wc -l)"; \
	  printf 'Unreachable functions (deadcode ./cmd/...): %s\n' "$$dead_n"; \
	else \
	  printf 'Unreachable functions: install deadcode or run `GOWORK=off go run golang.org/x/tools/cmd/deadcode@latest ./cmd/...`\n'; \
	fi
