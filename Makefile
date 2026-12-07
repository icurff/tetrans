GO ?= go
NPM ?= npm

.PHONY: frontend-install frontend-build frontend-embed test build release

frontend-install:
	cd frontend && $(NPM) ci

frontend-build: frontend-install
	cd frontend && $(NPM) run build

frontend-embed: frontend-build
	rm -rf internal/web/dist
	mkdir -p internal/web/dist
	cp -R frontend/dist/. internal/web/dist/
	touch internal/web/dist/.gitkeep

test:
	$(GO) test ./...

build: frontend-embed
	mkdir -p dist
	$(GO) build -trimpath -o dist/teletransfer ./cmd/teletransfer

release: frontend-embed
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -o dist/teletransfer ./cmd/teletransfer
