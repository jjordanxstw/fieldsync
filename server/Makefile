BIN := bin/fieldsync-server

.PHONY: all lint test build run tidy

all: lint test build

lint:
	golangci-lint run ./...

test:
	go test -race -count=1 ./...

build:
	go build -trimpath -o $(BIN) ./cmd/fieldsync-server

run:
	go run ./cmd/fieldsync-server

tidy:
	go mod tidy
