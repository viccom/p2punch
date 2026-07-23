#!/usr/bin/env bash
# p2punch 一键交叉编译（Windows Git Bash 运行）
#
# 产物（仓库根 _release/）：
#   cli      windows × {amd64,arm64}   linux × {amd64,arm64,armv7}   (5)
#           注：Go 不支持 GOOS=windows GOARCH=arm（仅 windows/{386,amd64,arm64}），故 Windows 无 armv7。
#   relay    windows / linux × amd64                     (2)
#   desktop  windows/amd64                               (1)   仅 wails build（需本机 CGO）
#
# 用法： bash build.sh [all|cli|relay|desktop]    默认 all
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
RELEASE="$ROOT/_release"
mkdir -p "$RELEASE"

# release 优化：去符号表/DWARF + 去编译机绝对路径（与 nattraversal release 约定一致）
LDFLAGS='-s -w'
TRIMPATH='-trimpath'

# 交叉编译纯 Go 二进制：CGO_ENABLED=0 纯静态，任意 GOOS/GOARCH 无需交叉 C 工具链。
build_go() {
  local name=$1 pkg=$2 goos=$3 goarch=$4 goarm=${5:-}
  local ext=''; [[ $goos == windows ]] && ext='.exe'
  local arch=$goarch; [[ -n $goarm ]] && arch="${goarch}v${goarm}" # arm+GOARM=7 → armv7
  local out="$RELEASE/${name}_${goos}_${arch}${ext}"
  printf '  → %s\n' "${out#"$ROOT/"}"
  local env=(GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0)
  [[ -n $goarm ]] && env+=(GOARM="$goarm")
  env "${env[@]}" go build $TRIMPATH -ldflags="$LDFLAGS" -o "$out" "$pkg"
}

build_cli() {
  echo '[cli] 构建前端 dist（平台无关，embed 进各平台二进制）'
  # dist 已 tracked，但源码（如 ChatTab.svelte）改动后需重建 dist 才会进新二进制。
  ( cd cmd/cli/frontend
    [[ -d node_modules ]] || npm install --silent
    npm run build )
  echo '[cli] 交叉编译 5 目标（windows 无 armv7：Go 不支持 windows/arm）'
  build_go p2punch-cli ./cmd/cli windows amd64
  build_go p2punch-cli ./cmd/cli windows arm64
  build_go p2punch-cli ./cmd/cli linux   amd64
  build_go p2punch-cli ./cmd/cli linux   arm64
  build_go p2punch-cli ./cmd/cli linux   arm 7
}

build_relay() {
  echo '[relay] 交叉编译 2 目标'
  build_go relay ./cmd/relaysrv windows amd64
  build_go relay ./cmd/relaysrv linux   amd64
}

build_desktop() {
  echo '[desktop] wails build (windows/amd64，本机 CGO，wails 自动 npm build + embed + go build)'
  ( cd cmd/desktop && wails build -platform windows/amd64 )
  cp cmd/desktop/build/bin/desktop.exe "$RELEASE/p2punch-desktop_windows_amd64.exe"
  printf '  → %s\n' "_release/p2punch-desktop_windows_amd64.exe"
}

case "${1:-all}" in
  all)     build_cli; build_relay; build_desktop ;;
  cli)     build_cli ;;
  relay)   build_relay ;;
  desktop) build_desktop ;;
  *) echo "usage: bash build.sh [all|cli|relay|desktop]" >&2; exit 1 ;;
esac

echo; echo '✓ 完成，产物清单：'
ls -1 "$RELEASE"
