BINARY  := deepseek-agy
PREFIX  ?= $(HOME)/.local
BINDIR  := $(PREFIX)/bin

.PHONY: all build test vet install uninstall launch doctor smoke clean

all: build

build:
	go build -trimpath -o $(BINARY) ./cmd/deepseek-agy

test:
	go test -count=1 -race ./...

vet:
	go vet ./...

install: build
	@mkdir -p "$(BINDIR)"
	install -m 0755 $(BINARY) "$(BINDIR)/$(BINARY)"
	@echo "installed $(BINDIR)/$(BINARY)"

uninstall:
	rm -f "$(BINDIR)/$(BINARY)"
	@echo "removed $(BINDIR)/$(BINARY)"

launch:
	./scripts/launch-agy.sh

doctor:
	go run ./cmd/deepseek-agy doctor

smoke:
	go run ./cmd/deepseek-agy smoke

clean:
	rm -f $(BINARY)
