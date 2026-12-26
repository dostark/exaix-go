# Shared Go gates for exaix-go. The pre-commit hook and CI both call this file.
GO ?= go
GOFMT ?= $(shell $(GO) env GOROOT)/bin/gofmt
GO_FILES := $(shell find . -name '*.go' -not -path './.build/*' -not -path './vendor/*')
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
CHECK_STEP_STAMP := $(shell git rev-parse --path-format=absolute --git-path exaix-check-step-pass 2>/dev/null)
STEP_BASE ?=
CHECK_KEY = { git write-tree && $(GO) version && git ls-files -o --exclude-standard && \
  git ls-files -o --exclude-standard | git hash-object --stdin-paths; } | git hash-object --stdin

.PHONY: check check-step check-cached ci build-all check-index fmt agentsdoc layercheck vet tidy lint lint-version vuln test build hooks scenarios audit-bloat

# STEP_STATIC_TARGETS are the static gates shared by check-step and check.
STEP_STATIC_TARGETS := check-index fmt agentsdoc layercheck vet tidy lint

# CHECK_TARGETS is the full gate list. tools/gaterun runs it in order and prints each target's duration.
CHECK_TARGETS := $(STEP_STATIC_TARGETS) test build
# Only pass fast-step static targets to gaterun precommit when CHECK_TARGETS was not overridden.
PRECOMMIT_STEP_ARGS := $(if $(filter file,$(origin CHECK_TARGETS)),$(STEP_STATIC_TARGETS),)

# The stamp is written on its own recipe line: make runs a line that names $(MAKE) even under -n,
# and a dry run must never record a pass.
check:
	@GOWORK=off $(GO) run ./tools/gaterun run -make "$(MAKE)" $(CHECK_TARGETS)
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ]; then key="$$($(CHECK_KEY))"; printf '%s\n' "$$key" > "$(CHECK_STAMP)"; fi

# check-step runs the static gates, affected internal package tests, and go build ./... when all
# changed paths sit under internal/ (outside verified components) plus optional docs; otherwise it
# runs full make check.
check-step:
	@GOWORK=off $(GO) run ./tools/gaterun step -make "$(MAKE)" -go "$(GO)" -base "$(STEP_BASE)" $(STEP_STATIC_TARGETS)
	@set -eu; \
	if [ -n "$(CHECK_STEP_STAMP)" ]; then key="$$($(CHECK_KEY))"; printf '%s\n' "$$key" > "$(CHECK_STEP_STAMP)"; fi

# check-cached skips check when the full stamp matches, or when the step stamp matches on an
# internal-plus-docs staged tree. The pre-commit hook calls it.
check-cached:
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ] && [ -s "$(CHECK_STAMP)" ] && git diff --quiet && \
	  key="$$($(CHECK_KEY))" && [ "$$key" = "$$(cat "$(CHECK_STAMP)")" ]; then \
	  echo "make check passed on this tree. Skipping the rerun."; \
	elif [ -n "$(CHECK_STEP_STAMP)" ] && [ -s "$(CHECK_STEP_STAMP)" ] && git diff --quiet && \
	  key="$$($(CHECK_KEY))" && [ "$$key" = "$$(cat "$(CHECK_STEP_STAMP)")" ] && \
	  GOWORK=off $(GO) run ./tools/gaterun step-eligible >/dev/null 2>&1; then \
	  echo "make check-step passed on this internal-only tree. Skipping the rerun."; \
	else \
	  GOWORK=off $(GO) run ./tools/gaterun precommit -make "$(MAKE)" -go "$(GO)" $(PRECOMMIT_STEP_ARGS); \
	fi

# ci adds the vulnerability scan, the race detector and the release targets to the check list.
ci: vuln
	$(MAKE) check RACE=1 BUILD_TARGETS="$(TARGETS)"

build-all:
	$(MAKE) build BUILD_TARGETS="$(TARGETS)"

check-index:
	@set -eu; \
	if [ -n "$(CHECK_STAMP)" ]; then : > "$(CHECK_STAMP)"; fi; \
	if [ -n "$(CHECK_STEP_STAMP)" ]; then : > "$(CHECK_STEP_STAMP)"; fi; \
	if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then \
	  git diff --quiet || { echo "Unstaged tracked changes are present. Stage or revert them before check."; exit 1; }; \
	fi

fmt:
	@set -eu; \
	unformatted="$$($(GOFMT) -l $(GO_FILES))"; \
	if [ -n "$$unformatted" ]; then echo "gofmt needs to format:"; echo "$$unformatted"; exit 1; fi; \
	unformatted="$$($(GO) tool goimports -l $(GO_FILES))"; \
	if [ -n "$$unformatted" ]; then echo "goimports needs to format:"; echo "$$unformatted"; exit 1; fi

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
	@set -eu; \
	GOWORK=off $(GO) run ./tools/lint run; \
	GOWORK=off $(GO) run ./tools/lint fmt --diff

lint-version:
	@GOWORK=off $(GO) run ./tools/lint version

vuln:
	@set -eu; \
	$(GO) tool govulncheck -db "$(VULN_DB)" -version; \
	$(GO) tool govulncheck -db "$(VULN_DB)" ./...

# scenarios runs the standalone scenario pack end to end. make test runs the same test inside check.
scenarios:
	@GOWORK=off $(GO) test ./tools/scenariorun -run '^TestStandaloneFixturePackEndToEnd$$' -count=1

test:
	@set -eu; \
	race="$(if $(filter 1,$(RACE)),-race,)"; \
	GOWORK=off CGO_ENABLED=1 $(GO) test -timeout 20m $$race ./...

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
