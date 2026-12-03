.PHONY: build test race selftest tidy clean

build:
	go build -o bin/doubletake ./cmd/doubletake

test:
	go test ./...

# The engine is single-threaded by contract, but run under -race anyway to
# catch any accidental goroutine or shared-state mistake as the tool grows.
race:
	go test -race ./...

selftest: build
	./bin/doubletake selftest

tidy:
	go mod tidy

clean:
	rm -rf bin
