.PHONY: build test check clean

build:
	go build -trimpath -o bin/lore ./cmd/lore

test:
	go test ./...

check:
	@unformatted="$$(git ls-files -z '*.go' | xargs -0 gofmt -l)"; \
	if [ -n "$$unformatted" ]; then echo "unformatted files:"; echo "$$unformatted"; exit 1; fi
	go vet ./...
	go test -race ./...
	@tmp="$$(mktemp -d)" && CGO_ENABLED=0 go build -o "$$tmp/lore" ./cmd/lore; rc=$$?; rm -rf "$$tmp"; exit $$rc

clean:
	rm -f bin/lore
