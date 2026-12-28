# Go 1.26 lives in /usr/local/go/bin; /usr/bin/go (1.19) is too old.
export PATH := /usr/local/go/bin:$(PATH)

# make install puts aw in $(BINDIR) (default ~/.local/bin, which is on PATH).
BINDIR ?= $(HOME)/.local/bin

# The git tag is the only source of the version (D230): v0.2.0 on the tag, v0.2.0-3-gabc1234 after it,
# the commit when there is no v* tag, -dirty with changed files. Without git the stamp is empty.
STAMP = agent-watch/internal/version.stamped
.PHONY: test test-short e2e build install release cover lint
test:        ## all tests incl. tmux integration
	go test -race -count=1 ./...
test-short:  ## unit tests only (no tmux)
	go test -short -count=1 ./...
e2e:         ## end-to-end: real aw binary + real tmux, shell personas
	go test -count=1 -v ./e2e/
build:
	go build -ldflags "-X $(STAMP)=$$(git describe --tags --match 'v[0-9]*' --always --abbrev=7 --dirty 2>/dev/null) -X $(STAMP)Commit=$$(git rev-parse HEAD 2>/dev/null)" -o bin/aw ./cmd/aw
release:     ## the human's: make release VERSION=vX.Y.Z checks, tests, tags, pushes the tag and makes the GitHub release (DRY_RUN=1: only say so)
	@DRY_RUN='$(DRY_RUN)' scripts/release.sh '$(VERSION)'
install: build  ## build, put aw in $(BINDIR) (a rename, so running agents keep the old file), and update the human's aw skill
	mkdir -p $(BINDIR)
	install -m 0755 bin/aw $(BINDIR)/.aw.new
	mv -f $(BINDIR)/.aw.new $(BINDIR)/aw
	@echo "installed $(BINDIR)/aw"
	env -u AW_AGENT $(BINDIR)/aw skill install
cover:
	go test -short -coverprofile=cover.out ./... && go tool cover -func=cover.out | tail -1
lint:
	go vet ./...
