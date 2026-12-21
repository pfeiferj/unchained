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

.PHONY: ui
ui:
	$(GO) run github.com/a-h/templ/cmd/templ@v0.3.960 fmt cmd/client/web.templ
	$(GO) run github.com/a-h/templ/cmd/templ@v0.3.960 generate -path cmd/client
	npm install --prefix build/ui --no-audit --no-fund --ignore-scripts htmx.org@2.0.11 daisyui@5.8.3 mediabunny@1.66.8 esbuild@0.28.2 leaflet@1.9.4
	cp cmd/client/player.js build/ui/player.js
	build/ui/node_modules/.bin/esbuild build/ui/player.js --bundle --minify --format=esm --outfile=cmd/client/assets/player.js
	cp build/ui/node_modules/htmx.org/dist/htmx.min.js cmd/client/assets/htmx.js
	cp build/ui/node_modules/daisyui/daisyui.css cmd/client/assets/
	for file in leaflet.js leaflet.css; do tr -d '\r' < build/ui/node_modules/leaflet/dist/$$file > cmd/client/assets/$$file; done
	(for pkg in htmx.org daisyui mediabunny leaflet; do echo "$$pkg"; cat build/ui/node_modules/$$pkg/LICENSE; echo; done) | tr -d '\r' > cmd/client/assets/licenses.txt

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

.PHONY: vuln
check: test race vet lint vuln

vuln:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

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
