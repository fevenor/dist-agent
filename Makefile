VERSION ?= dev
LDFLAGS := -s -w -X main.Version=$(VERSION)
OUT_DIR := dist

.PHONY: test integration test-plugin build-linux build-macos build-windows build-windows-tray build-all clean

test:
	@mkdir -p tmp/test
	TMPDIR=$(CURDIR)/tmp/test CGO_ENABLED=0 go test ./cmd/... ./internal/...
	TMPDIR=$(CURDIR)/tmp/test CGO_ENABLED=0 go vet -tags headless ./cmd/... ./internal/...

integration: build-linux
	python3 tests/integration.py

test-plugin:
	cd plugins/dsh-dist-agent && npm test

build-linux:
	@mkdir -p $(OUT_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags headless -ldflags "$(LDFLAGS)" -o $(OUT_DIR)/dist-agent-linux-amd64 ./cmd/dist-agent
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(OUT_DIR)/dist-agent-linux-amd64-desktop ./cmd/dist-agent

build-macos:
	@mkdir -p $(OUT_DIR)
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o $(OUT_DIR)/dist-agent-darwin-arm64 ./cmd/dist-agent
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(OUT_DIR)/dist-agent-darwin-amd64 ./cmd/dist-agent

build-windows:
	@mkdir -p $(OUT_DIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(OUT_DIR)/dist-agent-windows-amd64.exe ./cmd/dist-agent

build-windows-tray:
	@mkdir -p $(OUT_DIR) tmp/build
	TMPDIR=$(CURDIR)/tmp/build CGO_ENABLED=0 MYGO_LDFLAGS="$(LDFLAGS)" go run github.com/egoist/mygo/cmd/mygo@v0.11.0 build -platform windows/amd64 -skip-installer -version "$(VERSION)" -o $(OUT_DIR)/mygo-windows
	cp $(OUT_DIR)/mygo-windows/windows-amd64/dist-agent.exe $(OUT_DIR)/dist-agent-windows-amd64-tray.exe

build-all: build-linux build-macos build-windows

clean:
	rm -rf $(OUT_DIR)
