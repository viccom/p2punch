package main

import (
	"path/filepath"
	"testing"
)

// writeRoomConfig 写一个含指定 room 的配置文件，返回路径（供 NewDaemon 测试）。
func writeRoomConfig(t *testing.T, room string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cli.json")
	if err := SaveConfig(p, Config{Room: room}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	return p
}

// 未传 -room 时，NewDaemon 必须用本机 defaultRoom()，无视配置文件里的旧自定义 room。
// （需求 1：CLI 默认只能用本机 id 作为 room；旧配置 room 不再作为来源）
func TestNewDaemon_NoRoom_UsesDefaultRoom_IgnoresConfigRoom(t *testing.T) {
	p := writeRoomConfig(t, "old-custom-room")
	d, err := NewDaemon(":0", p, "", "", "")
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	want := defaultRoom()
	if d.cfg.Room != want {
		t.Fatalf("room=%q want defaultRoom %q (config room must be ignored)", d.cfg.Room, want)
	}
}

// 传 -room 时，NewDaemon 用 flag room（本次运行时生效）。
func TestNewDaemon_RoomOverride_UsesFlagRoom(t *testing.T) {
	p := writeRoomConfig(t, "old-custom-room")
	d, err := NewDaemon(":0", p, "flagroom12345", "", "")
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if d.cfg.Room != "flagroom12345" {
		t.Fatalf("room=%q want flagroom12345", d.cfg.Room)
	}
}

// -room 非法（太短）→ NewDaemon 报错（大声失败，不让非法 room 进入运行时）。
func TestNewDaemon_InvalidRoomOverride_Errors(t *testing.T) {
	p := writeRoomConfig(t, "old-custom-room")
	if _, err := NewDaemon(":0", p, "short", "", ""); err == nil {
		t.Fatal("invalid -room should error, got nil")
	}
}
