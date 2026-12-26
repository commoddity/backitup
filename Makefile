BIN := backitup
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.Version=$(VERSION)

.PHONY: build test vet lint coverage vuln install clean hooks lint-terms release release-patch release-minor

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/backitup

test:
	go test ./...

vet:
	go vet ./...

lint: vet
	gofmt -l . | tee /dev/stderr | wc -l | grep -qx 0
	staticcheck ./...

coverage:
	scripts/check-coverage.sh 60

vuln:
	govulncheck ./...

lint-terms:
	scripts/check-private-terms.sh --all

hooks:
	@if command -v lefthook >/dev/null 2>&1; then \
		lefthook install && echo "hooks: lefthook installed"; \
	else \
		scripts/install-hooks.sh; \
	fi

install:
	CGO_ENABLED=0 go install -trimpath -ldflags '$(LDFLAGS)' ./cmd/backitup

release:
	@test -n "$(TAG)" || { echo "usage: make release TAG=v1.2.3" >&2; exit 1; }
	git tag -a "$(TAG)" -m "$(TAG)"
	git push origin "$(TAG)"

release-patch:
	scripts/release.sh patch

release-minor:
	scripts/release.sh minor

clean:
	rm -f $(BIN)
