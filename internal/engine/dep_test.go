package engine

import "testing"

func TestParseModes_Default(t *testing.T) {
	got, err := ParseModes("")
	if err != nil {
		t.Fatal(err)
	}
	// tcp-v4 不在默认链（国内 <10% 成功率 + TCP SYN 爆破致网络瘫痪），可手选
	if len(got) != 4 || got[0] != "lan" || got[1] != "tcp-v6" || got[2] != "udp-v6" || got[3] != "udp-v4" {
		t.Fatalf("default chain wrong: %v", got)
	}
}

func TestParseModes_Explicit(t *testing.T) {
	got, _ := ParseModes("lan,tcp-v6")
	if len(got) != 2 || got[0] != "lan" || got[1] != "tcp-v6" {
		t.Fatalf("got %v", got)
	}
}

func TestParseModes_AllowsRelay(t *testing.T) {
	got, err := ParseModes("v4-relay")
	if err != nil {
		t.Fatalf("v4-relay should be allowed: %v", err)
	}
	if len(got) != 1 || got[0] != "v4-relay" {
		t.Fatalf("got %v", got)
	}
}

func TestDefaultModes_ExcludesRelay(t *testing.T) {
	got, _ := ParseModes("")
	for _, m := range got {
		if m == "v4-relay" {
			t.Fatal("default chain must not include v4-relay")
		}
	}
}

func TestParseModes_Unknown(t *testing.T) {
	if _, err := ParseModes("bogus"); err == nil {
		t.Fatal("expected error for unknown mode")
	}
}

func TestParseModes_Duplicate(t *testing.T) {
	if _, err := ParseModes("lan,lan"); err == nil {
		t.Fatal("expected error for duplicate")
	}
}
