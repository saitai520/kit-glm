#!/bin/bash

readonly APP=kit-glm-refresh
readonly BAR=kit-glm-menubar

# 优化编译标志：移除调试信息、符号表、build ID，并修剪路径
LDFLAGS="-w -s -buildid="

if [ $# -eq 0 ]; then
	go build -ldflags "$LDFLAGS" -trimpath -o $APP ./cmd/$APP
	cp -rf $APP ~/bin/$APP
	# GOOS=windows GOARCH=amd64 go build -ldflags "-w -s" -o /mnt/d/.go/bin/$APP.exe ./cmd/$APP
	# GOOS=darwin GOARCH=arm64 go build -ldflags "-w -s" -trimpath -o bin/$APP-xos-arm ./cmd/$APP
	# 菜单栏（仅 darwin）
	go build -ldflags "$LDFLAGS" -trimpath -o $BAR ./cmd/$BAR
	cp -rf $BAR ~/bin/$BAR
else
	go build -ldflags "$LDFLAGS -X main.env=${1}" -trimpath -o $APP ./cmd/$APP
	# upx --best $APP >/dev/null
	cp -rf $APP ~/bin/$APP
	# GOOS=windows GOARCH=amd64 go build -ldflags "-w -s -X main.env=${1}" -o /mnt/d/.go/bin/$APP.exe ./cmd/$APP
	# GOOS=darwin GOARCH=arm64 go build -ldflags "-w -s -X main.env=${1}" -o /mnt/d/.go/bin/$APP.exe ./cmd/$APP
fi
