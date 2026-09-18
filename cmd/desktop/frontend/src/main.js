import { mount } from 'svelte'
import App from './App.svelte'
import './style.css'

// svelte 5 标准挂载方式（new App 是 legacy，在某些 run-mode 配置下不渲染）。
const app = mount(App, {
  target: document.getElementById('app'),
})

export default app
