# OpenClash 控制面引擎
# 版本单点来自 ../../metadata.json, 与 build.py 的 version-gate 对齐
VERSION := $(shell python3 -c 'import json;print(json.load(open("../metadata.json"))["version"])')
GO ?= /usr/local/go/bin/go
OUT ?= ../bins/openclash-x86_64

.PHONY: all build-go version clean

all: build-go

version:
	@echo $(VERSION)

build-go:
	cd . && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build \
		-ldflags "-X main.Version=$(VERSION) -s -w" -o $(OUT) .
	@echo "built $(OUT) version=$(VERSION)"
	@$(GO) version

clean:
	rm -f $(OUT)
