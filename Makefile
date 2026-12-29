# Go 1.26 lives in /usr/local/go/bin; /usr/bin/go (1.19) is too old.
export PATH := /usr/local/go/bin:$(PATH)

# make install puts aw in $(BINDIR) (default ~/.local/bin, which is on PATH).
BINDIR ?= $(HOME)/.local/bin

# The git tag is the only source of the version (D230): v0.2.0 on the tag, v0.2.0-3-gabc1234 after it,
# the commit when there is no v* tag, -dirty with changed files. Without git the stamp is empty.
# On a commit with a final tag and a candidate's, the final wins (D231).
DESCRIBE = git describe --tags --match 'v[0-9]*' --dirty
STAMP = agent-watch/internal/version.stamped
# How long one package's tests may take before go test stops them as hung (its default is 10m).
# internal/cli took 500 s with -race on a loaded machine.
TEST_TIMEOUT ?= 20m
.PHONY: test test-short e2e build install release cover lint
test:        ## all tests incl. tmux integration
	go test -race -count=1 -timeout $(TEST_TIMEOUT) ./...
test-short:  ## unit tests only (no tmux)
	go test -short -count=1 -timeout $(TEST_TIMEOUT) ./...
e2e:         ## end-to-end: real aw binary + real tmux, shell personas
	go test -count=1 -timeout $(TEST_TIMEOUT) -v ./e2e/
build:
	go build -ldflags "-X $(STAMP)=$$($(DESCRIBE) --exact-match --exclude '*-*' 2>/dev/null || $(DESCRIBE) --always --abbrev=7 2>/dev/null) -X $(STAMP)Commit=$$(git rev-parse HEAD 2>/dev/null)" -o bin/aw ./cmd/aw
install: build  ## build, put aw in $(BINDIR) (a rename, so running agents keep the old file), and update the human's aw skill
	mkdir -p $(BINDIR)
	install -m 0755 bin/aw $(BINDIR)/.aw.new
	mv -f $(BINDIR)/.aw.new $(BINDIR)/aw
	@echo "installed $(BINDIR)/aw"
	env -u AW_AGENT $(BINDIR)/aw skill install
release:     ## the human's, see docs/RELEASING.md: BUMP=minor|patch or VERSION=vX.Y.Z[-rc.N]; NOTES=file DRY_RUN=1 YES=1
	@go run ./scripts/release
cover:
	go test -short -timeout $(TEST_TIMEOUT) -coverprofile=cover.out ./... && go tool cover -func=cover.out | tail -1
lint:
	go vet ./...
