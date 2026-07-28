// Package version 提供构建时注入（ldflags -X）的版本信息。
// 默认值（未注入）为 "dev"/"unknown"，方便本地开发与 dev build。
package version

import (
	"regexp"
	"strings"
	"testing"
)

func TestVersionString_DefaultIsDev(t *testing.T) {
	// 未注入 ldflags 时 Version="dev"
	if !strings.HasPrefix(VersionString(), "dev") {
		t.Fatalf("expected VersionString to start with 'dev' default, got %q", VersionString())
	}
}

func TestVersionString_Format(t *testing.T) {
	// VersionString 形如 "v1.2.3 (githash, date)"
	orig := struct {
		v, h, d string
	}{Version, GitHash, BuildDate}
	Version = "v1.2.3"
	GitHash = "abc1234"
	BuildDate = "2026-07-28T00:00:00Z"
	defer func() { Version = orig.v; GitHash = orig.h; BuildDate = orig.d }()

	s := VersionString()
	re := regexp.MustCompile(`^v1\.2\.3 \(abc1234, 2026-07-28T00:00:00Z\)$`)
	if !re.MatchString(s) {
		t.Errorf("format mismatch: got %q want match %s", s, re)
	}
}

func TestGetSystemInfo_ContainsRuntimeFields(t *testing.T) {
	orig := Version
	Version = "v0.1.0"
	defer func() { Version = orig }()

	info := GetSystemInfo()
	if info.Version != "v0.1.0" {
		t.Errorf("expected Version 'v0.1.0', got %q", info.Version)
	}
	if info.BinaryPath == "" {
		t.Errorf("expected non-empty BinaryPath")
	}
	if info.CPUNum <= 0 {
		t.Errorf("expected positive CPUNum, got %d", info.CPUNum)
	}
	if info.Goroutines <= 0 {
		t.Errorf("expected positive Goroutines, got %d", info.Goroutines)
	}
}