<script>
  import { onMount } from 'svelte'
  import { tunnelConfigs, status } from '../../lib/stores'
  import { addTunnelConfig, updateTunnelConfig, removeTunnelConfig, listTunnelConfigs, openTunnel } from '../../lib/api'

  let proto = 'tcp', lport = '', host = '', rport = '', appProto = 'none', user = '', err = ''
  let editingIndex = null // null=新增模式；数字=编辑该行
  $: connected = $status.state === 'connected'
  // UDP 隧道承载 TCP 应用协议无意义，强制 appProto 只能 none
  $: if (proto === 'udp' && appProto !== 'none') appProto = 'none'
  $: submitLabel = editingIndex === null ? 'Add' : '保存'

  async function refresh() {
    try { tunnelConfigs.set(await listTunnelConfigs()) } catch (e) {}
  }
  onMount(refresh)
  // 连接/重连成功后自动刷新，展示隧道重建的 active 状态
  $: if ($status.state === 'connected') refresh()

  function resetForm() {
    proto = 'tcp'; lport = ''; host = ''; rport = ''; appProto = 'none'; user = ''; editingIndex = null
  }

  async function submit() {
    err = ''
    try {
      const ap = appProto === 'none' ? '' : appProto
      const cfg = {
        Protocol: proto, LocalPort: Number(lport), TargetHost: host, TargetPort: Number(rport),
        AppProto: ap, User: (ap === 'ssh' || ap === 'rdp') ? user : '',
      }
      if (editingIndex === null) {
        await addTunnelConfig(cfg)
      } else {
        await updateTunnelConfig(editingIndex, cfg)
      }
      resetForm()
      await refresh()
    } catch (e) { err = String(e) }
  }
  function edit(i) {
    const t = $tunnelConfigs[i]
    proto = t.protocol; lport = String(t.localPort); host = t.targetHost; rport = String(t.targetPort)
    appProto = t.appProto || 'none'; user = t.user || ''
    editingIndex = i; err = ''
  }
  async function remove(i) {
    try {
      await removeTunnelConfig(i)
      if (editingIndex === i) resetForm()
      await refresh()
    } catch (e) { err = String(e) }
  }
  async function openTun(i) {
    err = ''
    try { await openTunnel(i) } catch (e) { err = String(e) }
  }
  function fmtSize(n) {
    if (!n) return '0'
    if (n < 1024) return n + 'B'
    if (n < 1048576) return (n / 1024).toFixed(1) + 'KB'
    return (n / 1048576).toFixed(1) + 'MB'
  }
</script>

<div class="card">
  <h2>Tunnels（端口映射）</h2>
  <p>配置自动持久化；P2P 重连后自动恢复。IPv6 目标用 bracket 形式（如 [fe80::1]）。</p>
  <div class="form-row">
    <div class="form-group" style="max-width:90px"><label>Proto</label>
      <select bind:value={proto}><option value="tcp">tcp</option><option value="udp">udp</option></select>
    </div>
    <div class="form-group" style="max-width:100px"><label>本地端口</label><input type="number" bind:value={lport}></div>
    <div class="form-group" style="flex:2"><label>目标 Host</label><input bind:value={host} placeholder="10.0.0.2 或 [fe80::1]"></div>
    <div class="form-group" style="max-width:100px"><label>目标端口</label><input type="number" bind:value={rport}></div>
    <div class="form-group" style="max-width:110px"><label>应用</label>
      <select bind:value={appProto} disabled={proto === 'udp'}>
        {#if proto === 'udp'}
          <option value="none">none</option>
        {:else}
          <option value="none">none</option>
          <option value="http">http</option>
          <option value="https">https</option>
          <option value="ssh">ssh</option>
          <option value="rdp">rdp</option>
        {/if}
      </select>
    </div>
    {#if (appProto === 'ssh' || appProto === 'rdp') && proto !== 'udp'}
      <div class="form-group" style="max-width:140px"><label>用户名</label><input bind:value={user} placeholder="可选"></div>
    {/if}
    <button class="btn primary" on:click={submit}>{submitLabel}</button>
    {#if editingIndex !== null}
      <button class="btn" on:click={resetForm}>取消</button>
      <span class="msg">编辑第 {editingIndex + 1} 条</span>
    {/if}
    <button class="btn" on:click={refresh}>刷新</button>
  </div>
  {#if err}<div class="msg err">{err}</div>{/if}
  <table>
    <thead><tr><th>Proto</th><th>本地 → 目标</th><th>应用</th><th>状态</th><th>流量 in/out</th><th></th></tr></thead>
    <tbody>
      {#each $tunnelConfigs as t, i}
        <tr>
          <td>{t.protocol}</td>
          <td class="mono">:{t.localPort} → {t.targetHost}:{t.targetPort}</td>
          <td>{t.appProto || '—'}</td>
          <td>{t.active ? '✓ 已建立' : '— 待连接'}</td>
          <td class="mono">{fmtSize(t.bytesIn)}/{fmtSize(t.bytesOut)}</td>
          <td>
            {#if t.appProto}<button class="btn btn-sm primary" on:click={() => openTun(i)}>打开</button>{/if}
            <button class="btn btn-sm" on:click={() => edit(i)}>编辑</button>
            <button class="btn btn-sm danger" on:click={() => remove(i)}>删除</button>
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
