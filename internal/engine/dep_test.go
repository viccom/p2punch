package engine

import "testing"

func TestParseModes_Default(t *testing.T) {
	got, err := ParseModes("")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0] != "lan" || got[3] != "v4-tcp" {
		t.Fatalf("default chain wrong: %v", got)
	}
}

func TestParseModes_Explicit(t *testing.T) {
	got, _ := ParseModes("lan,v4-udp")
	if len(got) != 2 || got[0] != "lan" || got[1] != "v4-udp" {
		t.Fatalf("got %v", got)
	}
}

func TestParseModes_RejectsRelay(t *testing.T) {
	if _, err := ParseModes("v4-relay"); err == nil {
		t.Fatal("expected error: p2punch has no relay")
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
