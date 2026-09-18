// 全局响应式状态（svelte/store）。事件订阅写入，组件订阅读取。
import { writable, get } from 'svelte/store'
import { sendFile, statPath } from './api'
import { showToast } from './toast'

// 连接状态快照（对应 Go Status struct）
export const status = writable({
  state: 'disconnected', transport: '', mode: '', local: '', remote: ''
})

// 消息列表：{ dir: 'in'|'out', text, time }
export const messages = writable([])

// 测速事件：{ dir: 'in'|'out', SizeMB, Elapsed, Mbps }
export const speedResults = writable([])

// mode 尝试/失败/重连日志（字符串数组）
export const modeLogs = writable([])

// 隧道配置列表（TunnelConfigView[]，含运行时状态；后端持久化 + 重连自动恢复）
export const tunnelConfigs = writable([])

// --- 文件发送/接收 ---
// shape: { queue, active, done, received }
//   queue:    待发送（仅 status='pending'）。校验失败的文件不进队列，直接落 done + toast。
//   active:   正在发送的一项（status='sending'），发送结束立刻移入 done 并置空。
//   done:     发送历史（含成功/失败/校验拒绝），新条目置顶，最多 MAX_HISTORY 条。
//   received: 接收历史（file:in 事件），新条目置顶，最多 MAX_HISTORY 条。
// 条目都带唯一 id（单调递增），用作 Svelte {#each} key 与 removeItem 定位。
const MAX_SIZE = 1 << 30 // 1 GiB — 与 engine.MaxFileSize（internal/engine/filetransfer.go）一致
const MAX_HISTORY = 50

let _id = 0
function nextId() { return ++_id }

function baseName(p) { return p.split(/[/\\]/).pop() }

function createFiles() {
  const state = writable({ queue: [], active: null, done: [], received: [] })
  const { subscribe, update } = state

  // ticking 防重入：tick 是异步循环，若已在跑则丢弃本次触发。
  let ticking = false
  async function tick() {
    if (ticking) return
    ticking = true
    try {
      while (true) {
        const s = get(state)
        if (s.active || s.queue.length === 0) return
        const next = s.queue[0] // 队列里只有 pending，可直接取首项
        update(st => ({
          ...st,
          active: { ...next, status: 'sending', startedAt: Date.now() },
          queue: st.queue.slice(1),
        }))
        const cur = get(state).active
        if (!cur) return // 防御性：active 已被清空
        try {
          const res = await sendFile(cur.path)
          update(st => ({
            ...st,
            active: null,
            done: [{ id: cur.id, path: cur.path, name: cur.name, size: cur.size, status: 'done', result: res, time: Date.now() }, ...st.done].slice(0, MAX_HISTORY),
          }))
        } catch (e) {
          const msg = (e && e.message) || String(e)
          update(st => ({
            ...st,
            active: null,
            done: [{ id: cur.id, path: cur.path, name: cur.name, size: cur.size, status: 'failed', err: msg, time: Date.now() }, ...st.done].slice(0, MAX_HISTORY),
          }))
          showToast(`${cur.name}: ${msg}`) // 发送期失败也要可见（原先只闪 200ms 就被清空）
        }
      }
    } finally {
      ticking = false
    }
  }

  return {
    subscribe,
    async enqueuePaths(paths) {
      for (const p of paths) {
        const name = baseName(p)
        let stat
        try {
          stat = await statPath(p)
        } catch (e) {
          // IPC/绑定层异常（极少见，如 runtime 尚未就绪）也按校验失败处理，避免整批静默丢失
          stat = { err: (e && e.message) || String(e) }
        }
        let item
        if (stat.err) {
          item = { id: nextId(), path: p, name, size: 0, status: 'failed', err: stat.err }
        } else if (!stat.exists) {
          item = { id: nextId(), path: p, name, size: 0, status: 'failed', err: '路径不存在' }
        } else if (stat.isDir) {
          item = { id: nextId(), path: p, name, size: 0, status: 'failed', err: '不支持目录' }
        } else if (stat.size > MAX_SIZE) {
          item = { id: nextId(), path: p, name, size: stat.size, status: 'failed', err: '文件过大 (>1 GiB)' }
        } else {
          item = { id: nextId(), path: p, name, size: stat.size, status: 'pending' }
        }
        if (item.status === 'pending') {
          update(s => ({ ...s, queue: [...s.queue, item] }))
        } else {
          // 校验失败的不进队列、不发送，直接落历史 + 提示
          update(s => ({ ...s, done: [{ ...item, time: Date.now() }, ...s.done].slice(0, MAX_HISTORY) }))
          showToast(`${item.name}: ${item.err}`)
        }
      }
      tick()
    },
    removeItem(id) {
      // 只移除队列里的待发送项；正在发送的 active 无法中止，不动它。
      update(s => ({ ...s, queue: s.queue.filter(i => i.id !== id) }))
      tick()
    },
    addReceived(r) {
      update(s => ({ ...s, received: [{ id: nextId(), ...r, time: Date.now() }, ...s.received].slice(0, MAX_HISTORY) }))
    },
  }
}

export const files = createFiles()
