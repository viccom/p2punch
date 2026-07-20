<script>
  import { onMount } from 'svelte'
  import { modeLogs, status } from '../../lib/stores'
  import { connect, loadConfig, saveConnectConfig } from '../../lib/api'

  let room = '', modes = '', stun = '', mqttBrokers = ''
  let err = '', busy = false

  onMount(async () => {
    try {
      const cfg = await loadConfig()
      room = cfg.room || ''; modes = cfg.modes || ''
      stun = cfg.stun || ''; mqttBrokers = cfg.mqttBrokers || ''
    } catch (e) {}
  })

  async function doConnect() {
    err = ''; busy = true
    try {
      await connect({ room, modes, stun, mqttBrokers, listenPort: 0 })
      await saveConnectConfig({ room, modes, stun, mqttBrokers, listenPort: 0 })
    } catch (e) { err = String(e) }
    finally { busy = false }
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

  $: connected = $status.state === 'connected' || $status.state === 'connecting'
</script>

<div class="card">
  <h2>Connect to Peer</h2>
  <p>通过公共 MQTT broker + STUN 建立 P2P 直连（零基础设施），设置自动保存。</p>
  <div class="form-row">
    <div class="form-group">
      <label>Room</label>
      <div class="input-row">
        <input bind:value={room} placeholder="myroom">
        <button class="btn btn-sm" type="button" on:click={randomRoom} title="生成 16 位随机房间号">🎲 生成</button>
      </div>
    </div>
    <div class="form-group" style="flex:2"><label>Modes（空 = 默认链 lan,v6,v4-udp,v4-tcp）</label><input bind:value={modes} placeholder="lan,v4-udp"></div>
  </div>
  <div class="form-row" style="margin-top:12px">
    <div class="form-group" style="flex:2"><label>STUN（逗号分隔，空 = 默认公共列表）</label><input bind:value={stun} placeholder="stun.cloudflare.com:3478"></div>
    <div class="form-group" style="flex:2"><label>MQTT Brokers（逗号分隔，空 = 默认公共列表）</label><input bind:value={mqttBrokers} placeholder="broker.hivemq.com:1883"></div>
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
