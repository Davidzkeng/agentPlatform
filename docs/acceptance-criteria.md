# 验收标准（M0 与 P0–P10）

| 项 | 内容 |
|---|---|
| 文档版本 | v1.0（M0 产品定义；P8–P10 工具插件里程碑补充） |
| 依据文档 | `.trae/documents/agent-brain-environment-plan.md` 第 9 节、`.trae/documents/agent-team-execution-plan.md` 第 6/8 节、`docs/prd.md`、`.trae/documents/pluggable-tool-plugin-plan.md` |
| 验收节奏 | M0 → P0 → P1 → … → P7 → P8 → P9 → P10，共 12 个验收门，逐门验收，不跳门 |
| 验收模式 | 默认 **Mock 模式**（无需配置 LLM key）；真实 LLM / 真实 CLI 冒烟为可选增强项，用户可跳过 |
| 验收人 | 用户（逐门回复「通过」或「不通过 + 具体问题」）；Tech Lead 提交里程碑报告 `docs/milestone-reports/pX.md` |

## 0. 通用验收约定

- **执行位置**：除特别说明外，命令均在项目根目录 `/home/david/work/agentPlatform` 执行；默认端口 `PORT=8080`（Go server）、`WEB_PORT=3000`（Next.js）。
- **前置环境**：已安装 Go 与 Node.js/npm（版本以项目 `go.mod` 与 `web/package.json` 为准）；可以访问本地回环端口。
- **Mock 约束**：验收默认不设置 `LLM_API_KEY`（或显式 `LLM_MODE=mock`），离线应完成全部验收项；`LLM_MODE=live` 缺少 key 时启动报错属预期行为。
- **用户回复格式**：
  - 通过：`Px 通过`
  - 不通过：`Px 不通过` + 缺陷清单（页面/命令、操作步骤、实际现象、期望现象）；缺陷一次列全。
- **不通过处理（所有门通用）**：缺陷清单 → Tech Lead 指派责任角色修复（后端/前端/测试/Tech Lead）→ QA 回归并重跑当前里程碑验收命令 → 用户对**同一里程碑**重新验收，通过后才进入下一门。
- **回归要求**：每个新里程碑验收前，Tech Lead/测试需重跑之前所有 `scripts/acceptance/p0.sh`–前一门脚本并全绿（G4）；用户如发现历史功能回归，按不通过处理。

## 1. 验收总览

| 验收门 | 里程碑 | 核心交付物 | 验收命令 / 方式 | 通过标准（摘要） |
|---|---|---|---|---|
| M0 | 产品定义 | `docs/prd.md`、`docs/acceptance-criteria.md`、`docs/demo-script.md` | 审阅 3 份文档 | 用户审阅通过，回复「通过」或修改点 |
| P0 | 脚手架 | Go 骨架、`/healthz`、Next.js 占位页、`p0.sh`、启动文件 | `./scripts/acceptance/p0.sh` | Go 构建、`/healthz` 返回 ok、web 占位页可访问、`go test ./...` 通过、`npm run build` 通过 |
| P1 | 数据模型与存储 | 9 张表迁移（含 `meeting_tools`）、`agents` 工具列、`internal/store/*` CRUD、`store_test.go`、`p1.sh` | `./scripts/acceptance/p1.sh`；`go test ./internal/store/...` | 临时库迁移 9 表；CRUD/快照/级联/删除通过；单测通过 |
| P2 | LLM 客户端与 Mock | `internal/llm/*`、`client_test.go`、`p2.sh` | `./scripts/acceptance/p2.sh`；`go test ./internal/llm/...` | Mock 输出协议路由/角色/阶段产物/总结样例；SSE 流解析/取消单测通过 |
| P3 | 领域 API 与 WS | `internal/server/api/*`、`ws/hub.go`、`web/src/lib/protocol.ts`、`p3.sh` | `./scripts/acceptance/p3.sh`；`go test ./...` | Agent/环境/成员/会议 CRUD、WS 订阅推送、导出接口通过；`go test ./...` 通过 |
| P4 | 会议编排引擎 | `internal/server/core/*` + 测试、`p4.sh` | `./scripts/acceptance/p4.sh`；`go test ./...` | Mock 会议全链路（自动路由 `planning` → 4 阶段+产物 → 总结/未决/完成检查/待办 → confirm → OPEN 任务）通过 |
| P5 | Web 界面 | `web/src/app/*`、`components/*`、`lib/{api,ws}.ts`、`p5.sh` | `./scripts/acceptance/p5.sh`；`cd web && npm run build`；浏览器按 §7 走查 | 浏览器走通全流程；刷新持久化；构建通过 |
| P6 | 一键启动与演示 | 种子数据、`start.sh`、`docker-compose.yml`、`README.md`、`p6.sh` | 清空 `data/` 后 `./start.sh`；`./scripts/acceptance/p6.sh`；按 `docs/demo-script.md` 走查 | 一键启动 + 自动种子；演示剧本 Mock 全流程走通；`p6.sh` 通过 |
| P7 | 最终验收 | `docs/milestone-reports/p7.md`、全量回归结果 | 全量回归命令（§9.1）+ 边界证据核对 + 独立走查演示剧本 | 验收标准逐条有证据且全绿；无未解决 P0/P1 缺陷；用户最终验收通过 |
| P8 | 工具插件 SPI | `internal/tools/**`、`internal/server/api/tool_types.go`、`AgentForm` 动态表单、`p8.sh`、`p8.md` | `./scripts/acceptance/p8.sh`；`go test ./internal/tools/...` | 4 内置插件（llm/cli/http/remote）描述符/校验/执行通过；Agent 工具配置 CRUD/400 校验；动态表单 DOM 通过 |
| P9 | LLM Tool Calling | `internal/llm` Tool Calling、`meeting_tools`、工具循环、WS `tool.status`、前端工具面板/工具消息/工具选择、`p9.sh`、`p9.md` | `./scripts/acceptance/p9.sh`；`go test ./...` + race | 含工具会议 LLM 自主调用、工具消息落库/广播、参与人引用、详情/导出、无工具回归、DOM+CDP 全通过 |
| P10 | 插拔性验证与最终验收 | 自定义机器人插件测试、`remote` 机器人网关冒烟、`scripts/acceptance/p10.sh`、文档、`p10.md` | `./scripts/acceptance/p10.sh`；真实冒烟记录 | 自定义插件零改核心被 API/引擎/前端通用表单识别；remote 机器人全链路；p0–p9 全量回归；文档完整 |

---

## 2. M0 产品定义

### 2.1 交付物清单
- `docs/prd.md`：产品概述、概念模型、端到端流程、5 个页面规格、状态机、4 种协议与完成检查、关键规则、边界与非目标、异常与提示文案。
- `docs/acceptance-criteria.md`：本文件，覆盖 M0 与 P0–P7。
- `docs/demo-script.md`：Mock 模式演示剧本（4 个预置 Agent + 环境「产品周会」+「Q1 版本上线计划」会议全流程）。

### 2.2 验收方式（无命令，文档审阅）
1. 打开 `docs/prd.md`：
   - 核对概念模型与实施计划 3.1 节一致（Agent、Environment、EnvironmentMember、Meeting、MeetingProtocol、MeetingParticipant、MeetingPhase、PhaseArtifact、UnresolvedIssue、CompletionCheck、Message、ActionItem）。
   - 核对页面：`/`、`/agents`、`/environments/[id]`、`/meetings/[id]`、`/tasks` 的核心元素、中文文案、空/加载/错误态。
   - 核对状态机：Meeting、MeetingPhase、ActionItem；核对 4 种协议与完成检查、路由兜底规则、角色/轮数/主持人/Mock/导出/重启恢复/人工确认规则、异常提示文案。
2. 打开 `docs/acceptance-criteria.md`：核对 9 个验收门、每门均有交付物、验收命令或浏览器步骤、预期结果、不通过处理；默认 Mock；真实 LLM 仅 P7 可选。
3. 打开 `docs/demo-script.md`：逐步核对演示步骤（预置 4 Agent/产品周会/发起会议/自动路由 `planning`/4 阶段/阶段产物/总结编辑/确认开工/`/tasks`），每步有操作、预期现象、验收要点，以及 Mock 启动与真实 LLM 配置说明。
4. 核对 3 份文档未引入两份计划之外的新功能，字段/状态/路由/接口/验收标准与计划一致。

### 2.3 预期结果
- 用户能仅凭 3 份文档理解产品范围、页面流程、验收口径；每条验收项可直接对照计划或执行。
- 文档内无自相矛盾、无未定义术语；范围与计划 MVP 一致。

### 2.4 不通过处理
- 产品按用户修改点修订 3 份文档 → Tech Lead 复核 → 用户重新验收 M0；通过后进入 P0。

---

## 3. P0 脚手架

### 3.1 交付物清单
- Go 工程骨架：`go.mod`、`cmd/server/main.go`、`GET /healthz`。
- Next.js 工程骨架：`web/package.json` 与占位页（`web/src/app/*`）。
- `.env.example`、`start.sh`、`docker-compose.yml`。
- 验收脚本：`scripts/acceptance/p0.sh`。

### 3.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p0.sh
```

### 3.3 预期结果（脚本退出码为 0，且逐项可核对）
脚本 `p0.sh` 应覆盖并全部通过：
1. **Go 构建通过**：`go build ./...` 成功（无编译错误，退出码 0）。
2. **`/healthz` 返回 ok**：启动 server 后 `GET http://localhost:8080/healthz` 返回 HTTP 200，响应体包含 `ok`（响应体格式由 P0 契约冻结，脚本断言通过）。
3. **web 占位页可访问**：启动 web 后访问 `http://localhost:3000`（或 `WEB_PORT`）返回 HTTP 200，显示占位页内容（如产品名称/占位文案），无白屏/启动报错。
4. **`go test ./...` 通过**：退出码 0（P0 阶段无测试包时无失败即可）。
5. **`npm run build` 通过**：`cd web && npm run build` 退出码 0（类型检查与构建通过）。
6. 脚本结束输出明确的通过/失败汇总；失败时返回非 0 退出码并且不残留占用端口的进程。

可选人工复核（脚本通过后如需眼检）：
```bash
./start.sh
# 另开终端：
curl -i http://localhost:8080/healthz
curl -I http://localhost:3000
```
浏览器打开 `http://localhost:3000` 应看到占位页；核对后停止 `start.sh`。

### 3.4 不通过处理
- 构建/健康检查/启动脚本问题 → 后端 + Tech Lead 修复；web 占位/构建问题 → 前端修复；脚本断言问题 → 测试/ Tech Lead 修正脚本后回归。
- 修复后重新执行 `./scripts/acceptance/p0.sh`，用户对 P0 重新验收。

---

## 4. P1 数据模型与存储

### 4.1 交付物清单
- `internal/store/models.go`、`db.go`、`agents.go`、`environments.go`、`meetings.go`、`store_test.go`。
- 8 张表迁移：`agents`、`environments`、`environment_members`、`meetings`、`meeting_participants`、`meeting_phases`、`messages`、`action_items`。
- `scripts/acceptance/p1.sh`。

### 4.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p1.sh
go test ./internal/store/...
```

### 4.3 预期结果
1. `p1.sh` 使用临时 SQLite 库执行迁移，退出码 0；迁移后恰好存在 8 张业务表（表名与上列一致）。
2. Agent CRUD：创建/查询/更新/删除通过；字段包含 `name/role/responsibilities/systemPrompt/model/temperature`。
3. 环境与成员 CRUD：创建环境、添加成员（记录 `roleInEnv`，默认取 `Agent.role`）、移除成员通过。
4. 会议创建：同事务写入 `meeting_participants` 快照与 4 条 `meeting_phases`（`orderIndex` 0–3，初始 `PENDING`）；快照包含名称/角色/分工/Prompt/顺序/来源。
5. 级联与快照：删除环境后其成员、会议、参与人、阶段、消息、待办一并删除；删除或编辑 Agent 不影响已固化的参与人快照（名称/角色/Prompt 保留）。
6. 时间字段以 UTC RFC3339 字符串存储；外键开启。
7. `go test ./internal/store/...` 全部通过（迁移、CRUD、快照+4 阶段、级联删除）。

### 4.4 不通过处理
- 后端修复表结构/CRUD/事务逻辑，测试复核脚本与断言；修复后重跑 `p1.sh` 与 `go test ./internal/store/...`，用户重新验收 P1（并回归 `p0.sh`）。

---

## 5. P2 LLM 客户端与 Mock

### 5.1 交付物清单
- `internal/llm/client.go`（OpenAI 兼容流式 `ChatStream`，解析 SSE `data: {...}` / `data: [DONE]`，支持 context 取消与超时）。
- `internal/llm/mock.go`（规则路由、模板角色、确定性发言、模板阶段产物、模板总结）。
- `internal/llm/factory.go`（`LLM_MODE=auto|live|mock` 选择 Live/Mock）。
- `internal/llm/client_test.go`、`scripts/acceptance/p2.sh`。

### 5.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p2.sh
go test ./internal/llm/...
```

### 5.3 预期结果
1. `p2.sh` 退出码 0，Mock 模式下输出可读样例：
   - **协议路由**：4 类关键词命中文样例（计划/排期/里程碑→`planning`；故障/报错/根因/排查→`problem_solving`；验证/规则/证据/一致性/检查→`verification`；选型/对比/选择/决策→`decision_selection`）与默认 `problem_solving`，附带理由。
   - **角色生成**：数量 2–8、默认 4 的模板角色列表，包含 `name/role/responsibilities/systemPrompt`。
   - **阶段产物**：严格 JSON `{summary, keyFindings, decisions, unresolvedIssues}`，字段齐全。
   - **最终总结**：严格 JSON `{summary, keyPoints, decisions, unresolvedIssues, completionCheck[{item,passed,note}], actionItems[{title,description,assigneeAgentId,priority}]}`；Mock 模板含 3 条要点、1–2 条决议、未决问题、完成检查全部通过、按参与人轮询分配 2–3 条待办。
2. `LLM_MODE=auto` 且无 `LLM_API_KEY` 时自动选择 Mock，无需网络；`LLM_MODE=mock` 强制 Mock；`LLM_MODE=live` 缺 key 启动报错（错误信息可读）。
3. `go test ./internal/llm/...` 通过：`httptest` 模拟 SSE 增量解析、context 取消、超时处理、Mock 输出格式校验。

### 5.4 不通过处理
- 后端修复客户端/Mock/factory，测试复核；修复后重跑 `p2.sh` 与 `go test ./internal/llm/...`，用户重新验收 P2（并回归 `p0.sh`、`p1.sh`）。

---

## 6. P3 领域 API 与 WS

### 6.1 交付物清单
- `internal/server/api/{router,agents,environments,meetings,action_items}.go`。
- `internal/server/ws/hub.go`。
- `web/src/lib/protocol.ts`（与 Go `internal/protocol` 镜像的类型契约，Tech Lead 终审）。
- API/WS 测试、`scripts/acceptance/p3.sh`。

### 6.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p3.sh
go test ./...
```

### 6.3 预期结果
1. `p3.sh` 退出码 0，覆盖：
   - Agent：`GET/POST /api/agents`、`GET/PUT/DELETE /api/agents/{id}` 正常；
   - 环境：`GET/POST /api/environments`、`GET/PUT/DELETE /api/environments/{id}`、成员添加/移除 `POST/DELETE /api/environments/{id}/agents...` 正常；环境详情含成员与会议列表；
   - 会议：`POST /api/environments/{id}/meetings` 创建 `DRAFT`（固化参与人快照 + 4 阶段），`GET /api/environments/{id}/meetings`、`GET /api/meetings/{id}`、`GET /api/meetings/{id}/export` 正常；
   - 参数/状态校验：非法协议、非法 `roleMode`、`autoRoleCount` 越界（不在 2–8）、`phaseRounds` 越界（不在 1–3）、手动模式参与人为空/非法、自动模式带 `hostAgentId` 均返回明确错误；
   - WS：连接 `GET /ws`，发送 `subscribe` 后可收到该会议的广播事件（`meeting.status` / `meeting.phase` / `phase.artifact` / `message.delta` / `message.created` / `meeting.summary` / `action_items.updated` / `error` 事件编解码与推送通道可用），`unsubscribe` 后不再接收；
   - 导出 JSON 字段齐全：`task、protocol、routingJustification、roles、phaseArtifacts、unresolvedIssues、completionCheck、finalAnswer、transcript`。
2. `go test ./...` 全部通过（含 protocol 事件编解码/状态校验、API/WS 测试）。
3. （接口契约）`internal/protocol/messages.go` 与 `web/src/lib/protocol.ts` 字段一致，已由 Tech Lead 冻结。

### 6.4 不通过处理
- 后端修复 API/WS/校验；契约问题由 Tech Lead 裁定并同步前后端与测试；前端 `protocol.ts` 问题由前端修复。
- 修复后重跑 `p3.sh` 与 `go test ./...`，用户重新验收 P3（并回归 `p0.sh`–`p2.sh`）。

---

## 7. P4 会议编排引擎（Mock 会议端到端）

### 7.1 交付物清单
- `internal/server/core/protocols.go`：4 种协议 × 4 阶段定义与完成检查模板、默认协议 `problem_solving`。
- `protocol_router.go`：LLM 路由 + 关键词兜底。
- `role_generator.go`：`auto` 互补角色生成（2–8）+ Mock 兜底。
- `prompt_builder.go`：路由/角色/发言/阶段产物/总结 prompt 与上下文截断（`MAX_CONTEXT_MESSAGES` 默认 40）。
- `phase_artifact.go`：阶段产物合成、未决问题合并去重、完成检查按模板补齐。
- `summary.go`：总结 JSON 提取/校验/负责人映射/优先级归一化/降级。
- `meeting_engine.go`：Moderator + 四阶段编排、停止、总结、失败重试、重启恢复。
- `task_sink.go`：`TaskSink` 接口 + 默认 `StoreTaskSink`。
- 对应单元测试（`protocols_test.go`、`protocol_router_test.go`、`role_generator_test.go`、`phase_artifact_test.go`、`summary_test.go`、`meeting_engine_test.go`）。
- `scripts/acceptance/p4.sh`。

### 7.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p4.sh
go test ./...
```

### 7.3 预期结果（Mock 模式，`LLM_MODE=mock` 或无 key，无需 LLM）

`p4.sh` 退出码 0，完成并断言以下端到端链路：
1. **创建 Agent**：创建 4 个 Agent（主持人/项目经理、产品经理、研发负责人、测试负责人；至少包含项目经理）成功。
2. **创建环境并添加成员**：创建环境（如「产品周会」）并添加上述 4 名成员成功。
3. **创建会议（自动路由）**：议题为「Q1 版本上线计划」，协议留空（自动路由）→ 创建成功：
   - 状态 `DRAFT`；
   - `protocol=planning`，`protocolSource=auto`，`protocolReason` 非空；
   - 存在 4 条 `meeting_phases`：`frame/propose/challenge/converge`，顺序正确，状态均为 `PENDING`；
   - 参与人快照为 4 人、`roleSource=agent`；手动模式主持人为项目经理（每轮最后发言）。
4. **启动会议**：`POST /api/meetings/{id}/start` 返回成功，状态变 `RUNNING`（异步执行）。
5. **4 阶段讨论与阶段产物**：等待会议离开 `RUNNING`；核对：
   - 4 个阶段依次变为 `RUNNING → DONE`（顺序 `frame → propose → challenge → converge`）；
   - 每阶段每名参与人按 `speakOrder` 发言（主持人项目经理在每轮最后）；消息带 `phaseKey/phaseIndex/round` 且 `round=1`（`phaseRounds=1`）；
   - 每个阶段均有阶段产物（`summary/keyFindings/decisions/unresolvedIssues` 字段齐全）并落库；
   - 未决问题已合并去重（`open` 状态）。
6. **总结**：状态经 `SUMMARIZING` 进入 `AWAITING_CONFIRMATION`；会议详情包含：
   - `summary` 非空；`keyPoints`（Mock 3 条）、`decisions`（Mock 1–2 条）非空；
   - `unresolvedIssues` 列表；
   - `completionCheck` 3 项，与 `planning` 模板一致（目标与范围明确、关键步骤有负责人、风险与依赖已列出），每项含 `item/passed/note`（Mock 全部 `passed=true`）；
   - 待办列表 2–3 条，状态均为 `PENDING_CONFIRM`，负责人均属于本次参与人，优先级合法。
7. **确认并开工**：`POST /api/meetings/{id}/confirm`（可提交 1 条待办编辑后的负责人/标题）→ 成功：
   - 会议状态 `CONFIRMED`；
   - 保留的待办状态变为 `OPEN`，编辑后的字段生效，被删除的待办不再存在。
8. **开工任务查询**：`GET /api/action-items?status=OPEN` 返回本次已确认的全部保留待办（含编辑后的负责人与标题），不包含未确认会议待办；`GET /api/meetings/{id}/export` 返回 AgendaFlow 风格 JSON 且字段齐全。

`go test ./...` 通过，且覆盖以下引擎行为（由单测提供证据）：
- 4 种协议各含 4 阶段与完成检查清单、默认协议 `problem_solving`；
- 协议关键词路由命中 4 种协议、默认兜底、LLM 非法输出回退；
- `auto` 角色生成数量 2–8 校验、Mock 模板输出、非法输出兜底；
- 阶段产物 JSON 解析、未决问题去重合并、完成检查按模板补齐；
- 总结 JSON 提取（裸 JSON/```json 代码块）、负责人非法映射为 `null`、优先级归一化、未决问题/完成检查归一化、解析失败标记；
- 引擎：协议路由/角色生成入参、4 阶段顺序执行、`phaseRounds=1` 与 `phaseRounds=2`、每阶段产物落库、未决问题合并、`stop` 提前结束与 `SKIPPED` 阶段、状态流转、失败重试（发言失败重试 1 次后记系统消息继续；阶段产物失败空产物继续）、确认开工后 ActionItem 状态；
- WS 事件（`meeting.status` / `meeting.phase` / `phase.artifact` / `message.delta` / `message.created` / `meeting.summary` / `action_items.updated` / `error`）编解码与广播。

补充验证（P4 期间由 `p4.sh` 或单测/QA 独立验证覆盖，证据写入 `docs/milestone-reports/p4.md`）：
- 手动指定协议（如 `decision_selection`）使用对应 4 阶段与完成检查清单；
- `roleMode=auto`、`autoRoleCount=4` 创建会议生成 4 个互补角色快照（`roleSource=generated`、`agentId=null`、无主持人）并完成讨论；
- 边界：无参与人/`topic` 为空 `start` 被拒；`autoRoleCount` 超出 2–8、`phaseRounds` 超出 1–3、自动模式带 `hostAgentId` 创建被拒；
- 导出接口返回完整 AgendaFlow JSON。

### 7.4 不通过处理
- 协议/路由/角色/引擎/产物/总结/校验缺陷 → 后端修复并补/改单测；Mock 断言问题 → 测试复核脚本；Prompt 与协议内容偏差 → 产品评审 + 后端调整。
- 修复后重跑 `./scripts/acceptance/p4.sh` 与 `go test ./...`；用户重新验收 P4（并回归 `p0.sh`–`p3.sh`）。

---

## 8. P5 Web 界面

### 8.1 交付物清单
- `web/src/app/page.tsx`（总览）、`agents/page.tsx`、`environments/[id]/page.tsx`、`meetings/[id]/page.tsx`、`tasks/page.tsx`。
- `web/src/components/*`（AgentForm、MemberPicker、MeetingSetup、PhaseStepper、PhaseArtifactCard、MessageBubble、StreamingMessage、SummaryPanel、ActionItemEditor、StatusBadge 等）。
- `web/src/lib/{api,ws,protocol}.ts`（REST 封装、WS 订阅自动重连、契约类型）。
- `scripts/acceptance/p5.sh`、QA 浏览器走查清单（写入 `docs/milestone-reports/p5.md`）。

### 8.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p5.sh
cd web && npm run build && cd ..
./start.sh   # 启动后打开 http://localhost:3000
```

### 8.3 预期结果

**A. 自动化部分**
1. `p5.sh` 退出码 0（前端构建 + 依赖/契约检查通过）。
2. `cd web && npm run build` 退出码 0（TypeScript 类型检查与构建通过）。
3. 后端与前端通过 `./start.sh` 正常启动，浏览器打开 `http://localhost:3000` 可访问。

**B. 浏览器走查部分（Mock 模式，无需 LLM key）**

以下以空库/干净数据为起点；若已有种子演示数据，可复用已有 4 个 Agent 并从步骤 2 开始，另用 1 个临时 Agent 验证新建/编辑/删除。

1. **Agent 库 `/agents`**：
   - 点击「新建 Agent」，创建 4 个 Agent：`项目经理`（角色：主持人/项目经理）、`产品经理`、`研发负责人`、`测试负责人`，填写分工与 System Prompt → 保存后列表出现 4 个 Agent，字段完整。
   - 编辑其中一个 Agent，修改分工/角色并保存 → 列表实时反映修改。
   - 新建一个临时 Agent 并点击「删除」→ 出现删除确认，确认后从列表消失。
2. **总览 `/`**：
   - 点击「新建环境」，名称填「产品周会」，描述可选 → 环境卡片出现在总览，显示成员数/会议数（初始 0）。
   - 点击「进入环境」进入 `/environments/[id]`。
3. **环境详情 `/environments/[id]` 与成员管理**：
   - 点击「添加成员」，从 Agent 库依次添加 4 个 Agent（`roleInEnv` 默认取各自角色）→ 成员列表显示 4 人；移除其中 1 人后再重新添加 → 成员列表正确。
   - 空状态核对：无成员/无会议时显示 PRD §4.3 对应提示（可在添加前快速观察成员区空状态）。
4. **发起会议**：
   - 点击「发起会议」：议题填 `Q1 版本上线计划`，议程可选填写，协议选「自动路由（推荐）」，角色模式选「手动选择环境成员」，参与人全选 4 人，主持人选「项目经理」，每阶段轮数保持 1。
   - 交互核对：切换角色模式为「自动生成互补角色」，确认主持人字段隐藏/清空且自动角色数默认 4（可选范围 2–8）；再切回手动模式。
   - 点击「创建会议」→ 进入 `/meetings/[id]`（或会议列表出现该会议）：状态徽标 `草稿 DRAFT`，协议徽标 `planning`，显示非空路由理由，4 阶段进度条均为待开始，参与人 4 人且项目经理带主持人标识。
5. **会议室实时讨论 `/meetings/[id]`**：
   - 点击「开始会议」→ 状态变为 `RUNNING（进行中）`；按钮切换为「结束并总结」。
   - 观察：4 阶段依次高亮推进；每阶段每名参与人按顺序出现流式打字发言（显示阶段徽标与「第 1 轮」），项目经理固定在该轮最后发言；消息自动滚动到底部。
   - 每阶段结束出现「阶段产物」卡片（小结/关键发现/决议/未决问题）；阶段进度条对应阶段变为已完成。
   - 全部阶段完成后状态经 `SUMMARIZING（总结中）` 变为 `AWAITING_CONFIRMATION（待确认）`。
6. **总结查看与编辑**：
   - 页面展示「总结」「要点」「决议」「未决问题」「完成检查」「待办」：总结非空；要点 3 条；决议 1–2 条；完成检查 3 项与 `planning` 模板一致（结果/说明可见）；待办 2–3 条，含负责人、优先级。
   - 编辑一条待办：修改负责人（改为另一名参与人）与标题；并可编辑总结/要点/未决问题文本，核对可编辑且能保留到确认提交。
7. **确认并开工**：
   - 点击「确认并开工」→ 状态变为 `CONFIRMED（已开工）`；页面展示开工任务清单与「查看开工任务」按钮；已修改的待办显示修改后的负责人与标题；待办状态均为已开工（`OPEN`）。
   - 「导出 JSON」按钮可获取 AgendaFlow 风格 JSON，包含 `task、protocol、routingJustification、roles、phaseArtifacts、unresolvedIssues、completionCheck、finalAnswer、transcript`。
8. **任务看板 `/tasks`**：
   - 点击「查看开工任务」或导航进入 `/tasks`：默认筛选「已开工 OPEN」，任务按负责人分组展示（包含修改后的负责人分组与标题）；切换到「待确认 PENDING_CONFIRM」筛选正常（本次已确认会议无待确认项）。
9. **刷新持久化**：
   - 在 `/meetings/[id]` 按浏览器刷新：状态仍为 `CONFIRMED`，4 阶段、全部历史发言、阶段产物、总结/要点/决议/未决问题/完成检查、编辑后的待办仍在。
   - 在 `/tasks` 刷新：分组与任务数据仍在；在 `/environments/[id]` 刷新：成员 4 人与会议列表仍在。
10. **实时同步（可选但建议核对）**：两个浏览器标签同时打开同一会议，其中一个标签发起/观察会议，另一标签的阶段切换、消息、阶段产物与状态同步更新（WS 推送）；关闭重连后刷新可补齐数据。
11. **错误/空态核对**：访问不存在的 `/meetings/不存在的id` 显示资源不存在/加载失败提示与重试；`/tasks` 空库时显示空状态文案；创建会议空议题/无参与人/越界轮数被前端拦截并显示提示。

### 8.4 不通过处理
- 页面交互/样式/状态展示/WS 订阅问题 → 前端修复；接口或事件契约问题 → Tech Lead 裁定，后端/前端同步修复；验收脚本问题 → 测试复核。
- 修复后重跑 `./scripts/acceptance/p5.sh`、`cd web && npm run build`，并按 §8.3 B 重新走查；用户重新验收 P5（并回归 `p0.sh`–`p4.sh`）。

---

## 9. P6 一键启动与演示

### 9.1 交付物清单
- 种子数据：空库首次启动自动写入 4 个演示 Agent（主持人/项目经理、产品经理、研发负责人、测试负责人）与演示环境「产品周会」（4 人入会）。
- `start.sh`：`go build -o bin/server ./cmd/server` → 启动 server → `web` 安装依赖并启动 → 输出访问地址。
- `docker-compose.yml`：`server` + `web` 服务，挂载 `./data`。
- `README.md`：快速开始、概念模型、AgendaFlow 协议映射、Mock 与真实 LLM 配置、演示剧本、`TaskSink` 后续接入说明。
- `scripts/acceptance/p6.sh`。

### 9.2 验收命令与步骤
```bash
cd /home/david/work/agentPlatform
# 1) 自动化验收（脚本自行使用隔离数据或临时目录时可直接运行）
./scripts/acceptance/p6.sh

# 2) 清洁启动走查：先停止已运行的 server/web 进程，再清空数据并一键启动
rm -rf ./data
./start.sh
```
`./start.sh` 启动完成后，浏览器打开 `http://localhost:3000`；按 `docs/demo-script.md` 逐步完成 Mock 演示。

可选容器方式（本机已安装 Docker 且端口空闲时）：
```bash
rm -rf ./data
docker compose up --build
```
同样打开 `http://localhost:3000` 验证种子与演示流程（与 `./start.sh` 二选一即可）。

### 9.3 预期结果
1. `p6.sh` 退出码 0，覆盖一键启动/构建检查、空库种子校验与 Mock 演示主链路。
2. 清空 `data/` 后执行 `./start.sh`：自动构建并启动 server（8080）与 web（3000），终端输出访问地址；无需配置 LLM key 即可运行（Mock 模式）。
3. 首次启动空库自动种子：
   - `/agents` 出现 4 个演示 Agent：项目经理（主持人）、产品经理、研发负责人、测试负责人；
   - `/` 出现环境「产品周会」，含 4 名成员；
   - 已存在数据的库再次启动不重复种子（不产生重复 Agent/环境）。
4. 按 `docs/demo-script.md` 走通 Mock 全流程：发起会议「Q1 版本上线计划」自动路由 `planning` → 启动 → 4 阶段实时发言与阶段产物 → 总结/未决/完成检查/待办 → 编辑一条待办负责人与标题 → 确认并开工 → `/tasks` 按负责人分组看到 `OPEN` 任务。
5. `README.md` 包含一键启动、演示剧本、Mock/真实 LLM 配置、概念模型与 AgendaFlow 映射及 `TaskSink` 说明；按 README 步骤可复现。

### 9.4 不通过处理
- 启动脚本/种子/容器问题 → Tech Lead + 后端 + 前端修复；演示流程缺陷按归属回修；脚本断言问题 → 测试复核。
- 修复后重新执行 `./scripts/acceptance/p6.sh` 与清空 `data/` 一键启动走查；用户重新验收 P6（并回归 `p0.sh`–`p5.sh`）。

---

## 10. P7 最终验收

### 10.1 交付物清单
- `docs/milestone-reports/p7.md`：逐条对应本验收标准的证据（命令输出/浏览器记录/截图）、全量回归结果、边界验证证据、已知问题清单。
- 全部源代码、测试、验收脚本、README、`docker-compose.yml`、`start.sh`、`.env.example`。
- 无未解决的 P0/P1 缺陷。

### 10.2 验收命令
```bash
cd /home/david/work/agentPlatform

# 全量单测与前端构建
go test ./...
(cd web && npm run build)

# 全部验收脚本（按序回归，全部退出码 0）
./scripts/acceptance/p0.sh
./scripts/acceptance/p1.sh
./scripts/acceptance/p2.sh
./scripts/acceptance/p3.sh
./scripts/acceptance/p4.sh
./scripts/acceptance/p5.sh
./scripts/acceptance/p6.sh
```
随后按 `docs/demo-script.md` 在浏览器独立完成一次 Mock 完整会议闭环（建议清空 `data/` 后 `./start.sh`）。

### 10.3 预期结果
1. **全量回归全绿**：`go test ./...`、`npm run build`、`p0.sh`–`p6.sh` 全部通过，输出中无失败项；QA 在 `docs/milestone-reports/p7.md` 记录逐条结果。
2. **验收标准逐条有证据**：本文件 M0、P0–P7 各节条目均能在 `p7.md` 找到对应证据（命令/输出/走查记录），无遗漏。
3. **边界验证（证据来自 QA/测试与 p7 报告，必要时用户抽查）**：
   - 无参与人、`topic` 为空时 `start` 被拒；`phaseRounds` 超出 1–3、`autoRoleCount` 超出 2–8 被拒；自动模式传 `hostAgentId` 被拒；
   - `phaseRounds=1` 与 `phaseRounds=2` 均正常完成；
   - `LLM_MODE=live` 配置错误地址（或失败 LLM）：单个 Agent 失败重试后写入失败系统消息并继续；阶段产物失败写入空产物继续；最终总结失败 → 会议 `FAILED`，修正配置后可「重试总结」恢复正常；
   - 服务重启时残留 `RUNNING`/`SUMMARIZING` 会议被标记 `FAILED`，已落库阶段/消息保留，可重试总结；
   - `GET /api/meetings/{id}/export` 返回完整 AgendaFlow 风格 JSON；
   - 两标签同开同一会议，实时同步正常；刷新页面后数据持久化完整。
4. **用户独立走查通过**：用户按 `docs/demo-script.md` 在 Mock 模式下独立走通一次完整会议闭环（创建/发起/四阶段/阶段产物/总结编辑/确认开工/`/tasks`），现象与剧本一致。
5. **缺陷清零**：无未解决 P0/P1 缺陷；P2 及以下已知问题已在 `p7.md` 列明并经用户认可。
6. **（可选）真实 LLM 冒烟**：若用户提供可用 `LLM_API_KEY`，配置 `LLM_BASE_URL`/`LLM_MODEL` 并设 `LLM_MODE=live`（或 auto）重启，重复一场会议，验证真实流式发言、路由理由、阶段产物、总结 JSON（含未决问题、完成检查）解析与负责人映射；用户不配置 key 时本项标记「跳过」，不影响 P7 通过。

### 10.4 不通过处理
- 用户提交最终缺陷清单 → Tech Lead 分派修复（后端/前端/测试）→ 重跑受影响门脚本、对应单测与全量回归（`go test ./...`、`npm run build`、`p0.sh`–`p6.sh`）→ 更新 `docs/milestone-reports/p7.md` 证据 → 用户重新验收 P7；如缺陷影响前置里程碑结论，同时重新验收对应前置门。

## 11. P8 工具插件 SPI 与 Agent 工具接入

### 11.1 交付物清单
- `internal/tools/**`：`Plugin`/`Tool`/`Registry`、`Descriptor`/`ConfigField`/`Capability`/`Preset`、`DecodeConfig`/`MarshalConfig`；内置插件 `llm/cli/http/remote` 与对应单测。
- `internal/server/api/tool_types.go`：`GET /api/tool-types`；`internal/store/models.go`/`db.go`/`agents.go`：`agents.tool_type/tool_config` 幂等补列与校验。
- `web/src/components/AgentForm.tsx`、`web/src/lib/{protocol,api,labels}.ts`：描述符驱动动态表单与 Codex/Trae CLI 预设。
- `scripts/acceptance/p8.sh`、`docs/milestone-reports/p8.md`。

### 11.2 验收命令
```bash
cd /home/david/work/agentPlatform
go test -count=1 ./internal/tools/...
go test -race -count=1 ./internal/tools/...
./scripts/acceptance/p8.sh
```

### 11.3 预期结果
1. `GET /api/tool-types` 返回 `llm/cli/http/remote` 4 个内置描述符，`configFields/presets/capabilities` 均为数组、`defaultConfig` 为 JSON 对象；`cli` 含 `Codex CLI`/`Trae CLI` 预设，`remote` 配置字段含 `capabilities`。
2. 种子 Agent 默认 `toolType=llm`、`toolConfig={}`；Agent 创建/更新支持 `cli/http/remote` 合法配置并规范化；非法类型/配置返回 400 错误体 `{error:{code:"BAD_REQUEST",message}}` 且不落库。
3. CLI 插件直接 `exec` 无 shell、支持 `stdin/arg`、超时/取消杀进程组、64KB 输出截断、临时 workdir 清理；HTTP/remote 仅保存环境变量名不存明文密钥；相关单测通过。
4. `/agents` 新建/编辑表单按描述符动态渲染工具类型下拉、字段与 Codex/Trae 预设；无头浏览器 DOM/CDP 验证通过。
5. `p8.sh` 退出码 0（PASS），临时目录/进程/端口清理完成；前置门 `p0`–`p7` 回归通过（无工具路径零影响）。
6. 已知边界：真实 `codex`/`trae` 命令未安装时用 CLI 假脚本验证等价配置形态，真实冒烟按文档手动执行。

### 11.4 不通过处理
- 缺陷清单 → 修复插件 SPI/内置插件/动态表单/校验 → 重跑 `go test ./internal/tools/...` 与 `./scripts/acceptance/p8.sh` 及受影响回归 → 更新 `p8.md` → 用户重验 P8。

## 12. P9 LLM Tool Calling 与会议通用工具调用

### 12.1 交付物清单
- `internal/llm/client.go`：可选 `ToolCallingClient` 接口与 `ChatWithTools`（非流式/流式 `tool_calls` 聚合），Mock 确定性触发/回灌；对应单测。
- `internal/store/**`：`meeting_tools` 第 9 张表（快照/级联/SET NULL）；`CreateMeeting` 支持 `toolAgentIds`（去空/去重、拒绝与参与人重叠）。
- `internal/server/core/meeting_engine.go`/`prompt_builder.go`：工具循环（最多 2 轮/每轮 3 调用、8KB 截断、失败写系统消息继续、停止取消）、工具使用指引、工具消息落库与 `tool.status` 广播。
- `internal/server/api/**`：会议创建校验、详情/导出 `tools` 字段（保留原 9 顶层字段并新增 `tools`）。
- 前端：`MeetingSetup` 工具多选与冲突禁选提示、会议室工具面板/`tool.status`/工具消息徽标、环境页传全量 Agent。
- `scripts/acceptance/p9.sh`、`docs/milestone-reports/p9.md`。

### 12.2 验收命令
```bash
cd /home/david/work/agentPlatform
go test -count=1 ./...
go test -race -count=1 ./internal/llm/... ./internal/server/core/... ./internal/store/... ./internal/tools/...
./scripts/acceptance/p9.sh
```

### 12.3 预期结果
1. 含工具会议：参会 Agent 发言触发 LLM Tool Calling，工具插件被真实调用，工具结果落库为 `senderType=tool` 消息，参与人基于工具结果生成最终发言（引用工具意见）。
2. WS 实时事件包含 `tool.status`（`running` → `done`，失败为 `failed`+`error`，含 `meetingId/phaseKey/agentId/name/toolType/capability`）与 `message.created` 工具消息；阶段产物/总结/导出 transcript 含工具消息。
3. 工具调用边界：最多 2 轮/每轮 3 个、结果 8KB 截断、失败写系统消息继续、停止取消工具调用；无工具会议完全走原路径（消息数、导出结构保留）。
4. 会议创建校验：`toolAgentIds` 自动去空/去重；不存在工具 Agent 或工具与参与人重叠返回 400；工具与 Agent 快照固化（`meeting_tools`）。
5. 前端：会议发起页可多选工具（参与人自动禁选并提示）；会议室展示工具面板（类型/状态/已调用次数）、「工具」徽标消息与参与人引用；DOM/CDP 验证通过。
6. `p9.sh` 退出码 0（PASS）：真实 CLI 假脚本调用次数、32 条消息、4 阶段 DONE、详情/导出断言与无工具回归均通过，清理完成。
7. 回归：`p0`–`p8` 及 `p4` 无工具路径 transcript=16/导出原字段保持通过。

### 12.4 不通过处理
- 缺陷清单 → 修复 Tool Calling/工具循环/API/前端 → 重跑全量单测与 `./scripts/acceptance/p9.sh` 及受影响回归 → 更新 `p9.md` → 用户重验 P9。

## 13. P10 插拔性验证、全量回归与真实冒烟

### 13.1 交付物清单
- `internal/server/api/tool_pluggability_test.go`、`internal/server/core/robot_pluggability_test.go`：自定义机器人插件（如 `robot-gateway`，能力 `get_status`/`perform_skill`）只注册即可被 `/api/tool-types`、Agent 校验、会议快照与会议引擎调用。
- `remote` 插件 + 本地模拟机器人网关全链路冒烟（`/invoke` 请求、上下文透传、工具消息/WS 事件/详情/导出）。
- 前端零改动通用表单验证（描述符驱动新插件类型字段渲染）。
- `docs/tool-plugin-development.md`、更新 `README.md`/`docs/prd.md`/`docs/acceptance-criteria.md`/`docs/demo-script.md`/`docs/test-plan.md`、`docs/milestone-reports/p9.md`、`docs/milestone-reports/p10.md`。
- `scripts/acceptance/p10.sh`。

### 13.2 验收命令
```bash
cd /home/david/work/agentPlatform
./scripts/acceptance/p10.sh
# 真实 LLM/HTTP 插件冒烟（若配置 LLM_API_KEY，使用现有 Qwen 网关）：
# 见 docs/milestone-reports/p10.md 与 docs/test-plan.md「P10 最终验收记录」
```

### 13.3 预期结果
1. **插拔性证明**：`TestP10CustomRobotPlugin*` 通过——新增第三方插件只需实现 SPI 并注册，`GET /api/tool-types` 即出现描述符，Agent 配置校验/会议快照/引擎工具调用/WS 广播/结果回灌全部复用现有路径，不修改引擎/数据库/前端。
2. **remote 机器人全链路**：配置 `capabilities` → 会议选择工具 → LLM 自主调用 → 本地机器人网关收到 `POST /invoke`（含 `capability/arguments/agent/context`）→ 返回 `{text,data}` 回写工具消息 → 参与人引用 → 详情/导出/WS 一致。
3. **前端通用表单**：新插件类型描述符出现在 `GET /api/tool-types` 后，`/agents` 新建表单自动渲染其 `configFields`（label/必填/默认值/输入类型），无需发版前端代码；会议页工具面板与工具消息渲染正常。
4. **全量回归**：`go test ./...`、`go test -race`（tools/llm/core/ws）、`web tsc/build`、`p0.sh`–`p9.sh` 全部退出码 0，无失败项。
5. **文档完整**：README（插件体系/配置示例/Codex+Trae 预设/HTTP+remote 示例/`GET /api/tool-types`/安全提示）、PRD、验收标准 P8–P10、演示剧本工具演示、`docs/tool-plugin-development.md`（SPI/ConfigField/Capability/robot 骨架/remote 协议）与 `p9.md`/`p10.md` 齐备。
6. **真实冒烟记录**：HTTP 插件接真实 Qwen 网关观察模型自主 tool call 与工具消息/总结；remote 插件本地机器人网关全链路。真实 Codex/Trae CLI 在当前环境未安装，文档提供配置示例与手动验证步骤；如用户提供命令则补充手动冒烟记录。
7. **清理**：`p10.sh` 退出码 0，后台进程/端口/临时目录清理完成；未触碰仓库 `data/` 与用户既有 `./start.sh` 进程。

### 13.4 不通过处理
- 缺陷清单 → 修复插件接口/工具循环/前端/文档/脚本 → 重跑受影响门与 `./scripts/acceptance/p10.sh` 全量回归 → 更新 `p10.md` 与 `test-plan.md` → 用户最终确认。
