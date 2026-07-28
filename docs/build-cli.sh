#!/usr/bin/env bash
# CLI 构建 + 发布。dispatch: bash docs/build-cli.sh [build|publish]
#   build（默认）：交叉编译 linux 三架构（盒子场景快速构建）
#   publish：交叉编译全平台（linux/windows/darwin，对标 moleAgent Makefile）+ 生成 latest.json + scp 上传升级服务器
#
# 依赖：GNU coreutils（stat -c%s、sha256sum）；OpenSSH 9.0+（scp -O 强制旧 SCP 协议，
#       规避 9.0+ 默认 SFTP 传 ssh 'px' 别名的兼容性问题）。macOS/BSD 的 BSD stat 需改 -f%z。
# 版本号来自 git tag：无 tag 时 git describe --always 输出纯 hash（含字母），
#       go-selfupdater.ValidateVersion 拒收 → 自升级静默失效。故 publish 强制要求有 tag。
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
BUILD=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
GO_LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$BUILD -X p2punch/internal/version.BuildDate=$DATE"

UPLOAD_DIR="px:/lhcos-data/appupdater/p2punch"
UPDATE_BASE="https://fs.px.metme.top/app/p2punch"

ACTION="${1:-build}"

# 无 tag 检测：VERSION 退化为 hash 会致自升级失效（ValidateVersion 拒收非数字段）。
if ! git describe --tags >/dev/null 2>&1; then
	if [ "$ACTION" = "publish" ]; then
		echo "ERROR: publish 需要至少一个 git tag（VERSION=$VERSION 为 hash，go-selfupdater 拒收）" >&2
		exit 1
	fi
	echo "WARNING: 无 git tag，VERSION=$VERSION 为 hash，自升级将失效（仅 build 可用）" >&2
fi

# build_asset <os/arch>：交叉编译到 build/p2punchd-{os}-{arch_tag}[.exe]。
# armv7 → GOARCH=arm GOARM=7；windows → .exe。命名对标 moleAgent Makefile release。
build_asset() {
	local target=$1
	local goos=${target%/*}
	local arch_tag=${target##*/}
	local goarch=$arch_tag goarm="" ext=""
	if [ "$goarch" = "armv7" ]; then goarch="arm"; goarm="7"; fi
	if [ "$goos" = "windows" ]; then ext=".exe"; fi
	local out="build/p2punchd-${goos}-${arch_tag}${ext}"
	echo "==> $goos/$arch_tag → $out"
	CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch GOARM=$goarm \
		go build -ldflags="$GO_LDFLAGS" -trimpath -o "$out" ./cmd/cli
}

echo "==> vite build (embed dist)"
( cd cmd/cli/frontend && npm install --no-audit --no-fund && npm run build )

mkdir -p build

if [ "$ACTION" = "publish" ]; then
	# 全平台（对标 moleAgent Makefile TARGETS）
	PUBLISH_TARGETS=(
		linux/amd64 linux/arm64 linux/armv7
		windows/amd64 windows/arm64
		darwin/amd64 darwin/arm64
	)
	echo "==> cross-compile all platforms ($VERSION)"
	for t in "${PUBLISH_TARGETS[@]}"; do build_asset "$t"; done
	file build/p2punchd-*

	# latest.json：key = "{goos}/{arch_tag}"，url 指向 UPDATE_BASE 下的二进制
	echo "==> generate latest.json"
	first=1
	{
		printf '{"version":"%s","date":"%s","assets":{' "$VERSION" "$DATE"
		for t in "${PUBLISH_TARGETS[@]}"; do
			goos=${t%/*}; arch_tag=${t##*/}
			ext=""
			[ "$goos" = "windows" ] && ext=".exe"
			f="build/p2punchd-${goos}-${arch_tag}${ext}"
			[ -f "$f" ] || continue
			sha=$(sha256sum "$f" | cut -d' ' -f1)
			sz=$(stat -c%s "$f")
			[ "$first" -eq 1 ] || printf ','
			first=0
			printf '"%s/%s":{"url":"%s/p2punchd-%s-%s%s","sha256":"%s","size":%d}' \
				"$goos" "$arch_tag" "$UPDATE_BASE" "$goos" "$arch_tag" "$ext" "$sha" "$sz"
		done
		printf '}}'
	} > build/latest.json
	echo "==> validate latest.json"
	python3 -m json.tool < build/latest.json
	echo "==> upload to $UPLOAD_DIR"
	scp -O build/p2punchd-* build/latest.json "$UPLOAD_DIR"/
	echo "==> published $VERSION"
else
	BUILD_TARGETS=(linux/amd64 linux/arm64 linux/armv7)
	echo "==> build linux targets ($VERSION)"
	for t in "${BUILD_TARGETS[@]}"; do build_asset "$t"; done
	file build/p2punchd-*
	echo "==> done: build/p2punchd-linux-*"
fi
