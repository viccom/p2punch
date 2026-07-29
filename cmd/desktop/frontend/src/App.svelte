<script>
  import { onMount, onDestroy } from 'svelte'
  import { status, files } from './lib/stores'
  import { startEventListeners } from './lib/events'
  import { disconnect } from './lib/api'
  import { showToast } from './lib/toast'
  import { OnFileDrop } from '../wailsjs/runtime/runtime'
  import { Version } from '../wailsjs/go/main/App'
  import ConnectTab from './components/tabs/ConnectTab.svelte'
  import ChatTab from './components/tabs/ChatTab.svelte'
  import FilesTab from './components/tabs/FilesTab.svelte'
  import SpeedTab from './components/tabs/SpeedTab.svelte'
  import TunnelsTab from './components/tabs/TunnelsTab.svelte'

  let activeTab = 'connect'
  let appVersion = ''
  onMount(startEventListeners)
  // 应用级版本（本机 desktop.exe），显示在顶部 h1 最右侧；非对端版本
  onMount(async () => { try { appVersion = await Version() } catch (e) {} })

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

  // --- OS 拖拽：Wails OnFileDrop 拿绝对路径；window 监听做全窗高亮 ---
  // useDropTarget=false：不限制到 --wails-drop-target 元素（本应用未设该 CSS），全窗口响应拖入。
  OnFileDrop((_x, _y, paths) => {
    if (!connected) { showToast('未连接，无法接收文件'); return }
    files.enqueuePaths(paths)
  }, false)

  let dragDepth = 0
  function onDragEnter() {
    if (++dragDepth === 1) document.body.classList.add('app-drag-over')
  }
  function onDragLeave() {
    if (--dragDepth <= 0) { dragDepth = 0; document.body.classList.remove('app-drag-over') }
  }
  function onDropWindow() {
    dragDepth = 0
    document.body.classList.remove('app-drag-over')
  }

  onMount(() => {
    window.addEventListener('dragenter', onDragEnter)
    window.addEventListener('dragleave', onDragLeave)
    window.addEventListener('drop', onDropWindow)
  })
  onDestroy(() => {
    window.removeEventListener('dragenter', onDragEnter)
    window.removeEventListener('dragleave', onDragLeave)
    window.removeEventListener('drop', onDropWindow)
  })
</script>

<header>
  <h1>🚀 NAT Traversal P2P <span>Desktop</span> <span class="app-version">{appVersion}</span></h1>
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
