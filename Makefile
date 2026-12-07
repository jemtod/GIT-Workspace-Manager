VERSION ?= 0.1.0

.PHONY: build test check clean

build:
	go build -buildvcs=false -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/gwm ./cmd/gwm

test:
	go test ./...

check:
	go vet ./...
	go test -race ./...

clean:
	go clean
	rm -f bin/gwm bin/gwm.exe
