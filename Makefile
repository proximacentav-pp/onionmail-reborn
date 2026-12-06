GO ?= go

.PHONY: all bin deb test clean

all: deb

bin:
	mkdir -p build/bin
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o build/bin/om ./cmd/om
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o build/bin/om-front ./cmd/front
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w" -o build/bin/om-voucher ./cmd/voucher

deb:
	./scripts/build-deb.sh

test:
	$(GO) test ./...

clean:
	rm -rf build
	rm -f onionmail-reborn_*.deb onionmail-reborn_*.deb.sha256
