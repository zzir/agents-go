BINARY   := agents-server
FRONTEND := internal/web/frontend
DIST     := dist

VERSION  := $(shell git describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || echo dev)
COMMIT   := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE     := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS  := -s -w \
	-X main.version=$(VERSION) \
	-X main.commit=$(COMMIT) \
	-X main.date=$(DATE)

# The tags the binary ships with — decisions §5.102.
TAGS     := nomsgpack,validator_novalidatefn

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: all build frontend dev run clean test release openapi openapi-generate settings-doc

all: build

# Regenerate the OpenAPI 3.1 spec (internal/docs/swagger.yaml) from swag annotations.
openapi:
	go tool swag fmt -g main.go -d .,internal/handler
	$(MAKE) openapi-generate

openapi-generate:
	go tool swag init --v3.1 -g main.go --parseDependency --parseInternal -o internal/docs --outputTypes yaml --quiet
	go run ./internal/cmd/openapi

# Regenerate the runtime-settings table of docs/reference/configuration.md from the registry.
settings-doc:
	go test ./internal/settings -run TestConfigurationDocTable -update

frontend:
	cd $(FRONTEND) && npm install --ignore-scripts && npm run build

build: frontend
	CGO_ENABLED=0 go build -trimpath -tags '$(TAGS)' -ldflags '$(LDFLAGS)' -o $(BINARY) .

run: build
	./$(BINARY)

release: frontend
	@mkdir -p $(DIST)
	@for platform in $(PLATFORMS); do \
		os=$${platform%/*}; \
		arch=$${platform#*/}; \
		ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		out=$(DIST)/$(BINARY)-$$os-$$arch$$ext; \
		echo "  build $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch \
			go build -trimpath -tags '$(TAGS)' -ldflags '$(LDFLAGS)' -o $$out . || exit 1; \
	done
	@echo "done → $(DIST)/"

dev:
	cd $(FRONTEND) && npm run dev

test:
	go test -tags '$(TAGS)' ./...

clean:
	rm -f $(BINARY)
	rm -rf $(DIST)
	rm -rf $(FRONTEND)/dist
	rm -rf $(FRONTEND)/node_modules/.vite
