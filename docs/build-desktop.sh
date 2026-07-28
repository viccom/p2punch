#!/usr/bin/env bash
# 桌面 wails build，注入版本号（不入 latest.json，桌面不自升级）。
set -euo pipefail
cd "$(dirname "$0")/../cmd/desktop"

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

wails build -ldflags "$LDFLAGS"