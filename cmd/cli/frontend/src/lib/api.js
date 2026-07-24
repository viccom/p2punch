// 封装 daemon REST 调用，组件统一经此调后端。
const json = (method, path, body) =>
  fetch(path, {
    method,
    headers: body ? { 'Content-Type': 'application/json' } : {},
    body: body ? JSON.stringify(body) : undefined,
  }).then(r => {
    if (!r.ok) return r.text().then(t => Promise.reject(new Error(t || r.statusText)))
    return r.json()
  })

export const status              = ()     => json('GET',    '/api/status')
export const loadConfig          = ()     => json('GET',    '/api/config')
export const saveConnectConfig   = (opts) => json('POST',   '/api/config', opts)
export const setReceiveDir       = (dir)  => json('POST',   '/api/receivedir', { dir })
export const connect             = (opts) => json('POST',   '/api/connect', opts)
export const disconnect          = ()     => json('POST',   '/api/disconnect')
export const sendText            = (msg)  => json('POST',   '/api/message', { text: msg })
export const speedtest           = (mb)   => json('POST',   '/api/speedtest', { mb })
export const listTunnelConfigs   = ()     => json('GET',    '/api/tunnels')
export const addTunnelConfig     = (cfg)  => json('POST',   '/api/tunnels', cfg)
export const updateTunnelConfig  = (i, c) => json('PUT',    `/api/tunnels/${i}`, c)
export const removeTunnelConfig  = (i)    => json('DELETE', `/api/tunnels/${i}`)

// 文件上传：multipart。
export const sendFile = (file) => {
  const fd = new FormData()
  fd.append('file', file)
  return fetch('/api/sendfile', { method: 'POST', body: fd }).then(r => {
    if (!r.ok) return r.text().then(t => Promise.reject(new Error(t || r.statusText)))
    return r.json()
  })
}

// 桌面专属：浏览器不需要。
export const selectFile = () => Promise.reject(new Error('use file input'))
export const statPath = () => Promise.resolve({ exists: false })
