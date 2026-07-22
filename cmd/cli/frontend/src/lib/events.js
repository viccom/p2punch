import { status, messages, files, speedResults, modeLogs } from './stores'

const MAX = 200

function push(store, item) {
  store.update(arr => {
    const next = [...arr, item]
    return next.length > MAX ? next.slice(next.length - MAX) : next
  })
}

export function startEventListeners() {
  const es = new EventSource('/api/events')
  es.addEventListener('status', e => status.set(JSON.parse(e.data)))
  es.addEventListener('message', e => push(messages, { dir: 'in', text: JSON.parse(e.data), time: Date.now() }))
  es.addEventListener('file', e => files.addReceived(JSON.parse(e.data)))
  es.addEventListener('speed', e => push(speedResults, { dir: 'in', ...JSON.parse(e.data) }))
  es.addEventListener('modeLog', e => push(modeLogs, JSON.parse(e.data)))
}
