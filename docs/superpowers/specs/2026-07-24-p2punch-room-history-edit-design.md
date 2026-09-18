# desktop room history 编辑与启动回填方案

> **日期**：2026-07-24  
> **状态**：设计初版，待用户评审后进入实现计划  
> **范围**：`cmd/desktop/frontend/` room history 闭环修复（编辑 + 启动回填）  
> **不修改**：Go 后端 `Config`、`SaveConnectConfig`；公共 MQTT broker 集成；secure 升级链路

---

## 1. 背景

`feat(frontend): add desktop room history`（`286cd2f`）在 desktop 前端引入 `p2punch.roomHistory.v1` localStorage 历史，落地了：

- 输入 room 后点击 Connect 自动写入历史（去重 + 置顶 + 20 条上限）。
- 历史下拉选择后回填 room + 备注到输入框。
- 单条删除按钮（🗑）。

实测存在两个 UX 缺口，导致用户感受为「room-id 存了，备注没存」：

1. **启动不回填备注**：desktop 启动时只从 Go 恢复 `room`，未把当前 `room` 对应的历史 `note` 同步到输入框，看起来备注丢了。
2. **无独立编辑入口**：要修改已保存 room 的备注只能再点一次 Connect；用户期望「保存成功后修改备注」立即生效，但当前链路需要再走一次连接流程（且未明确"只改备注"与"再连"两种语义）。

数据层无 bug：`recordHistory(room, note)` 已用 9 个 vitest 用例验证能原样持久化 note，本设计不修改 `roomHistory.js` 行为。

## 2. 目标 / 非目标

### 2.1 目标

- 启动后，若 Go 恢复的 `room` 命中历史，自动回填对应 `note` 到输入框。
- 新增「✎ 编辑」按钮（与 🗑 删除 并列），点击后把历史项的 room + note 填入输入框并重置 onMount 状态；用户改完输入框后点「💾 保存备注」即可写回历史，不必走 Connect。
- 「保存备注」按钮仅在「输入框中的 room 命中某条历史」时启用；非命中场景 disabled，避免误创建空 note 记录。
- 现有「点 Connect 时记录历史」行为保留，作为缺省入口。

### 2.2 非目标

- 不修改 `roomHistory.js` 的存储 schema / 配额 / 错误处理。
- 不引入历史备注的多行 / 富文本。
- 不在 Go 端持久化 note（与既有设计一致：note 是前端偏好，不入 Go 配置）。
- 不修改 CLI 端（CLI 已无 room 编辑能力，无此缺口）。

## 3. 设计

### 3.1 模块边界

| 模块 | 责任 | 改动范围 |
| --- | --- | --- |
| `lib/roomHistory.js` | localStorage 读写 | **不改** |
| `lib/roomHistory.test.js` | 纯函数回归 | **不改**（已 9/9 通过） |
| `components/tabs/ConnectTab.svelte` | 组件 UI + 状态机 | 新增 onMount 回填 / 新增按钮 / 新增 saveNote 函数 |
| `lib/api.js` | wails 绑定 | **不改**（saveNote 纯前端，不动 Go） |

### 3.2 数据流

```
启动
 └─ onMount
     ├─ loadConfig() → room = ...
     └─ history = loadHistory()
         └─ 若 history.find(h => h.room === room) 命中
            └─ note = matched.note  （新逻辑，启动回填）

用户操作
 ├─ 在「Room / 备注」输入框修改
 ├─ 选历史项（pickHistory）：room = h.room; note = h.note  （保持）
 ├─ 点击「✎ 编辑」按钮：等同于 pickHistory 行为，但触发于当前行（语义清晰）
 ├─ 点击「💾 保存备注」按钮：
 │   ├─ 仅当 history.some(h => h.room === room) 可点
 │   └─ recordHistory(room, note); history = loadHistory()  （新函数 saveNote）
 └─ 点击「Connect」：原有路径不变，再 recordHistory(room, note) 一次（去重 + 置顶）
```

### 3.3 行为合约（用于实现 + 回归）

数据层（已有测试）：

- `recordHistory(room, note)` 在 note 非空时原样写入；note 为空字符串也允许（语义：用户主动清空备注）。
- 同 room 重复记录：note 取最新值，lastUsed 置顶。

UI 层（新增，vitest 不直接覆盖 Svelte 组件；通过纯函数 + 组件代码 review 落实）：

1. **启动回填**：组件挂载并完成 `loadHistory()` 后，若当前 `room` 命中历史中任一项，自动把该 note 赋给本地 `note`。
2. **编辑入口**：每个历史下拉项右侧新增「✎」按钮，点击后调用与 `pickHistory` 等价的赋值逻辑；不引入弹窗。
3. **保存备注**：
   - 仅在 `history.some(h => h.room === room)` 为 true 时按钮可点。
   - 行为：`recordHistory(room, note); history = loadHistory()`。
   - 不调用 `connect()` / `saveConnectConfig()`，不触网。
4. **删除入口**：🗑 行为保持，点击后从历史移除当前 room，不动输入框（与现状一致）。
5. **不破坏 Connect 路径**：`doConnect` 仍按现有顺序 `connect → saveConnectConfig → recordHistory`，行为不变。

### 3.4 UI 草图

历史下拉行：把现有「room · note」option 旁新增「✎」按钮列；或者保留下拉，新增"编辑 / 删除"两按钮作用于"当前 room"。考虑简洁性，**采用后者**：在历史下拉 `<select>` 右侧把现有单个 🗑 改成 `✎` + `🗑` 双按钮，按钮 disable 规则与原 🗑 一致（仅当 current room 命中历史时可点）。"💾 保存备注"按钮放在备注输入框右侧，仅当 current room 命中历史时可点。

### 3.5 风险与回退

- 风险 1：启动回填覆盖用户已修改的 note。  
  缓解：仅在 `onMount` 内执行一次；之后用户任何输入不再被覆盖。
- 风险 2：保存备注按钮位置/文案与现有「Connect」视觉权重冲突。  
  缓解：使用 `btn-sm` 与现有「🎲 生成」按钮同级样式。
- 风险 3：vitest 与 vite-plugin-svelte 6 不兼容导致无法直接挂组件测 Svelte 行为。  
  缓解：本次只验证 `roomHistory.js` 数据层；Svelte 行为通过代码 review + 现有 Svelte a11y warnings 不再恶化的方式兜底。
- 回退：本次改动仅限 `ConnectTab.svelte` 一个文件，可一次性 revert。

## 4. 验收标准

1. `cd cmd/desktop/frontend && npm test` 9/9 通过（roomHistory 纯函数）。
2. `cd cmd/desktop/frontend && npm run build` 成功；构建产物的 `index-*.js` 中能找到 `saveNote` 或对应的新函数名。
3. 手动回归（开发描述，非脚本）：
   - 启动 desktop → 备注输入框自动显示当前 room 的历史备注（若命中）。
   - 修改备注 → 点「💾 保存备注」→ 历史下拉中该 room 的 `· 备注` 立即更新。
   - 未命中历史的 room → 「💾 保存备注」与「✎ / 🗑」按钮 disabled。
   - 点 Connect 一次后，note 仍按现有路径写入；新增的「💾 保存备注」不影响。
4. 既有 Go 测试、MQTT 集成测试行为不变（本次不涉及）。

## 5. 后续可能（不在本次范围）

- 历史备注支持 emoji / 多行（仅需 `<input>` 改 `<textarea>`，但当前 placeholder 暗示单行短标签）。
- 全局"重命名 room"：把历史中的 roomA 改名成 roomB 并保留 note。
- 跨设备同步：通过已存在的 `Config` 持久化通道同步最近一条 note。
