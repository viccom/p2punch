package main

import "testing"

// TestPlanAttempt_FiltersDisabled 验证 disabled 集合中的 mode 被剔除，顺序保留。
func TestPlanAttempt_FiltersDisabled(t *testing.T) {
	modes := []string{"v6-tcp", "v6-quic", "v4-quic", "v4-relay"}
	disabled := map[string]bool{"v6-tcp": true}
	got := planAttempt(modes, disabled)
	want := []string{"v6-quic", "v4-quic", "v4-relay"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, m := range want {
		if got[i] != m {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// TestPlanAttempt_Empty 验证空输入返回 nil（runConnection 据此判定无可用 mode）。
func TestPlanAttempt_Empty(t *testing.T) {
	if got := planAttempt(nil, nil); got != nil {
		t.Fatalf("planAttempt(nil,nil) = %v, want nil", got)
	}
	if got := planAttempt([]string{}, map[string]bool{}); got != nil {
		t.Fatalf("planAttempt([],{}) = %v, want nil", got)
	}
}

// TestPlanAttempt_NoneDisabled 验证无禁用时原样返回（顺序保留）。
func TestPlanAttempt_NoneDisabled(t *testing.T) {
	modes := []string{"v6-tcp", "v4-quic"}
	got := planAttempt(modes, map[string]bool{})
	if len(got) != 2 || got[0] != "v6-tcp" || got[1] != "v4-quic" {
		t.Fatalf("got %v, want [v6-tcp v4-quic]", got)
	}
}

// TestPlanAttempt_AllDisabled 验证全部禁用时返回空切片（runConnection 报 no usable modes）。
func TestPlanAttempt_AllDisabled(t *testing.T) {
	modes := []string{"v6-tcp", "v4-quic"}
	disabled := map[string]bool{"v6-tcp": true, "v4-quic": true}
	if got := planAttempt(modes, disabled); len(got) != 0 {
		t.Fatalf("got %v, want empty", got)
	}
}
