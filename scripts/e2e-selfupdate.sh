#!/usr/bin/env bash
# p2punch 自升级端到端回归（mock HTTP，跨平台 host + linux asset）。
# 需：go、python3、git。Mock 用 python http.server，不需真实 ssh。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d -t p2punch-e2e.XXXXXX)"
trap "kill $(cat $TMP/srv.pid 2>/dev/null) 2>/dev/null; rm -rf '$TMP'" EXIT
cd "$ROOT"

# 编译 v1 + v2（用当前 host GOOS/GOARCH 跑 v1，linux/amd64 作 v2 asset）
HOST_OS=$(go env GOOS)
HOST_ARCH=$(go env GOARCH)

LDFLAGS_V1="-s -w -X p2punch/internal/version.Version=v0.1.0 -X p2punch/internal/version.GitHash=e2e1 -X p2punch/internal/version.BuildDate=2026-07-28T00:00:00Z"
go build -ldflags="$LDFLAGS_V1" -trimpath -o "$TMP/p2punchd_v1" ./cmd/cli

LDFLAGS_V2="-s -w -X p2punch/internal/version.Version=v0.2.0 -X p2punch/internal/version.GitHash=e2e2 -X p2punch/internal/version.BuildDate=2026-07-28T01:00:00Z"
mkdir -p "$TMP/srv"
GOOS=linux GOARCH=amd64 go build -ldflags="$LDFLAGS_V2" -trimpath -o "$TMP/srv/p2punchd_linux_amd64" ./cmd/cli

# 生成 latest.json（含 linux/amd64 + 当前 host platform）
SHA=$(sha256sum "$TMP/srv/p2punchd_linux_amd64" | cut -d' ' -f1)
SZ=$(stat -c%s "$TMP/srv/p2punchd_linux_amd64")
printf '{"version":"v0.2.0","date":"2026-07-28","assets":{"linux/amd64":{"url":"http://127.0.0.1:8080/p2punchd_linux_amd64","sha256":"%s","size":%d},"%s/%s":{"url":"http://127.0.0.1:8080/p2punchd_%s_%s","sha256":"%s","size":%d}}}\n' \
    "$SHA" "$SZ" "$HOST_OS" "$HOST_ARCH" "$HOST_OS" "$HOST_ARCH" "$SHA" "$SZ" \
    > "$TMP/srv/latest.json"
# 补 v2 当前平台二进制
if [ "$HOST_OS" = "windows" ]; then V2_EXT=".exe"; else V2_EXT=""; fi
cp "$TMP/srv/p2punchd_linux_amd64" "$TMP/srv/p2punchd_${HOST_OS}_${HOST_ARCH}${V2_EXT}"

# mock HTTP
(cd "$TMP/srv" && python3 -m http.server 8080) &
echo $! > "$TMP/srv.pid"
sleep 1

# test 1: -check-update 子命令
echo "=== test -check-update ==="
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json "$TMP/p2punchd_v1" -check-update -room e2e-subcmd | grep "Update available"

# test 2: -self-update 子命令（实际升级：v0.1.0 → v0.2.0）
echo "=== test -self-update ==="
cp "$TMP/p2punchd_v1" "$TMP/p2punchd_subcmd_test"
P2PUNCH_UPDATE_URL=http://127.0.0.1:8080/latest.json "$TMP/p2punchd_subcmd_test" -self-update -room e2e-subcmd 2>&1 | grep -E "^Updating|^downloaded|^validating|^replacing|^updated to" || true
NEW_VER=$(strings "$TMP/p2punchd_subcmd_test" | grep "^v0.2.0$" | head -1)
[ -n "$NEW_VER" ] && echo "OK: binary now $NEW_VER" || { echo "FAIL: binary not v0.2.0"; exit 1; }
[ -f "$TMP/p2punchd_subcmd_test.old" ] && echo "OK: .old backup exists" || { echo "FAIL: no .old"; exit 1; }

echo "e2e OK"
