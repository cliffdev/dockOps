.PHONY: test build run dev lint fmt-check clean

test:
	go test ./... -short -count=1

test-integration:
	go test ./... -count=1

build:
	go build -o bin/dockops ./cmd/dockops

run: build
	./bin/dockops

dev:
	docker compose up --build

fmt-check:
	@out=$$(gofmt -l ./cmd ./internal); if [ -n "$$out" ]; then echo "gofmt issues:"; echo "$$out"; exit 1; fi

lint: fmt-check
	go vet ./...

clean:
	rm -rf bin/
