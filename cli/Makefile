.PHONY: build install clean clean-test-home vet test test-live test-e2e test-battery test-usage dev

BINARY := 2nb
VERSION := $(shell cat ../VERSION | tr -d '\n')
BUILD_DIR := bin
MODULE := github.com/apresai/2ndbrain
LDFLAGS := -ldflags "-s -w -X $(MODULE)/internal/cli.Version=$(VERSION)"

# Pure-Go SQLite (modernc.org/sqlite): no CGO, no fts5 build tag — FTS5 is
# compiled into the driver (sqlite-vec ships in modernc's vec/ package, wired
# in the per-chunk vec0 PR). The shipped binary builds with CGO_ENABLED=0 so it
# cross-compiles to any GOOS/GOARCH from a single host with no C toolchain.
# Tests keep CGO on (the -race detector requires it); modernc is pure Go either way.

build:
	@mkdir -p $(BUILD_DIR)
	CGO_ENABLED=0 go build $(LDFLAGS) -o $(BUILD_DIR)/$(BINARY) ./cmd/2nb

install: build
	cp $(BUILD_DIR)/$(BINARY) /usr/local/bin/$(BINARY)

clean:
	rm -rf $(BUILD_DIR)
	$(MAKE) clean-test-home
	go clean

# The hermetic HOME is not removable by a plain rm -rf once anything has put a
# Go module cache under it: the module cache is deliberately read-only, so the
# recursive delete fails partway and, chained with &&, silently takes the rest
# of the command with it. Make it writable first.
clean-test-home:
	@if [ -d "$(TEST_HOME)" ]; then chmod -R u+w "$(TEST_HOME)"; rm -rf "$(TEST_HOME)"; fi

# The release gate and CI must agree, and neither may depend on what happens to
# be sitting in the environment. Provider tests skip on CAPABILITY, so a machine
# carrying real credentials runs a strictly larger suite than CI does, against
# real endpoints, at real latency. On 2026-09-05 that difference pushed
# internal/ai and internal/cli past Go's 10m per-package timeout and failed a
# release whose CI run of this same target was green in two minutes.
#
# So `test` is hermetic, and each part is load-bearing:
#   - 2NB_SKIP_KEYCHAIN=1 stops the macOS Keychain supplying a stored Gemini key;
#   - HOME and XDG_CONFIG_HOME are redirected so tests never read the
#     developer's real ~/.config/2nb files;
#   - XDG_CACHE_HOME keeps the discovery cache and baseline out of the
#     developer's real ~/Library/Caches/2nb.
# Omitting any one of them silently restores non-determinism.
#
# `make test-live` is the opt-in that runs against whatever this machine can
# actually reach. It is the one that spends money.
# Go derives GOCACHE, GOMODCACHE and GOPATH from HOME, so redirecting HOME alone
# throws away the build and module caches and makes every run a cold download
# plus a full recompile. Resolve them from the REAL environment first and pass
# them back in: the isolation is meant to hide 2nb's credentials, not Go's cache.
TEST_HOME := $(CURDIR)/build/test-home
REAL_GOCACHE := $(shell go env GOCACHE)
REAL_GOMODCACHE := $(shell go env GOMODCACHE)
REAL_GOPATH := $(shell go env GOPATH)

HERMETIC_ENV = \
	-u GEMINI_API_KEY -u GOOGLE_API_KEY -u GOOGLE_APPLICATION_CREDENTIALS \
	-u GOOGLE_CLOUD_PROJECT -u GCLOUD_PROJECT -u CLOUDSDK_CORE_PROJECT \
	AWS_EC2_METADATA_DISABLED=true \
	2NB_SKIP_KEYCHAIN=1 \
	HOME="$(TEST_HOME)" XDG_CONFIG_HOME="$(TEST_HOME)/config" XDG_CACHE_HOME="$(TEST_HOME)/cache" \
	GOCACHE="$(REAL_GOCACHE)" GOMODCACHE="$(REAL_GOMODCACHE)" GOPATH="$(REAL_GOPATH)"

vet:
	go vet ./...

test: vet
	@mkdir -p "$(TEST_HOME)"
	env $(HERMETIC_ENV) go test -race ./...

# The same Go tests against whatever this machine can actually reach. This is the
# one that spends money.
#
# It still redirects XDG_CACHE_HOME so test discovery runs do not overwrite the
# developer's real discovery cache or baseline.
test-live:
	@mkdir -p "$(TEST_HOME)/cache"
	env XDG_CACHE_HOME="$(TEST_HOME)/cache" go test -race ./...

test-e2e:
	go test -race -v -run TestE2E -timeout 120s .

test-battery:
	go test -race -v -run TestBattery -timeout 180s .

# Usage suite: MCP write->query index round-trips (internal/mcp) + the runnable
# end-to-end usage battery (real binary + real mcp-server over stdio). The
# -run TestUsage regex catches both TestUsageMCP_* and TestUsageBattery_*.
# AI-gated steps skip without provider credentials.
test-usage:
	go test -race -v -run TestUsage -timeout 300s ./...

# Skill-usage eval: feeds the canonical SKILL.md to a real model and scores
# command selection (~$0.01/run). Opt-in only, never part of test-all.
test-skill-eval:
	env 2NB_SKILL_EVAL=1 go test -v -run TestSkillUsageSelection -timeout 600s ./internal/eval/

dev: build
	./$(BUILD_DIR)/$(BINARY) --help
