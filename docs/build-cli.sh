#!/usr/bin/env bash
# CLI 构建 + 发布。dispatch: bash docs/build-cli.sh [build|publish]
# 默认 build：三架构交叉编译；publish：build + 生成 latest.json + scp 上传。
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
GO_LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

UPLOAD_DIR="px:/lhcos-data/appupdater/p2punch"
UPDATE_BASE="https://fs.px.metme.top/app/p2punch"

ACTION="${1:-build}"
TARGETS=(arm64 amd64 arm)

echo "==> vite build (embed dist)"
( cd cmd/cli/frontend && npm install --no-audit --no-fund && npm run build )

mkdir -p build

if [ "$ACTION" = "publish" ]; then
    echo "==> cross-compile + generate latest.json ($VERSION)"
    for arch in "${TARGETS[@]}"; do
        echo "==> linux/$arch"
        GOOS=linux GOARCH=$arch go build -ldflags="$GO_LDFLAGS" -trimpath -o "build/p2punchd_linux_$arch" ./cmd/cli
    done
    file build/p2punchd_linux_*
    {
        printf '{"version":"%s","date":"%s","assets":{' "$VERSION" "$DATE"
        first=1
        for arch in "${TARGETS[@]}"; do
            f="build/p2punchd_linux_$arch"
            [ -f "$f" ] || continue
            sha=$(sha256sum "$f" | cut -d' ' -f1)
            sz=$(stat -c%s "$f")
            [ $first -eq 1 ] || printf ','
            first=0
            printf '"linux/%s":{"url":"%s/p2punchd_linux_%s","sha256":"%s","size":%d}' \
                "$arch" "$UPDATE_BASE" "$arch" "$sha" "$sz"
        done
        printf '}}'
    } > build/latest.json
    echo "==> validate latest.json"
    python3 -m json.tool < build/latest.json
    echo "==> upload to $UPLOAD_DIR"
    scp -O build/p2punchd_linux_* build/latest.json "$UPLOAD_DIR"/
    echo "==> published $VERSION"
else
    for arch in "${TARGETS[@]}"; do
        echo "==> linux/$arch"
        GOOS=linux GOARCH=$arch go build -ldflags="$GO_LDFLAGS" -trimpath -o "build/p2punchd_linux_$arch" ./cmd/cli
    done
    file build/p2punchd_linux_*
    echo "==> done: build/p2punchd_linux_{arm64,amd64,arm}"
fi