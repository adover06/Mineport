VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
LINUX   := GOOS=linux GOARCH=amd64 CGO_ENABLED=0

.PHONY: test race vet build linux dist deploy deploy-all clean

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

# Release tarball for scripts/install.sh: binaries + deploy files + docs.
DIST := dist/craftbox-$(VERSION)
dist: linux
	mkdir -p $(DIST)/bin
	cp dist/linux-amd64/* $(DIST)/bin/
	cp -R deploy config docs $(DIST)/
	mkdir -p $(DIST)/scripts && cp -R scripts/install.sh scripts/config-backup.sh scripts/migrate $(DIST)/scripts/
	cp scripts/install.sh $(DIST)/install.sh && sed -i.bak 's|HERE="$$(cd "$$(dirname "$$0")" \&\& pwd)"|HERE="$$(cd "$$(dirname "$$0")" \&\& pwd)"|' $(DIST)/install.sh && rm -f $(DIST)/install.sh.bak
	tar -C dist -czf $(DIST).tar.gz craftbox-$(VERSION)
	@echo "built $(DIST).tar.gz"

# Update a running box. HOST is an ssh destination; NUC_KEY an identity file.
# deploy: dashboard only (craftboxd runs unprivileged; logs browsers out).
# deploy-all: also the root network helper (re-applies network + firewall).
HOST    ?= adover@10.7.0.12
NUC_KEY ?= $(HOME)/.ssh/nuc
SSH     := ssh -i $(NUC_KEY) $(HOST)
deploy: linux
	scp -q -i $(NUC_KEY) dist/linux-amd64/craftboxd $(HOST):/tmp/
	$(SSH) 'sudo install -m0755 /tmp/craftboxd /usr/local/bin/ && sudo systemctl restart craftboxd && systemctl is-active craftboxd'

deploy-all: linux
	scp -q -i $(NUC_KEY) dist/linux-amd64/* $(HOST):/tmp/
	$(SSH) 'sudo install -m0755 /tmp/craftbox-netd /tmp/craftboxd /tmp/craftboxctl /usr/local/bin/ && sudo systemctl restart craftbox-netd && sleep 2 && sudo systemctl restart craftboxd && systemctl is-active craftbox-netd craftboxd'

clean:
	rm -rf bin dist
