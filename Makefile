.PHONY: all build test fmt vet tidy clean check

all: build

build:
	go build ./...

test:
	go test -race ./...

fmt:
	go tool gofumpt -l -w . 2>/dev/null || gofmt -l -w .

vet:
	go vet ./...

tidy:
	go mod tidy

clean:
	rm -rf build dist coverage.out

# What CI runs. Push and read CI rather than running this locally.
check: vet test
