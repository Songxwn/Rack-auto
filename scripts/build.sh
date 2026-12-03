#!/usr/bin/env bash
set -euo pipefail
# 固定用 Go 1.27 工具链，避开本机 Go 安装不完整时缺 unicode/norm 表。
export GOTOOLCHAIN="${GOTOOLCHAIN:-go1.27.4}"
export GOPROXY="${GOPROXY:-https://goproxy.cn,direct}"
mkdir -p bin
go build -trimpath -ldflags "-s -w" -o bin/rackauto ./cmd/rackauto
go build -trimpath -ldflags "-s -w" -o bin/rackauto-agent ./cmd/rackauto-agent
echo "ok: bin/rackauto  bin/rackauto-agent"
