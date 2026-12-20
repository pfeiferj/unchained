GO ?= go
GOLANGCI_LINT ?= golangci-lint
VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)
BUILD = $(GO) build -trimpath -ldflags '-X unchained/internal/version.version=$(VERSION) -X unchained/internal/version.commit=$(COMMIT)'
DIST = build/release
CLIENT_PLATFORMS = linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64
SERVER_PLATFORMS = linux-amd64 linux-arm64
ASSETS = $(addprefix unchained-client-,$(CLIENT_PLATFORMS)) $(addprefix unchained-server-,$(SERVER_PLATFORMS))
FILES = $(patsubst %-windows-amd64,%-windows-amd64.exe,$(ASSETS))

.PHONY: all build client server comma check test race vet lint format clean

all: build comma

.PHONY: docker docker-client docker-server
docker: docker-client docker-server

docker-client docker-server:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --target $(@:docker-%=%) -t unchained-$(@:docker-%=%) .

build: client server

client server comma: | build/

build/:
	mkdir -p $@

client:
	$(BUILD) -o build/unchained-client ./cmd/client

server:
	$(BUILD) -o build/unchained-server ./cmd/server

comma:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(BUILD) -o build/unchained-client-arm64 ./cmd/client

.PHONY: release $(FILES)
release: $(FILES)
	cd $(DIST) && sha256sum $(FILES) > checksums.txt

$(FILES):
	CGO_ENABLED=0 GOOS=$(word 3,$(subst -, ,$@)) GOARCH=$(word 4,$(subst -, ,$(basename $@))) \
		$(BUILD) -o $(DIST)/$@ ./cmd/$(word 2,$(subst -, ,$@))

check: test race vet lint

test:
	$(GO) test ./...

race:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

lint:
	$(GOLANGCI_LINT) run --config .golangci.yml ./...

format:
	$(GOLANGCI_LINT) fmt --config .golangci.yml ./...

clean:
	$(RM) $(addprefix $(DIST)/,$(FILES) checksums.txt)
	$(RM) build/unchained-client build/unchained-server build/unchained-client-arm64
