package main

import (
	"strings"
	"testing"
)

func TestValidateRoom(t *testing.T) {
	cases := []struct {
		room    string
		wantErr bool
		desc    string
	}{
		{"", true, "空"},
		{"ab", true, "太短"},
		{"abcdefg", true, "7字符（<8 边界）"},
		{"abcdefgh", false, "8字符（下界）"},
		{"abcdefghijklmnop", false, "16字符"},
		{strings.Repeat("a", 32), false, "32字符（上界）"},
		{strings.Repeat("a", 33), true, "33字符（>32）"},
		{"ABCDEF123_-", false, "大小写+数字+_-（合法）"},
		{"room space", true, "空格（非法）"},
		{"room+plus", true, "+（MQTT topic 通配符）"},
		{"room#hash", true, "#（MQTT topic 通配符）"},
		{"room/slash", true, "/（topic 分隔符）"},
		{"中文room1234", true, "非ASCII"},
	}
	for _, c := range cases {
		err := validateRoom(c.room)
		if (err != nil) != c.wantErr {
			t.Errorf("validateRoom(%q) [%s] err=%v, wantErr=%v", c.room, c.desc, err, c.wantErr)
		}
	}
}

func TestDefaultRoom(t *testing.T) {
	r1 := defaultRoom()
	r2 := defaultRoom()

	// 格式：恰好 12 字符，字符集 [0-9a-z]（base36，与随机 room [a-z0-9] 一致）
	if len(r1) != 12 {
		t.Fatalf("defaultRoom len=%d (%q), want 12", len(r1), r1)
	}
	for _, c := range r1 {
		ok := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z')
		if !ok {
			t.Errorf("defaultRoom char %q invalid in %q", c, r1)
		}
	}

	// 同进程稳定性：machineUUID 不变 → defaultRoom 不变。
	// 跨进程/重启稳定性靠 MachineGuid 恒定（系统级，无法单测，由实现保证）。
	if r1 != r2 {
		t.Errorf("defaultRoom not stable within process: %q vs %q", r1, r2)
	}

	// 合法性：默认 room 必须通过 validateRoom
	if err := validateRoom(r1); err != nil {
		t.Errorf("defaultRoom %q fails validateRoom: %v", r1, err)
	}
}
