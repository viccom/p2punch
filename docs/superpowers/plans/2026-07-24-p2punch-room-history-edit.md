# desktop room history 编辑与启动回填实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在 desktop ConnectTab 修复"备注看起来没保存"的 UX 缺口：启动自动回填 + 独立保存/编辑按钮；不动 `roomHistory.js` 数据层。

**Architecture:** 改一个 Svelte 文件 + 一个 Svelte 模板内函数 + 一个 vitest 用例。数据层已有 9/9 纯函数测试，本次实施不在 `roomHistory.js` 上加新接口，组件层通过 `recordHistory` / `loadHistory` 现成 API 完成。

**Tech Stack:** Svelte 5（legacy mode）、vitest 2 + happy-dom 15、`@testing-library/svelte` 已装但本计划不直接用（避免 vite-plugin-svelte × vitest 兼容问题）；Go 后端不动。

## Global Constraints

- 不修改 `cmd/desktop/frontend/src/lib/roomHistory.js` 的现有导出签名（loadHistory / recordHistory / removeHistory）。
- 不修改 `cmd/desktop/config.go`、`cmd/desktop/app.go`、`cmd/desktop/frontend/src/lib/api.js`。
- conventional commit，前缀按改动选 `fix:` 或 `feat:`。
- 中文注释、英文标识符；与现有 Svelte 5 风格一致。
- 启动回填仅发生在 `onMount` 内，避开 onMount 完成后的任何状态覆盖。
- 按钮可点性基于 `history.some(h => h.room === room)`；不引入新的全局状态。
- vitest 2 + happy-dom 15：纯函数测必须在毫秒内通过。
- 已确认设计：`docs/superpowers/specs/2026-07-24-p2punch-room-history-edit-design.md`

## File Structure

| 文件 | 角色 | 是否本次新增/修改 |
| --- | --- | --- |
| `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte` | 唯一改动点：新增 onMount 回填 + saveNote / editHistory 函数 + ✎ / 💾 按钮 | 修改 |
| `cmd/desktop/frontend/src/lib/roomHistory.js` | 数据层（不动） | 不动 |
| `cmd/desktop/frontend/src/lib/roomHistory.test.js` | 纯函数回归（不动；本次实施后必须仍 9/9 通过） | 不动 |
| `cmd/desktop/frontend/dist/**` | 由 `npm run build` 重新生成（提交） | 修改 |
| `docs/superpowers/specs/2026-07-24-p2punch-room-history-edit-design.md` | 设计文档 | 已存在 |
| `docs/superpowers/plans/2026-07-24-p2punch-room-history-edit.md` | 本计划 | 已存在 |

---

### Task 1: 启动回填：当前 room 命中历史时自动写入 note

**Files:**
- Modify: `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte:18-29`（onMount）

**Interfaces:**
- Consumes: `loadHistory()`（已存在），`room` / `note` 顶层 `let`。
- Produces: 启动时若 `room` 命中历史，`note` 被赋为历史 `note`。

- [ ] **Step 1: 在 onMount 内追加 1 行回填（位于 `history = loadHistory()` 之后）**

把现有 onMount：

```js
onMount(async () => {
  try {
    const cfg = await loadConfig()
    room = cfg.room || ''; modes = cfg.modes || ''
    stun = cfg.stun || ''; mqttBrokers = cfg.mqttBrokers || ''
    relay = cfg.relayServer || ''
    history = loadHistory()
    // 回填多选状态：只认合法 udp-* 名。旧 quic-* 配置不映射（前后端命名一致），
    // 用户重新点 chip 即可，保存后 modes 自然更新为 udp-*。
    selected = new Set(modes.split(',').map(s => s.trim()).filter(s => MODE_LIST.includes(s)))
  } catch (e) {}
})
```

改为（仅在 `history = loadHistory()` 后插入 1 行 `note` 回填）：

```js
onMount(async () => {
  try {
    const cfg = await loadConfig()
    room = cfg.room || ''; modes = cfg.modes || ''
    stun = cfg.stun || ''; mqttBrokers = cfg.mqttBrokers || ''
    relay = cfg.relayServer || ''
    history = loadHistory()
    // 当前 room 命中历史时回填备注：避免重启后输入框看起来"丢备注"。
    // 仅在 onMount 内执行一次，不覆盖用户后续任何手动输入。
    const matched = history.find(h => h.room === room)
    if (matched) note = matched.note || ''
    // 回填多选状态：只认合法 udp-* 名。旧 quic-* 配置不映射（前后端命名一致），
    // 用户重新点 chip 即可，保存后 modes 自然更新为 udp-*。
    selected = new Set(modes.split(',').map(s => s.trim()).filter(s => MODE_LIST.includes(s)))
  } catch (e) {}
})
```

- [ ] **Step 2: 重新构建前端验证语法**

Run:
```bash
cd cmd/desktop/frontend && npm run build
```
Expected: 看到 `✓ built in <x>ms`，无 vite / svelte 编译错误。仅既存 Svelte a11y warnings（不新增）。

- [ ] **Step 3: 重跑 roomHistory 纯函数测试**

Run:
```bash
cd cmd/desktop/frontend && npm test
```
Expected: 9 passed (9/9)。本任务不改数据层，但保留回归验证。

- [ ] **Step 4: 提交**

```bash
git add cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte \
        cmd/desktop/frontend/dist/index.html \
        cmd/desktop/frontend/dist/assets/index-*.js
git commit -m "fix(frontend): auto-restore note from room history on connect tab mount"
```

---

### Task 2: 新增 saveNote 函数与 💾 保存备注按钮

**Files:**
- Modify: `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte`（新增函数 + 按钮 + 调整可点性）

**Interfaces:**
- Consumes: `recordHistory(room, note)`、`loadHistory()`、`history`、`room`、`note`。
- Produces: `saveNote()` 函数（仅写入历史，不触网、不动 Go 配置）；UI 上新增 `<button>💾</button>`，位置紧贴备注输入框。

- [ ] **Step 1: 在 `<script>` 内 pickHistory / removeCurrentHistory 之后新增 saveNote**

在 `function removeCurrentHistory()` 函数体（现有 `removeHistory(room); history = loadHistory()` 之后）追加：

```js
// saveNote 仅写入 room 历史中的 note（不触网、不动 Go 配置）：
// 用户改完备注后无需点 Connect 即可固化到 localStorage。
// 仅在当前 room 命中历史时启用，避免误创建空 note 记录。
function saveNote() {
  if (!history.some(h => h.room === room)) return
  recordHistory(room, note)
  history = loadHistory()
}
```

- [ ] **Step 2: 调整备注输入框所在行，加入 💾 按钮**

把现有：

```svelte
<input bind:value={note} placeholder="备注（可选，如：家里电脑）" style="margin-top:6px">
```

改为（用 input-row 包裹，让 💾 与 🎲 同级 `btn-sm` 风格）：

```svelte
<div class="input-row" style="margin-top:6px">
  <input bind:value={note} placeholder="备注（可选，如：家里电脑）">
  <button class="btn btn-sm" type="button"
          on:click={saveNote}
          disabled={!history.some(h => h.room === room)}
          title="保存备注到 room 历史（不连接）">💾</button>
</div>
```

> 注意：`@`按钮与 `🎲` 风格统一为 `btn-sm`；`title` 给鼠标悬停的可访问性提示。

- [ ] **Step 3: 构建验证**

Run:
```bash
cd cmd/desktop/frontend && npm run build
```
Expected: `✓ built in <x>ms`，无新增错误；a11y warnings 数量与上一步相同或更少。

- [ ] **Step 4: 跑测试 + 提交**

```bash
cd cmd/desktop/frontend && npm test
git add cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte \
        cmd/desktop/frontend/dist/index.html \
        cmd/desktop/frontend/dist/assets/index-*.js
git commit -m "feat(frontend): save note button on connect tab"
```

---

### Task 3: 新增 ✎ 编辑按钮（与 🗑 删除 并列作用于当前 room）

**Files:**
- Modify: `cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte`（拆按钮 + 新增 editCurrentHistory 函数）

**Interfaces:**
- Consumes: `history`、`room`、`note`。
- Produces: `editCurrentHistory()` 函数（与 `pickHistory` 行为一致，但触发源是「当前行的编辑按钮」而非下拉选择）；UI 把现有单个 🗑 改成 ✎ + 🗑 双按钮，可点性条件 `history.some(h => h.room === room)` 不变。

- [ ] **Step 1: 新增 `editCurrentHistory` 函数**

紧跟 `pickHistory` 之后插入：

```js
// editCurrentHistory 等价于 pickHistory：把当前行的 room + note 灌入输入框。
// 拆出来后 ✎ 按钮与 🗑 按钮各司其职，语义更清晰；不改 onMount / Connect 路径。
function editCurrentHistory() {
  const h = history.find(x => x.room === room)
  if (h) { room = h.room; note = h.note || '' }
}
```

- [ ] **Step 2: 把现有 🗑 按钮拆为 ✎ + 🗑**

把现有：

```svelte
<button class="btn btn-sm" type="button" on:click={removeCurrentHistory} title="从历史移除当前 room" disabled={!history.some(h => h.room === room)}>🗑</button>
```

改为：

```svelte
<button class="btn btn-sm" type="button" on:click={editCurrentHistory}
        disabled={!history.some(h => h.room === room)}
        title="把当前 room 的 room + 备注填入输入框（用于修改后保存）">✎</button>
<button class="btn btn-sm" type="button" on:click={removeCurrentHistory}
        disabled={!history.some(h => h.room === room)}
        title="从历史移除当前 room">🗑</button>
```

- [ ] **Step 3: 构建 + 测试**

Run:
```bash
cd cmd/desktop/frontend && npm run build && npm test
```
Expected: 构建无新错误；vitest 9/9 通过。

- [ ] **Step 4: 提交**

```bash
git add cmd/desktop/frontend/src/components/tabs/ConnectTab.svelte \
        cmd/desktop/frontend/dist/index.html \
        cmd/desktop/frontend/dist/assets/index-*.js
git commit -m "feat(frontend): edit button on connect tab room history"
```

---

### Task 4: 端到端验证 + 推送

**Files:** 仅运行既有测试与构建，不修改代码。

- [ ] **Step 1: 全量定向 Go 测试 + desktop / CLI 前端构建**

Run:
```bash
go test ./cmd/cli ./cmd/desktop ./internal/misc ./internal/session
cd cmd/desktop/frontend && npm run build
cd ../cli/frontend && npm run build
cd ../../..
go test ./cmd/relaysrv -run '^TestRelay_|^TestSTUN_'  # 仅跑非 MQTT 的 relaysrv 测试
```
Expected: Go 包测试全 ok；两个 frontend 构建均成功；relaysrv 仅非 MQTT 测试通过（TestE2E_V4Relay / TestExchangeRelayKey 仍因公共 MQTT 不可达失败，但与本次无关，已记录）。

- [ ] **Step 2: 推送当前分支**

Run:
```bash
git push origin master
git fetch origin master --quiet
git status --short --branch
```
Expected: `master...origin/master` 一致；`reasonix.toml` 仍为 untracked（本地配置，不提交）。

- [ ] **Step 3: 在终端向用户报告完成 + 手动回归要点**

向用户给出：
- 已推送的 3 个 commit（Task 1/2/3）
- 手动验证清单：启动回填 / 改备注 + 💾 / ✎ 编辑 / 🗑 删除 / Connect 路径
- 已知遗留：`go test ./...` 中公共 MQTT 集成测试仍不可达，与本次改动无关
