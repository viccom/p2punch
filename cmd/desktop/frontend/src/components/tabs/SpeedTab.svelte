<script>
  import { speedResults, status } from '../../lib/stores'
  import { speedtest } from '../../lib/api'

  let mb = 10, err = '', running = false, lastOut = null
  $: connected = $status.state === 'connected'

  async function run() {
    running = true; err = ''
    try {
      const r = await speedtest(Number(mb))
      lastOut = r
      speedResults.update((s) => [...s, { dir: 'out', ...r }])
    } catch (e) { err = String(e) }
    finally { running = false }
  }
</script>

<div class="card">
  <h2>Speed Test</h2>
  <div class="form-row">
    <div class="form-group" style="max-width:120px"><label>MB</label><input type="number" bind:value={mb} min="1" max="1000"></div>
    <button class="btn primary" on:click={run} disabled={!connected || running}>
      {running ? 'Running…' : 'Start'}
    </button>
  </div>
  {#if lastOut}
    <div class="speed-result">
      <div class="big">{lastOut.Mbps ? lastOut.Mbps.toFixed(2) : '--'}<span class="unit"> Mbps</span></div>
    </div>
  {/if}
  {#if err}<div class="msg err">{err}</div>{/if}
  <table>
    <thead><tr><th>Dir</th><th>MB</th><th>Mbps</th></tr></thead>
    <tbody>
      {#each $speedResults as r}
        <tr><td>{r.dir}</td><td>{r.SizeMB}</td><td>{r.Mbps ? r.Mbps.toFixed(2) : '-'}</td></tr>
      {/each}
    </tbody>
  </table>
</div>
