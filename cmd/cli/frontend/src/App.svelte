<script>
  import { onMount, onDestroy } from 'svelte'
  import { status, files } from './lib/stores'
  import { startEventListeners } from './lib/events'
  import { disconnect } from './lib/api'
  import { showToast } from './lib/toast'
  import ConnectTab from './components/tabs/ConnectTab.svelte'
  import ChatTab from './components/tabs/ChatTab.svelte'
  import FilesTab from './components/tabs/FilesTab.svelte'
  import SpeedTab from './components/tabs/SpeedTab.svelte'
  import TunnelsTab from './components/tabs/TunnelsTab.svelte'

  let activeTab = 'connect'
  onMount(startEventListeners)

  const tabs = [
    { id: 'connect', label: 'Connect' },
    { id: 'chat', label: 'Chat' },
    { id: 'files', label: 'Files' },
    { id: 'speed', label: 'SpeedTest' },
    { id: 'tunnels', label: 'Tunnels' },
  ]

  $: connected = $status.state === 'connected'
  $: dotClass = $status.state === 'connected' ? 'on' : $status.state === 'connecting' ? 'connecting' : ''
  $: statusText = $status.state === 'connected'
    ? `Connected · ${$status.mode} (${$status.transport})`
    : $status.state === 'connecting'
    ? `Connecting… ${$status.mode}`
    : 'Disconnected'
  $: detail = $status.remote ? `${$status.local} → ${$status.remote}` : ''

  // --- 浏览器拖拽：HTML5 drop 直接取得 File 对象；window 监听做全窗高亮。

  let dragDepth = 0
  function onDragEnter() {
    if (++dragDepth === 1) document.body.classList.add('app-drag-over')
  }
  function onDragLeave() {
    if (--dragDepth <= 0) { dragDepth = 0; document.body.classList.remove('app-drag-over') }
  }
  function onDragOver(event) {
    event.preventDefault()
  }
  function onDropWindow(event) {
    event.preventDefault()
    dragDepth = 0
    document.body.classList.remove('app-drag-over')
    if (!connected) { showToast('未连接，无法发送文件'); return }
    const dropped = Array.from(event.dataTransfer.files || [])
    if (dropped.length) files.enqueueFiles(dropped)
  }

  onMount(() => {
    window.addEventListener('dragenter', onDragEnter)
    window.addEventListener('dragover', onDragOver)
    window.addEventListener('dragleave', onDragLeave)
    window.addEventListener('drop', onDropWindow)
  })
  onDestroy(() => {
    window.removeEventListener('dragenter', onDragEnter)
    window.removeEventListener('dragover', onDragOver)
    window.removeEventListener('dragleave', onDragLeave)
    window.removeEventListener('drop', onDropWindow)
  })
</script>

<header>
  <h1>🚀 NAT Traversal P2P <span>Desktop</span></h1>
  <div class="status-bar">
    <div class="status-dot {dotClass}"></div>
    <div class="status-text">{statusText}</div>
    <div class="status-detail">{detail}</div>
    <button class="btn danger btn-sm" on:click={disconnect} disabled={!connected}>Disconnect</button>
  </div>
</header>

<nav>
  {#each tabs as t}
    <button class:active={activeTab === t.id} on:click={() => (activeTab = t.id)}>{t.label}</button>
  {/each}
</nav>

<main>
  {#if activeTab === 'connect'}
    <ConnectTab />
  {:else if activeTab === 'chat'}
    <ChatTab />
  {:else if activeTab === 'files'}
    <FilesTab />
  {:else if activeTab === 'speed'}
    <SpeedTab />
  {:else if activeTab === 'tunnels'}
    <TunnelsTab />
  {/if}
</main>
