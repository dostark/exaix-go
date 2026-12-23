# Shared Go gates for exaix-go. The pre-commit hook and CI both call this file.
GO ?= go
GOFMT ?= $(shell $(GO) env GOROOT)/bin/gofmt
GO_FILES := $(shell find . -name '*.go' -not -path './.build/*' -not -path './vendor/*' -not -path './internal/verified/*')
# WITNESS_FILES finds any root or nested Go file named *_planwitness*.go or carrying a pre-package
# //go:build or // +build line referencing planwitness (excluding .git, .build, vendor, testdata at any depth).
WITNESS_FILES := $(shell find . -name '*.go' -not -path '*/.git/*' -not -path '*/.build/*' -not -path '*/vendor/*' -not -path '*/testdata/*' | LC_ALL=C sort | awk ' \
  function is_witness(file,    line, s, inblock, stop) { \
    if (file ~ /_planwitness[^\/]*\.go$$/) return 1; \
    inblock = 0; \
    while ((getline line < file) > 0) { \
      sub(/\r$$/, "", line); \
      sub(/^[[:space:]]+/, "", line); \
      sub(/[[:space:]]+$$/, "", line); \
      if (!inblock && (line ~ /^\/\/go:build([[:space:]]|$$)/ || line ~ /^\/\/[[:space:]]*\+build([[:space:]]|$$)/) && \
          line ~ /(^|[^[:alnum:]_.])planwitness([^[:alnum:]_.]|$$)/) { close(file); return 1; } \
      stop = 0; \
      s = line; \
      while (length(s) > 0) { \
        if (inblock) { \
          if (index(s, "*/") > 0) { \
            s = substr(s, index(s, "*/") + 2); \
            sub(/^[[:space:]]+/, "", s); \
            sub(/[[:space:]]+$$/, "", s); \
            inblock = 0; \
            continue; \
          } \
          break; \
        } \
        if (substr(s, 1, 2) == "//") break; \
        if (substr(s, 1, 2) == "/*") { \
          inblock = 1; \
          s = substr(s, 3); \
          sub(/^[[:space:]]+/, "", s); \
          sub(/[[:space:]]+$$/, "", s); \
          continue; \
        } \
        stop = 1; \
        break; \
      } \
      if (stop) break; \
    } \
    close(file); \
    return 0; \
  } \
  { if (is_witness($$0)) print $$0 }')
# RELEASE_GOFLAGS_GUARD rejects any GOFLAGS -tags/--tags token equal to planwitness while preserving other flags.
define RELEASE_GOFLAGS_GUARD
goflags_env="$$($(GO) env GOFLAGS)"; \
printf '%s\n%s\n' "$${GOFLAGS:-}" "$$goflags_env" | awk ' \
  function check_tags(val,    n, arr, k) { \
    gsub(/^["'\'']|["'\'']$$/, "", val); \
    n = split(val, arr, /[,[:space:]]+/); \
    for (k = 1; k <= n; k++) if (arr[k] == "planwitness") exit 1; \
  } \
  { \
    s = $$0; expect = 0; \
    while (length(s) > 0) { \
      sub(/^[[:space:]]+/, "", s); \
      if (length(s) == 0) break; \
      if (substr(s, 1, 1) == "\"" || substr(s, 1, 1) == "'\''") { \
        q = substr(s, 1, 1); s = substr(s, 2); \
        i = index(s, q); \
        tok = (i > 0) ? substr(s, 1, i - 1) : s; \
        s = (i > 0) ? substr(s, i + 1) : ""; \
      } else { \
        if (match(s, /[[:space:]]/)) { tok = substr(s, 1, RSTART - 1); s = substr(s, RSTART); } \
        else { tok = s; s = ""; } \
      } \
      if (expect) { check_tags(tok); expect = 0; continue; } \
      if (tok == "-tags" || tok == "--tags") { expect = 1; continue; } \
      if (tok ~ /^--?tags=/) { sub(/^--?tags=/, "", tok); check_tags(tok); } \
    } \
  }' || { echo "release build refuses GOFLAGS tag planwitness" >&2; exit 1; }
endef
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

.PHONY: docs-update check check-step check-cached ci build-all check-index fmt agentsdoc docs-check pkgdoc layercheck witness conformance sqlitequal inventory inventory-close parsers vet tidy lint lint-version vuln test build stub hooks scenarios formalgate formalgate-version verify

# STEP_STATIC_TARGETS are the static gates shared by check-step and check.
STEP_STATIC_TARGETS := check-index fmt agentsdoc layercheck docs-check pkgdoc conformance inventory inventory-close parsers vet tidy lint
ifneq ($(strip $(WITNESS_FILES)),)
STEP_STATIC_TARGETS += witness
endif

# CHECK_TARGETS is the full gate list. tools/gaterun runs it in order and prints each target's duration.
CHECK_TARGETS := $(STEP_STATIC_TARGETS) test build stub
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
	@set -eu; \
	$(RELEASE_GOFLAGS_GUARD)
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
	@set -eu; \
	GOWORK=off $(GO) vet ./...; \
	(cd editionstub && GOWORK=off $(GO) vet ./...); \
	(cd tools/sqlitequal && GOWORK=off $(GO) vet ./...)

tidy:
	@set -eu; \
	GOWORK=off $(GO) mod tidy -diff; \
	GOWORK=off $(GO) mod verify; \
	(cd editionstub && GOWORK=off $(GO) mod tidy -diff && GOWORK=off $(GO) mod verify); \
	(cd tools/sqlitequal && GOWORK=off $(GO) mod tidy -diff && GOWORK=off $(GO) mod verify)

agentsdoc:
	@GOWORK=off $(GO) run ./tools/agentsdoc

docs-check docs-update:
	@GOWORK=off $(GO) run ./tools/inventory -mode=$@

pkgdoc:
	@GOWORK=off $(GO) run ./tools/pkgdoc

layercheck:
	@GOWORK=off $(GO) run ./tools/layercheck

witness:
	@set -eu; \
	if [ -z "$(strip $(WITNESS_FILES))" ]; then \
	  echo "witness: no planwitness files selected"; \
	  exit 0; \
	fi; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	echo "witness gate: layercheck"; \
	GOWORK=off $(GO) run ./tools/layercheck -tags planwitness || { echo "witness gate rejected: layercheck"; exit 1; }; \
	echo "witness gate: build"; \
	GOWORK=off CGO_ENABLED=0 $(GO) build -tags planwitness ./... || { echo "witness gate rejected: build"; exit 1; }; \
	echo "witness gate: test-compile-host"; \
	host_pkgs="$$(GOWORK=off CGO_ENABLED=1 $(GO) list -tags planwitness -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...)" || { echo "witness gate rejected: test-compile-host"; exit 1; }; \
	i=0; \
	for pkg in $$host_pkgs; do \
	  i=$$((i + 1)); \
	  GOWORK=off CGO_ENABLED=1 $(GO) test -tags planwitness -c -o "$$tmp/host-$$i.test" "$$pkg" || { echo "witness gate rejected: test-compile-host"; exit 1; }; \
	done; \
	echo "witness gate: test-compile-foreign"; \
	for target in $(TARGETS); do \
	  os="$${target%/*}"; arch="$${target#*/}"; \
	  mkdir -p "$$tmp/$${os}_$${arch}"; \
	  list_out="$$(GOWORK=off GOOS="$$os" GOARCH="$$arch" CGO_ENABLED=0 $(GO) list -tags planwitness -f '{{.ImportPath}}|{{join .TestGoFiles " "}} {{join .XTestGoFiles " "}}' ./...)" || { echo "witness gate rejected: test-compile-foreign"; exit 1; }; \
	  foreign_pkgs="$$(printf '%s\n' "$$list_out" | awk -F '|' '$$2 ~ /_planwitness_test\.go/ {print $$1}')" || { echo "witness gate rejected: test-compile-foreign"; exit 1; }; \
	  j=0; \
	  for pkg in $$foreign_pkgs; do \
	    j=$$((j + 1)); \
	    GOWORK=off GOOS="$$os" GOARCH="$$arch" CGO_ENABLED=0 $(GO) test -tags planwitness -c -o "$$tmp/$${os}_$${arch}/witness-$$j.test" "$$pkg" || { echo "witness gate rejected: test-compile-foreign"; exit 1; }; \
	  done; \
	done; \
	echo "witness gate: vet"; \
	GOWORK=off $(GO) vet -tags planwitness ./... || { echo "witness gate rejected: vet"; exit 1; }; \
	echo "witness gate: lint"; \
	GOWORK=off $(GO) run ./tools/lint run --build-tags=planwitness ./... || { echo "witness gate rejected: lint"; exit 1; }

conformance:
	@GOWORK=off $(GO) run ./tools/conformance

sqlitequal:
	@cd tools/sqlitequal && GOWORK=off $(GO) run . -report=../../port/decisions/sqlite_driver.json

inventory:
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/schemas.json -exports=port/inventory/schemas_exports.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/core-l0.json -exports=port/inventory/core-l0_exports.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/core-l1.json -exports=port/inventory/core-l1_exports.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/storage_tables.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/storage-journal.json -exports=port/inventory/storage-journal_exports.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=classify -inventory=port/inventory/domain_events.json -exports=port/inventory/domain_events_exports.json

inventory-close:
	@GOWORK=off $(GO) run ./tools/inventory -mode=close
	@GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/schemas.json -exports=port/inventory/schemas_exports.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/core-l0.json -exports=port/inventory/core-l0_exports.json -evidence=port/inventory/core_l0_evidence.json -tests=internal/leaf,internal/core/l0
	@GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/storage_tables.json
	@GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/storage-journal.json -exports=port/inventory/storage-journal_exports.json -evidence=port/inventory/storage_journal_evidence.json -tests=internal/core/l1
	@GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/domain_events.json -exports=port/inventory/domain_events_exports.json
	@set -eu; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	GOWORK=off $(GO) run ./tools/conformance --receipt testdata/conformance/core-l1 > "$$tmp/replay.json"; \
	GOWORK=off $(GO) test -json -count=1 ./internal/core/l1 ./internal/core/l0 ./internal/schemas ./internal/platform/configstore > "$$tmp/tests.json" || { cat "$$tmp/tests.json"; exit 1; }; \
	GOWORK=off $(GO) run ./tools/inventory -mode=close -inventory=port/inventory/core-l1.json -exports=port/inventory/core-l1_exports.json -core-l1-evidence=port/inventory/core_l1_evidence.json -replay-receipt="$$tmp/replay.json" -core-l1-manifest=testdata/conformance/core-l1/suite.json -core-l1-assertions="$$tmp/tests.json" -results=port/inventory/core_l1_specs.json

parsers:
	@GOWORK=off $(GO) run ./tools/parsers

lint: lint-version
	@GOWORK=off $(GO) run ./tools/magicvalues
	@set -eu; \
	GOWORK=off $(GO) run ./tools/lint run; \
	GOWORK=off $(GO) run ./tools/lint fmt --diff; \
	(cd editionstub && GOWORK=off $(GO) run github.com/dostark/exaix-go/tools/lint run); \
	(cd editionstub && GOWORK=off $(GO) run github.com/dostark/exaix-go/tools/lint fmt --diff); \
	GOWORK=off $(GO) run ./tools/lint -C tools/sqlitequal run; \
	GOWORK=off $(GO) run ./tools/lint -C tools/sqlitequal fmt --diff

lint-version:
	@GOWORK=off $(GO) run ./tools/lint version

vuln:
	@set -eu; \
	$(GO) tool govulncheck -db "$(VULN_DB)" -version; \
	$(GO) tool govulncheck -db "$(VULN_DB)" ./...; \
	$(GO) tool govulncheck -db "$(VULN_DB)" -C editionstub ./...; \
	$(GO) tool govulncheck -db "$(VULN_DB)" -C tools/sqlitequal ./...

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
	GOWORK=off CGO_ENABLED=1 $(GO) test $$race ./...; \
	(cd tools/sqlitequal && GOWORK=off CGO_ENABLED=1 $(GO) test $$race ./...)

build:
	@set -eu; \
	$(RELEASE_GOFLAGS_GUARD); \
	lc_out="$$(GOWORK=off $(GO) run ./tools/layercheck)" || { printf '%s\n' "$$lc_out" >&2; exit 1; }; \
	selected="$$(GOWORK=off CGO_ENABLED=0 $(GO) list -f '{{join .GoFiles " "}}' ./...)"; \
	case "$$selected" in *_planwitness*) echo "release build selected planwitness file" >&2; exit 1 ;; esac; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	GOWORK=off CGO_ENABLED=0 $(GO) build ./...; \
	for target in $(BUILD_TARGETS); do \
	  os="$${target%/*}"; arch="$${target#*/}"; \
	  echo "build $$os/$$arch"; \
	  GOWORK=off CGO_ENABLED=0 GOOS="$$os" GOARCH="$$arch" $(GO) build -o "$$tmp/exaix-$$os-$$arch" ./cmd/exaix; \
	done

stub:
	@set -eu; \
	$(RELEASE_GOFLAGS_GUARD); \
	lc_out="$$(GOWORK=off $(GO) run ./tools/layercheck)" || { printf '%s\n' "$$lc_out" >&2; exit 1; }; \
	selected="$$(cd editionstub && GOWORK=off CGO_ENABLED=0 $(GO) list -f '{{join .GoFiles " "}}' .)"; \
	case "$$selected" in *_planwitness*) echo "release stub selected planwitness file" >&2; exit 1 ;; esac; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT INT TERM; \
	(cd editionstub && GOWORK=off CGO_ENABLED=0 $(GO) build -o "$$tmp/editionstub" .); \
	status=0; out="$$("$$tmp/editionstub")" || status=$$?; \
	echo "$$out"; \
	test "$$status" -eq 0 && test "$$out" = "edition stub ok" || { echo "edition stub failed with status $$status"; exit 1; }

hooks:
	@set -eu; \
	mkdir -p "$(HOOKS)"; \
	printf '#!/bin/sh\nset -eu\nroot="$$(git rev-parse --show-toplevel)"\nexec make -C "$$root" check-cached\n' > "$(HOOKS)/pre-commit"; \
	chmod +x "$(HOOKS)/pre-commit"; \
	printf '#!/bin/sh\nset -eu\nroot="$$(git rev-parse --show-toplevel)"\ncd "$$root"\ncount="$$(git diff --cached --name-only | wc -l | tr -d " ")"\nexec %s run ./tools/commitmsg -files "$$count" "$$1"\n' "$(GO)" > "$(HOOKS)/commit-msg"; \
	chmod +x "$(HOOKS)/commit-msg"
