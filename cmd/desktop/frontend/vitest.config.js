// vitest 仅覆盖 pure-helper 测试（roomHistory 纯函数 + 后续可扩展的 lib/）。
// - 不引入 svelte 插件，避免 vite-plugin-svelte hot-update 与 vitest 2 启动钩子不兼容
// - happy-dom 提供 window.localStorage，避免 jsdom 的体积
import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    environment: 'happy-dom',
    include: ['src/lib/**/*.test.js', 'src/lib/**/*.test.svelte'],
    globals: false,
  },
})
