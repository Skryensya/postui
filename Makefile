.PHONY: build install test

build:
	go build -o postui .

install:
	go build -o $(HOME)/.local/bin/postui .

test:
	go test ./...
