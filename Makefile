BIN    := bin/denia
HELPER := bin/axhelper

.PHONY: run mock run-macos probe helper build test fmt clean

## 按配置启动（没有配置文件时自动 mock）
run:
	go run ./cmd/denia

## 强制纯 mock：假模型 + 假计算器，不联网
mock:
	go run ./cmd/denia -mock

## 真机：Swift helper + 真实屏幕（需辅助功能权限）
run-macos: $(HELPER)
	go run ./cmd/denia -host macos $(ARGS)

## 只做一次观察，验证权限与链路
probe: $(HELPER)
	go run ./cmd/denia -host macos -probe

helper: $(HELPER)

$(HELPER): helper/axhelper.swift
	@mkdir -p bin
	swiftc -O -swift-version 5 -o $(HELPER) helper/axhelper.swift \
		-framework AppKit -framework ApplicationServices

build: $(HELPER)
	go build -o $(BIN) ./cmd/denia

test:
	go test ./...

fmt:
	gofmt -w .

clean:
	rm -rf bin
