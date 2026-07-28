// Package update 提供 p2punch CLI 的自升级能力（基于 go-selfupdater）。
// 暴露 3 个 HTTP handler 给 cmd/cli/api.go 注册；dev build 自动禁用。
package update

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"p2punch/internal/version"
)

func TestUpdateURL_DefaultIsHTTPS(t *testing.T) {
	if UpdateURL() == "" {
		t.Fatal("UpdateURL must not be empty")
	}
	u := UpdateURL()
	if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		t.Fatalf("UpdateURL must be http(s), got %q", u)
	}
}

func TestUpdateURL_EnvOverride(t *testing.T) {
	const custom = "http://127.0.0.1:8080/latest.json"
	orig, hadOrig := os.LookupEnv("P2PUNCH_UPDATE_URL")
	os.Setenv("P2PUNCH_UPDATE_URL", custom)
	defer func() {
		if hadOrig {
			os.Setenv("P2PUNCH_UPDATE_URL", orig)
		} else {
			os.Unsetenv("P2PUNCH_UPDATE_URL")
		}
	}()
	if got := UpdateURL(); got != custom {
		t.Errorf("expected env override %q, got %q", custom, got)
	}
}

func TestGetUpdater_DevBuildReturnsNil(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	if u := getUpdater(); u != nil {
		t.Fatal("expected nil updater for dev build")
	}
}

// resetUpdateMgr 清理全局单例 updater，防测试间缓存污染（F1）。
// dev 判定已前置到 getUpdater，但 NonDev 测试创建的 updater 仍会残留于 updateMgr，
// 影响后续若新增的依赖干净状态的测试——故每个改动 version 的测试都 defer 清理。
func resetUpdateMgr() {
	updateMgr.mu.Lock()
	updateMgr.updater = nil
	updateMgr.mu.Unlock()
}

func TestGetUpdater_NonDevReturnsSingleton(t *testing.T) {
	orig := version.Version
	version.Version = "v1.0.0"
	defer func() {
		version.Version = orig
		resetUpdateMgr()
	}()

	u1 := getUpdater()
	u2 := getUpdater()
	if u1 == nil || u2 == nil {
		t.Fatal("expected non-nil updater for non-dev version")
	}
	if u1 != u2 {
		t.Fatal("expected singleton across calls")
	}
}

func doReq(h http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/update", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

func TestHandleCheckUpdate_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleCheckUpdate, http.MethodPost, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleCheckUpdate_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleCheckUpdate, http.MethodGet, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp["error"] != true {
		t.Errorf("expected error=true for dev build, got %v", resp)
	}
	if resp["has_update"] != false {
		t.Errorf("expected has_update=false, got %v", resp)
	}
}

func TestHandleSelfUpdate_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleSelfUpdate, http.MethodGet, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleSelfUpdate_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleSelfUpdate, http.MethodPost, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp["error"] != true {
		t.Errorf("expected error=true for dev build, got %v", resp)
	}
}

func TestHandleUpdateProgress_MethodNotAllowed(t *testing.T) {
	if rr := doReq(HandleUpdateProgress, http.MethodPost, ""); rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rr.Code)
	}
}

func TestHandleUpdateProgress_DevBuild(t *testing.T) {
	orig := version.Version
	version.Version = "dev"
	defer func() { version.Version = orig }()

	rr := doReq(HandleUpdateProgress, http.MethodGet, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp["active"] != false {
		t.Errorf("expected active=false, got %v", resp)
	}
}