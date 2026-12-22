BINARY := diffdeck
PREFIX := $(HOME)/.local
BINDIR := $(PREFIX)/bin
APPDIR := $(PREFIX)/share/applications
ICONDIR := $(PREFIX)/share/icons/hicolor/scalable/apps

.PHONY: build test fuzz vet install uninstall clean

build:
	go build -trimpath -o $(BINARY) ./cmd/diffdeck

vet:
	go vet ./...

test: vet
	go test -race ./...

fuzz:
	go test -fuzz=FuzzParsePatch -fuzztime=10s ./internal/diff

install: build
	install -Dm755 $(BINARY) $(BINDIR)/$(BINARY)
	install -Dm644 internal/ui/assets/diffdeck.svg $(ICONDIR)/diffdeck.svg
	install -Dm644 packaging/diffdeck.desktop $(APPDIR)/diffdeck.desktop
	@command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database $(APPDIR) || true

uninstall:
	rm -f $(BINDIR)/$(BINARY) $(ICONDIR)/diffdeck.svg $(APPDIR)/diffdeck.desktop

clean:
	rm -f $(BINARY)
