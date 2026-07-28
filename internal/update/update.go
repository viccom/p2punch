// Package update 提供 p2punch CLI 的自升级能力（基于 go-selfupdater）。
// 暴露 3 个 HTTP handler 给 cmd/cli/api.go 注册；dev build 自动禁用。
// URL 可通过 P2PUNCH_UPDATE_URL 环境变量覆盖（用于 staging / 端到端测试）。
package update

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"

	selfupdate "github.com/viccom/go-selfupdater"

	"p2punch/internal/version"
)

// defaultUpdateURL 是默认 latest.json 端点；与 docs/build-cli.sh publish 的 UPDATE_BASE 对应。
const defaultUpdateURL = "https://fs.px.metme.top/app/p2punch/latest.json"

// UpdateURL 返回当前升级源 URL；P2PUNCH_UPDATE_URL 环境变量优先（用于 staging / e2e）。
// 注意：URL 在 updater singleton 首次创建时固定（见 getUpdater 缓存），daemon 运行中
// 改 env 不会重建 updater——如需切换升级源请重启进程。
func UpdateURL() string {
	if u := os.Getenv("P2PUNCH_UPDATE_URL"); u != "" {
		return u
	}
	return defaultUpdateURL
}

// updateManager 是 updater 单例，dev build 不创建（getUpdater 返 nil）。
type updateManager struct {
	mu      sync.Mutex
	updater *selfupdate.Updater
}

var updateMgr = &updateManager{}

// getUpdater 返回单例 *selfupdate.Updater；dev build（version="dev" 或空）返 nil。
//
// dev 判定必须前置（在 nil 缓存检查之外）：否则一旦被某次非 dev 调用缓存了 updater，
// 后续 dev 调用会因 updateMgr.updater != nil 直接返回缓存、绕过 dev 禁用，转而发起
// 真实 Check() 网络请求（测试污染、生产语义错误）。
func getUpdater() *selfupdate.Updater {
	ver := version.Version
	if ver == "" || ver == "dev" {
		return nil
	}
	updateMgr.mu.Lock()
	defer updateMgr.mu.Unlock()
	if updateMgr.updater == nil {
		src := selfupdate.NewHTTPSource(UpdateURL())
		updateMgr.updater = selfupdate.New(src, ver,
			selfupdate.WithLogger(func(format string, args ...any) {
				fmt.Printf("[update] "+format+"\n", args...)
			}),
		)
	}
	return updateMgr.updater
}

// HandleCheckUpdate 是 GET /api/update/check 的 handler。
// 返回 {current, has_update, latest?, download_url?, download_size?}。
// dev build 返 {error:true, message:"dev build"}（200，便于前端统一处理）。
func HandleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "dev build",
			"current": version.Version, "has_update": false,
		})
		return
	}
	release, err := u.Check()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": err.Error(),
			"current": version.Version, "has_update": false,
		})
		return
	}
	if release == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"current": version.Version, "has_update": false, "latest": version.Version,
		})
		return
	}
	resp := map[string]any{
		"current": version.Version, "has_update": true, "latest": release.Version,
	}
	if asset, err := release.AssetForCurrentPlatform(); err == nil {
		resp["download_url"] = asset.URL
		resp["download_size"] = asset.Size
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// HandleSelfUpdate 是 POST /api/update 的 handler（异步升级）。
// 已在升级返 error。否则 Check + goroutine UpdateAndRestart，立即返 {accepted:true, new_version}。
func HandleSelfUpdate(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "dev build, cannot update",
		})
		return
	}
	if u.Progress().Snapshot().Active {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "update already in progress",
		})
		return
	}
	release, err := u.Check()
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": fmt.Sprintf("check failed: %v", err),
		})
		return
	}
	if release == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": true, "message": "already up to date",
			"current": version.Version,
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted":    true,
		"message":     "update started",
		"new_version": release.Version,
	})
	go func() {
		if err := u.UpdateAndRestart(release); err != nil {
			fmt.Printf("[update] failed: %v\n", err)
		}
	}()
}

// HandleUpdateProgress 是 GET /api/update/progress 的 handler。
// 返回 go-selfupdater ProgressState Snapshot（{active, phase, percent, downloaded, total, error?}）。
func HandleUpdateProgress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		return
	}
	u := getUpdater()
	if u == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"active": false})
		return
	}
	_ = json.NewEncoder(w).Encode(u.Progress().Snapshot())
}