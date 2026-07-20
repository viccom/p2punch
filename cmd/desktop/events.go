package main

import wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

// 后端 → 前端 的事件名。
const (
	evtStatusChanged = "status:changed"
	evtMessageIn     = "message:in"
	evtFileIn        = "file:in"
	evtSpeedIn       = "speedtest:in"
	evtModeLog       = "mode:log"
)

// emit 推送事件给前端；ctx 未注入（startup 前）时静默忽略。
func (a *App) emit(name string, data ...interface{}) {
	if a.ctx == nil {
		return
	}
	wailsRuntime.EventsEmit(a.ctx, name, data...)
}
