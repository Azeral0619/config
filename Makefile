BINARY := bin/envctl
GO := $(shell command -v go || echo /usr/local/go/bin/go)

.PHONY: build test build-all clean

build:
	@mkdir -p bin
	$(GO) build -mod=vendor -trimpath -o $(BINARY) ./cmd/envctl

test:
	$(GO) test -mod=vendor -v ./...

build-all:
	@bash scripts/build-all.sh

clean:
	rm -rf bin dist
