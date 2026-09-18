#!/usr/bin/env bash
# p2punch 一键构建 + 发布（Windows Git Bash / Linux 均可）。
#
# 用法： bash build.sh [all|cli|relay|desktop|publish]    默认 all
#   all      cli + relay + desktop
#   cli      CLI daemon 交叉编译（windows×{amd64,arm64} + linux×{amd64,arm64,armv7}，版本注入）
#   relay    relaysrv 交叉编译（windows/linux × amd64）
#   desktop  wails build（windows/amd64，本机 CGO，wails 自动 npm build+embed+go build，版本注入）
#   publish  CLI 全平台（linux/windows/darwin × amd64/arm64/armv7）+ latest.json + scp 上传升级服务器
#
# 产物目录：build/（.gitignore 已忽略）
# 依赖：GNU coreutils（stat -c%s、sha256sum）；publish 另需 OpenSSH 9.0+（scp -O）+ ssh 别名 px。
#       macOS/BSD 的 BSD stat 需改 -f%z。
# 版本号来自 git tag：无 tag 时退化为 hash（含字母），go-selfupdater.ValidateVersion 拒收
#       → publish 强制要求 tag；build 仅 warning。
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$ROOT"
BUILD="$ROOT/build"
mkdir -p "$BUILD"

# 版本注入（ldflags -X internal/version）+ release 优化（去符号表/DWARF/编译路径）
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo dev)
GIT_HASH=$(git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
GO_LDFLAGS="-s -w -X p2punch/internal/version.Version=$VERSION -X p2punch/internal/version.GitHash=$GIT_HASH -X p2punch/internal/version.BuildDate=$DATE"

# 升级服务器（publish 用；与 internal/update.defaultUpdateURL 对应）
UPLOAD_DIR="px:/lhcos-data/appupdater/p2punch"
UPDATE_BASE="https://fs.px.metme.top/app/p2punch"

ACTION="${1:-all}"

# 无 tag 检测：VERSION 退化为 hash 会致自升级失效（ValidateVersion 拒收非数字段）。
if ! git describe --tags >/dev/null 2>&1; then
	if [ "$ACTION" = "publish" ]; then
		echo "ERROR: publish 需要至少一个 git tag（VERSION=$VERSION 为 hash，go-selfupdater 拒收）" >&2
		exit 1
	fi
	echo "WARNING: 无 git tag，VERSION=$VERSION 为 hash，自升级将失效（仅 build 可用）" >&2
fi

# build_go <name> <pkg> <goos> <goarch> [goarm]：交叉编译到 build/<name>-<os>-<arch>[v7][.exe]。
# armv7 → GOARCH=arm GOARM=7；windows → .exe。CGO_ENABLED=0 纯静态，无需交叉 C 工具链。
build_go() {
	local name=$1 pkg=$2 goos=$3 goarch=$4 goarm=${5:-}
	local ext=''; [[ $goos == windows ]] && ext='.exe'
	local arch=$goarch; [[ -n $goarm ]] && arch="${goarch}v${goarm}" # arm+GOARM=7 → armv7
	local out="$BUILD/${name}-${goos}-${arch}${ext}"
	printf '  → %s\n' "${out#"$ROOT/"}"
	local env=(GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0)
	[[ -n $goarm ]] && env+=(GOARM="$goarm")
	env "${env[@]}" go build -trimpath -ldflags="$GO_LDFLAGS" -o "$out" "$pkg"
}

build_cli_frontend() {
	echo '[cli] 构建前端 dist（平台无关，embed 进各平台二进制）'
	( cd cmd/cli/frontend
	  [[ -d node_modules ]] || npm install --silent
	  npm run build )
}

build_cli() {
	build_cli_frontend
	echo '[cli] 交叉编译 5 目标（windows 无 armv7：Go 不支持 windows/arm）'
	build_go p2punchd ./cmd/cli windows amd64
	build_go p2punchd ./cmd/cli windows arm64
	build_go p2punchd ./cmd/cli linux   amd64
	build_go p2punchd ./cmd/cli linux   arm64
	build_go p2punchd ./cmd/cli linux   arm 7
}

build_relay() {
	echo '[relay] 交叉编译 2 目标'
	build_go relaysrv ./cmd/relaysrv windows amd64
	build_go relaysrv ./cmd/relaysrv linux   amd64
}

build_desktop() {
	echo '[desktop] wails build (windows/amd64，本机 CGO；wails 自动 npm build + embed + go build)'
	( cd cmd/desktop && wails build -platform windows/amd64 -ldflags "$GO_LDFLAGS" )
	cp cmd/desktop/build/bin/desktop.exe "$BUILD/p2punch-desktop_windows_amd64.exe"
	printf '  → %s\n' "build/p2punch-desktop_windows_amd64.exe"
}

# publish：CLI 全平台 + latest.json + scp（自升级发布到升级服务器）
publish() {
	echo "[publish] 交叉编译 CLI 全平台 ($VERSION)"
	rm -f "$BUILD"/p2punchd-* "$BUILD"/latest.json   # 清旧 CLI 产物，避免上传陈旧文件
	# 全平台目标（对标 moleAgent Makefile）：os/arch 或 os/armv7
	local targets=(
		"linux/amd64" "linux/arm64" "linux/armv7"
		"windows/amd64" "windows/arm64"
		"darwin/amd64" "darwin/arm64"
	)
	build_cli_frontend
	for t in "${targets[@]}"; do
		local goos=${t%/*} arch_tag=${t##*/}
		local goarch=$arch_tag goarm=""
		[[ $arch_tag == armv7 ]] && { goarch=arm; goarm=7; }
		build_go p2punchd ./cmd/cli "$goos" "$goarch" "$goarm"
	done

	# latest.json：key = "{goos}/{arch_tag}"，url 指向 UPDATE_BASE 下的二进制
	echo '[publish] 生成 latest.json'
	local first=1
	{
		printf '{"version":"%s","date":"%s","assets":{' "$VERSION" "$DATE"
		for t in "${targets[@]}"; do
			local goos=${t%/*} arch_tag=${t##*/}
			local ext=''; [[ $goos == windows ]] && ext='.exe'
			local f="$BUILD/p2punchd-${goos}-${arch_tag}${ext}"
			[[ -f "$f" ]] || continue
			local sha=$(sha256sum "$f" | cut -d' ' -f1)
			local sz=$(stat -c%s "$f")
			[[ $first -eq 1 ]] || printf ','
			first=0
			printf '"%s/%s":{"url":"%s/p2punchd-%s-%s%s","sha256":"%s","size":%d}' \
				"$goos" "$arch_tag" "$UPDATE_BASE" "$goos" "$arch_tag" "$ext" "$sha" "$sz"
		done
		printf '}}'
	} > "$BUILD/latest.json"
	echo '[publish] 校验 latest.json'
	python3 -m json.tool < "$BUILD/latest.json" >/dev/null && echo '  json OK'
	echo "[publish] 上传到 $UPLOAD_DIR"
	scp -O "$BUILD"/p2punchd-* "$BUILD/latest.json" "$UPLOAD_DIR"/
	echo "[publish] 发布完成: $VERSION"
}

case "$ACTION" in
	all)     build_cli; build_relay; build_desktop ;;
	cli)     build_cli ;;
	relay)   build_relay ;;
	desktop) build_desktop ;;
	publish) publish ;;
	*) echo "usage: bash build.sh [all|cli|relay|desktop|publish]" >&2; exit 1 ;;
esac

echo; echo '✓ 完成，产物清单（build/）：'
ls -1 "$BUILD" | sed 's/^/  /'
