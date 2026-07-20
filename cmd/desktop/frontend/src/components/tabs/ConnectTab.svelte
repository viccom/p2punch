<script>
  import { onMount } from 'svelte'
  import { modeLogs, status } from '../../lib/stores'
  import { connect, loadConfig, saveConnectConfig } from '../../lib/api'

  let signal = '', room = '', modes = ''
  let err = '', busy = false

  onMount(async () => {
    try {
      const cfg = await loadConfig()
      signal = cfg.signal || ''; room = cfg.room || ''; modes = cfg.modes || ''
    } catch (e) {}
  })

  async function doConnect() {
    err = ''; busy = true
    try {
      await connect({ signal, room, modes, publicAddr: '', stun: '', listenPort: 0, idDir: '' })
      await saveConnectConfig({ signal, room, modes, publicAddr: '', stun: '', listenPort: 0 })
    } catch (e) { err = String(e) }
    finally { busy = false }
  }

  // 生成 16 位随机房间号（小写字母+数字）。房间号用作 signal 协议 token，不能含空格；
  // IPv6 路径会追加 _v6 后缀，故房间号本身不用 _，避免歧义。
  function randomRoom() {
    const chars = 'abcdefghijklmnopqrstuvwxyz0123456789'
    const buf = new Uint8Array(16)
    crypto.getRandomValues(buf)
    let s = ''
    for (let i = 0; i < 16; i++) s += chars[buf[i] % chars.length]
    room = s
  }

  $: connected = $status.state === 'connected' || $status.state === 'connecting'
</script>

<div class="card">
  <h2>Connect to Peer</h2>
  <p>通过 signal server 建立 P2P 连接，设置自动保存。</p>
  <div class="form-row">
    <div class="form-group" style="flex:2"><label>Signal Server</label><input bind:value={signal} placeholder="vps.example.com:9999"></div>
    <div class="form-group">
      <label>Room</label>
      <div class="input-row">
        <input bind:value={room} placeholder="myroom">
        <button class="btn btn-sm" type="button" on:click={randomRoom} title="生成 16 位随机房间号">🎲 生成</button>
      </div>
    </div>
  </div>
  <div class="form-row" style="margin-top:12px">
    <div class="form-group" style="flex:2"><label>Modes（空 = 默认链 v6-tcp,v6-quic,v4-quic,v4-relay）</label><input bind:value={modes} placeholder="v6-tcp,v4-quic"></div>
  </div>
  <div class="form-actions">
    <button class="btn primary" on:click={doConnect} disabled={busy || connected}>
      {busy ? 'Connecting…' : 'Connect'}
    </button>
  </div>
  {#if err}<div class="msg err">{err}</div>{/if}
  <div class="log-box">
    {#each $modeLogs as line}<div class="line">{line}</div>{/each}
  </div>
</div>
