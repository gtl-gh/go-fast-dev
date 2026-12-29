.PHONY: fmt vet lint test bench build check

export GOTOOLCHAIN=auto

fmt:
	@test -z "$$(gofmt -l .)"

vet:
	go vet ./...

lint:
	golangci-lint run

test:
	go test -race -count=1 -shuffle=on -coverprofile=coverage.out ./...

bench:
	go test -run=^$$ -bench=. -benchmem ./desensitize ./web ./dbx

build:
	CGO_ENABLED=0 GOOS=linux go build ./...
	CGO_ENABLED=0 GOOS=windows go build ./...

check: fmt vet test build
