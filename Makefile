ifeq ($(OS),Windows_NT)
EXE     := .exe
PREFIX  ?= $(if $(USERPROFILE),$(subst \,/,$(USERPROFILE)),$(HOME))/.local
else
EXE     :=
PREFIX  ?= $(HOME)/.local
endif

BINARY  := deepseek-agy$(EXE)
BINDIR  := $(PREFIX)/bin

.PHONY: all build build-windows test vet install uninstall launch doctor smoke clean

all: build

build:
	go build -trimpath -o $(BINARY) ./cmd/deepseek-agy

build-windows:
	GOOS=windows GOARCH=amd64 go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy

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
ifeq ($(OS),Windows_NT)
	powershell -NoProfile -ExecutionPolicy Bypass -File scripts/launch-agy.ps1
else
	./scripts/launch-agy.sh
endif

doctor:
	go run ./cmd/deepseek-agy doctor

smoke:
	go run ./cmd/deepseek-agy smoke

clean:
	rm -f deepseek-agy deepseek-agy.exe
