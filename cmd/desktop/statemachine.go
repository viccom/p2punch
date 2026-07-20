package main

// planAttempt 返回从 modes 中剔除已禁用（disabled）mode 后的尝试列表，顺序保留。
// 纯函数，供 runConnection 调用、供 statemachine_test.go 覆盖。
func planAttempt(modes []string, disabled map[string]bool) []string {
	if len(modes) == 0 {
		return nil
	}
	out := make([]string, 0, len(modes))
	for _, m := range modes {
		if !disabled[m] {
			out = append(out, m)
		}
	}
	return out
}
