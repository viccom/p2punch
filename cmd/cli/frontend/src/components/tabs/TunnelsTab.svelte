<script>
  import { onMount } from 'svelte'
  import { tunnelConfigs, status } from '../../lib/stores'
  import { addTunnelConfig, updateTunnelConfig, removeTunnelConfig, listTunnelConfigs } from '../../lib/api'

  // daemon 模式无桌面 GUI，应用协议启动器（浏览器 / mstsc / ssh 控制台）不可用；
  // 仅保留「端口映射」核心功能（tcp/udp 隧道、流量、active 状态、重连自愈）。
  // AppProto 一律提交空串，后端 TunnelConfig.AppProto 字段保留兼容 desktop。
  let proto = 'tcp', lport = '', host = '', rport = '', err = ''
  let editingIndex = null // null=新增模式；数字=编辑该行
  $: connected = $status.state === 'connected'
  $: submitLabel = editingIndex === null ? 'Add' : '保存'

  async function refresh() {
    try { tunnelConfigs.set(await listTunnelConfigs()) } catch (e) {}
  }
  onMount(refresh)
  // 连接/重连成功后自动刷新，展示隧道重建的 active 状态
  $: if ($status.state === 'connected') refresh()

  function resetForm() {
    proto = 'tcp'; lport = ''; host = ''; rport = ''; editingIndex = null
  }

  async function submit() {
    err = ''
    try {
      const cfg = {
        Protocol: proto, LocalPort: Number(lport), TargetHost: host, TargetPort: Number(rport),
        AppProto: '', User: '',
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
    editingIndex = i; err = ''
  }
  async function remove(i) {
    try {
      await removeTunnelConfig(i)
      if (editingIndex === i) resetForm()
      await refresh()
    } catch (e) { err = String(e) }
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
  <p>daemon 模式无桌面，应用协议启动器不可用；仅创建端口映射（tcp/udp 隧道 + 流量 + active）。
     配置自动持久化；P2P 重连后自动恢复。IPv6 目标用 bracket 形式（如 [fe80::1]）。</p>
  <div class="form-row">
    <div class="form-group" style="max-width:90px"><label>Proto</label>
      <select bind:value={proto}><option value="tcp">tcp</option><option value="udp">udp</option></select>
    </div>
    <div class="form-group" style="max-width:100px"><label>本地端口</label><input type="number" bind:value={lport}></div>
    <div class="form-group" style="flex:2"><label>目标 Host</label><input bind:value={host} placeholder="10.0.0.2 或 [fe80::1]"></div>
    <div class="form-group" style="max-width:100px"><label>目标端口</label><input type="number" bind:value={rport}></div>
    <button class="btn primary" on:click={submit}>{submitLabel}</button>
    {#if editingIndex !== null}
      <button class="btn" on:click={resetForm}>取消</button>
      <span class="msg">编辑第 {editingIndex + 1} 条</span>
    {/if}
    <button class="btn" on:click={refresh}>刷新</button>
  </div>
  {#if err}<div class="msg err">{err}</div>{/if}
  <table>
    <thead><tr><th>Proto</th><th>本地 → 目标</th><th>状态</th><th>流量 in/out</th><th></th></tr></thead>
    <tbody>
      {#each $tunnelConfigs as t, i}
        <tr>
          <td>{t.protocol}</td>
          <td class="mono">:{t.localPort} → {t.targetHost}:{t.targetPort}</td>
          <td>{t.active ? '✓ 已建立' : '— 待连接'}</td>
          <td class="mono">{fmtSize(t.bytesIn)}/{fmtSize(t.bytesOut)}</td>
          <td>
            <button class="btn btn-sm" on:click={() => edit(i)}>编辑</button>
            <button class="btn btn-sm danger" on:click={() => remove(i)}>删除</button>
          </td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>
