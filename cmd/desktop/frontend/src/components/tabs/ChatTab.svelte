<script>
  import { messages, status } from '../../lib/stores'
  import { sendText } from '../../lib/api'

  let input = '', err = ''
  $: connected = $status.state === 'connected'

  async function send() {
    if (!input.trim()) return
    try {
      await sendText(input)
      messages.update((m) => [...m, { dir: 'out', text: input, time: Date.now() }])
      input = ''
    } catch (e) { err = String(e) }
  }
  function onKey(e) { if (e.key === 'Enter') send() }
</script>

<div class="card">
  <h2>Chat</h2>
  <div class="chat-log">
    {#each $messages as m}
      <div class="chat-row {m.dir}">
        <div class="bubble-wrap">
          <div class="bubble">{m.text}</div>
          <div class="bubble-time">{new Date(m.time).toLocaleTimeString()}</div>
        </div>
      </div>
    {/each}
  </div>
  <div class="form-row">
    <div class="form-group" style="flex:1"><input bind:value={input} on:keydown={onKey} placeholder="消息，回车发送" disabled={!connected}></div>
    <button class="btn primary" on:click={send} disabled={!connected}>Send</button>
  </div>
  {#if err}<div class="msg err">{err}</div>{/if}
</div>
