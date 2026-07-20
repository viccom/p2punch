package session

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/quic-go/quic-go"
)

// verifyQUICConn 验证 probe 返回的 *quic.Conn 是否真的能跑 stream。
//
// 解决问题：probe engine 双向 listen+dial，两端同时成功时可能各自选到不配对的
// conn（不同 4-tuple）。如果不验证，session 创建时才暴露（mainStream Accept/Open
// 失败，日志报 CONNECTION_REFUSED），浪费一次 mode 失败 + 重连。
//
// 验证方式：基于 role 做一次完整握手
//
//	(isServer=true / initiator):  AcceptStream → 读 magic
//	(isServer=false / joiner):    OpenStreamSync → 写 magic
//
// 验证用的 stream 用完即 Close。session 创建时会再 Accept/Open 一个新 stream
// （QUIC stream id 递增，不冲突）。
//
// 如果 race 让两端选到不配对的 conn，两端 verify 都会 timeout/EOF，
// 调用方据此回退到 hole punch（v4-quic）或下一个 mode（v6-quic）。
func verifyQUICConn(conn *quic.Conn, isServer bool, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var st *quic.Stream
	var err error
	if isServer {
		st, err = conn.AcceptStream(ctx)
	} else {
		st, err = conn.OpenStreamSync(ctx)
	}
	if err != nil {
		return fmt.Errorf("open verify stream: %w", err)
	}
	defer st.Close()

	const magic = "QUIROK" // 6 bytes，Quic Verify OK
	if isServer {
		buf := make([]byte, len(magic))
		if _, err := io.ReadFull(st, buf); err != nil {
			return fmt.Errorf("read magic: %w", err)
		}
		if string(buf) != magic {
			return fmt.Errorf("magic mismatch: got %q", buf)
		}
	} else {
		if _, err := st.Write([]byte(magic)); err != nil {
			return fmt.Errorf("write magic: %w", err)
		}
	}
	return nil
}
