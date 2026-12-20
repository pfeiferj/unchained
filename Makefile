GO ?= go
GOLANGCI_LINT ?= golangci-lint

.PHONY: all build client server comma check test race vet lint format clean

all: build comma

.PHONY: docker docker-client docker-server
docker: docker-client docker-server

docker-client docker-server:
	docker build --target $(@:docker-%=%) -t unchained-$(@:docker-%=%) .

build: client server

client server comma: | build/

build/:
	mkdir -p $@

client:
	$(GO) build -o build/unchained-client ./cmd/client

server:
	$(GO) build -o build/unchained-server ./cmd/server

comma:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 $(GO) build -o build/unchained-client-arm64 ./cmd/client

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
	$(RM) build/unchained-client build/unchained-server build/unchained-client-arm64
