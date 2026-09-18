#!/usr/bin/env bash
# p2punch 自升级端到端回归（mock HTTP）。
# 需：go、python3、git、GNU coreutils（sha256sum/stat -c%s）、strings。
# 主要面向 Linux CI。Windows host 上 go build -o 的 .exe 后缀与 restart 语义不同
# （UpdateAndRestart 重启的新进程是 daemon，会驻留），仅作尽力而为验证——见 test 2 注释。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d -t p2punch-e2e.XXXXXX)"
# trap 用单引号：$(cat ...) 与 $TMP 延迟到 EXIT 触发时才展开。若用双引号，命令替换会在
# trap 定义时执行（此时 srv.pid 不存在→展开为空→kill 无参失败），mock http.server 进程泄漏。
trap 'kill $(cat "$TMP/srv.pid" 2>/dev/null) 2>/dev/null; rm -rf "$TMP"' EXIT
cd "$ROOT"

HOST_OS=$(go env GOOS)
HOST_ARCH=$(go env GOARCH)
[ "$HOST_OS" = "windows" ] && EXE=".exe" || EXE=""

LDFLAGS_V1="-s -w -X p2punch/internal/version.Version=v0.1.0 -X p2punch/internal/version.GitHash=e2e1 -X p2punch/internal/version.BuildDate=2026-07-28T00:00:00Z"
LDFLAGS_V2="-s -w -X p2punch/internal/version.Version=v0.2.0 -X p2punch/internal/version.GitHash=e2e2 -X p2punch/internal/version.BuildDate=2026-07-28T01:00:00Z"

go build -ldflags="$LDFLAGS_V1" -trimpath -o "$TMP/p2punchd_v1${EXE}" ./cmd/cli

# v2 asset：当前 host platform 真编译（非 cp 冒充）。
# 早期版本用 `cp linux_binary host_binary` 冒充 windows asset，替换后 Windows PE 加载器
# 无法执行 ELF → restart 失败；曾被误诊为 go-selfupdater 库 bug，实为 mock setup 假阳性。
mkdir -p "$TMP/srv"
GOOS=$HOST_OS GOARCH=$HOST_ARCH go build -ldflags="$LDFLAGS_V2" -trimpath -o "$TMP/srv/p2punchd_${HOST_OS}_${HOST_ARCH}${EXE}" ./cmd/cli
HOST_ASSET="p2punchd_${HOST_OS}_${HOST_ARCH}${EXE}"
HOST_PLATFORM="$HOST_OS/$HOST_ARCH"
HOST_SHA=$(sha256sum "$TMP/srv/$HOST_ASSET" | cut -d' ' -f1)
HOST_SZ=$(stat -c%s "$TMP/srv/$HOST_ASSET")
# latest.json：host asset 必有；仅当 host 非 linux/amd64 时额外加 linux/amd64 asset
# （验证跨架构匹配），避免 host=linux/amd64 时产生重复 JSON 键。
HOST_ENTRY="\"$HOST_PLATFORM\":{\"url\":\"http://127.0.0.1:8080/$HOST_ASSET\",\"sha256\":\"$HOST_SHA\",\"size\":$HOST_SZ}"
if [ "$HOST_PLATFORM" != "linux/amd64" ]; then
	GOOS=linux GOARCH=amd64 go build -ldflags="$LDFLAGS_V2" -trimpath -o "$TMP/srv/p2punchd_linux_amd64" ./cmd/cli
	LINUX_SHA=$(sha256sum "$TMP/srv/p2punchd_linux_amd64" | cut -d' ' -f1)
	LINUX_SZ=$(stat -c%s "$TMP/srv/p2punchd_linux_amd64")
	LINUX_ENTRY=",\"linux/amd64\":{\"url\":\"http://127.0.0.1:8080/p2punchd_linux_amd64\",\"sha256\":\"$LINUX_SHA\",\"size\":$LINUX_SZ}"
else
	LINUX_ENTRY=""
fi
printf '{"version":"v0.2.0","date":"2026-07-28","assets":{%s%s}}\n' "$HOST_ENTRY" "$LINUX_ENTRY" > "$TMP/srv/latest.json"

# mock HTTP
(cd "$TMP/srv" && python3 -m http.server 8080) &
echo $! > "$TMP/srv.pid"
sleep 1

# test 1: -check-update 子命令
echo "=== test -check-update ==="
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json "$TMP/p2punchd_v1${EXE}" -check-update -room e2e-subcmd | grep "Update available"

# test 2: -self-update 子命令（实际升级：v0.1.0 → v0.2.0）
# 验证核心链路 download+sha256+原子替换+.old 备份（strings + .old 双断言）。
# Windows host 上 restart 会拉起新 v2 daemon 并驻留（trap 不杀它），属已知副作用；
# Linux 上 syscall.Exec 原地替换 PID，无残留。
echo "=== test -self-update ==="
cp "$TMP/p2punchd_v1${EXE}" "$TMP/p2punchd_subcmd_test${EXE}"
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json "$TMP/p2punchd_subcmd_test${EXE}" -self-update -room e2e-subcmd 2>&1 | grep -E "^Updating|^downloaded|^validating|^replacing|^updated to" || true
NEW_VER=$(strings "$TMP/p2punchd_subcmd_test${EXE}" | grep "^v0.2.0$" | head -1)
[ -n "$NEW_VER" ] && echo "OK: binary now $NEW_VER" || { echo "FAIL: binary not v0.2.0"; exit 1; }
[ -f "$TMP/p2punchd_subcmd_test${EXE}.old" ] && echo "OK: .old backup exists" || { echo "FAIL: no .old"; exit 1; }

echo "e2e OK"
