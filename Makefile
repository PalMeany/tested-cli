BINARY  := tested
PKG     := github.com/PalMeany/tested-cli
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X $(PKG)/internal/app.Version=$(VERSION)
PREFIX  ?= $(shell go env GOPATH)/bin

.PHONY: build install test vet fmt clean cross sums site

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) ./cmd/tested

install: build
	install -d $(PREFIX)
	install -m 0755 $(BINARY) $(PREFIX)/$(BINARY)
	@echo "installed $(PREFIX)/$(BINARY)"

test:
	go test ./...

vet:
	go vet ./...
	GOOS=linux GOARCH=amd64 go vet ./...
	GOOS=linux GOARCH=arm64 go vet ./...
	GOOS=darwin GOARCH=amd64 go vet ./...

fmt:
	gofmt -w cmd internal

cross:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$(BINARY)-linux-amd64 ./cmd/tested
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$(BINARY)-linux-arm64 ./cmd/tested
	GOOS=darwin GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$(BINARY)-darwin-amd64 ./cmd/tested
	GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/$(BINARY)-darwin-arm64 ./cmd/tested

sums: cross
	cd dist && (sha256sum $(BINARY)-* 2>/dev/null || shasum -a 256 $(BINARY)-*) > SHA256SUMS

# site/: run.sh + full.sh + long.sh (same script, different default profile) + index.html
site:
	cp run.sh site/run.sh
	sed 's/^DEFAULT_PROFILE=""/DEFAULT_PROFILE="--full"/' run.sh > site/full.sh
	sed 's/^DEFAULT_PROFILE=""/DEFAULT_PROFILE="--long"/' run.sh > site/long.sh

clean:
	rm -rf $(BINARY) dist
