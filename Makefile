# Shared Go gates for exaix-go. The pre-commit hook and CI both call this file.
GO ?= go
GOFMT ?= $(shell $(GO) env GOROOT)/bin/gofmt
GO_FILES := $(shell find . -name '*.go' -not -path './.build/*' -not -path './vendor/*' -not -path './internal/verified/*')
# TARGETS are the release targets that make ci builds. make check builds BUILD_TARGETS only.
TARGETS := linux/amd64 linux/arm64 darwin/arm64 windows/amd64
BUILD_TARGETS ?= linux/amd64
# RACE=1 runs the tests with the race detector. make ci sets it; run make check RACE=1 before a merge.
RACE ?=
HOOKS := $(shell git rev-parse --path-format=absolute --git-path hooks 2>/dev/null)
VULN_DB ?= https://vuln.go.dev
# DAFNY is the pinned Dafny 4.11.0 binary that make formalgate and make verify run.
DAFNY ?=
VERIFY_TOOLS_DIR := $(CURDIR)/.build/bin
# Contradictory-assumption checking needs headroom on the largest verified component.
VERIFY_RESOURCE_LIMIT ?= 4000000
# VERIFY_COMPONENTS optionally narrows make verify to a space-separated list of component names.
VERIFY_COMPONENTS ?=
# CHECK_STAMP holds the key of the last tree that passed check. The key covers the index tree,
# the Go version and the untracked files, so any change to them runs check again.
CHECK_STAMP := $(shell git rev-parse --path-format=absolute --git-path exaix-check-pass 2>/dev/null)
CHECK_STEP_STAMP := $(shell git rev-parse --path-format=absolute --git-path exaix-check-step-pass 2>/dev/null)
STEP_BASE ?=
CHECK_KEY = { git write-tree && $(GO) version && git ls-files -o --exclude-standard && \
  git ls-files -o --exclude-standard | git hash-object --stdin-paths; } | git hash-object --stdin

.PHONY: check check-step check-cached ci build-all check-index fmt agentsdoc layercheck conformance parsers vet tidy lint lint-version vuln test build hooks scenarios formalgate formalgate-version verify

# STEP_STATIC_TARGETS are the static gates shared by check-step and check.
STEP_STATIC_TARGETS := check-index fmt agentsdoc layercheck conformance parsers vet tidy lint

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
	  GOWORK=off $(GO) run ./tools/gaterun verify-staged -make "$(MAKE)"; \
	elif [ -n "$(CHECK_STEP_STAMP)" ] && [ -s "$(CHECK_STEP_STAMP)" ] && git diff --quiet && \
	  key="$$($(CHECK_KEY))" && [ "$$key" = "$$(cat "$(CHECK_STEP_STAMP)")" ] && \
	  GOWORK=off $(GO) run ./tools/gaterun step-eligible >/dev/null 2>&1; then \
	  echo "make check-step passed on this internal-only tree. Skipping the rerun."; \
	  GOWORK=off $(GO) run ./tools/gaterun verify-staged -make "$(MAKE)"; \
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

conformance:
	@GOWORK=off $(GO) run ./tools/conformance

parsers:
	@GOWORK=off $(GO) run ./tools/parsers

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

# formalgate runs the pinned provright third-party conformance corpus with the Dafny binary of
# DAFNY. It is manual: make test runs the unit suite without a Dafny install.
formalgate:
	@test -n "$(DAFNY)" || { echo "Set DAFNY to the pinned Dafny 4.11.0 binary."; exit 1; }
	@GOWORK=off $(GO) run ./tools/formalgate corpus -dafny "$(DAFNY)"

formalgate-version:
	@GOWORK=off $(GO) run ./tools/formalgate version

# verify checks every internal/verified component with the pinned Dafny binary and goimports.
# The layout and lock checks fail closed before Dafny or goimports runs.
verify:
	@test -n "$(DAFNY)" || { echo "Set DAFNY to the pinned Dafny 4.11.0 binary."; exit 1; }
	@set -eu; \
	if [ -d internal/verified ]; then \
	  for entry in internal/verified/* internal/verified/.[!.]* internal/verified/..?*; do \
	    [ -e "$$entry" ] || continue; \
	    base="$$(basename "$$entry")"; \
	    case "$$base" in \
	      .*) echo "make verify: layout: unexpected entry $$entry" >&2; exit 1 ;; \
	    esac; \
	    if [ -d "$$entry" ]; then \
	      if [ ! -d "$$entry/dafny" ]; then \
	        echo "make verify: layout: $$entry has no dafny folder" >&2; exit 1; \
	      fi; \
	    else \
	      case "$$base" in \
	        *.lock.json) comp="$${base%.lock.json}"; \
	          [ -n "$$comp" ] && [ -d "internal/verified/$$comp" ] || { \
	            echo "make verify: layout: $$entry has no matching component folder" >&2; exit 1; } ;; \
	        *.approved.json) comp="$${base%.approved.json}"; \
	          [ -n "$$comp" ] && [ -d "internal/verified/$$comp" ] || { \
	            echo "make verify: layout: $$entry has no matching component folder" >&2; exit 1; } ;; \
	        *) echo "make verify: layout: unexpected entry $$entry" >&2; exit 1 ;; \
	      esac; \
	    fi; \
	  done; \
	fi; \
	components=""; \
	for dafny in internal/verified/*/dafny; do \
	  [ -d "$$dafny" ] || continue; \
	  components="$$components $$dafny"; \
	done; \
	if [ -z "$$components" ]; then \
	  if [ -n "$(strip $(VERIFY_COMPONENTS))" ]; then \
	    echo "make verify: unknown component $(firstword $(VERIFY_COMPONENTS))" >&2; exit 1; \
	  fi; \
	  echo "make verify: no components"; exit 0; \
	fi; \
	for dafny in $$components; do \
	  comp="$$(basename "$$(dirname "$$dafny")")"; \
	  lock="internal/verified/$$comp.lock.json"; \
	  [ -f "$$lock" ] || { echo "make verify: $$lock is missing" >&2; exit 1; }; \
	done; \
	selected="$$components"; \
	if [ -n "$(strip $(VERIFY_COMPONENTS))" ]; then \
	  selected=""; \
	  for comp in $(VERIFY_COMPONENTS); do \
	    case "$$comp" in \
	      ""|*/*|.*) echo "make verify: unknown component $$comp" >&2; exit 1 ;; \
	    esac; \
	    dafny="internal/verified/$$comp/dafny"; \
	    [ -d "$$dafny" ] || { echo "make verify: unknown component $$comp" >&2; exit 1; }; \
	    selected="$$selected $$dafny"; \
	  done; \
	fi; \
	mkdir -p $(VERIFY_TOOLS_DIR); \
	GOWORK=off $(GO) build -o $(VERIFY_TOOLS_DIR)/goimports golang.org/x/tools/cmd/goimports; \
	for dafny in $$selected; do \
	  [ -d "$$dafny" ] || continue; \
	  comp="$$(basename "$$(dirname "$$dafny")")"; \
	  approved=""; \
	  if [ -f "internal/verified/$$comp.approved.json" ]; then \
	    approved="-approved internal/verified/$$comp.approved.json"; \
	  fi; \
	  PATH="$(VERIFY_TOOLS_DIR):$$PATH" GOWORK=off $(GO) run ./tools/formalgate check \
	    -dafny "$(DAFNY)" \
	    -lock "internal/verified/$$comp.lock.json" \
	    $$approved \
	    -go-module-name "github.com/dostark/exaix-go/internal/verified/$$comp" \
	    -resource-limit "$(VERIFY_RESOURCE_LIMIT)" \
	    "internal/verified/$$comp/dafny"; \
	done

# scenarios runs the standalone scenario pack end to end. make test runs the same test inside check.
scenarios:
	@GOWORK=off $(GO) test ./tools/scenariorun -run '^TestStandaloneFixturePackEndToEnd$$' -count=1

test:
	@set -eu; \
	race="$(if $(filter 1,$(RACE)),-race,)"; \
	GOWORK=off CGO_ENABLED=1 $(GO) test $$race ./...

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
