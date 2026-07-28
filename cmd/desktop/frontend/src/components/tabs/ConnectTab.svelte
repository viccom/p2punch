<script>
  import { get } from 'svelte/store'
  import { onMount } from 'svelte'
  import { modeLogs, status } from '../../lib/stores'
  import { connect, disconnect, loadConfig, saveConnectConfig } from '../../lib/api'
  import { showToast } from '../../lib/toast'
  import { loadHistory, recordHistory, removeHistory } from '../../lib/roomHistory'
  import { Version } from '../../../wailsjs/go/main/App'

  // 与 internal/engine/dep.go 的 DefaultModes / validModes 保持一致（顺序即默认链）
  // 与 internal/engine AllModes / DefaultModes 一致（前后端命名统一，无别名映射）
  const MODE_LIST = ['lan', 'tcp-v6', 'udp-v6', 'udp-v4', 'tcp-v4', 'v4-relay']

  let room = '', modes = '', stun = '', mqttBrokers = '', relay = ''
  let note = '', history = []
  let err = '', busy = false
  let selected = new Set()
  let appVersion = ''

  onMount(async () => {
    try {
      appVersion = await Version()
    } catch (e) { appVersion = '' }
    try {
      const cfg = await loadConfig()
      room = cfg.room || ''; modes = cfg.modes || ''
      stun = cfg.stun || ''; mqttBrokers = cfg.mqttBrokers || ''
      relay = cfg.relayServer || ''
      history = loadHistory()
      // 当前 room 命中历史时回填备注：避免重启后输入框看起来"丢备注"。
      // 仅在 onMount 内执行一次，不覆盖用户后续任何手动输入。
      const matched = history.find(h => h.room === room)
      if (matched) note = matched.note || ''
      // 回填多选状态：只认合法 udp-* 名。旧 quic-* 配置不映射（前后端命名一致），
      // 用户重新点 chip 即可，保存后 modes 自然更新为 udp-*。
      selected = new Set(modes.split(',').map(s => s.trim()).filter(s => MODE_LIST.includes(s)))
    } catch (e) {}
  })

  // chip 选中结果按固定顺序写回 modes 输入框（输入框仍可手动编辑覆盖）
  function syncModes() {
    modes = MODE_LIST.filter(m => selected.has(m)).join(',')
  }
  function toggleMode(m) {
    const next = new Set(selected)
    if (next.has(m)) next.delete(m); else next.add(m)
    selected = next
    syncModes()
  }

  async function doConnect() {
    err = ''
    if (room.length < 8 || room.length > 32) {
      err = `room 需 8-32 字符（当前 ${room.length}）`
      return
    }
    if (!/^[a-zA-Z0-9_-]+$/.test(room)) {
      err = 'room 仅允许字母数字、-、_'
      return
    }
    busy = true
    try {
      await connect({ room, modes, stun, mqttBrokers, relayServer: relay, listenPort: 0 })
      await saveConnectConfig({ room, modes, stun, mqttBrokers, relayServer: relay, listenPort: 0 })
      // 连接请求被接受后记录到历史（第一版语义：记录"用过"，不等真正握手成功）
      recordHistory(room, note)
      history = loadHistory()
    } catch (e) { err = String(e) }
    finally { busy = false }
  }

  async function doDisconnect() {
    err = ''
    try { await disconnect() } catch (e) { err = String(e) }
  }

  // 生成 16 位随机房间号（小写字母+数字）。房间号即 MQTT 信令 PSK，不能含空格。
  function randomRoom() {
    const chars = 'abcdefghijklmnopqrstuvwxyz0123456789'
    const buf = new Uint8Array(16)
    crypto.getRandomValues(buf)
    let s = ''
    for (let i = 0; i < 16; i++) s += chars[buf[i] % chars.length]
    room = s
  }

  // 从历史下拉选择：填充 room + 备注，重置 select 允许重复选同一项。
  function pickHistory(e) {
    const r = e.currentTarget.value
    const h = history.find(x => x.room === r)
    if (h) { room = h.room; note = h.note || '' }
    e.currentTarget.value = ''
  }

  // editCurrentHistory 等价于 pickHistory：把当前行的 room + note 灌入输入框。
  // 拆出来后 ✎ 按钮与 🗑 按钮各司其职，语义更清晰；不改 onMount / Connect 路径。
  function editCurrentHistory() {
    const h = history.find(x => x.room === room)
    if (h) { room = h.room; note = h.note || '' }
  }

  // 从历史移除当前 room（仅影响 localStorage 下拉，不动 Go 配置）。
  function removeCurrentHistory() {
    if (!history.some(h => h.room === room)) return
    removeHistory(room)
    history = loadHistory()
  }

  // saveNote 仅写入 room 历史中的 note（不触网、不动 Go 配置）：
  // 用户改完备注后无需点 Connect 即可固化到 localStorage。
  // 仅在当前 room 命中历史时启用，避免误创建空 note 记录。
  function saveNote() {
    if (!history.some(h => h.room === room)) return
    recordHistory(room, note)
    history = loadHistory()
  }

  // connecting/connected 期间显示 Disconnect（可随时中止，不再被卡在循环里）
  $: active = $status.state === 'connecting' || $status.state === 'connected'

  function clearLogs() { modeLogs.set([]) }
  async function copyLogs() {
    // wails asset server（wails://）是 secure context，Clipboard API 可用。
    // 用 toast 反馈结果（成功/失败），不污染表单 err 显示位。
    const logs = get(modeLogs)
    try {
      await navigator.clipboard.writeText(logs.join('\n'))
      showToast(`已复制 ${logs.length} 行日志`)
    } catch (e) { showToast('复制失败: ' + e) }
  }
</script>

<div class="card">
  <h2>Connect to Peer
    {#if appVersion}<span class="text-xs text-gray-400 font-normal ml-2">v{appVersion}</span>{/if}
  </h2>
  <p>通过公共 MQTT broker + STUN 建立 P2P 直连（零基础设施），设置自动保存。</p>
  <div class="form-group">
    <label>Room</label>
    <div class="input-row">
      <input bind:value={room} placeholder="8-32位字母数字">
      <button class="btn btn-sm" type="button" on:click={randomRoom} title="生成 16 位随机房间号">🎲 生成</button>
    </div>
    {#if history.length}
      <div class="input-row" style="margin-top:6px">
        <select on:change={pickHistory} value="">
          <option value="">选择历史 room…</option>
          {#each history as h}
            <option value={h.room}>{h.room}{h.note ? ` · ${h.note}` : ''}</option>
          {/each}
        </select>
        <button class="btn btn-sm" type="button" on:click={editCurrentHistory}
                disabled={!history.some(h => h.room === room)}
                title="把当前 room 的 room + 备注填入输入框（用于修改后保存）">✎</button>
        <button class="btn btn-sm" type="button" on:click={removeCurrentHistory}
                disabled={!history.some(h => h.room === room)}
                title="从历史移除当前 room">🗑</button>
      </div>
    {/if}
    <div class="input-row" style="margin-top:6px">
      <input bind:value={note} placeholder="备注（可选，如：家里电脑）">
      <button class="btn btn-sm" type="button"
              on:click={saveNote}
              disabled={!history.some(h => h.room === room)}
              title="保存备注到 room 历史（不连接）">💾</button>
    </div>
  </div>
  <div class="form-group" style="margin-top:12px">
    <label>Modes（点击选择，空 = 默认链 lan,tcp-v6,udp-v6,udp-v4）</label>
    <div class="mode-chips">
      {#each MODE_LIST as m}
        <button type="button" class="mode-chip" class:active={selected.has(m)} on:click={() => toggleMode(m)}>{m}</button>
      {/each}
    </div>
    <input bind:value={modes} placeholder="lan,tcp-v6" style="margin-top:6px">
  </div>
  <div class="form-row" style="margin-top:12px">
    <div class="form-group" style="flex:2"><label>STUN（逗号分隔，空 = 默认公共列表）</label><input bind:value={stun} placeholder="stun.cloudflare.com:3478"></div>
    <div class="form-group" style="flex:2"><label>MQTT Brokers（逗号分隔，空 = 默认公共列表）</label><input bind:value={mqttBrokers} placeholder="broker.hivemq.com:1883"></div>
  </div>
  <div class="form-group" style="margin-top:12px">
    <label>Relay Server（v4-relay 用，空 = 禁用中转兜底）</label>
    <input bind:value={relay} placeholder="relay.example.com:9999">
  </div>
  <div class="form-actions">
    {#if active}
      <button class="btn danger" on:click={doDisconnect}>Disconnect</button>
    {:else}
      <button class="btn primary" on:click={doConnect} disabled={busy}>
        {busy ? 'Connecting…' : 'Connect'}
      </button>
    {/if}
  </div>
  {#if err}<div class="msg err">{err}</div>{/if}
  <div class="log-header">
    <span class="log-title">日志 ({$modeLogs.length})</span>
    <div class="log-actions">
      <button class="btn btn-sm" type="button" on:click={copyLogs} disabled={!$modeLogs.length} title="复制全部日志到剪贴板">📋 复制</button>
      <button class="btn btn-sm" type="button" on:click={clearLogs} disabled={!$modeLogs.length} title="清空日志">🗑 清空</button>
    </div>
  </div>
  <div class="log-box">
    {#each $modeLogs as line}<div class="line">{line}</div>{/each}
  </div>
</div>
