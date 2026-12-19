BINARY  := ronto
VERSION ?= 0.5.0
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
# -trimpath keeps the builder's folders out of the binary.
BUILDFLAGS := -trimpath
LDFLAGS := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.date=$(DATE)

.PHONY: all build build-eval test fmt vet check clean run

all: build

build:
	CGO_ENABLED=0 go build $(BUILDFLAGS) -ldflags '$(LDFLAGS)' -o $(BINARY) ./cmd/ronto

build-eval:
	CGO_ENABLED=0 go build $(BUILDFLAGS) -ldflags '$(LDFLAGS)' -o ronto-eval ./cmd/ronto-eval

test:
	go test -race ./...

fmt:
	gofmt -l .

vet:
	go vet ./...

check: fmt vet test

run: build
	./$(BINARY)

clean:
	rm -f $(BINARY) ronto-eval
