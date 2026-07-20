// 极简 toast：右下角堆叠展示，3s 自动消失。组件不持状态。
const ROOT_ID = 'app-toast-root'

function ensureRoot() {
  let root = document.getElementById(ROOT_ID)
  if (root) return root
  root = document.createElement('div')
  root.id = ROOT_ID
  Object.assign(root.style, {
    position: 'fixed', right: '16px', bottom: '16px', zIndex: '9999',
    display: 'flex', flexDirection: 'column', gap: '8px',
    pointerEvents: 'none',
  })
  document.body.appendChild(root)
  return root
}

export function showToast(message, { duration = 3000 } = {}) {
  const root = ensureRoot()
  const el = document.createElement('div')
  el.textContent = message
  Object.assign(el.style, {
    background: 'rgba(15, 17, 23, 0.92)', color: '#e6e6e6',
    padding: '8px 12px', borderRadius: '6px', fontSize: '13px',
    boxShadow: '0 4px 12px rgba(0,0,0,0.35)', maxWidth: '320px',
    pointerEvents: 'auto', wordBreak: 'break-all',
  })
  root.appendChild(el)
  setTimeout(() => {
    el.style.transition = 'opacity 200ms'
    el.style.opacity = '0'
    setTimeout(() => el.remove(), 220)
  }, duration)
}
