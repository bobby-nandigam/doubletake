.PHONY: build test race selftest web tidy clean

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

# Rebuild the WebAssembly engine + loader for the web demo (web/).
web:
	GOOS=js GOARCH=wasm go build -o web/main.wasm ./cmd/wasm
	cp "$(shell go env GOROOT)/lib/wasm/wasm_exec.js" web/wasm_exec.js
	@echo "web/ rebuilt — serve it with: (cd web && python3 -m http.server 8099)"

tidy:
	go mod tidy

clean:
	rm -rf bin
