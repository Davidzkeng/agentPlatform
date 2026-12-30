# 智能体大脑协作平台（环境 / 会议先行模块）— 实施计划

## 1. 背景与目标（Summary）

来源：用户提出方向调整——平台最终管理的是**机器人大脑中的 agent**，而非先做肢体动作。本计划作为 **先行模块**：暂时抛开机器人硬件与肢体技能，先把「机器人大脑」的协作能力跑通。

核心诉求（用户意图）：
- 创建一个**环境**（对应现实空间/场合，如公司、会议室）；
- 拉一个**会议**，让多个智能体加入环境；
- 每个智能体按自己的**角色与分工**自动讨论；
- 输出**总结**与**分工/待办**；
- 人工确认后**开工**（产出可执行任务清单）；
- 后续开会时，直接让 agent 去讨论。

目标产物（可运行 MVP）：

**创建 Agent → 创建环境并拉 Agent 入会 → 发起会议（选择/自动路由会议协议与角色）→ 按四阶段协议自动讨论（实时流式、阶段产出物）→ 输出总结 + 未决问题 + 完成检查 + 待办/分工 → 人工确认并开工 → 开工任务清单**。

与旧计划的关系（已确认）：
- 旧计划 [embodied-agent-platform-plan.md](file:///home/david/work/agentPlatform/.trae/documents/embodied-agent-platform-plan.md) 保留为后续执行层（机器人设备/技能调度/真实硬件适配），本模块先交付并可独立运行。
- 本模块沿用 Go + Next.js + SQLite 决策；未来实现旧计划时在其上增量扩展（共用 `cmd/server`、`internal/server`、`web/`）。已确认的开工任务通过 `TaskSink` 预留接入旧平台任务调度。

会议协议说明：本计划的讨论流程引入 **AgendaFlow**（EMNLP 2026 Findings）的会议协议思想——**任务自适应的 4 种议程协议、互补角色生成、四阶段结构化审议、阶段产物、未决问题、完成检查**；具体映射见 3.4 节。

## 2. 当前状态分析（Current State Analysis）

- 工作目录 `/home/david/work/agentPlatform` 仅有计划文档 `.trae/documents/embodied-agent-platform-plan.md`，**无任何源码/构建配置**，属全新（greenfield）项目。
- 可复用的既有决策：Go 后端（`chi` + `gorilla/websocket`）、Next.js + React + TypeScript 前端、SQLite（`modernc.org/sqlite`，无 CGO）、一键启动、OpenAI 兼容 LLM、中文界面、MVP 不含鉴权。
- 本模块不包含旧计划的：`cmd/robot-agent`、`internal/agent`、`internal/skills`、`adapters/python`、设备注册/技能调度。
- 本模块新增核心域：Agent 库、Environment（环境）、Meeting（会议/讨论）、MeetingPhase（会议阶段）、Message、ActionItem（待办/开工任务）。

## 3. 核心概念与领域模型

### 3.1 概念定义

| 概念 | 说明 |
|---|---|
| Agent（智能体） | 可复用的「大脑」角色：名称、角色、分工/职责、System Prompt、模型参数。 |
| Environment（环境） | 对应现实空间/场合（如"产品周会会议室"）；包含成员（加入的 Agent 及其角色）。 |
| EnvironmentMember | 环境与 Agent 的关联；记录 `roleInEnv`（默认取 `Agent.role`）。 |
| Meeting（会议） | 在某个环境内发起的一次讨论：议题、议程、**会议协议**、参与人快照、主持人、阶段设置、状态、总结、未决问题、完成检查与待办。 |
| MeetingProtocol（会议协议） | 4 种任务自适应议程模板：`planning` / `problem_solving` / `verification` / `decision_selection`；每种协议固定 4 个阶段与完成检查清单。 |
| MeetingParticipant | 会议参与人快照（名称/角色/分工/Prompt/发言顺序/来源 `agent|generated`），保证会议可复现，不受后续 Agent 编辑影响。 |
| MeetingPhase（会议阶段） | 协议的 4 个阶段之一：`frame → propose → challenge → converge`；记录状态、阶段说明快照与阶段产物。 |
| PhaseArtifact（阶段产物） | 每个阶段结束时的结构化中间产物：`summary / keyFindings / decisions / unresolvedIssues`。 |
| Message | 会议中的一条发言（Agent 或系统），记录阶段、轮次与内容。 |
| UnresolvedIssue（未决问题） | 阶段/总结中暴露但尚未解决的问题：`{id, text, phaseKey, status:open|resolved}`。 |
| CompletionCheck（完成检查） | 协议模板定义的完成检查项及评估结果：`{item, passed, note}`。 |
| ActionItem（待办/开工任务） | 会议产出的分工事项：标题、描述、负责人、优先级、状态。确认前为 `PENDING_CONFIRM`，确认后为 `OPEN`（= 开工）。 |

### 3.2 关系与存储表

- Environment 1—N Meeting；Environment N—N Agent（经 `environment_members`）。
- Meeting 1—N MeetingParticipant（快照）；Meeting 1—N MeetingPhase；Meeting 1—N Message；Meeting 1—N ActionItem。
- SQLite 表（共 8 张）：`agents`、`environments`、`environment_members`、`meetings`、`meeting_participants`、`meeting_phases`、`messages`、`action_items`。
- 关键字段：
  - `meetings`：`id, environment_id, topic, agenda, protocol, protocol_reason, protocol_source(auto|manual), role_mode(manual|auto), auto_role_count, phase_rounds, host_agent_id, status, current_phase_key, summary, key_points(JSON), decisions(JSON), unresolved_issues(JSON), completion_check(JSON), created_at, started_at, ended_at`。
  - `meeting_participants`：`id, meeting_id, agent_id(nullable), name, role, responsibilities, system_prompt, speak_order, role_source(agent|generated)`。
  - `meeting_phases`：`id, meeting_id, phase_key, phase_name, order_index, goal, instructions, status(PENDING|RUNNING|DONE|SKIPPED), artifact(JSON), started_at, ended_at`。
  - `messages`：`id, meeting_id, phase_key, phase_index, round, sender_type(agent|system), sender_agent_id(nullable), sender_name, role, content, created_at`。
  - `action_items`：`id, meeting_id, title, description, assignee_agent_id(nullable), priority, status, created_at, updated_at`。
- 外键级联：删除环境级联删除成员/会议/阶段/消息/待办；删除 Agent 时若非会议参与人快照则允许（快照仍保留名称/角色）。

### 3.3 状态机

- **Meeting**：`DRAFT → RUNNING → SUMMARIZING → AWAITING_CONFIRMATION → CONFIRMED`；异常分支 `SUMMARIZING → FAILED →（重试总结）SUMMARIZING`。
  - 约束：`start` 仅允许 `DRAFT` 且至少 1 名参与人、`topic` 非空、4 个阶段已生成；`stop` 仅允许 `RUNNING`；`confirm` 仅允许 `AWAITING_CONFIRMATION`。
  - 服务重启恢复：启动时将残留的 `RUNNING`/`SUMMARIZING` 会议置为 `FAILED`（消息与阶段产物已落库，可重试总结）。
- **MeetingPhase**：`PENDING → RUNNING → DONE`；提前结束/异常时未执行阶段置 `SKIPPED`。
- **ActionItem**：`PENDING_CONFIRM → OPEN`（人工确认并开工）；预留 `IN_PROGRESS → DONE`（后续执行模块使用，MVP 仅展示）。

### 3.4 AgendaFlow 会议协议映射

| AgendaFlow 概念 | 本系统落地 | 数据模型 / 位置 |
|---|---|---|
| Task / query | 会议议题 + 议程 | `meetings.topic`、`meetings.agenda` |
| Protocol routing（4 种协议 + 路由理由） | 创建会议时自动路由，也允许手动指定；`protocol_reason` 记录理由 | `meetings.protocol`、`protocol_reason`、`protocol_source`；`protocol_router.go` |
| Complementary roles（2–8，默认 4） | `roleMode=manual` 用环境内已有 Agent；`roleMode=auto` 由 LLM 生成互补角色并固化为参与人快照 | `meetings.role_mode`、`auto_role_count`；`meeting_participants.role_source=generated`；`role_generator.go` |
| Four-phase deliberation | 每种协议固定 4 阶段：`frame → propose → challenge → converge`；每阶段执行 `phaseRounds` 轮（默认 1，范围 1–3） | `meeting_phases`；`messages.phase_key/phase_index`；`meeting_engine.go` |
| Moderator（管阶段、发言顺序、产物、未决、完成检查） | **引擎内置 Moderator 逻辑**负责阶段推进/顺序/产物合成/未决问题/完成检查；可选 `hostAgentId` 在每轮最后发言并给主持意见 | `meeting_engine.go`、`prompt_builder.go` |
| Shared artifacts | 阶段产物落库，并在后续阶段/总结 prompt 中注入 | `meeting_phases.artifact`；`prompt_builder.go` |
| Phase-level artifact synthesis | 每阶段结束一次 LLM 调用生成阶段产物 | `phase_artifact.go`；WS `phase.artifact` |
| Unresolved issues | 阶段产物与最终总结都输出未决问题，合并去重并跟踪状态 | `meetings.unresolved_issues`（JSON） |
| Completion checks | 从协议模板取检查清单，最终总结阶段由 LLM 评估并通过校验补齐 | `meetings.completion_check`（JSON）；`protocols.go` |
| Final answer / synthesis | 最终总结由各阶段产物 + 未决问题 + 完整发言综合生成（总结/要点/决议/未决/完成检查/待办） | `meetings.summary/key_points/decisions`、`action_items`；`summary.go` |
| JSON result persistence / transcript | SQLite 持久化；提供导出接口输出 AgendaFlow 风格 JSON | `GET /api/meetings/{id}/export` |

**4 种协议与完成检查（内置在 `protocols.go`）**

| 协议 | 适用场景 | 4 阶段（key / 名称） | 完成检查项（示例） |
|---|---|---|---|
| `planning` | 计划、排期、步骤、安排 | `frame` 目标与约束 / `propose` 方案与分工 / `challenge` 风险与依赖 / `converge` 计划收敛 | 目标与范围明确；关键步骤有负责人；风险与依赖已列出 |
| `problem_solving` | 诊断问题、找根因、提出修复 | `frame` 现象与信息 / `propose` 根因假设 / `challenge` 验证与方案比较 / `converge` 修复计划收敛 | 根因假设有证据支撑；至少比较 2 个方案；修复步骤可执行 |
| `verification` | 规则、证据、主张、一致性核验 | `frame` 主张与证据 / `propose` 逐条核验 / `challenge` 反例与冲突 / `converge` 结论与置信度 | 关键主张有证据；冲突/反例已处理或列为未决；结论明确 |
| `decision_selection` | 多选项、标准、约束下选择 | `frame` 选项与标准 / `propose` 选项论证 / `challenge` 权衡与质询 / `converge` 选择与理由 | 选项与标准明确；各选项已比较；选择有理由与实施待办 |

- 自动路由规则兜底（无 LLM 或 LLM 失败时）：`计划/排期/里程碑` → `planning`；`故障/报错/根因/排查` → `problem_solving`；`验证/规则/证据/一致性/检查` → `verification`；`选型/对比/选择/决策` → `decision_selection`；否则默认 `problem_solving`。

## 4. 总体架构（Architecture）

```
┌──────────────────────────────┐
│      Web (Next.js 仪表盘)     │  Agent 库 / 环境管理 / 会议设置 / 阶段化会议室 / 总结确认 / 开工任务
└───────────────┬──────────────┘
                │ REST + WebSocket（实时流式推送）
┌───────────────▼──────────────┐
│        Go Server (控制面)      │  API · WS Hub · Meeting Engine（Moderator + 四阶段状态机）
│  chi + gorilla/websocket      │  Protocol Router · Role Generator · Prompt Builder
│  持久化 SQLite (modernc)       │  Phase Artifact / Summary Parser / Completion Check · LLM Client(Live/Mock)
│                               │  TaskSink（默认落库，预留接回旧平台）
└───────────────┬──────────────┘
                │ HTTPS（流式 chat/completions）
      ┌─────────┴─────────┐
┌─────▼─────┐       ┌─────▼─────┐
│OpenAI兼容 │       │ MockLLM   │  无 key 时兜底，保证离线可演示
│  LLM API  │       │（规则模拟）│
└───────────┘       └───────────┘
```

关键机制：
- **协议路由（Protocol Router）**：创建会议时按议题/议程选择 4 种协议之一并记录理由；可手动覆盖。
- **角色生成（Role Generator）**：`manual` 使用环境内 Agent；`auto` 用 LLM 生成 2–8（默认 4）个互补角色并固化为参与人快照。
- **四阶段会议编排（Meeting Engine）**：引擎即 Moderator；逐阶段执行 `frame → propose → challenge → converge`，每阶段执行 `phaseRounds` 轮；每轮参与人按 `speakOrder` 发言（配置了主持人则主持人最后）；每阶段结束生成阶段产物并广播。
- **流式实时回传**：LLM 增量 token 通过 WS `message.delta` 推送，结束后落库并广播 `message.created`；阶段切换与阶段产物广播 `meeting.phase` / `phase.artifact`。
- **结构化总结**：最终总结基于阶段产物 + 未决问题 + 完整发言，输出严格 JSON（总结/要点/决议/未决/完成检查/待办）；解析失败重试 1 次，仍失败置 `FAILED` 可重试。
- **Mock 兜底**：`LLM_MODE=auto` 且无 key 时自动用 MockLLM（规则路由、模板角色、模板阶段产物、模板总结/待办），保证开箱即用演示。
- **上下文控制**：发言 prompt 保留最近 `MAX_CONTEXT_MESSAGES`（默认 40）条消息 + 前序阶段产物 + 未决问题；超出时截断并注明。

### 技术选型（沿用旧计划决策）
- **后端**：Go（单一 `go.mod`）+ `chi` + `gorilla/websocket`，单二进制部署。
- **前端**：Next.js + React + TypeScript；REST + WS；`web/src/lib/protocol.ts` 与 Go 协议镜像。
- **持久化**：SQLite（`modernc.org/sqlite`，无 CGO）+ `database/sql` + 轻量迁移。
- **LLM**：OpenAI 兼容 `POST {baseUrl}/chat/completions`（`stream: true`），Go HTTP 客户端；MockLLM 兜底。
- **一键启动**：`start.sh`（构建并启动 server + web，首次自动种子数据）/ `docker-compose.yml`。
- **鉴权**：MVP 不做（单用户本地使用）。

## 5. 目录结构（拟新建）

```
agentPlatform/
├── go.mod                          # Go module 根（本模块 + 后续旧计划共用）
├── go.sum
├── .env.example                    # PORT/DB_PATH/LLM_*/MAX_CONTEXT_MESSAGES/SEED_DEMO/WEB_PORT
├── start.sh                        # 一键启动：go build → server → web → 提示打开浏览器
├── docker-compose.yml              # server + web 一键容器启动
├── README.md                       # 快速开始、概念模型、协议说明、LLM 配置、Mock 演示说明
├── cmd/
│   └── server/main.go              # 入口：加载配置、迁移、种子数据、启动 HTTP+WS
├── internal/
│   ├── protocol/
│   │   ├── messages.go             # WS 事件: subscribe / meeting.status / meeting.phase / phase.artifact / message.delta / message.created / meeting.summary / action_items.updated / error
│   │   └── messages_test.go        # 事件编解码与状态校验测试
│   ├── config/config.go            # 读取 env（含 LLM_MODE 自动判定）
│   ├── store/
│   │   ├── db.go                   # 打开 SQLite、迁移、种子入口
│   │   ├── models.go               # Agent/Environment/EnvironmentMember/Meeting/MeetingParticipant/MeetingPhase/Message/ActionItem
│   │   ├── agents.go               # Agent CRUD
│   │   ├── environments.go         # 环境 + 成员 CRUD
│   │   ├── meetings.go             # 会议/参与人快照/阶段/消息/待办读写
│   │   └── store_test.go           # 迁移与 CRUD 测试
│   ├── llm/
│   │   ├── client.go               # OpenAI 兼容流式 ChatCompletion 客户端
│   │   ├── mock.go                 # MockLLM（规则路由/模板角色/阶段产物/总结）
│   │   ├── factory.go              # 按 LLM_MODE/key 选择 Live/Mock
│   │   └── client_test.go          # SSE 流解析（httptest）与 Mock 测试
│   └── server/
│       ├── api/
│       │   ├── router.go           # chi 路由注册、JSON/错误封装
│       │   ├── agents.go           # /api/agents
│       │   ├── environments.go     # /api/environments + 成员
│       │   ├── meetings.go         # /api/meetings（创建/启动/停止/确认/重试总结/导出）
│       │   └── action_items.go     # /api/action-items
│       ├── ws/hub.go               # 连接管理、按 meetingId 订阅/广播
│       └── core/
│           ├── protocols.go        # 4 种协议定义（4 阶段、目标、指令、完成检查清单）
│           ├── protocol_router.go  # 协议路由（LLM + 关键词规则兜底）
│           ├── role_generator.go   # 自动生成互补角色（LLM + Mock 兜底）
│           ├── meeting_engine.go   # Moderator + 四阶段讨论编排/停止/总结/失败重试/重启恢复
│           ├── prompt_builder.go   # 路由/角色/发言/阶段产物/总结 prompt 与上下文截断
│           ├── phase_artifact.go   # 阶段产物合成、未决问题合并、完成检查评估
│           ├── summary.go          # 总结 JSON 解析/校验/负责人映射/降级
│           ├── task_sink.go        # TaskSink 接口 + StoreTaskSink（默认落库）
│           ├── protocols_test.go
│           ├── protocol_router_test.go
│           ├── role_generator_test.go
│           ├── phase_artifact_test.go
│           ├── meeting_engine_test.go
│           └── summary_test.go
└── web/
    ├── package.json
    └── src/
        ├── app/
        │   ├── page.tsx            # 总览：环境列表 + 快捷创建
        │   ├── agents/page.tsx     # Agent 库：列表/新建/编辑/删除
        │   ├── environments/[id]/page.tsx  # 环境详情：成员、会议列表、发起会议
        │   ├── meetings/[id]/page.tsx      # 会议室：阶段进度 + 实时讨论 + 阶段产物 + 总结确认 + 开工
        │   └── tasks/page.tsx      # 开工任务看板（按负责人分组）
        ├── components/             # AgentForm、MemberPicker、MeetingSetup、PhaseStepper、PhaseArtifactCard、MessageBubble、StreamingMessage、SummaryPanel、ActionItemEditor、StatusBadge
        └── lib/
            ├── api.ts              # REST 封装
            ├── ws.ts               # WS 订阅封装（自动重连）
            └── protocol.ts         # 与 internal/protocol 对齐的类型
```

## 6. 接口与协议

### 6.1 REST API

**Agents**
- `GET /api/agents`；`POST /api/agents` `{name, role, responsibilities, systemPrompt, model?, temperature?}`
- `GET /api/agents/{id}`；`PUT /api/agents/{id}`；`DELETE /api/agents/{id}`

**Environments**
- `GET /api/environments`；`POST /api/environments` `{name, description}`
- `GET /api/environments/{id}`（含成员与会议列表）；`PUT /api/environments/{id}`；`DELETE /api/environments/{id}`
- `POST /api/environments/{id}/agents` `{agentId, roleInEnv?}`；`DELETE /api/environments/{id}/agents/{agentId}`

**Meetings**
- `POST /api/environments/{id}/meetings` `{topic, agenda?, protocol?, roleMode?, autoRoleCount?, participantAgentIds?, hostAgentId?, phaseRounds?}`：
  - `protocol` 为空时自动路由；`roleMode` 默认 `manual`；`autoRoleCount` 仅在 `auto` 生效（2–8，默认 4）；`phaseRounds` 默认 1（1–3）；手动模式参与人默认取环境全部成员；自动模式忽略 `participantAgentIds` 且 `hostAgentId` 必须为空。
  - 创建 `DRAFT` 会议：固化参与人快照、生成 4 条 `meeting_phases`（PENDING）。
- `GET /api/environments/{id}/meetings`（会议历史）
- `GET /api/meetings/{id}`（详情：protocol/reason、participants、phases、messages（含 phaseKey）、summary/keyPoints/decisions、unresolvedIssues、completionCheck、actionItems）
- `GET /api/meetings/{id}/export`（AgendaFlow 风格 JSON：task、protocol、routingJustification、roles、phaseArtifacts、unresolvedIssues、completionCheck、finalAnswer、transcript）
- `POST /api/meetings/{id}/start` → `RUNNING`（异步执行四阶段讨论，立即返回）
- `POST /api/meetings/{id}/stop` → 停止当前阶段并进入 `SUMMARIZING`（基于已完成阶段产物 + 已有发言总结）
- `POST /api/meetings/{id}/confirm` `{summary?, keyPoints?, decisions?, unresolvedIssues?, actionItems?: [{id, title, description, assigneeAgentId, priority}]}` → `CONFIRMED`；按传入列表更新/删除待办并将保留项置为 `OPEN`（开工）。
- `POST /api/meetings/{id}/retry-summary`（`FAILED → SUMMARIZING`）

**Action Items**
- `GET /api/action-items?status=OPEN|PENDING_CONFIRM`（开工任务看板）

### 6.2 WebSocket 事件

- 连接 `GET /ws`；客户端发送 `{"type":"subscribe","meetingId":"..."}` / `{"type":"unsubscribe","meetingId":"..."}`。
- Server → client：
  - `meeting.status` `{meetingId, status, currentPhaseKey?}`
  - `meeting.phase` `{meetingId, phaseKey, phaseIndex, phaseName, status}`
  - `phase.artifact` `{meetingId, phaseKey, artifact}`
  - `message.delta` `{meetingId, messageId, agentId, phaseKey, phaseIndex, round, delta}`
  - `message.created` `{meetingId, message}`（message 含 `phaseKey` / `phaseIndex`）
  - `meeting.summary` `{meetingId, summary, keyPoints, decisions, unresolvedIssues, completionCheck, actionItems}`
  - `action_items.updated` `{meetingId, actionItems}`
  - `error` `{meetingId, message}`

### 6.3 讨论与总结 Prompt 约定

- **协议路由**：输入议题/议程 + 4 种协议描述，要求输出严格 JSON `{"protocol":"planning|problem_solving|verification|decision_selection","reason":"..."}`；失败或值非法时走关键词规则兜底，默认 `problem_solving`。
- **角色生成（auto 模式）**：输入协议、议题/议程、角色数（2–8），输出严格 JSON `{"roles":[{"name":"","role":"","responsibilities":"","systemPrompt":""}]}`；不足/非法时补默认角色或回退到模板角色。
- **发言**：system 包含 Agent 名称/角色/分工/System Prompt、会议协议、当前阶段名称/目标/指令、前序阶段产物摘要、未决问题、参与人列表；要求聚焦当前阶段、按分工发言、≤300 字、回应前文、不重复、纯文本。若配置主持人，主持人每轮最后发言并总结共识/分歧、推进阶段。
- **上下文**：user message 放前序阶段产物 + 未决问题 + 最近 `MAX_CONTEXT_MESSAGES` 条发言（格式 `【阶段key·第N轮】角色（姓名）：内容`），末尾提示当前阶段与发言人；超出限制截断并注明"更早发言已省略"。
- **阶段产物**：每阶段结束调用一次 LLM（system 为会议主持人/记录员），输入当前阶段发言 + 前序阶段产物，要求输出严格 JSON：

```json
{
  "summary": "string",
  "keyFindings": ["string"],
  "decisions": ["string"],
  "unresolvedIssues": ["string"]
}
```

- **最终总结**：输入所有阶段产物 + 未决问题 + 完整发言 + 协议完成检查清单，要求输出严格 JSON：

```json
{
  "summary": "string",
  "keyPoints": ["string"],
  "decisions": ["string"],
  "unresolvedIssues": ["string"],
  "completionCheck": [
    {"item": "string", "passed": true, "note": "string"}
  ],
  "actionItems": [
    {"title": "string", "description": "string", "assigneeAgentId": "string|null", "priority": "high|medium|low"}
  ]
}
```

- **校验与降级**：`assigneeAgentId` 必须属于本次会议参与人，否则置 `null`；`priority` 非法则 `medium`；`completionCheck` 按协议模板逐项补齐（缺失项置 `passed=false`，note 注明未评估）；未决问题按文本去重合并（新问题 `status=open`）；支持从 ```json 代码块提取；阶段产物解析失败重试 1 次，仍失败写入带 `error` 的空产物并继续；最终总结解析失败重试 1 次，仍失败会议置 `FAILED`。

### 6.4 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `PORT` | `8080` | Go server 端口 |
| `DB_PATH` | `./data/agentplatform.db` | SQLite 文件路径 |
| `LLM_MODE` | `auto` | `auto`（有 key 走 live，否则 mock）/ `live` / `mock` |
| `LLM_BASE_URL` | `https://api.openai.com/v1` | OpenAI 兼容接口地址 |
| `LLM_API_KEY` | 空 | 为空时 `auto` 自动走 MockLLM |
| `LLM_MODEL` | `gpt-4o-mini` | 模型名 |
| `LLM_TIMEOUT` | `120s` | 单次 LLM 调用超时 |
| `MAX_CONTEXT_MESSAGES` | `40` | prompt 中保留的最近发言条数 |
| `SEED_DEMO` | `true` | 首次空库时种子演示 Agent/环境 |
| `WEB_PORT` | `3000` | Next.js 端口 |

## 7. 实施步骤（Roadmap）

| 阶段 | 目标 | 主要产出 | 依赖 |
|---|---|---|---|
| P0 脚手架 | 可编译、可启动的空壳工程 | `go.mod`、`cmd/server/main.go` 骨架、`web` Next.js 骨架、`start.sh`、`docker-compose.yml`、`.env.example` | 无 |
| P1 数据模型与存储 | 8 张表结构与 CRUD | `internal/store/*`、`internal/protocol/messages.go` | P0 |
| P2 LLM 客户端与 Mock | 可流式调用 + 离线兜底 | `internal/llm/*` | P0 |
| P3 领域 API 与 WS | Agent/环境/会议 REST、实时通道、导出 | `internal/server/api/*`、`internal/server/ws/hub.go` | P1 |
| P4 会议编排引擎 | 协议路由/角色生成/四阶段讨论/阶段产物/总结/待办 | `internal/server/core/{protocols,protocol_router,role_generator,meeting_engine,prompt_builder,phase_artifact,summary,task_sink}.go` + 测试 | P1、P2 |
| P5 Web 界面 | 图形化完成会议闭环 | `web/src/*`（Agent 库/环境/会议设置/会议室阶段视图/总结确认/任务看板） | P3、P4 |
| P6 一键启动与演示 | 开箱即用 | 种子数据（4 个演示 Agent + 演示环境 + 演示会议配置）、`start.sh`/`docker-compose.yml`/`README.md` | P0–P5 |
| P7 验收与测试 | 端到端验证 | 第 9 节清单；`go test ./...`；`web` 构建通过 | P6 |

各阶段关键实现要点：

**P1 数据模型与存储**
- `models.go`：定义 8 张表结构体与查询参数；时间为 UTC RFC3339 字符串。
- `db.go`：启动时执行 `CREATE TABLE IF NOT EXISTS` 迁移；开启外键；`SEED_DEMO=true` 且 `agents` 为空时写入 4 个演示 Agent（主持人/项目经理、产品经理、研发负责人、测试负责人）与 1 个演示环境"产品周会"（4 人入会）。
- `meetings.go`：创建会议时同事务写入 `meeting_participants` 快照 + 4 条 `meeting_phases`；确认开工时同事务更新 meeting 状态、未决问题与 action_items 状态。

**P2 LLM 客户端与 Mock**
- `client.go`：实现 `ChatStream(ctx, req, onDelta)`，解析 OpenAI SSE（`data: {...}` / `data: [DONE]`），支持 context 取消与超时；返回完整文本与 usage（可选）。
- `mock.go`：
  - 协议路由：按关键词规则返回协议与理由。
  - 角色生成：按协议/人数生成模板角色（如产品经理/技术负责人/风控评审/记录员）。
  - 发言：按 Agent 角色关键词与当前阶段生成确定性发言。
  - 阶段产物：返回模板 `{summary, keyFindings, decisions, unresolvedIssues}`（合理带入少量未决问题）。
  - 最终总结：模板 JSON（3 条要点、1–2 条决议、未决问题、完成检查全部通过、按参与人轮询分配 2–3 条待办）。
- `factory.go`：`LLM_MODE=auto` 时按 `LLM_API_KEY` 是否为空选择 Live/Mock；`live` 缺 key 启动报错；`mock` 强制 Mock。

**P3 领域 API 与 WS**
- `router.go`：chi 路由、统一 JSON 响应与错误码；`GET /healthz`。
- `ws/hub.go`：连接注册/注销、按 `meetingId` 订阅集合、`Broadcast(meetingId, event)`；写锁保护并发写；断线清理订阅。
- `meetings.go`：参数校验（`protocol` 合法、`roleMode` 合法、`autoRoleCount` 2–8、`phaseRounds` 1–3、手动模式参与人合法且非空、自动模式 `hostAgentId` 为空）、状态前置校验；`export` 接口聚合导出 JSON。

**P4 会议编排引擎**
- `protocols.go`：定义 4 种协议 × 4 阶段（`frame/propose/challenge/converge`）的 `phaseKey/phaseName/goal/instructions`，以及各协议 `completionChecks` 与默认协议 `problem_solving`。
- `protocol_router.go`：`Route(topic, agenda)` → LLM 结构化输出 + 校验；非法/失败走关键词规则；返回 `{protocol, reason}`。
- `role_generator.go`：`Generate(protocol, topic, agenda, count)` → LLM 生成角色列表 + 校验（数量 2–8、字段非空）+ Mock 兜底；仅用于 `roleMode=auto`。
- `phase_artifact.go`：`SynthesizePhase(ctx, meeting, phase, messages)` → 调用 LLM 生成阶段产物 JSON → 校验/归一化；`MergeUnresolvedIssues` 去重合并；`EvaluateCompletionCheck` 按模板补齐完成检查结果。
- `meeting_engine.go`（Moderator + 四阶段状态机）：
  - `Start(meetingId)`：校验 `DRAFT` → 置 `RUNNING` → 启动 goroutine（保存可取消的 `meetingCtx` 到内存 map）→ 按 `orderIndex` 遍历 4 个阶段。
  - 阶段循环：置阶段 `RUNNING`、`currentPhaseKey` → 广播 `meeting.phase` → 对 `r = 1..phaseRounds`：按 `speakOrder` 依次发言（配置了主持人则主持人移至每轮最后）→ 每个 Agent 调 `ChatStream`，逐 delta 广播 `message.delta`，完成后落库（带 `phaseKey/phaseIndex/round`）并广播 `message.created` → 阶段结束调 `phase_artifact` 生成并落库产物、合并未决问题、标记 `DONE` → 广播 `phase.artifact` + `meeting.phase`。
  - 错误处理：单个 Agent 调用失败重试 1 次；仍失败写入系统消息 `[发言失败: ...]` 并继续下一位；阶段产物失败重试 1 次后写空产物继续；`stop` 取消 context：当前阶段有发言则补产阶段产物并 `DONE`，无发言置 `SKIPPED`，其余阶段 `SKIPPED`，然后进入总结。
  - 总结阶段：置 `SUMMARIZING` → 组装总结 prompt（全部阶段产物 + 未决问题 + 完整发言 + 完成检查清单）→ 调 LLM → `summary.go` 解析校验 + `completionCheck` 补齐 + 未决问题合并 → 落库 summary/keyPoints/decisions/unresolvedIssues/completionCheck 并创建 `PENDING_CONFIRM` ActionItems → 置 `AWAITING_CONFIRMATION` → 广播 `meeting.summary` + `action_items.updated` + `meeting.status`；失败置 `FAILED` 并广播 `error`。
  - `Confirm(meetingId, payload)`：仅 `AWAITING_CONFIRMATION`；按 payload 更新/删除/保留待办与未决问题；事务内置 `OPEN`、会议 `CONFIRMED`；广播并调用 `TaskSink.Publish`。
  - `RetrySummary(meetingId)`：`FAILED → SUMMARIZING`，基于已落库的阶段产物/消息重新总结。
  - 并发：不同会议可并行；同一会议禁止重复 `Start`/`Confirm`（内存 map + 状态校验双保险）。
- `prompt_builder.go`：按 6.3 组装协议路由/角色生成/发言/阶段产物/最终总结 prompt；注入阶段产物与未决问题；截断逻辑可单测。
- `summary.go`：JSON 提取（直接/代码块）、字段校验、负责人映射、优先级归一化、未决问题/完成检查归一化；错误返回可重试标记。
- `task_sink.go`：`TaskSink` 接口 `Publish(ctx, []ActionItem) error`；默认 `StoreTaskSink` 仅确认落库（为后续接入旧平台任务调度预留）。

**P5 Web 界面**
- `agents/page.tsx`：Agent 卡片/表格，表单含名称、角色、分工、System Prompt、模型参数；删除有确认。
- `environments/[id]/page.tsx`：成员管理（从 Agent 库添加/移除）；会议列表（状态徽标、协议徽标）；"发起会议"弹窗：议题、议程、协议（自动路由/手动指定）、角色模式（手动选 Agent / 自动生成 + 人数 2–8）、主持人（仅手动模式）、每阶段轮数（默认 1）。
- `meetings/[id]/page.tsx`：顶部显示协议徽标与路由理由、4 阶段进度条（`frame → propose → challenge → converge`）；中间按阶段分组展示实时发言流（阶段徽标、轮次徽标、流式打字、自动滚底）、每阶段产物卡片；`AWAITING_CONFIRMATION` 时展示总结/要点/决议/未决问题/完成检查与可编辑待办表，点击"确认并开工"；`CONFIRMED` 后展示开工任务清单与跳转 `/tasks`；提供导出 JSON 按钮。
- `tasks/page.tsx`：按负责人分组展示 `OPEN` 待办，支持按状态筛选。
- `lib/ws.ts`：WS 连接、订阅当前会议、自动重连、事件回调（含阶段与产物事件）。

**P6 一键启动与演示**
- `start.sh`：`go build -o bin/server ./cmd/server` → 启动 server → `cd web && npm install && npm run dev` → 输出访问地址。
- `docker-compose.yml`：`server` 与 `web` 两个服务，挂载数据卷 `./data`。
- `README.md`：快速开始、演示剧本（4 个预置 Agent 在"产品周会"发起"Q1 版本上线计划"会议：自动路由 `planning`、4 阶段讨论、阶段产物、总结确认开工）、LLM 配置与 Mock 说明、概念模型与 AgendaFlow 协议映射、后续接入旧平台 `TaskSink` 说明。

## 8. 假设与决策（Assumptions & Decisions）

1. **定位 = 先行模块**：旧机器人计划保留为后续执行层；本模块独立可运行，共用 `cmd/server`/`internal/server`/`web/`，旧计划实现时增量扩展；确认的 ActionItem 通过 `TaskSink` 对接后续任务调度。
2. **技术栈 = Go + Next.js + SQLite**（沿用旧计划）：Go server（chi + gorilla/websocket）、Next.js + React + TypeScript、`modernc.org/sqlite`（无 CGO）。
3. **LLM = OpenAI 兼容 + Mock 兜底**：`LLM_MODE=auto|live|mock`，默认 `auto`；无 key 自动走 MockLLM，保证离线可完整演示会议闭环。
4. **会议协议 = AgendaFlow 风格四阶段**：4 种协议（`planning/problem_solving/verification/decision_selection`），每种固定 4 阶段（`frame/propose/challenge/converge`）；默认自动路由、可手动覆盖；每阶段执行 `phaseRounds` 轮（默认 1，1–3）；每轮按参与人顺序依次发言，配置主持人时主持人最后；引擎即 Moderator，不做动态选人/抢话/并行发言。
5. **角色模式 = manual 默认 + auto 可选**：`manual` 使用环境内已有 Agent；`auto` 由 LLM 生成 2–8（默认 4）个互补角色并固化为参与人快照（`agentId=null`、`roleSource=generated`），默认不写入全局 Agent 库（后续可加"保存为 Agent"）。
6. **阶段产物与未决问题/完成检查**：每阶段生成并落库 PhaseArtifact；未决问题跨阶段合并去重；完成检查在最终总结时按协议模板补齐；`completionCheck` 未通过不阻塞确认，但必须在 UI 展示并允许人工处理。
7. **人工参与范围 = 会议外控制**：MVP 人类不参与讨论发言；支持"结束并总结"、确认前编辑总结/未决问题/待办、确认开工；人类插话后续迭代。
8. **「开工」定义**：确认总结后，待办状态置 `OPEN` 并在任务看板按负责人展示；MVP 不执行具体任务，执行层由后续模块通过 `TaskSink` 承接。
9. **参会人快照**：创建会议时固化角色/分工/Prompt/顺序与阶段定义（`meeting_phases` 存 goal/instructions 快照），保证会议可复现，不受后续 Agent 或模板变更影响。
10. **失败语义**：单个 Agent 发言失败重试 1 次后记系统消息继续；阶段产物失败重试 1 次后写空产物继续；最终总结失败置 `FAILED` 可重试；服务重启将残留 `RUNNING`/`SUMMARIZING` 置 `FAILED`。
11. **MVP 不含鉴权/多租户**：单用户本地部署；鉴权与权限模型后续迭代。
12. **界面语言 = 中文**。
13. **单实例部署**：会议引擎使用内存 map 管理运行中会议；不保证多实例分布式编排（后续如需横向扩展再迁移到队列/DB 租约）。

## 9. 验证步骤（Verification）

端到端（开箱即用）：
1. 执行 `./start.sh`（或 `docker compose up`），自动构建并启动 server 与 web，打开浏览器。
2. 首次启动空库种子：Agent 库出现 4 个演示 Agent，环境列表出现"产品周会"（含 4 名成员）。
3. **会议闭环（Mock 模式，不配 LLM key）**：
   - 在"产品周会"环境发起会议，议题"Q1 版本上线计划"，协议选"自动路由"，角色模式选为手动（参与人全选，主持人选项目经理），每阶段轮数 1 → 创建后显示自动路由结果 `planning` 与理由，状态 `DRAFT`。
   - 点击"开始会议" → 状态 `RUNNING`；4 阶段依次推进，每阶段每名参与人按顺序流式发言、主持人最后；每阶段结束出现阶段产物卡片；全部完成后进入 `SUMMARIZING` → `AWAITING_CONFIRMATION`。
   - 页面展示总结、要点、决议、未决问题、完成检查与待办表；修改一条待办负责人与标题 → 点击"确认并开工" → 状态 `CONFIRMED`。
   - 打开 `/tasks` 看到状态 `OPEN` 的开工任务按负责人分组展示。
4. **角色自动生成**：创建会议时选择 `roleMode=auto`、角色数 4 → 系统生成 4 个互补角色（参与人快照 `roleSource=generated`），按四阶段完成讨论并产出阶段产物与总结。
5. **协议手动指定与路由兜底**：手动选择 `decision_selection` 创建会议 → 使用该协议 4 阶段；Mock/无 LLM 时用关键词规则验证四种协议路由与默认 `problem_solving`。
6. **真实 LLM 模式**：配置 `LLM_API_KEY`、`LLM_BASE_URL`、`LLM_MODEL`，`LLM_MODE=live`（或 auto）重启；重复一场会议，验证真实流式内容、协议路由理由、阶段产物、总结 JSON（含未决问题与完成检查）正确解析、负责人映射到参与人。
7. **提前结束**：会议 `RUNNING` 中点击"结束并总结" → 当前阶段已发言则补产阶段产物，未执行阶段标记 `SKIPPED` → `SUMMARIZING` → `AWAITING_CONFIRMATION`，总结基于已有阶段产物与发言。
8. **实时与持久化**：两个浏览器标签同时打开同一会议，阶段切换、消息、阶段产物与状态实时同步；刷新页面后会议详情、阶段、消息、产物、总结、待办仍在；`GET /api/meetings/{id}/export` 返回 AgendaFlow 风格 JSON。
9. **异常路径**：
   - 无参与人/topic 为空时 `start` 被拒；`phaseRounds` 超出 1–3、`autoRoleCount` 超出 2–8 被拒；自动模式传 `hostAgentId` 被拒。
   - `phaseRounds=1` 与 `phaseRounds=2` 均正常完成。
   - `LLM_MODE=live` 配置错误地址：单个 Agent 失败重试后写入失败系统消息继续；阶段产物失败写空产物继续；总结失败 → 会议 `FAILED`，修正配置后可"重试总结"。
   - server 重启时残留 `RUNNING`/`SUMMARIZING` 会议被标记 `FAILED`，可重试总结。

单元/集成测试（`go test ./...`）：
- `protocols`（`internal/server/core/protocols_test.go`）：4 种协议各含 4 阶段与完成检查清单；默认协议 `problem_solving`。
- `protocol_router`（`internal/server/core/protocol_router_test.go`）：关键词路由命中 4 种协议、默认兜底、LLM 非法输出回退。
- `role_generator`（`internal/server/core/role_generator_test.go`）：auto 角色数量 2–8 校验、Mock 模板输出、非法输出兜底。
- `phase_artifact`（`internal/server/core/phase_artifact_test.go`）：阶段产物 JSON 解析、未决问题去重合并、完成检查按模板补齐。
- `store`（`internal/store/store_test.go`）：迁移（8 张表）、CRUD、会议创建快照 + 4 阶段写入、级联删除。
- `summary`（`internal/server/core/summary_test.go`）：JSON 提取（裸 JSON/代码块）、负责人非法映射为 null、优先级归一化、未决问题/完成检查归一化、解析失败标记。
- `meeting_engine`（`internal/server/core/meeting_engine_test.go`，使用 fake LLM）：协议路由/角色生成入参、4 阶段顺序执行、`phaseRounds` 轮次、每阶段产物落库、未决问题合并、`stop` 提前结束与 `SKIPPED` 阶段、状态流转、失败重试、确认开工后 ActionItem 状态。
- `llm`（`internal/llm/client_test.go`）：`httptest` 模拟 SSE 流解析、context 取消、Mock 输出格式。
- `protocol`（`internal/protocol/messages_test.go`）：WS 事件编解码与状态校验。
- 前端：`cd web && npm run build` 通过（类型检查）。

README 需包含：一键启动命令、架构图、概念模型（Agent/环境/会议/阶段/待办）、**AgendaFlow 四阶段协议与映射说明**、Mock 与真实 LLM 配置、演示剧本、以及未来通过 `TaskSink` 接入旧平台任务调度的说明。

## 10. 风险与说明

- **LLM 输出不稳定**：协议路由/角色生成/阶段产物/总结均强校验 + 重试 + Mock 兜底；总结失败暴露 `FAILED` 让人介入重试。
- **调用成本增加**：每阶段增加一次产物合成、总结增加一次调用；Mock 模式无成本；真实模式可通过 `phaseRounds=1` 与发言长度限制控制 token。
- **上下文膨胀**：固定截断最近 `MAX_CONTEXT_MESSAGES` 条 + 前序阶段产物摘要；MVP 会议规模小（≤8 人 × 4 阶段 × ≤3 轮）可控。
- **长任务与重启**：会议编排为后台 goroutine；服务重启将残留 `RUNNING`/`SUMMARIZING` 置 `FAILED`，阶段/消息已持久化可重试总结。
- **范围控制**：MVP 不实现任务真实执行、不实现人类插话、不做鉴权与多实例；这些作为后续迭代或旧计划执行层接入点。
