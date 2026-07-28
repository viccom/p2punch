package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"p2punch/internal/engine"
	"p2punch/internal/misc"
	"p2punch/internal/session"
	"p2punch/internal/tunnel"
	"p2punch/internal/version"
)

// App 是 wails 绑定给前端的根对象。所有公开方法自动生成 TS 绑定。
type App struct {
	ctx context.Context // 由 startup 注入

	mu        sync.Mutex
	status    string // disconnected | connecting | connected
	transport string // secure | ""（统一 secure 后端）
	mode      string // 当前尝试/已建立的 mode
	local     string
	remote    string

	sess          session.Session
	cancelFn      context.CancelFunc
	disabled      map[string]bool
	lastModes     []string
	stopping      bool           // 只有 Disconnect() 置 true；runConnection 据此退出（区别于 session 自然结束）
	loopID        uint64         // 新 Connect 递增，旧重连循环检测不匹配自动退出
	tunnelConfigs []TunnelConfig // 用户配置的隧道（持久化 + 重连自动重建）
	receiveDir    string         // 文件接收目录；空=CWD（getter 动态读，连接后改不重连）
	persistMu     sync.Mutex     // 串行化配置文件读-改-写，防并发 Add/Remove 丢更新
}

func NewApp() *App {
	return &App{status: "disconnected", disabled: map[string]bool{}}
}

// startup 由 wails 在启动时调用，注入 context、初始化系统托盘。
// OS 文件拖拽由前端 OnFileDrop(cb, false) 直接接收（见 App.svelte），Go 侧无需注册。
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	cfg := a.LoadConfig()
	a.tunnelConfigs = cfg.TunnelConfigs // 启动加载持久化的隧道配置
	a.receiveDir = cfg.ReceiveDir       // 启动恢复文件接收目录（空=CWD）
	initSystray(a)                      // Windows 起托盘；其他平台空实现
}

// shutdown 由 wails 在退出时调用。
func (a *App) shutdown(ctx context.Context) {}

// ---- 状态 ----

func (a *App) Status() Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	return Status{State: a.status, Transport: a.transport, Mode: a.mode, Local: a.local, Remote: a.remote}
}

// Version 返回当前版本字符串（含 githash + builddate），用于 UI 显示。
// 桌面不自升级，仅展示（CLI 才有自升级）。
func (a *App) Version() string {
	return version.VersionString()
}

// currentSession 在持锁下返回当前 session（可能 nil）。
func (a *App) currentSession() session.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sess
}

func (a *App) emitStatus() { a.emit(evtStatusChanged, a.Status()) }

// ---- 连接 ----

// Connect 校验 mode 链并把连接流程交给 runConnection（重连循环）。
func (a *App) Connect(opts ConnectOpts) error {
	if err := validateRoom(opts.Room); err != nil {
		return err
	}
	modeList, err := engine.ParseModes(opts.Modes)
	if err != nil {
		return fmt.Errorf("invalid modes: %w", err)
	}
	a.mu.Lock()
	if a.status != "disconnected" {
		a.mu.Unlock()
		return errors.New("already connecting/connected; disconnect first")
	}
	a.status = "connecting"
	a.mode = ""
	a.lastModes = modeList
	a.disabled = map[string]bool{} // 新连接重置 disabled
	a.stopping = false // 新连接重置退出标志
	a.loopID++        // 递增 loopID，旧重连循环检测不匹配自动退出
	a.mu.Unlock()
	a.emitStatus()

	go a.runConnection(opts, modeList, a.loopID)
	return nil
}

// Disconnect 取消当前连接并等待 session 收尾。
func (a *App) Disconnect() {
	a.mu.Lock()
	cancel := a.cancelFn
	sess := a.sess
	a.sess = nil
	a.cancelFn = nil
	a.status = "disconnected"
	a.stopping = true // 标记主动断开，runConnection 退出重连循环
	a.transport = ""
	a.mode = ""
	a.local = ""
	a.remote = ""
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Close()
		<-sess.Done()
	}
	a.emitStatus()
}

// cancelSession 取消当前 session 但不置 stopping=true，使 runConnection 重连循环继续。
// 用于 signal 断开或对端重连时触发无缝重连（区别于用户主动 Disconnect）。
func (a *App) cancelSession() {
	a.mu.Lock()
	cancel := a.cancelFn
	sess := a.sess
	a.sess = nil
	a.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if sess != nil {
		_ = sess.Close()
	}
}

// ---- 应用层操作（转发给 session） ----

func (a *App) SendText(msg string) error {
	sess := a.currentSession()
	if sess == nil {
		return errors.New("not connected")
	}
	return sess.SendText(msg)
}

func (a *App) SendFile(path string) (session.FileTransferResult, error) {
	sess := a.currentSession()
	if sess == nil {
		return session.FileTransferResult{}, errors.New("not connected")
	}
	return sess.SendFile(path)
}

// SelectFile 弹出原生文件选择框，返回所选文件的绝对路径（前端无法直接拿真实路径，
// 故由后端用 wails runtime 的 OpenFileDialog 代选）。
func (a *App) SelectFile() (string, error) {
	return wailsRuntime.OpenFileDialog(a.ctx, wailsRuntime.OpenDialogOptions{Title: "选择文件"})
}

// SelectDir 弹出原生目录选择框，返回所选目录绝对路径（取消返回空串）。
// 前端无法直接拿真实目录路径，由后端 wails runtime OpenDirectoryDialog 代选。
func (a *App) SelectDir() (string, error) {
	return wailsRuntime.OpenDirectoryDialog(a.ctx, wailsRuntime.OpenDialogOptions{Title: "选择文件接收目录"})
}

func (a *App) Speedtest(sizeMB int) (session.SpeedtestResult, error) {
	sess := a.currentSession()
	if sess == nil {
		return session.SpeedtestResult{}, errors.New("not connected")
	}
	return sess.RunSpeedtest(sizeMB)
}

func (a *App) CreateTunnel(p tunnel.Params) (session.TunnelInfo, error) {
	sess := a.currentSession()
	if sess == nil {
		return session.TunnelInfo{}, errors.New("not connected")
	}
	return sess.CreateTunnel(p)
}

func (a *App) ListTunnels() []session.TunnelInfo {
	sess := a.currentSession()
	if sess == nil {
		return nil
	}
	return sess.ListTunnels()
}

func (a *App) CloseTunnel(id uint32) error {
	sess := a.currentSession()
	if sess == nil {
		return errors.New("not connected")
	}
	return sess.CloseTunnel(id)
}

// ---- 隧道配置（持久化 + 重连自动恢复）----
// 设计：用户配置的端口映射独立于运行时 session 持久保存（文件 + 内存）。
// AddTunnelConfig/RemoveTunnelConfig 管配置（持久化），并在已连接时同步建/关运行时隧道。
// tryConnect 连接成功后自动遍历配置重建所有隧道，实现重连自愈。

// AddTunnelConfig 添加隧道配置（持久化），并在已连接时立即建立隧道。
func (a *App) AddTunnelConfig(cfg TunnelConfig) error {
	a.mu.Lock()
	a.tunnelConfigs = append(a.tunnelConfigs, cfg)
	sess := a.sess
	a.mu.Unlock()
	a.persistTunnels()
	if sess != nil {
		go func() {
			_, _ = sess.CreateTunnel(tunnel.Params{
				Protocol: cfg.Protocol, LocalPort: cfg.LocalPort,
				TargetHost: cfg.TargetHost, TargetPort: cfg.TargetPort,
			})
		}()
	}
	return nil
}

// RemoveTunnelConfig 按索引删除隧道配置（持久化），并在已连接时关闭对应运行时隧道。
func (a *App) RemoveTunnelConfig(index int) error {
	a.mu.Lock()
	if index < 0 || index >= len(a.tunnelConfigs) {
		a.mu.Unlock()
		return fmt.Errorf("invalid tunnel index %d", index)
	}
	removed := a.tunnelConfigs[index]
	a.tunnelConfigs = append(a.tunnelConfigs[:index], a.tunnelConfigs[index+1:]...)
	sess := a.sess
	a.mu.Unlock()
	a.persistTunnels()
	if sess != nil {
		for _, t := range sess.ListTunnels() {
			if t.LocalPort == removed.LocalPort && t.Protocol == removed.Protocol {
				_ = sess.CloseTunnel(t.ID)
				break
			}
		}
	}
	return nil
}

// UpdateTunnelConfig 按索引修改隧道配置（持久化），并在已连接时拆旧运行时隧道、按新配置重建。
// 改端口或目标都得换一个隧道（运行时隧道按 LocalPort 匹配配置），故采用"拆旧+重建"而非热改。
func (a *App) UpdateTunnelConfig(index int, cfg TunnelConfig) error {
	a.mu.Lock()
	if index < 0 || index >= len(a.tunnelConfigs) {
		a.mu.Unlock()
		return fmt.Errorf("invalid tunnel index %d", index)
	}
	old := a.tunnelConfigs[index]
	a.tunnelConfigs[index] = cfg
	sess := a.sess
	a.mu.Unlock()
	a.persistTunnels()
	if sess != nil {
		// 按旧 LocalPort 关旧隧道
		for _, t := range sess.ListTunnels() {
			if t.LocalPort == old.LocalPort && t.Protocol == old.Protocol {
				_ = sess.CloseTunnel(t.ID)
				break
			}
		}
		// 按新配置建新隧道
		go func() {
			_, _ = sess.CreateTunnel(tunnel.Params{
				Protocol: cfg.Protocol, LocalPort: cfg.LocalPort,
				TargetHost: cfg.TargetHost, TargetPort: cfg.TargetPort,
			})
		}()
	}
	return nil
}

// ListTunnelConfigs 返回所有隧道配置，合并运行时状态（ID/流量/active）。
func (a *App) ListTunnelConfigs() []TunnelConfigView {
	a.mu.Lock()
	configs := make([]TunnelConfig, len(a.tunnelConfigs))
	copy(configs, a.tunnelConfigs)
	sess := a.sess
	a.mu.Unlock()
	var runtime []session.TunnelInfo
	if sess != nil {
		runtime = sess.ListTunnels()
	}
	out := make([]TunnelConfigView, 0, len(configs))
	for _, c := range configs {
		v := TunnelConfigView{
			Protocol: c.Protocol, LocalPort: c.LocalPort,
			TargetHost: c.TargetHost, TargetPort: c.TargetPort,
			AppProto: c.AppProto, User: c.User,
		}
		for _, t := range runtime {
			if t.LocalPort == c.LocalPort && t.Protocol == c.Protocol {
				v.ID, v.BytesIn, v.BytesOut, v.Active = t.ID, t.BytesIn, t.BytesOut, true
				break
			}
		}
		out = append(out, v)
	}
	return out
}

// persistTunnels 把当前 tunnelConfigs 写入配置文件（跨重启持久化）。
// persistMu 串行化 LoadConfig+SaveConfig 的读-改-写，防并发 Add/Remove 互相覆盖丢更新。
func (a *App) persistTunnels() {
	a.mu.Lock()
	snapshot := append([]TunnelConfig(nil), a.tunnelConfigs...)
	a.mu.Unlock()
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	cfg := a.LoadConfig()
	cfg.TunnelConfigs = snapshot
	_ = a.SaveConfig(cfg)
}

// SaveConnectConfig 只更新连接参数（signal/room/modes 等），保留 tunnelConfigs 不被覆盖。
// 前端 ConnectTab 必须用这个而非通用 SaveConfig——后者收到的 Config 不含隧道配置，
// 会把 AddTunnelConfig 持久化的 tunnelConfigs 覆盖成 null，导致重启丢失端口映射。
func (a *App) SaveConnectConfig(opts ConnectOpts) error {
	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	cfg := a.LoadConfig() // 读现有（含 tunnelConfigs）
	cfg.Room = opts.Room
	cfg.Modes = opts.Modes
	cfg.STUN = opts.STUN
	cfg.MQTTBrokers = opts.MQTTBrokers
	cfg.RelayServer = opts.RelayServer
	cfg.ListenPort = opts.ListenPort
	return a.SaveConfig(cfg) // 写回，tunnelConfigs 保留
}

// SetReceiveDir 设置文件接收目录：空串=恢复 CWD；非空校验存在且为目录（misc.ValidateReceiveDir）。
// 更新运行时 receiveDir（session getter 动态读，无需重连）+ 持久化（读改写，保留 tunnelConfigs）。
func (a *App) SetReceiveDir(path string) error {
	if err := misc.ValidateReceiveDir(path); err != nil {
		return err
	}
	a.mu.Lock()
	a.receiveDir = path
	a.mu.Unlock()

	a.persistMu.Lock()
	defer a.persistMu.Unlock()
	cfg := a.LoadConfig()
	cfg.ReceiveDir = path
	return a.SaveConfig(cfg)
}

// ---- 隧道应用协议启动器 ----

// OpenTunnel 按 AppProto 用系统默认程序访问隧道的本地端口。
// http/https→默认浏览器；ssh→新控制台窗口起 ssh；rdp→mstsc。
// 需隧道已建立（active），否则本地端口无监听。ssh/rdp v1 仅 Windows。
func (a *App) OpenTunnel(index int) error {
	a.mu.Lock()
	if index < 0 || index >= len(a.tunnelConfigs) {
		a.mu.Unlock()
		return fmt.Errorf("invalid tunnel index %d", index)
	}
	cfg := a.tunnelConfigs[index] // 值拷贝（LocalPort/AppProto/User 均为值类型）
	a.mu.Unlock()

	// 激活守卫：ListTunnelConfigs 内部自锁 a.mu，此处不能再持锁，否则死锁。
	views := a.ListTunnelConfigs()
	if index >= len(views) || !views[index].Active {
		return errors.New("隧道未建立，无法打开")
	}

	spec, err := buildLaunchSpec(cfg.AppProto, cfg.LocalPort, cfg.User)
	if err != nil {
		return err
	}

	// ssh/rdp v1 仅 Windows；其余平台大声报错，不静默跳过。
	if spec.kind != launchBrowser && runtime.GOOS != "windows" {
		return errors.New("ssh/rdp 启动暂仅支持 Windows")
	}

	switch spec.kind {
	case launchBrowser:
		wailsRuntime.BrowserOpenURL(a.ctx, spec.url)
	case launchRDP:
		// 无用户名→mstsc /v:；有用户名→生成临时 .rdp 文件（含 username）。
		if err := startRDP(spec); err != nil {
			return err
		}
	case launchSSH:
		// 桌面进程无控制台；优先 Windows Terminal（wt.exe），否则回退 cmd 控制台。
		if err := startSSH(spec); err != nil {
			return err
		}
	}
	return nil
}

// startSSH 在新终端窗口启动 ssh 客户端。优先 Windows Terminal（wt.exe，新标签页跑 ssh），
// 找不到则回退 cmd /c start "" 弹独立控制台窗口。桌面进程本身无控制台。
func startSSH(spec launchSpec) error {
	if wt, err := exec.LookPath("wt.exe"); err == nil {
		if err := exec.Command(wt, append([]string{spec.name}, spec.args...)...).Start(); err != nil {
			return fmt.Errorf("启动 ssh 失败: %w", err)
		}
		return nil
	}
	cmdArgs := append([]string{"/c", "start", "", spec.name}, spec.args...)
	if err := exec.Command("cmd", cmdArgs...).Start(); err != nil {
		return fmt.Errorf("启动 ssh 失败: %w", err)
	}
	return nil
}

// startRDP 启动 mstsc 连接隧道本地端口。
// 无用户名 → mstsc /v:host；有用户名 → 生成临时 .rdp 文件（含 username）后 mstsc <文件>。
// mstsc 无 /user 命令行参数，带用户名只能靠 .rdp 文件。用稳定路径（每端口一文件，覆盖不堆积），
// 避免 mstsc 异步读取与立即删除的竞态。
func startRDP(spec launchSpec) error {
	if spec.user == "" {
		if err := exec.Command("mstsc.exe", "/v:"+spec.host).Start(); err != nil {
			return fmt.Errorf("启动 mstsc 失败: %w", err)
		}
		return nil
	}
	path := rdpFilePath(spec.host)
	if err := os.WriteFile(path, []byte(rdpFileContent(spec.host, spec.user)), 0o600); err != nil {
		return fmt.Errorf("写 RDP 配置失败: %w", err)
	}
	if err := exec.Command("mstsc.exe", path).Start(); err != nil {
		return fmt.Errorf("启动 mstsc 失败: %w", err)
	}
	return nil
}

// rdpFileContent 生成 .rdp 文件内容（full address + username）。.rdp 用 CRLF 换行。
func rdpFileContent(host, user string) string {
	return "full address:s:" + host + "\r\n" + "username:s:" + user + "\r\n"
}

// rdpFilePath 返回稳定的临时 .rdp 路径（按端口区分，覆盖不堆积）。host 形如 127.0.0.1:3389。
func rdpFilePath(host string) string {
	safe := strings.ReplaceAll(host, ":", "-")
	return filepath.Join(os.TempDir(), "p2punch-rdp-"+safe+".rdp")
}

// PathStat is the JSON-serializable result of os.Stat for drag-and-drop
// pre-filtering. The frontend uses Exists/IsDir/Size to decide whether to
// PathStat 是 os.Stat 结果的可序列化快照，供前端在入队前预校验拖入的路径。
// 路径不存在返回 Exists=false（无 Err）；其余 stat 错误（如 Windows 下的 EACCES）
// 一律以 Exists=false、IsDir=false、Err=原始错误字符串返回。
type PathStat struct {
	Exists bool   `json:"exists"`
	IsDir  bool   `json:"isDir"`
	Size   int64  `json:"size"`
	Err    string `json:"err,omitempty"`
}

// StatPath 让前端在进入串行发送队列前，先拒绝目录 / 不存在 / 超大文件。
// ENOENT 报告为 Exists=false（无 Err）；其余 stat 错误以 Err 原样返回。
func (a *App) StatPath(path string) PathStat {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return PathStat{}
		}
		return PathStat{Err: err.Error()}
	}
	return PathStat{Exists: true, IsDir: info.IsDir(), Size: info.Size()}
}
