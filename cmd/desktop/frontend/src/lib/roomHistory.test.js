// 单元测试：仅测 roomHistory.js 纯函数（localStorage 桩由 happy-dom 提供）。
// 不测 Svelte 组件本身，避免引入 vite-plugin-svelte × vitest 的兼容开销；
// ConnectTab 行为契约通过"模拟用户操作序列"驱动纯函数 + onMount 时机验证。
import { describe, it, expect, beforeEach } from 'vitest'
import { loadHistory, recordHistory, removeHistory } from './roomHistory.js'

const KEY = 'p2punch.roomHistory.v1'

function seed(list) {
  localStorage.setItem(KEY, JSON.stringify(list))
}

describe('loadHistory / recordHistory 契约', () => {
  beforeEach(() => localStorage.clear())

  it('空存储返回 []', () => {
    expect(loadHistory()).toEqual([])
  })

  it('JSON 损坏 / 非数组安全回退 []', () => {
    localStorage.setItem(KEY, 'not json')
    expect(loadHistory()).toEqual([])
    localStorage.setItem(KEY, '{"oops": true}')
    expect(loadHistory()).toEqual([])
  })

  it('元素字段类型异常时回填默认值，不抛错', () => {
    // 现状合约：room 字段必须为字符串；非字符串整条被过滤。note/lastUsed 字段降级到默认值。
    seed([{ room: 123, note: null, lastUsed: 'NaN' }, null, 'string', { room: 'ok' }])
    const list = loadHistory()
    expect(list).toEqual([{ room: 'ok', note: '', lastUsed: 0 }])
  })

  it('首次记录 room + 备注后能原样读出（核心复现点）', () => {
    recordHistory('studyroom01', '家里电脑')
    const [e] = loadHistory()
    expect(e.room).toBe('studyroom01')
    expect(e.note).toBe('家里电脑')
    expect(typeof e.lastUsed).toBe('number')
  })

  it('同 room 重复记录：去重并置顶，note 取最新值', () => {
    recordHistory('roomA', '旧备注')
    recordHistory('roomB', 'b')
    recordHistory('roomA', '新备注')
    const list = loadHistory()
    expect(list.map((x) => x.room)).toEqual(['roomA', 'roomB'])
    expect(list[0].note).toBe('新备注')
  })

  it('超过 20 条时按 lastUsed 倒序截断', () => {
    for (let i = 0; i < 25; i++) recordHistory('room' + i, 'n' + i)
    const list = loadHistory()
    expect(list).toHaveLength(20)
    expect(list[0].room).toBe('room24')
  })

  it('空 room 不写库', () => {
    recordHistory('', '应被丢弃')
    expect(loadHistory()).toEqual([])
  })

  it('removeHistory 精确删除指定 room，其它不动', () => {
    recordHistory('a', 'A')
    recordHistory('b', 'B')
    removeHistory('a')
    const list = loadHistory()
    expect(list.map((x) => x.room)).toEqual(['b'])
  })

  it('loadHistory 输出中 note 始终为字符串', () => {
    seed([{ room: 'r', note: undefined }, { room: 'r2' }])
    for (const e of loadHistory()) expect(typeof e.note).toBe('string')
  })
})
