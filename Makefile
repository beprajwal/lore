.PHONY: build test check clean

build:
	go build -trimpath -o bin/lore ./cmd/lore

test:
	go test ./...

check:
	go vet ./...
	@test -z "$$(gofmt -l assets.go cmd internal)" || (gofmt -l assets.go cmd internal; exit 1)

clean:
	rm -f bin/lore
