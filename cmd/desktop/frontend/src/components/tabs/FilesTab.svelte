<script>
  import { onMount } from 'svelte'
  import { files, status } from '../../lib/stores'
  import { selectFile, selectDir, setReceiveDir, loadConfig } from '../../lib/api'
  import { showToast } from '../../lib/toast'

  let recvDir = ''
  let dirHistory = []
  const DIR_HIST_KEY = 'p2punch.receiveDirHistory.v1'

  $: connected = $status.state === 'connected'
  $: sending = !!$files.active

  onMount(async () => {
    try { const cfg = await loadConfig(); recvDir = cfg.receiveDir || '' } catch {}
    dirHistory = loadDirHist()
  })
  function loadDirHist() {
    try {
      const a = JSON.parse(localStorage.getItem(DIR_HIST_KEY) || '[]')
      return Array.isArray(a) ? a.filter(x => typeof x === 'string') : []
    } catch { return [] }
  }
  function pushDirHist(dir) {
    if (!dir) return
    const list = loadDirHist().filter(x => x !== dir)
    list.unshift(dir)
    dirHistory = list.slice(0, 10)
    try { localStorage.setItem(DIR_HIST_KEY, JSON.stringify(dirHistory)) } catch {}
  }
  async function pickDir() {
    let path
    try { path = await selectDir() } catch { return }
    if (!path) return
    try { await setReceiveDir(path); recvDir = path; pushDirHist(path); showToast('接收目录已设置') }
    catch (e) { showToast('设置失败: ' + (e && e.message || e)) }
  }
  async function resetDir() {
    try { await setReceiveDir(''); recvDir = ''; showToast('已恢复到工作目录') }
    catch (e) { showToast('失败: ' + (e && e.message || e)) }
  }
  async function applyDirHistory(e) {
    const p = e.currentTarget.value
    e.currentTarget.value = ''
    if (!p) return
    try { await setReceiveDir(p); recvDir = p; pushDirHist(p) } catch (er) { showToast('失败: ' + er) }
  }

  async function pickAndSend() {
    let path
    try { path = await selectFile() } catch (e) { showToast('选择文件失败: ' + (e && e.message || e)); return }
    if (!path) return
    files.enqueuePaths([path])
  }

  function fmtSize(n) {
    if (!n) return '0'
    if (n < 1024) return n + 'B'
    if (n < 1048576) return (n / 1024).toFixed(1) + 'KB'
    return (n / 1048576).toFixed(1) + 'MB'
  }

  function statusLabel(s) {
    if (!s) return ''
    if (s.status === 'pending') return '⏳ 等待'
    if (s.status === 'sending') return '📤 发送中'
    if (s.status === 'done')    return '✅ 已发送'
    if (s.status === 'failed')  return `❌ 失败: ${s.err || ''}`
    return s.status
  }

  // Mbps 取自 FileTransferResult（发送成功存于 done[].result；接收项就是 result 本身）
  function mbps(r) { return r && r.Mbps ? r.Mbps.toFixed(2) : '-' }
</script>

<div class="card">
  <h2>Files</h2>
  <p>发送文件到对端（接收方落盘到接收目录，未设置则存工作目录）。可拖拽文件到任意位置；目录会被拒绝。</p>

  <div class="form-group" style="margin-bottom:12px">
    <label>接收目录{#if !recvDir}（当前：工作目录）{/if}</label>
    <div class="input-row">
      <input value={recvDir || '(工作目录 CWD)'} readonly placeholder="(工作目录 CWD)">
      <button class="btn btn-sm" type="button" on:click={pickDir}>选择…</button>
      {#if recvDir}<button class="btn btn-sm" type="button" on:click={resetDir} title="恢复到工作目录">↺</button>{/if}
    </div>
    {#if dirHistory.length}
      <select on:change={applyDirHistory} value="" style="margin-top:6px">
        <option value="">历史目录…</option>
        {#each dirHistory as d}<option value={d}>{d}</option>{/each}
      </select>
    {/if}
  </div>

  <button class="btn primary" on:click={pickAndSend} disabled={!connected}>
    {sending ? 'Sending…' : '选择文件并发送'}
  </button>

  {#if $files.active}
    <table>
      <thead><tr><th>Name</th><th>Size</th><th>Status</th><th></th></tr></thead>
      <tbody>
        <tr>
          <td>{$files.active.name}{#if $files.active.path}<div class="path">{$files.active.path}</div>{/if}</td>
          <td class="mono">{fmtSize($files.active.size)}</td>
          <td>{statusLabel($files.active)}</td>
          <td></td>
        </tr>
      </tbody>
    </table>
  {/if}

  {#if $files.queue.length}
    <table>
      <thead><tr><th>Name</th><th>Size</th><th>Status</th><th></th></tr></thead>
      <tbody>
        {#each $files.queue as item (item.id)}
          <tr>
            <td>{item.name}{#if item.path}<div class="path">{item.path}</div>{/if}</td>
            <td class="mono">{fmtSize(item.size)}</td>
            <td>{statusLabel(item)}</td>
            <td><button class="btn btn-sm" on:click={() => files.removeItem(item.id)}>✕</button></td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}

  {#if $files.done.length}
    <h3>已发送</h3>
    <table>
      <thead><tr><th>Name</th><th>Size</th><th>Mbps</th><th>状态</th></tr></thead>
      <tbody>
        {#each $files.done as d (d.id)}
          <tr>
            <td>{d.name}{#if d.path}<div class="path">{d.path}</div>{/if}</td>
            <td class="mono">{fmtSize(d.size)}</td>
            <td class="mono">{d.status === 'done' ? mbps(d.result) : '-'}</td>
            <td>{statusLabel(d)}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}

  {#if $files.received.length}
    <h3>已接收</h3>
    <table>
      <thead><tr><th>Name</th><th>Size</th><th>Mbps</th></tr></thead>
      <tbody>
        {#each $files.received as r (r.id)}
          <tr>
            <td>{r.FileName}{#if r.Path}<div class="path">{r.Path}</div>{/if}</td>
            <td class="mono">{fmtSize(r.Size)}</td>
            <td class="mono">{mbps(r)}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  {/if}
</div>
