VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
LINUX   := GOOS=linux GOARCH=amd64 CGO_ENABLED=0

.PHONY: test race vet build linux clean

test:
	go test ./...

race:
	go test -race -count=1 ./...

vet:
	go vet ./...
	GOOS=linux GOARCH=amd64 go vet ./...

build:
	go build -ldflags '$(LDFLAGS)' -o bin/ ./cmd/...

# Static binaries for the NUC (x86_64 Linux).
linux:
	mkdir -p dist/linux-amd64
	$(LINUX) go build -trimpath -ldflags '$(LDFLAGS)' -o dist/linux-amd64/ ./cmd/...

clean:
	rm -rf bin dist
