# 智能体大脑协作平台（环境 / 会议先行模块）PRD

| 项 | 内容 |
|---|---|
| 文档版本 | v1.0（M0 产品定义） |
| 依据文档 | `.trae/documents/agent-brain-environment-plan.md`、`.trae/documents/agent-team-execution-plan.md` |
| 交付范围 | MVP（P0–P7）：Agent 库、环境、会议、AgendaFlow 四阶段协议、阶段产物、总结确认、开工任务、Web 界面 |
| 读者 | 验收用户、Tech Lead、后端、前端、测试 |
| 约束 | 只定义两份计划中的 MVP 功能，不引入未列入计划的能力 |

## 1. 产品概述

### 1.1 定位

「智能体大脑协作平台」最终管理的是**机器人大脑中的 agent**。本模块是先行模块：暂不涉及机器人硬件、肢体技能、设备注册与技能调度，先把「机器人大脑」的协作能力跑通——让多个智能体在指定环境内、按会议协议与角色分工自动讨论，输出结构化结论与分工，经人工确认后形成可开工任务清单。

未来实现旧机器人计划时，确认开工的待办通过 `TaskSink` 接入旧平台任务调度；本模块保持独立可运行。

### 1.2 目标用户与核心价值

- **目标用户**：需要组织多个 AI 智能体围绕同一议题按角色分工讨论，并产出可执行计划、风险与待办的个人/小团队。MVP 为单用户本地使用，无鉴权、无多租户；验收用户通过浏览器与验收脚本完成走查。
- **核心价值**：
  1. **统一管理 Agent 大脑角色**：集中维护名称、角色、分工、System Prompt 与模型参数，可复用于多个环境与会议。
  2. **环境化协作**：把 Agent 拉入对应现实空间/场合（如「产品周会」），在环境内沉淀会议历史。
  3. **任务自适应结构化讨论**：4 种会议协议自动或手动选择，固定 `frame → propose → challenge → converge` 四阶段，避免无结构闲聊。
  4. **过程可追溯**：实时流式发言、阶段产物、阶段产物注入后续阶段、未决问题跨阶段合并去重。
  5. **产出可执行**：最终输出总结、要点、决议、未决问题、完成检查与待办。
  6. **人工把关后开工**：待办在人工确认前为待确认，确认后置为开工（`OPEN`）并进入任务看板；MVP 只产出任务清单，不执行真实任务。

### 1.3 核心能力清单

1. Agent 库：新建、编辑、删除（有确认）、查看列表与详情；支持工具插件类型与配置（内置 `llm/cli/http/remote`，可扩展自定义插件；描述符驱动动态表单与预设）。
2. 环境：新建/查看/编辑/删除、成员添加/移除（记录 `roleInEnv`）。
3. 发起会议：议题、议程、协议（自动路由/手动指定）、角色模式（`manual`/`auto` 及自动角色数 2–8）、主持人（仅手动模式可指定）、每阶段轮数（1–3）、工具多选 `toolAgentIds`（不占参与人席位，参与人自动禁选为工具）。
4. 四阶段实时讨论：逐阶段、逐轮、按顺序发言（配置主持人时主持人每轮最后），LLM 流式增量推送，消息落库；配置工具时参与人可自主发起 LLM Tool Calling，工具结果以 `senderType=tool` 消息落库并广播 `tool.status`。
5. 阶段产物：每阶段结束生成并展示 `summary / keyFindings / decisions / unresolvedIssues`。
6. 总结与确认：总结、要点、决议、未决问题、完成检查、待办展示与编辑；人工点击「确认并开工」。
7. 开工任务看板：按负责人分组展示已开工（`OPEN`）任务，支持按状态筛选。
8. 会议导出：`GET /api/meetings/{id}/export` 输出 AgendaFlow 风格 JSON（含 `tools` 快照）。
9. 工具插件体系：`GET /api/tool-types` 描述符驱动前端与会议引擎；Codex/Trae CLI 以 `cli` 预设接入，机器人可经 `remote` HTTP 协议零代码接入，也可扩展自定义插件。
10. 兜底能力：Mock 模式无 LLM key 可完整演示；失败重试、重启恢复。

## 2. 概念模型

与实施计划 3.1 节一致，共 12 个核心概念：

| 概念 | 说明 |
|---|---|
| Agent（智能体） | 可复用的「大脑」角色：名称、角色、分工/职责、System Prompt、模型参数（`model`、`temperature` 可选）；`toolType`/`toolConfig` 描述其作为工具时的插件类型与配置（默认 `llm`/`{}`）。 |
| ToolPlugin（工具插件） | 可插拔工具类型（内置 `llm/cli/http/remote`，可扩展自定义插件）：由 `GET /api/tool-types` 输出描述符（配置字段/预设/能力），驱动前端动态表单与会议引擎工具调用。 |
| Environment（环境） | 对应现实空间/场合（如「产品周会」）；包含成员与会议历史。 |
| EnvironmentMember | 环境与 Agent 的关联；记录 `roleInEnv`（默认取 `Agent.role`）。 |
| Meeting（会议） | 在某个环境内发起的一次讨论：议题、议程、会议协议、参与人快照、工具快照、主持人、角色模式、阶段设置、状态、总结、未决问题、完成检查与待办。 |
| MeetingProtocol（会议协议） | 4 种任务自适应议程模板：`planning` / `problem_solving` / `verification` / `decision_selection`；每种协议固定 4 个阶段与完成检查清单。 |
| MeetingParticipant | 会议参与人快照：名称/角色/分工/System Prompt/发言顺序/来源 `agent|generated`；创建会议时固化，不受后续 Agent 编辑影响。 |
| MeetingTool（会议工具） | 会议选用的工具 Agent 快照（不占参与人席位）：名称/角色/分工/System Prompt/`toolType`/`toolConfig`/模型参数/顺序；创建会议时固化。 |
| MeetingPhase（会议阶段） | 协议的 4 个阶段之一：`frame → propose → challenge → converge`；记录状态、阶段说明快照与阶段产物。 |
| PhaseArtifact（阶段产物） | 每个阶段结束时的结构化中间产物：`summary / keyFindings / decisions / unresolvedIssues`。 |
| UnresolvedIssue（未决问题） | 阶段/总结中暴露但尚未解决的问题：`{id, text, phaseKey, status: open|resolved}`。 |
| CompletionCheck（完成检查） | 协议模板定义的完成检查项及评估结果：`{item, passed, note}`。 |
| Message | 会议中的一条发言（`agent` 发言、`tool` 工具结果或 `system` 系统消息），记录阶段、阶段序号、轮次与内容。 |
| ActionItem（待办/开工任务） | 会议产出的分工事项：标题、描述、负责人、优先级、状态。确认前为 `PENDING_CONFIRM`，确认后为 `OPEN`（= 开工）。 |

### 2.1 关系与关键字段

- 关系：Environment 1—N Meeting；Environment N—N Agent（经 `environment_members`）；Meeting 1—N MeetingParticipant / MeetingTool / MeetingPhase / Message / ActionItem。
- 存储：SQLite 9 张表——`agents`、`environments`、`environment_members`、`meetings`、`meeting_participants`、`meeting_tools`、`meeting_phases`、`messages`、`action_items`。
- 关键字段：
  - **Agent**：新增 `toolType(TEXT default 'llm')`、`toolConfig(TEXT default '{}')`；`toolType` 必须为已注册插件类型，`toolConfig` 经插件 `ValidateConfig` 校验并规范化。
  - **Meeting**：`id, environmentId, topic, agenda, protocol, protocolReason, protocolSource(auto|manual), roleMode(manual|auto), autoRoleCount, phaseRounds, hostAgentId, status, currentPhaseKey, summary, keyPoints[], decisions[], unresolvedIssues[], completionCheck[], createdAt, startedAt, endedAt`。
  - **MeetingParticipant**：`id, meetingId, agentId(可空), name, role, responsibilities, systemPrompt, speakOrder, roleSource(agent|generated)`。
  - **MeetingTool**：`id, meetingId, agentId(删除 Agent 后置空), name, role, responsibilities, systemPrompt, toolType, toolConfig, model, temperature, orderIndex, createdAt`。
  - **MeetingPhase**：`id, meetingId, phaseKey, phaseName, orderIndex, goal, instructions, status(PENDING|RUNNING|DONE|SKIPPED), artifact, startedAt, endedAt`。
  - **Message**：`id, meetingId, phaseKey, phaseIndex, round, senderType(agent|tool|system), senderAgentId(可空), senderName, role, content, createdAt`。
  - **ActionItem**：`id, meetingId, title, description, assigneeAgentId(可空), priority(high|medium|low), status, createdAt, updatedAt`。
- 级联与快照：删除环境级联删除成员、会议、阶段、消息、待办、会议工具；删除 Agent 时若已被某会议参与人/工具快照引用，快照仍保留名称/角色/分工/Prompt/工具配置，不受后续编辑或删除影响；会议阶段定义（`goal/instructions`）同样在创建会议时固化为快照。

## 3. 用户核心流程（端到端）

1. **创建 Agent**：在 `/agents` 新建 Agent，填写名称、角色、分工/职责、System Prompt，可选模型参数；按需选择工具类型（`llm` 平台模型 / `cli` CLI 子进程 / `http` HTTP 模型服务 / `remote` 外部工具服务，或后续注册的新插件类型），并根据描述符填写工具配置或点击预设（如 Codex CLI / Trae CLI）。
2. **创建环境并添加成员**：在 `/` 新建环境（名称、描述）；进入 `/environments/[id]`，从 Agent 库添加成员（可指定 `roleInEnv`，默认取 Agent 角色）。
3. **发起会议**：在环境详情点击「发起会议」，填写议题、议程（可选），配置：
   - **协议**：自动路由（默认，创建后展示路由结果 `protocol` 与理由 `protocolReason`）或手动指定 4 种协议之一；
   - **角色模式**：`manual`（默认，从环境成员中选择参与人，默认全选环境成员）或 `auto`（LLM 生成 2–8 个互补角色，默认 4；忽略 `participantAgentIds`，不得指定主持人）；
   - **主持人**：仅 `manual` 可选，可为空；若指定必须是本次参与人，每轮最后发言；
   - **每阶段轮数 `phaseRounds`**：1–3，默认 1；
   - **工具（可选）**：从 Agent 库多选工具，不占参与人席位；手动模式下已是参与人的 Agent 不可再选为工具，自动角色模式下也可选择。
   - 创建后会议为 `DRAFT`：同事务固化参与人快照（`manual` 取所选 Agent；`auto` 取生成角色，`agentId=null`、`roleSource=generated`）、工具快照 `meeting_tools` 并生成 4 条 `PENDING` 阶段。
4. **启动与四阶段实时讨论**：点击「开始会议」→ `RUNNING`（异步执行，接口立即返回）。
   - 依次执行 `frame → propose → challenge → converge`；
   - 每阶段执行 `phaseRounds` 轮；每轮参与人按 `speakOrder` 依次发言，配置主持人则主持人移至每轮最后；
   - 发言通过 LLM 流式推送增量，结束后落库；页面实时打字、按阶段分组、自动滚底；
   - 当会议配置了工具时，参与人发言可触发 LLM 自主工具调用（最多 2 轮/每轮最多 3 个）：工具结果落库为 `senderType=tool` 消息并广播 `tool.status`，参与人基于工具结果生成最终发言；
   - 每阶段结束生成一次阶段产物并落库、合并未决问题，页面展示阶段产物卡片；后续阶段与总结 prompt 注入前序阶段产物与未决问题。
5. **总结**：4 阶段完成（或人工提前结束）后进入 `SUMMARIZING`。基于全部阶段产物、未决问题、完整发言与协议完成检查清单生成严格 JSON：总结/要点/决议/未决问题/完成检查/待办；完成检查按协议模板补齐；待办以 `PENDING_CONFIRM` 落库；成功后进入 `AWAITING_CONFIRMATION`。失败进入 `FAILED`，可重试总结。
6. **人工确认前编辑**：在会议室查看并编辑总结、要点、决议、未决问题与待办（标题、描述、负责人、优先级，可删除待办）；完成检查必须展示但不阻塞确认。
7. **确认并开工**：点击「确认并开工」→ `CONFIRMED`；按提交内容事务更新会议、未决问题与待办，保留的待办状态置为 `OPEN`（开工），并调用 `TaskSink.Publish`（默认落库）；页面展示开工任务清单与 `/tasks` 入口。
8. **任务看板**：在 `/tasks` 按负责人分组查看 `OPEN` 开工任务（支持按状态筛选）；MVP 不执行具体任务。
9. **再次开会**：在环境内可继续发起新会议，复用环境成员与 Agent 库。

可选流程（计划内能力）：
- **提前结束**：`RUNNING` 中点击「结束并总结」→ 当前阶段已有发言则补产阶段产物并 `DONE`，无发言置 `SKIPPED`，其余阶段 `SKIPPED` → `SUMMARIZING` → `AWAITING_CONFIRMATION`。
- **失败重试**：`FAILED` 会议点击「重试总结」→ `SUMMARIZING`，基于已落库阶段产物/消息重新总结。
- **手动指定协议**：绕过自动路由，直接使用所选协议 4 阶段与完成检查清单。

```mermaid
flowchart LR
  A[创建 Agent] --> B[创建环境并添加成员]
  B --> C[发起会议 DRAFT]
  C --> D[开始会议 RUNNING]
  D --> E[总结中 SUMMARIZING]
  E --> F[待确认 AWAITING_CONFIRMATION]
  F -->|确认并开工| G[已开工 CONFIRMED]
  G --> H["/tasks 开工任务看板"]
  E -->|失败| X[FAILED]
  X -->|重试总结| E
  D -->|结束并总结| E
```

## 4. 页面与交互规格

全局约束：界面语言为中文；统一顶部导航提供「总览 `/`」「Agent 库 `/agents`」「开工任务 `/tasks`」（当前页高亮）；所有异步数据加载需有加载态与错误重试；写操作按钮在提交期间禁用防重复提交。以下中文文案为验收基线文案。

状态徽标文案：`DRAFT` 草稿、`RUNNING` 进行中、`SUMMARIZING` 总结中、`AWAITING_CONFIRMATION` 待确认、`CONFIRMED` 已开工、`FAILED` 失败。

协议徽标文案：`planning` 计划 planning、`problem_solving` 问题解决 problem_solving、`verification` 核验 verification、`decision_selection` 决策选择 decision_selection。

优先级文案：`high` 高、`medium` 中、`low` 低。

阶段状态文案：`PENDING` 待开始、`RUNNING` 进行中、`DONE` 已完成、`SKIPPED` 已跳过。

### 4.1 `/` 总览

- **目的**：查看全部环境，快捷创建环境并进入环境详情。
- **核心元素**：
  - 页面标题「智能体大脑协作平台」与副标题说明（环境/会议先行模块）。
  - 快捷入口：「Agent 库」「开工任务」。
  - 「新建环境」按钮及表单：环境名称（必填）、描述（可选）；按钮「创建」「取消」。
  - 环境卡片列表：环境名称、描述、成员数、会议数；操作「进入环境」「删除」（删除需二次确认，提示将同时删除其成员、会议、阶段、消息与待办）。
- **关键文案**：按钮「新建环境」「创建」「取消」「进入环境」「删除」；删除确认「确认删除环境「{名称}」？其成员、会议、阶段、消息与待办将一并删除。」。
- **空状态**：`还没有环境，点击「新建环境」创建第一个环境。`
- **加载态**：环境列表区域展示加载占位（如「加载环境中…」）。
- **错误态**：`加载环境失败，请重试`，提供「重试」按钮；创建/删除失败时页面顶部提示错误信息并保留用户输入。
- **校验**：环境名称为空提示 `请填写环境名称`。

### 4.2 `/agents` Agent 库

- **目的**：管理可复用的智能体大脑角色。
- **核心元素**：
  - 标题「Agent 库」与「新建 Agent」按钮。
  - Agent 列表（卡片或表格）：名称、角色、分工/职责摘要、System Prompt 摘要（可截断）、模型参数（如已配置）、工具类型徽标；操作「编辑」「删除」。
  - 新建/编辑表单：名称（必填）、角色（必填）、分工/职责、System Prompt、模型（`model`，可选）、温度（`temperature`，可选）；工具类型与配置区（下拉选项来自 `GET /api/tool-types`，显示「标签（type）」）；按钮「保存」「取消」。
  - 工具配置区由描述符驱动：按 `configFields` 动态渲染 `string/text/number/boolean/select/json` 字段与中文标签/占位/帮助/必填标记（新插件类型无需改前端代码）；`presets` 非空时展示「快速预设」卡片（Codex CLI / Trae CLI 等）点击覆盖当前配置；`cli`/`http`/`remote`/`llm` 显示对应安全或说明提示；未加载到描述符时保留原配置并提示。
  - 删除二次确认。
- **关键文案**：按钮「新建 Agent」「保存」「编辑」「删除」；字段标签「名称」「角色」「分工/职责」「System Prompt」「模型（可选）」「温度（可选）」「工具类型与配置」「工具类型」「快速预设」；删除确认 `确认删除该 Agent？进行中或历史会议中的参与人快照不受影响。`
- **空状态**：`还没有 Agent，点击「新建 Agent」创建第一个智能体角色。`
- **加载态**：`加载 Agent 列表…`（列表区域占位）。
- **错误态**：`加载 Agent 列表失败，请重试` +「重试」；表单校验 `请填写名称与角色`；保存失败提示服务端错误信息并保留输入。
- **规则**：删除 Agent 不删除历史会议参与人快照；温度输入非法（非数字或越界）由前端校验并提示 `温度需为数字`。

### 4.3 `/environments/[id]` 环境详情与发起会议

- **目的**：管理环境成员、查看会议历史并发起新会议。
- **核心元素**：
  - 顶部：环境名称、描述。
  - **成员区**：成员列表（名称、角色/`roleInEnv`、分工摘要）；「添加成员」：从 Agent 库选择未加入的 Agent，可选填 `roleInEnv`（默认取 `Agent.role`）；每行「移除」操作（需确认或明确提示）。
  - **会议历史区**：会议列表（议题、状态徽标、协议徽标、创建/开始时间、路由来源自动/手动）；点击进入 `/meetings/[id]`。
  - **「发起会议」弹窗/面板**：
    - 议题 `topic`（必填）；
    - 议程 `agenda`（可选，多行）；
    - 协议：单选「自动路由（推荐）」/「手动指定」+ 下拉（计划 planning / 问题解决 problem_solving / 核验 verification / 决策选择 decision_selection）；
    - 角色模式：单选「手动选择环境成员」/「自动生成互补角色」；
    - 手动模式：参与人多选（默认选中全部环境成员，可取消）；主持人下拉（可选，选项为本次选中的参与人，含「不指定主持人」）；
    - 自动模式：自动角色数（2–8，默认 4）；隐藏参与人与主持人字段，提交时 `participantAgentIds` 不生效且 `hostAgentId` 为空；
    - 每阶段轮数 `phaseRounds`：数字输入或选择 1–3，默认 1，旁注「4 个阶段每阶段执行轮数」；
    - **工具（可选）**：多选 Agent 库中所有 Agent 作为工具（不占参与人席位，由 Agent 发言时自主调用）；手动模式下已是参与人的 Agent 自动禁选并提示 `已是本次参与人，不可同时作为工具`；切换参与人导致冲突时自动取消其工具选择并提示；工具不占参与人席位，由参与人发言时自主决定是否调用；
    - 按钮「创建会议」「取消」。
- **关键文案**：按钮「添加成员」「移除」「发起会议」「创建会议」「取消」；弹窗标题「发起会议」；字段标签「议题」「议程（可选）」「会议协议」「自动路由（推荐）」「手动指定」「角色模式」「手动选择环境成员」「自动生成互补角色」「参与人」「工具（可选，不占参与人席位，由 Agent 发言时自主调用）」「主持人」「不指定主持人」「自动角色数量」「每阶段轮数」；提示 `角色模式与主持人在创建后固化，不可修改。`
- **空状态**：
  - 成员为空：`该环境还没有成员，先点击「添加成员」从 Agent 库添加。`
  - 会议为空：`还没有会议，点击「发起会议」开始第一次讨论。`
  - Agent 库为空时打开添加成员：提示 `Agent 库为空，请先到「Agent 库」创建 Agent。`
- **加载态**：`加载环境详情…`；创建会议提交中按钮显示「创建中…」且禁用。
- **错误态**：`加载环境失败，请重试` +「重试」；环境不存在：`环境不存在或已删除`；表单校验提示见 §9；服务端拒绝时展示错误信息并保留表单内容。
- **交互**：创建成功后进入新会议 `/meetings/[id]`（或跳转会议列表后打开），会议状态为 `DRAFT`；自动路由结果与理由在会议详情顶部可见。

### 4.4 `/meetings/[id]` 会议室

- **目的**：完成「查看会议 → 启动/停止 → 实时观察四阶段讨论 → 查看阶段产物 → 查看并编辑总结/未决/完成检查/待办 → 确认并开工 → 导出」的闭环。
- **顶部信息区**：
  - 会议议题、所属环境入口、状态徽标；
  - 协议徽标、路由来源（自动/手动）、路由理由 `protocolReason`；
  - 参与人条：姓名、角色、来源（Agent / 自动生成），主持人标识「主持人」；
  - **工具面板**（会议含工具时展示）：标题「工具（不占参与人席位，由 Agent 发言时自主调用）」；每项显示名称、角色、类型徽标（如「CLI 子进程」「外部工具服务」）；根据 WS `tool.status` 展示状态（调用中/已完成/调用失败）、能力 `capability` 与阶段，刷新后若已有工具消息则显示「已调用 N 次」，否则显示「待调用」；
  - 操作按钮：`DRAFT` 显示「开始会议」；`RUNNING` 显示「结束并总结」；`FAILED` 显示「重试总结」；始终可用的「导出 JSON」（`GET /api/meetings/{id}/export`，触发浏览器下载/展示 JSON）。
- **阶段进度条**：横向 4 阶段 `frame → propose → challenge → converge`（展示各协议对应阶段名称），每阶段显示状态徽标；`currentPhaseKey` 高亮当前阶段；`SKIPPED` 显示已跳过。
- **实时讨论区**：
  - 按阶段分组展示发言流；每条消息带阶段徽标、轮次徽标「第 N 轮」、发送人（姓名/角色）、时间；
  - 流式发言时气泡内增量打字并显示「正在发言…」，内容完成后切换为正式消息；
  - 系统消息（如发言失败）使用系统样式展示；工具消息（`senderType=tool`）使用工具样式并带「工具」徽标，发送人/角色为工具 Agent 快照；消息区自动滚动到底部，用户上翻时提供合理滚动体验；
  - 阶段结束展示**阶段产物卡片**：标题「阶段产物」、阶段名称、小结、关键发现、决议、未决问题；阶段产物失败时仍展示卡片并注明「阶段产物生成失败，已使用空产物」。
- **总结确认区（`AWAITING_CONFIRMATION` 起展示）**：
  - 「总结」`summary`（可编辑多行）；
  - 「要点」`keyPoints`（可编辑列表）；
  - 「决议」`decisions`（可编辑列表）；
  - 「未决问题」`unresolvedIssues`（可编辑列表，可编辑文本与 `open/resolved` 状态）；
  - 「完成检查」`completionCheck` 表格：检查项 / 结果（通过 / 未通过）/ 说明；未通过项高亮但**不阻塞**确认，旁注 `完成检查未通过不影响确认开工，请人工判断处理。`；
  - 「待办」可编辑表格：标题、描述、负责人（`assigneeAgentId`，选项为本次会议参与人，可「未分配」）、优先级（高/中/低）、操作（删除）；支持行内编辑，确认前可反复修改；
  - 主按钮「确认并开工」；`CONFIRMED` 后区域变为确认结果视图：展示开工任务清单与「查看开工任务」按钮（跳转 `/tasks`）。
- **状态视图**：
  - `DRAFT`：展示会议配置、参与人快照与 4 阶段（待开始），主操作「开始会议」；
  - `RUNNING`：讨论区实时更新，主操作「结束并总结」；
  - `SUMMARIZING`：讨论区保留，总结区展示 `正在生成总结…`；
  - `AWAITING_CONFIRMATION`：总结确认区可编辑，主操作「确认并开工」；
  - `CONFIRMED`：只读展示总结、待办与开工任务清单；
  - `FAILED`：展示 `会议总结失败，可点击「重试总结」重新生成。` 与「重试总结」按钮，保留已有阶段/发言/产物。
- **关键文案**：按钮「开始会议」「结束并总结」「确认并开工」「重试总结」「导出 JSON」「查看开工任务」；区域标题「阶段进度」「参与人」「讨论记录」「阶段产物」「总结」「要点」「决议」「未决问题」「完成检查」「待办」「开工任务清单」；结果文案「已确认开工」；流式文案「正在发言…」；总结中文案「正在生成总结…」；实时连接断开提示 `实时连接已断开，正在重连…`。
- **空状态**：
  - 无消息时（`DRAFT`）：`会议尚未开始，点击「开始会议」后各参与人将按四阶段依次发言。`
  - 某阶段无发言（如被跳过或全部失败）：`该阶段暂无发言记录。`
  - 无待办：`本次会议未产出待办，可直接确认开工。`
  - 无未决问题：`暂无未决问题。`
  - 无阶段产物：`该阶段暂无阶段产物。`
- **加载态**：页面骨架 `加载会议中…`；启动/停止/确认/重试提交期间对应按钮禁用并显示「提交中…」。
- **错误态**：`加载会议失败，请重试` +「重试」；会议不存在：`会议不存在或已删除`；操作失败（状态不允许、参数非法、服务错误）在顶部或按钮附近展示错误信息；WS 断开时展示重连提示，重连成功后重新拉取会议详情补齐消息与状态。
- **交互规则**：
  - 同一会议禁止重复点击「开始会议」「确认并开工」；前端禁用 + 后端状态校验双保险；
  - 进入页面即拉取 `GET /api/meetings/{id}`，并订阅 WS 当前 `meetingId`；
  - 导出 JSON 调用 `GET /api/meetings/{id}/export`，返回 AgendaFlow 风格 JSON（`task、protocol、routingJustification、roles、tools、phaseArtifacts、unresolvedIssues、completionCheck、finalAnswer、transcript`；原 9 个顶层字段保留，新增 `tools` 工具快照数组，无工具会议为 `[]`）。

### 4.5 `/tasks` 开工任务看板

- **目的**：查看已确认开工的任务清单。
- **核心元素**：
  - 标题「开工任务看板」；
  - 状态筛选：`OPEN`（已开工，默认）/ `PENDING_CONFIRM`（待确认）；
  - 任务按负责人分组（`assigneeAgentId` 映射姓名；未分配归入「未分配」组）；任务卡片/行：标题、描述、负责人、优先级、状态徽标、所属会议链接；
  - 预留状态徽标：`IN_PROGRESS` 进行中、`DONE` 已完成（MVP 仅展示，不提供流转操作）。
- **关键文案**：标题「开工任务看板」；筛选项「已开工 OPEN」「待确认 PENDING_CONFIRM」；分组标题「未分配」；空状态 `暂无开工任务，请先在会议室确认待办后开工。`；加载 `加载任务中…`；错误 `加载任务失败，请重试` +「重试」。
- **规则**：默认请求 `GET /api/action-items?status=OPEN`；刷新后数据仍按持久化结果展示；MVP 无任务执行、指派变更或状态流转操作。

## 5. 状态机

### 5.1 Meeting（会议）

```
DRAFT ──start──▶ RUNNING ──讨论完成/stop──▶ SUMMARIZING ──总结成功──▶ AWAITING_CONFIRMATION ──confirm──▶ CONFIRMED
                    │                            │
                    └───── stop 直接进入 ─────────┘
                                                 │ 总结失败
                                                 ▼
                                              FAILED ──retry-summary──▶ SUMMARIZING
```

| 当前状态 | 触发动作 / 事件 | 目标状态 | 前置条件 / 说明 |
|---|---|---|---|
| `DRAFT` | `start` | `RUNNING` | 至少 1 名参与人、`topic` 非空、4 个阶段已生成；异步执行四阶段讨论，接口立即返回 |
| `RUNNING` | 4 阶段全部完成 | `SUMMARIZING` | 各阶段 `DONE`（或被跳过）后自动进入 |
| `RUNNING` | `stop`（结束并总结） | `SUMMARIZING` | 取消当前讨论：当前阶段有发言则补产阶段产物并 `DONE`，无发言置 `SKIPPED`，其余未执行阶段置 `SKIPPED` |
| `SUMMARIZING` | 总结解析校验成功并落库 | `AWAITING_CONFIRMATION` | 落库 summary/keyPoints/decisions/unresolvedIssues/completionCheck 并创建 `PENDING_CONFIRM` 待办 |
| `SUMMARIZING` | 总结失败（重试 1 次后仍失败） | `FAILED` | 广播错误；保留已落库阶段产物与消息，可重试总结 |
| `AWAITING_CONFIRMATION` | `confirm`（确认并开工） | `CONFIRMED` | 仅此状态可确认；事务更新会议状态、未决问题与待办；保留待办置 `OPEN`；调用 `TaskSink.Publish` |
| `FAILED` | `retry-summary` | `SUMMARIZING` | 基于已落库阶段产物/消息重新总结 |

补充规则：
- 服务重启恢复：启动时将残留的 `RUNNING` / `SUMMARIZING` 会议置为 `FAILED`（消息与阶段产物已落库，可重试总结）。
- 并发：不同会议可并行；同一会议禁止重复 `start` / `confirm`（内存运行态 + 状态校验双保险）。
- 状态不允许的操作必须拒绝并返回错误，前端展示对应提示（见 §9）。

### 5.2 MeetingPhase（会议阶段）

```
PENDING ──▶ RUNNING ──▶ DONE
                │
                └──────▶ SKIPPED（stop 时当前阶段无发言 / 提前结束未执行阶段 / 异常未执行）
```

- 创建会议时生成 4 条阶段，均为 `PENDING`，保存 `phaseKey/phaseName/orderIndex/goal/instructions` 快照。
- 阶段执行时置 `RUNNING` 并广播 `meeting.phase`；完成（含补产产物）置 `DONE`；跳过置 `SKIPPED`。
- `stop` 时：当前阶段有发言 → 补产阶段产物并 `DONE`；当前阶段无发言 → `SKIPPED`；其余未执行阶段 → `SKIPPED`。

### 5.3 ActionItem（待办/开工任务）

```
PENDING_CONFIRM ──confirm（人工确认并开工）──▶ OPEN ──（预留）──▶ IN_PROGRESS ──（预留）──▶ DONE
```

- 总结成功创建待办时为 `PENDING_CONFIRM`。
- 人工确认时：保留的待办置 `OPEN`；被删除的待办移除；编辑字段按提交内容更新。
- `IN_PROGRESS → DONE` 为后续执行模块预留，MVP 仅展示状态，不提供流转。

## 6. 会议协议与完成检查清单

### 6.1 4 种协议 × 4 阶段

每种协议固定 4 阶段，`phaseKey` 均为 `frame → propose → challenge → converge`，各协议阶段名称不同：

| 协议 | 适用场景 | `frame` | `propose` | `challenge` | `converge` | 完成检查项 |
|---|---|---|---|---|---|---|
| `planning` 计划 | 计划、排期、步骤、安排 | 目标与约束 | 方案与分工 | 风险与依赖 | 计划收敛 | 目标与范围明确；关键步骤有负责人；风险与依赖已列出 |
| `problem_solving` 问题解决 | 诊断问题、找根因、提出修复 | 现象与信息 | 根因假设 | 验证与方案比较 | 修复计划收敛 | 根因假设有证据支撑；至少比较 2 个方案；修复步骤可执行 |
| `verification` 核验 | 规则、证据、主张、一致性核验 | 主张与证据 | 逐条核验 | 反例与冲突 | 结论与置信度 | 关键主张有证据；冲突/反例已处理或列为未决；结论明确 |
| `decision_selection` 决策选择 | 多选项、标准、约束下选择 | 选项与标准 | 选项论证 | 权衡与质询 | 选择与理由 | 选项与标准明确；各选项已比较；选择有理由与实施待办 |

- 默认协议：`problem_solving`。
- 每阶段有明确的阶段目标与指令（`goal`、`instructions`），随阶段快照落库并注入发言 prompt；阶段产物注入后续阶段与总结 prompt。

### 6.2 自动路由与关键词规则兜底

创建会议未手动指定协议时自动路由：优先调用 LLM 输出严格 JSON `{"protocol":"...","reason":"..."}` 并校验；无 LLM 或 LLM 失败/输出非法时走关键词规则兜底：

| 关键词命中 | 路由协议 |
|---|---|
| 计划、排期、里程碑 | `planning` |
| 故障、报错、根因、排查 | `problem_solving` |
| 验证、规则、证据、一致性、检查 | `verification` |
| 选型、对比、选择、决策 | `decision_selection` |
| 以上均未命中 | `problem_solving`（默认） |

路由结果写入 `meetings.protocol`，同时写入 `protocolReason`（理由）与 `protocolSource=auto`；手动指定时 `protocolSource=manual`，`protocolReason` 记录手动指定说明。

### 6.3 完成检查评估

- 完成检查清单来自协议模板；总结阶段由 LLM 评估并通过校验按模板逐项补齐：缺失项置 `passed=false`，`note` 注明未评估。
- 完成检查结果落库 `meetings.completion_check`，并在会议室展示检查项/结果/说明。
- `completionCheck` 未通过**不阻塞**确认，但必须展示并允许人工通过编辑总结/未决问题/待办来处理。

### 6.4 未决问题

- 阶段产物与最终总结均输出未决问题；
- 解析后按文本去重合并，新问题 `status=open`，跨阶段持续跟踪；
- 人工确认时可编辑/标记 `resolved` 后提交。

## 7. 关键规则

### 7.1 路由与协议

- 协议可通过 `protocol` 手动指定；为空则自动路由；非法协议值被拒绝。
- 自动路由 LLM 输出校验失败/非法时走关键词规则兜底，仍无命中则默认 `problem_solving`。
- Mock/无 LLM 时使用规则路由并生成理由。

### 7.2 角色模式与参与人

- `roleMode` 默认 `manual`。
- `manual`：使用环境内已有 Agent；参与人默认取环境全部成员；创建时 `participantAgentIds` 必须合法且非空，每条生成 `roleSource=agent` 的参与人快照，并按顺序记录 `speakOrder`。
- `auto`：调用 LLM 生成互补角色，数量 2–8、默认 4；校验数量与字段非空，失败/非法用 Mock 模板角色兜底（模板角色如产品经理/技术负责人/风控评审/记录员）；生成角色固化为参与人快照（`agentId=null`、`roleSource=generated`），**不写入**全局 Agent 库。
- `auto` 模式忽略 `participantAgentIds`，且 `hostAgentId` 必须为空（否则拒绝）。
- 主持人 `hostAgentId` 仅在 `manual` 模式可配置，可为空；若配置必须属于本次会议参与人；配置后每轮发言将主持人移到该轮最后发言并给出主持意见。

### 7.3 阶段轮数与发言顺序

- `phaseRounds` 范围 1–3，默认 1；`autoRoleCount` 仅在 `auto` 生效，范围 2–8，默认 4。
- 每阶段执行 `phaseRounds` 轮；每轮按参与人 `speakOrder` 依次发言，配置主持人时主持人固定在该轮最后。
- 引擎即 Moderator：负责阶段推进、发言顺序、阶段产物合成、未决问题合并与完成检查；不做动态选人、抢话或并行发言。
- 单条发言 prompt 约束：聚焦当前阶段、按分工发言、≤300 字、回应前文、不重复、纯文本。
- 上下文控制：保留前序阶段产物 + 未决问题 + 最近 `MAX_CONTEXT_MESSAGES`（默认 40）条发言；超出截断并注明「更早发言已省略」。

### 7.4 失败处理与降级

- 单个 Agent 发言失败：重试 1 次；仍失败写入系统消息 `[发言失败: ...]` 并继续下一位。
- 阶段产物生成失败：重试 1 次；仍失败写入带 `error` 的空产物并继续。
- 最终总结解析失败：重试 1 次；仍失败会议置 `FAILED`，可重试总结。
- 总结字段容错：`assigneeAgentId` 必须属于本次会议参与人，否则置 `null`；`priority` 非法置 `medium`；支持从 ```json 代码块提取；未决问题去重合并；完成检查按模板补齐。

### 7.5 Mock 模式与 LLM 配置

- `LLM_MODE`：`auto`（默认；有 `LLM_API_KEY` 走 live，否则 mock）/ `live`（缺 key 启动报错）/ `mock`（强制 Mock）。
- 无 LLM key 时必须能离线完整演示会议闭环；MockLLM 提供：规则协议路由、模板角色、确定性发言、模板阶段产物、模板总结（3 条要点、1–2 条决议、未决问题、完成检查全部通过、按参与人轮询分配 2–3 条待办）。
- 相关环境变量：`PORT`（8080）、`DB_PATH`（`./data/agentplatform.db`）、`LLM_MODE`（auto）、`LLM_BASE_URL`、`LLM_API_KEY`、`LLM_MODEL`（gpt-4o-mini）、`LLM_TIMEOUT`（120s）、`MAX_CONTEXT_MESSAGES`（40）、`SEED_DEMO`（true）、`WEB_PORT`（3000）。
- 真实 LLM 使用 OpenAI 兼容 `POST {baseUrl}/chat/completions`（`stream: true`）流式调用，单次调用超时受 `LLM_TIMEOUT` 控制。

### 7.6 持久化、导出与恢复

- 所有实体、阶段、消息、产物、总结与待办落库 SQLite；页面刷新后数据仍在；时间统一 UTC RFC3339 存储。
- 实时通道：WebSocket `GET /ws`，客户端订阅 `meetingId`；服务端事件包括 `meeting.status`、`meeting.phase`、`phase.artifact`、`message.delta`、`message.created`、`meeting.summary`、`action_items.updated`、`error`；前端自动重连并在重连后拉取详情补齐。
- 导出：`GET /api/meetings/{id}/export` 返回 AgendaFlow 风格 JSON，包含 `task、protocol、routingJustification、roles、phaseArtifacts、unresolvedIssues、completionCheck、finalAnswer、transcript`。
- 重启恢复：服务启动时将残留 `RUNNING`/`SUMMARIZING` 会议置 `FAILED`，已落库阶段与消息保留，可重试总结。

### 7.7 人工确认与开工

- 会议必须经人工 `confirm` 才能从 `AWAITING_CONFIRMATION` 进入 `CONFIRMED`；未确认前待办保持 `PENDING_CONFIRM`，不会出现在 `/tasks` 默认的 `OPEN` 列表中。
- 确认提交可携带编辑后的 `summary、keyPoints、decisions、unresolvedIssues` 与 `actionItems`（`id, title, description, assigneeAgentId, priority`）；服务端按传入列表更新/删除待办，保留项置 `OPEN`，事务更新会议状态、未决问题与待办，并调用 `TaskSink.Publish`（默认 `StoreTaskSink` 落库）。
- 确认后 `CONFIRMED`，待办以 `OPEN` 出现在 `/tasks` 并按负责人分组展示。

## 8. 边界与非目标（MVP）

| 类别 | MVP 边界 / 非目标 |
|---|---|
| 任务执行 | 不执行真实任务，不调度机器人或外部技能；「开工」仅指待办置 `OPEN` 并展示在看板；`IN_PROGRESS/DONE` 仅预留；未来通过 `TaskSink` 接回旧机器人计划任务调度。 |
| 人类参会 | 人类不在会议中插话/发言/打断；人类仅做会议外控制：开始、结束并总结、确认前编辑总结/未决问题/待办、确认并开工。 |
| 鉴权与租户 | 无鉴权、无角色权限、无多租户；单用户本地部署。 |
| 部署形态 | 单实例；会议运行态用内存 map 管理；不支持多实例分布式编排、队列或 DB 租约。 |
| 讨论编排 | 固定顺序发言（主持人最后），不支持动态选人、抢话、并行发言、人类插话或会议中修改配置。 |
| 角色沉淀 | `auto` 生成角色只固化为当次会议参与人快照，不写入全局 Agent 库；「保存为 Agent」为后续迭代。 |
| 旧机器人计划 | 不包含 `cmd/robot-agent`、`internal/agent`、`internal/skills`、`adapters/python`、设备注册/技能调度等。 |
| 导出与集成 | 只提供会议导出 JSON，不提供外部平台同步、Webhook、第三方日历/IM 集成。 |
| 界面 | 仅中文界面，不做国际化、移动端专项适配或多用户实时协同编辑。 |
| 会议规模 | 假设参与人 ≤8、4 阶段、每阶段 ≤3 轮，MVP 不做更大规模优化。 |
| 完成检查 | 不做阻断式审批流；未通过项仅展示，不阻塞确认。 |

## 9. 异常与提示文案

以下为用户可见提示基线；接口错误码与统一错误结构由 Tech Lead 在契约中冻结，前端需将服务端错误映射为可读提示且不丢失用户输入。

### 9.1 创建/配置校验

| 场景 | 触发条件 | 提示文案 | 系统行为 |
|---|---|---|---|
| 议题为空 | 创建会议 `topic` 为空或仅空白 | `请填写会议议题` | 前端拦截；后端亦拒绝（`topic` 非空校验） |
| 无参与人 | `manual` 模式未选参与人 / 选了不存在的 Agent | `请至少选择 1 名参与人` | 创建被拒 |
| 无环境成员 | 环境无成员即发起手动会议 | `该环境还没有成员，请先添加成员或使用自动生成角色模式` | 前端提示，不提交 |
| 角色数越界 | `autoRoleCount` 不在 2–8 | `自动角色数量需为 2–8` | 前端限制输入；后端拒绝 |
| 每阶段轮数越界 | `phaseRounds` 不在 1–3 | `每阶段轮数需为 1–3` | 前端限制输入；后端拒绝 |
| 自动模式带主持人 | `roleMode=auto` 且传入非空 `hostAgentId` | `自动生成角色模式下不能指定主持人，请改用手动模式或清空主持人` | 后端拒绝；前端在自动模式下隐藏/清空主持人 |
| 主持人非参与人 | `manual` 模式 `hostAgentId` 不在参与者中 | `主持人必须是本次会议参与人` | 后端拒绝 |
| 协议非法 | `protocol` 不在 4 种协议内 | `不支持的会议协议` | 后端拒绝 |
| 角色模式非法 | `roleMode` 非 `manual/auto` | `不支持的角色模式` | 后端拒绝 |
| Agent 必填缺失 | Agent 名称/角色为空 | `请填写名称与角色` | 前端拦截；后端拒绝 |
| 环境名称缺失 | 环境名称为空 | `请填写环境名称` | 前端拦截；后端拒绝 |

### 9.2 状态与操作校验

| 场景 | 触发条件 | 提示文案 | 系统行为 |
|---|---|---|---|
| 重复/非法开始 | `start` 时会议非 `DRAFT`，或无参与人，或 `topic` 为空，或 4 阶段未生成 | `当前会议状态不允许开始` / `会议没有参与人，无法开始` / `会议议题不能为空` | 拒绝且不改状态 |
| 非法停止 | `stop` 时会议非 `RUNNING` | `当前会议不在进行中，无法结束并总结` | 拒绝 |
| 未总结即确认 | `confirm` 时会议非 `AWAITING_CONFIRMATION` | `当前会议尚未完成总结，无法确认开工` | 拒绝 |
| 非法重试总结 | `retry-summary` 时会议非 `FAILED` | `当前会议状态不允许重试总结` | 拒绝 |
| 资源不存在 | 访问不存在的环境/Agent/会议 | `资源不存在或已删除` | 返回 404 类错误，页面展示该提示 |
| 重复点击 | 同一会议重复 `start`/`confirm` | 按钮禁用，提示 `操作正在处理中，请稍候` | 前端防抖 + 后端状态校验双保险 |

### 9.3 LLM 失败与恢复

| 场景 | 提示文案 | 系统行为 |
|---|---|---|
| 单个 Agent 发言失败（重试 1 次后仍失败） | 讨论流中出现系统消息 `[发言失败: {错误摘要}]`；页面不中断 | 继续下一位发言 |
| 阶段产物生成失败（重试 1 次后仍失败） | 阶段产物卡片注明 `阶段产物生成失败，已使用空产物` | 写入带 `error` 的空产物并继续下一阶段 |
| 最终总结失败（重试 1 次后仍失败） | `会议总结失败，可点击「重试总结」重新生成。` | 会议置 `FAILED` 并广播错误；保留已落库阶段/消息/产物 |
| 重试总结 | 按钮显示 `重试总结`，提交中 `正在重试总结…` | `FAILED → SUMMARIZING`，基于已落库内容重新总结 |
| 服务重启中断 | `会议因服务重启中断，已保留已完成阶段的发言与产物，可点击「重试总结」重新生成总结。` | 启动时将残留 `RUNNING`/`SUMMARIZING` 会议置 `FAILED` |
| LLM 模式配置错误 | 启动报错提示缺少 `LLM_API_KEY`（`LLM_MODE=live`） | 启动失败并提示检查环境变量；`auto` 无 key 自动 Mock，`mock` 强制 Mock |
| WS 断开 | `实时连接已断开，正在重连…` | 自动重连；成功后重新拉取会议详情补齐消息、阶段产物与状态 |
| 服务端不可达 | `无法连接服务，请确认服务已启动后重试` | 展示重试按钮 |

### 9.4 空数据提示

| 页面 | 空状态文案 |
|---|---|
| `/` | `还没有环境，点击「新建环境」创建第一个环境。` |
| `/agents` | `还没有 Agent，点击「新建 Agent」创建第一个智能体角色。` |
| `/environments/[id]` 成员 | `该环境还没有成员，先点击「添加成员」从 Agent 库添加。` |
| `/environments/[id]` 会议 | `还没有会议，点击「发起会议」开始第一次讨论。` |
| `/meetings/[id]` 讨论 | `会议尚未开始，点击「开始会议」后各参与人将按四阶段依次发言。` |
| `/meetings/[id]` 未决问题 | `暂无未决问题。` |
| `/tasks` | `暂无开工任务，请先在会议室确认待办后开工。` |
