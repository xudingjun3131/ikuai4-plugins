GO ?= go
VERSION ?= $(shell jq -r '.version' ../metadata.json)
BINARY := ../bins/tvbox-x86_64

.PHONY: build test vet static-gate

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -ldflags "-X main.Version=$(VERSION) -s -w" -o $(BINARY) .

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

static-gate: build
	python3 -c 'import re; from pathlib import Path; d=Path("$(BINARY)").read_bytes(); assert b"ld-linux" not in d; assert b"ld-musl" not in d; assert set(re.findall(rb"-X main\.Version=([0-9][0-9A-Za-z._+-]*)", d)) == {b"$(VERSION)"}; print("static/version PASS")'
