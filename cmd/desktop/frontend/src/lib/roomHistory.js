// desktop room 历史记录：纯浏览器 localStorage，不碰 Go 后端与网络。
//
// room 是 MQTT 信令 topic 派生 + PSK 来源，明文存于 localStorage 由需求明确接受；
// 不要把其他敏感信息塞进 note。JSON 损坏 / localStorage 禁用时安全回退空列表，
// 保证页面永远可用（文档 §3.2）。
const KEY = 'p2punch.roomHistory.v1'
const MAX = 20

// loadHistory 读取历史；任何异常（缺失 / JSON 损坏 / 元素结构异常）回退 []。
export function loadHistory() {
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw) return []
    const arr = JSON.parse(raw)
    if (!Array.isArray(arr)) return []
    return arr
      .filter(x => x && typeof x.room === 'string')
      .map(x => ({
        room: x.room,
        note: typeof x.note === 'string' ? x.note : '',
        lastUsed: Number(x.lastUsed) || 0,
      }))
  } catch {
    return []
  }
}

function save(list) {
  try {
    localStorage.setItem(KEY, JSON.stringify(list))
  } catch {
    // 配额满 / 隐私模式禁用 localStorage：静默跳过，不阻塞连接主流程。
  }
}

// recordHistory 记录一次 room 使用：同 room 去重并置顶，截断到 MAX 条。
// 在连接请求被接受后调用（第一版语义：记录"用过"，不等真正握手成功）。
export function recordHistory(room, note) {
  if (!room) return
  const list = loadHistory().filter(x => x.room !== room)
  list.unshift({ room, note: note || '', lastUsed: Date.now() })
  save(list.slice(0, MAX))
}

// removeHistory 删除单条历史（仅影响 localStorage 下拉，不动 Go 配置）。
export function removeHistory(room) {
  save(loadHistory().filter(x => x.room !== room))
}
