// 订阅后端 wails 事件，写入 svelte store。在 App.svelte onMount 调一次。
import { EventsOn } from '../../wailsjs/runtime/runtime'
import { status, messages, files, speedResults, modeLogs } from './stores'

const MAX = 200 // 每类列表最多保留条数，防无限增长

function push(store, item) {
  store.update(arr => {
    const next = [...arr, item]
    return next.length > MAX ? next.slice(next.length - MAX) : next
  })
}

export function startEventListeners() {
  // 隧道配置由后端持久化 + 重连自动重建，前端不在断开时清空（保留用户配置）。
  // TunnelsTab 在连接成功时主动刷新 ListTunnelConfigs 以展示重建状态。
  EventsOn('status:changed', (s) => status.set(s))
  EventsOn('message:in', (text) => push(messages, { dir: 'in', text, time: Date.now() }))
  EventsOn('file:in', (r) => files.addReceived(r))
  EventsOn('speedtest:in', (r) => push(speedResults, { dir: 'in', ...r }))
  EventsOn('mode:log', (msg) => push(modeLogs, msg))
}
