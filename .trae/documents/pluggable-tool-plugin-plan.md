# 可插拔工具插件设计计划（Codex / Trae → 机器人可替换）

> 本计划替代并扩展 `.trae/documents/external-agent-runtime-tool-plan.md`：把「固定 runtimeType（llm/cli/http）」升级为**通用工具插件（Tool Plugin）体系**；Codex / Trae 只是 `cli` / `http` 插件的配置预设，未来机器人可作为新插件（`robot`）或通过通用的 `remote` 外部工具服务插件直接替换接入，**不改会议引擎、LLM tool-calling、数据库会议逻辑和前端表单框架**。

## 1. 摘要与用户决策

- **目标**：Codex / Trae 等外部能力以**可插拔插件**形式挂载到 Agent；后续把同一个 Agent 的工具换成机器人（`robot` 插件或 `remote` 服务）即可参与会议协作。
- **已确认**：
  - 通用适配器：CLI + HTTP；
  - 定位：不占会议参与人席位的**工具**；
  - 调用方式：**Agent 自主工具调用**（LLM Tool Calling，参与人/主持人发言时自主决定调用）。
- **核心调整（相对上一版计划）**：
  1. `runtimeType/runtimeConfig` → **`toolType/toolConfig`**；运行时不是硬编码枚举，而是**插件注册表**中的插件类型；
  2. `meeting_experts` / `expertAgentIds` / `expert` → **`meeting_tools` / `toolAgentIds` / `tool`**（通用工具快照，Codex/Trae/机器人统一）；
  3. 工具能力不写死为 `{question}`：插件声明 **Capabilities（name + description + JSON Schema）**，引擎按能力生成 LLM tool 并回传结果；
  4. 新增 `GET /api/tool-types` 插件描述接口（配置字段/预设/能力），前端由插件描述**动态渲染配置表单**；新增插件无需改前端；
  5. 内置 `remote` 插件（通用外部工具 HTTP 协议），未来机器人网关可实现 `/invoke` 直接以配置接入，**无需重新编译平台**；同时预留 `robot` 插件（实现 `Plugin` 接口）路径。
- **不做**：动态加载 Go `.so`/外置进程插件管理器；MCP/A2A；确认开工后由工具真正执行任务；机器人硬件驱动（后续另接）。

## 2. 现状分析（只读探索结论）

- **Agent/Store**：`internal/store/models.go:77-87` 的 `Agent` 仅 `name/role/responsibilities/systemPrompt/model/temperature`；`internal/store/db.go:67-77` `agents` 表 9 列，`Migrate`（L184-200）只有 `CREATE TABLE IF NOT EXISTS`，无 `ALTER` 机制，需要新增幂等 `ensureColumn`；`internal/store/meetings.go:25-91` `CreateMeeting(ctx, m, participants, phases)` 无工具快照参数；`MeetingDetail`（models.go:213-219）无 tools。
- **API**：`internal/server/api/router.go:30-35` `Deps{Store,Hub,LLM,Engine}`，`NewRouter` 注册 `/api` 路由（L57-83）；`/api/tool-types` 需新增依赖与 handler；`dto.go` 的 `agentRequest`/`createMeetingRequest`/`exportResponse` 需扩展；`agents.go` 仅校验 name/role；`meetings.go:173` 调 `CreateMeeting`。
- **LLM**：`internal/llm/client.go:54-57` `Client` 只有 `Chat/ChatStream`；`Message`（L26-29）只有 role/content；`ChatRequest`（L44-51）无 Tools；`OpenAIClient` 未解析 tool_calls；`MockClient` 无工具策略；`client_test.go:29-49` 严格限制请求体字段白名单（新增 `tools` 必须 omitempty 且同步白名单测试）。
- **引擎/提示词**：`internal/server/core/meeting_engine.go` 持有单 `llm.Client`；`speak`（L341-386）单 `ChatStream`；`runMeeting`（L226-338）阶段循环；`prompt_builder.go` 的 `BuildSpeechPrompt`（L43-111）无工具指引；`NewMeetingEngine` 被多处以固定签名调用（`meeting_engine_test.go` L130/389/721/794/840/872/1093/1173/1177/1208）；`engineFakeLLM`（L162-224）仅实现 `Client`（扩展 `ToolCallingClient` 可选接口不破坏）。
- **前端**：`web/src/lib/protocol.ts` 中 `Agent`/`AgentRequest`/`MeetingDetail`/`CreateMeetingRequest`/`ExportResponse`/`SenderType`/WS 事件需扩展；`AgentForm.tsx` 硬编码 model/temperature 表单；`MeetingSetup.tsx` 仅收环境成员；`meetings/[id]/page.tsx`（`handleServerEvent` L205-369、消息渲染 L805-879）和 `MessageBubble.tsx` 需支持工具状态/工具消息；`environments/[id]/page.tsx` 已加载全量 agents（L60-65），可传给 `MeetingSetup` 选工具。
- **现有扩展点**：无 plugin/registry/descriptor/capability 代码；`TaskSink` 仅确认开工钩子；旧机器人计划 `embodied-agent-platform-plan.md` 的「技能 manifest / 适配器」概念可参考但不实现。
- **测试/脚本影响**：`store_test.go` 硬编码 8 张表（`TestMigrateCreatesEightTablesAndIsIdempotent`）；`p1.sh:231-255` 硬编码 8 表（需改 9）；`p4.sh` 无工具会议 transcript=16、导出 9 字段；新增工具路径必须保持无工具会议零变化；p3/p4/p5/p6/p7 是回归门。

## 3. 目标架构

### 3.1 插件 SPI 与注册表（新包 `internal/tools`）

```go
// 插件本体（编译期注册；无状态，可校验配置、按 Agent 快照构建 Tool）
type Plugin interface {
    Descriptor() Descriptor
    ValidateConfig(raw json.RawMessage) (normalized json.RawMessage, err error)
    Build(spec AgentSpec) (Tool, error)
}

// 可调用工具实例（按 Agent 快照/配置构建）
type Tool interface {
    Capabilities() []Capability
    Invoke(ctx context.Context, req Invocation) (Result, error)
}

type Descriptor struct {
    Type        string        `json:"type"`        // 插件唯一类型，如 llm/cli/http/remote
    Label       string        `json:"label"`       // 中文名，如 "CLI 子进程"
    Description string        `json:"description"`
    Builtin     bool          `json:"builtin"`
    ConfigFields []ConfigField `json:"configFields"` // 驱动前端通用表单
    DefaultConfig json.RawMessage `json:"defaultConfig"`
    Presets     []Preset      `json:"presets"`     // 如 Codex CLI / Trae CLI 快速填充
    Capabilities []Capability `json:"capabilities"` // 默认能力（remote 可为空，由配置声明）
}

type ConfigField struct {
    Key, Label, Kind, Placeholder, Help string
    Required bool
    Default  any
    Options  []string // kind=select
}

type Preset struct {
    Name, Description string
    Config json.RawMessage
}

type Capability struct {
    Name        string         `json:"name"`
    Description string         `json:"description"`
    InputSchema map[string]any `json:"inputSchema"` // JSON Schema
}

type AgentSpec struct {
    AgentID, Name, Role, Responsibilities, SystemPrompt string
    ToolType string
    ToolConfig json.RawMessage
    Model string
    Temperature float64
}

type CallContext struct {
    MeetingID, Topic, Agenda, Protocol, PhaseKey, PhaseName, Goal, Instructions string
    Transcript []TranscriptEntry
    PriorArtifacts []PhaseArtifactSummary
    UnresolvedIssues []string
}

type Invocation struct {
    Capability string
    Arguments  json.RawMessage // LLM tool call 的 arguments JSON
    Agent      AgentSpec
    Context    CallContext
}

type Result struct {
    Text string          `json:"text"`
    Data json.RawMessage `json:"data,omitempty"`
}

type Registry struct { /* map[type]Plugin */ }
func NewRegistry() *Registry
func (r *Registry) Register(p Plugin) error       // 重名/空类型报错
func (r *Registry) Get(toolType string) (Plugin, bool)
func (r *Registry) List() []Descriptor            // 排序稳定，供 GET /api/tool-types
func (r *Registry) ValidateConfig(toolType string, raw json.RawMessage) (json.RawMessage, error)
func (r *Registry) Build(spec AgentSpec) (Tool, error)
```

- **扩展方式**：新增插件 = `internal/tools/plugins/<name>` 实现 `Plugin` + 在 `plugins.RegisterAll(r)` 加一行注册；`cmd/server/main.go` 使用 `plugins.RegisterAll(tools.NewRegistry())`。**API、Store、会议引擎、LLM tool-calling、前端均无需改动**。
- **可选外部插件（不重新编译）**：内建 `remote` 插件把任意 HTTP 工具服务/机器人网关按配置接入（见 3.2）。
- **插件信任边界**：编译进二进制的插件属于可信代码；CLI/HTTP/remote 插件的执行与网络由配置决定；插件内负责超时/取消/错误语义。

### 3.2 内置插件（`internal/tools/plugins/`）

| 插件 type | 用途 | 配置（toolConfig） | 能力（Capabilities） | 备注 |
|---|---|---|---|---|
| `llm`（默认） | 平台 LLM 作为工具（保持现有 Agent 模型/温度） | `{}`（`model/temperature` 用 Agent 顶层字段） | `consult`（`{question}`） | 无工具会议完全不调用 |
| `cli` | 本机 CLI 子进程（Codex/Trae/自定义） | `command, args[], promptMode(stdin\|arg), workdir, timeoutSeconds, env{}` | `consult`（`{question}`） | 预设 Codex/Trae；直接 exec 无 shell；超时/取消杀进程组；输出 64KB 截断；默认临时 workdir；继承服务环境 + env |
| `http` | OpenAI 兼容 HTTP 模型服务 | `baseUrl, model, apiKeyEnv, timeoutSeconds, temperature` | `consult`（`{question}`） | 仅保存环境变量名 `apiKeyEnv`（默认 `LLM_API_KEY`），不存明文 key；`POST {baseUrl}/chat/completions` |
| `remote` | **通用外部工具/机器人服务（HTTP）** | `baseUrl, invokePath(默认 /invoke), apiKeyEnv, timeoutSeconds, capabilities[]（JSON：name/description/inputSchema）` | 由 `capabilities` 配置声明（如机器人 `get_status` / `perform_skill`） | `POST {baseUrl}{invokePath}` 请求体 `{capability, arguments, agent:{name,role,responsibilities,toolType}, context:{meetingId,topic,agenda,protocol,phaseKey,phaseName,goal,instructions,transcript,priorArtifacts,unresolvedIssues}}`；响应 `{text, data?}`；可选 Bearer（apiKeyEnv）；超时/取消 |

- **CLI 预设（由插件描述返回，不硬编码为插件类型）**：
  - Codex CLI：`{"command":"codex","args":["exec","--skip-git-repo-check"],"promptMode":"stdin","timeoutSeconds":120}`；
  - Trae CLI：`{"command":"trae","args":[],"promptMode":"stdin","timeoutSeconds":120}`（实际命令/参数由用户按安装版本调整，不假设存在）。
- **配置校验**：`DisallowUnknownFields`；字段类型/范围/URL 方案/命令非空/`arg` 模式必须含 `{{prompt}}`/capabilities 名称符合 `[a-zA-Z0-9_-]{1,64}` 且唯一/配置可规范化输出；错误在 Agent 创建/更新返回 400。
- **capability 执行语义**：
  - `consult`：引擎/插件把 `question` + 工具 Agent 身份/职责/SystemPrompt + 会议阶段上下文拼成提示；`llm` 插件走全局 `llm.Client`（`KindTool`，带 Agent model/temperature）；`cli` 走子进程 stdin 或 arg；`http` 走 OpenAI 兼容接口。
  - 自定义 capability（`remote`/未来 `robot`）：引擎把 `arguments` 与上下文交给插件；插件自行解释参数并返回 `Result.Text`（或 `Data`）；不使用 `question` 强制格式。

### 3.3 Agent 与会议数据模型（工具化、向后兼容）

`internal/store/models.go`：
```go
type Agent struct {
    // 既有字段...
    ToolType   string          `json:"toolType"`   // 默认 "llm"
    ToolConfig json.RawMessage `json:"toolConfig"` // 默认 {}
}

type MeetingTool struct {
    ID               string          `json:"id"`
    MeetingID        string          `json:"meetingId"`
    AgentID          string          `json:"agentId"` // 可空（Agent 删除置空，快照保留）
    Name             string          `json:"name"`
    Role             string          `json:"role"`
    Responsibilities string          `json:"responsibilities"`
    SystemPrompt     string          `json:"systemPrompt"`
    ToolType         string          `json:"toolType"`
    ToolConfig       json.RawMessage `json:"toolConfig"`
    Model            string          `json:"model"`
    Temperature      float64         `json:"temperature"`
    OrderIndex       int             `json:"orderIndex"`
    CreatedAt        time.Time       `json:"createdAt"`
}
```
- `MeetingDetail` 增加 `Tools []MeetingTool`（JSON `tools`）；`ExportResponse` 增加 `tools`（保留原有 9 个顶层字段）。
- `SenderType` 新增 `SenderTypeTool = "tool"`（`messages.sender_type` 仍是 TEXT，无需改列）。
- 迁移（`internal/store/db.go`）：
  - `agents` 建表更新 + `ensureColumn(ctx, db, "agents", "tool_type", "ALTER TABLE agents ADD COLUMN tool_type TEXT NOT NULL DEFAULT 'llm'")`、`tool_config ... DEFAULT '{}'`；`ensureColumn` 查 `PRAGMA table_info` 缺列才执行，幂等。
  - 新建 `meeting_tools` 表（字段与上面快照一致，`meeting_id REFERENCES meetings(id) ON DELETE CASCADE`，`agent_id REFERENCES agents(id) ON DELETE SET NULL`，`UNIQUE(meeting_id, order_index)`，索引 `idx_meeting_tools_meeting(meeting_id, order_index)`）。
  - `SeedDemo` 种子 Agent 写 `tool_type='llm'`、`tool_config='{}'`。
- Store 变更：
  - `agents.go` 增列读写/默认归一化（空 `toolType`→`llm`，空 `toolConfig`→`{}`）；
  - `meetings.go`：`CreateMeeting(ctx, m, participants, phases, tools []MeetingTool) error` 单事务写入 tools；`GetMeetingDetail` 读取 tools；新增 `ListMeetingTools`；
  - 既有 Agent 删除时工具快照保留（`agent_id` 置 NULL），与现有参与人快照语义一致。

### 3.4 API 与工具类型发现

- `GET /api/tool-types`（新增，无需鉴权）返回 `{ "toolTypes": [Descriptor...] }`；来源为注入的 `*tools.Registry`；`api.Deps` 增加 `Tools *tools.Registry`（`main.go` 构造并注入；nil 时端点返回空列表/503 或以 501 约定处理——定为 `Tools==nil` 返回 `501 NOT_IMPLEMENTED`）。
- `Agent` 创建/更新（`agentRequest` 增加 `toolType?`、`toolConfig?`，缺省 `llm`/`{}`）：
  - 调 `Registry.ValidateConfig`；未知 `toolType` → 400；配置非法 → 400；持久化规范化后的 `toolConfig`；响应包含两字段。
  - `GET /api/agents` 返回这两个字段。
- `POST /api/environments/{id}/meetings`（`createMeetingRequest` 增加 `toolAgentIds? []string`）：
  - 按传入顺序校验存在、去重；manual 模式下不允许与参与人重复（400）；auto 模式允许；快照写入 `meeting_tools`；
  - 不传/空 → 与当前行为完全一致。
- `GET /api/meetings/{id}` 返回 `tools: MeetingTool[]`；`GET /api/meetings/{id}/export` 增加 `tools`；`MeetingDetail`/导出 transcript 中的 `tool` 消息自然包含。
- 无工具新增端点（工具调用由引擎在会议执行中完成）。

### 3.5 LLM Tool Calling（`internal/llm`）

- 保持 `Client` 接口不变；新增可选接口与类型（复用上一版设计）：
  ```go
  type ToolSpec struct { Name, Description string; Parameters map[string]any }
  type ToolCall struct { ID, Name, Arguments string }
  type Message struct {
      Role, Content string
      ToolCallID string     `json:",omitempty"`
      ToolCalls  []ToolCall `json:",omitempty"`
  }
  type ChatRequest struct { /* 现有 */; Tools []ToolSpec `json:"-"` }
  type AssistantTurn struct { Content string; ToolCalls []ToolCall; FinishReason string }
  type ToolCallingClient interface {
      Client
      ChatWithTools(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error)
  }
  ```
- `Kind` 新增 `KindTool = "tool"`（`llm` 插件 consult 使用；Mock 返回简洁工具意见）。
- `OpenAIClient` 实现 `ChatWithTools`：`tools` 仅在非空时输出；assistant 消息序列化 `tool_calls`，tool 消息序列化 `tool_call_id`；解析非流式 `message.tool_calls` 与流式 `delta.tool_calls`（按 index 聚合 id/name/arguments 增量）、`delta.content` 继续回调 `onDelta`；`client_test.go` 白名单补 `tools` 并断言无 tools 时请求体不变。
- `MockClient` 实现 `ChatWithTools`：
  - Tools 非空且最后一条为 `user`，内容包含任一工具描述中的工具名/Agent 名称，或关键词 `专家/技术评估/风险评估/咨询/代码评审` 时，返回第一个匹配工具的调用（`arguments: {"question":"..."}`）；否则按原 speech 逻辑；
  - 最后一条为 `tool` 时返回引用工具结果的最终发言；
  - 无 Tools 时行为与现有一致（p2 回归）。
- 测试：httptest 非流式/流式多工具增量/错误；序列化白名单；无 tools 回归；Mock 触发/结果回传/不触发；`KindTool`。

### 3.6 会议引擎通用工具调用（`internal/server/core`）

- `MeetingEngine` 增加 `registry *tools.Registry`（构造参数 `NewMeetingEngine(st, client, hub, maxContextMessages, sink, registry)`；同步修改 `cmd/server/main.go` 与全部测试调用点；`registry` 可为 nil → 不启用工具）。
- `speak` 工具循环（仅当 `len(meeting.Tools)>0` 且 `client` 实现 `ToolCallingClient` 且 `registry != nil`；否则走现有 `ChatStream` 路径，保证无工具会议零变化）：
  1. 对每个 `MeetingTool` 调 `registry.Build(spec)`；取 `Capabilities()`；为每个 capability 生成 LLM function tool：
     - 名称：`tool_<toolIndex>_<capability>`（清洗为合法字符、长度 ≤64；维护唯一映射到 tool+capability）；
     - 描述：`工具：<name>（<role>）。<capability.Description>`；
     - 参数：`capability.InputSchema`。
  2. system prompt 追加工具使用指引（`BuildToolGuidance(tools)`）：需要外部视角/专业能力时调用；工具结果作为参考；最终需给出结论；不强制调用。
  3. 调 `ChatWithTools`（`KindSpeech`，content 增量继续用同一 `messageID` 广播 `message.delta`）：
     - 有 `ToolCalls`：把 assistant 消息（含 tool_calls）加入会话；最多执行 `maxToolCallsPerRound=3` 个（超出部分补 error tool 结果）；对每个调用：
       - 未知工具名 → 追加 tool 错误结果；
       - 广播 `tool.status`(running, agentId, name, toolType, capability)；构造 `Invocation{Capability, Arguments, Agent: spec, Context: {MeetingID, Topic, Agenda, Protocol, PhaseKey, PhaseName, Goal, Instructions, Transcript, PriorArtifacts, UnresolvedIssues}}`；调 `tool.Invoke(ctx, inv)`；
       - 成功：创建 `store.Message{SenderType:"tool", SenderAgentID: tool.AgentID, SenderName: tool.Name, Role: tool.Role, Content: result.Text（为空则 Data JSON）, PhaseKey, PhaseIndex, Round: 当前轮}`；落库 + 广播 `message.created`；追加到 `messages`/`phaseMessages`；广播 `tool.status`(done)；向 LLM 会话追加 `Message{Role:"tool", ToolCallID: call.ID, Content: 截断后的结果文本（8KB）}`；
       - 失败/超时：广播 `tool.status`(failed, error)；写系统消息 `[工具调用失败: <name>/<capability>: <err>]`（落库/广播）；向 LLM 会话追加 tool 错误结果；继续循环，不使会议失败；ctx 取消按停止处理；
     - 将 assistant 消息加入会话后再次 `ChatWithTools`；最多 `maxToolRounds=2`；最终内容为空按现有重试逻辑；若仍失败按现有系统消息逻辑；
  4. 参与者最终消息在工具消息之后落库；`phaseHasAgent` 改 `phaseHasContent`（参与人或工具消息均算有内容），停止收尾时避免误 `SKIPPED`；阶段产物/总结/导出自然包含工具消息。
- `prompt_builder.go`：
  - 新增 `BuildToolGuidance(tools []ToolDescriptor)`（或等价）追加到发言 system prompt；无工具时不追加（输出与现有测试一致）；
  - 新增 `BuildConsultPrompt`/通用上下文拼装辅助，供内置 `llm`/`cli`/`http` 插件构造 `consult` 提示；插件接收 `CallContext`（已含 transcript/阶段产物/未决问题）与 `Arguments`；
  - 现有 `BuildSpeechPrompt`/`BuildPhaseArtifactPrompt`/`BuildSummaryPrompt` 无工具路径保持原输出。
- 协议/WS：`internal/protocol/messages.go` 新增 `TypeToolStatus = "tool.status"` 与 `ToolStatusEvent{Type, MeetingID, PhaseKey, AgentID, Name, ToolType, Capability, Status, Error}`（running/done/failed）；hub 广播沿用。
- 停止/恢复：`runCtx` 取消穿透 tool loop、CLI 进程组、HTTP/remote 请求；当前阶段有工具消息则收尾产物 DONE，否则 SKIPPED；重启恢复不变。

### 3.7 前端插件化

- `web/src/lib/protocol.ts`：
  - 新增 `ToolTypeDescriptor`/`ConfigField`/`Capability`/`Preset`、`ToolTypeListResponse`、`Agent.toolType/toolConfig`、`AgentRequest.toolType?/toolConfig?`、`MeetingTool`、`MeetingDetail.tools`、`CreateMeetingRequest.toolAgentIds?`、`ExportResponse.tools`、`SenderType` 增加 `"tool"`、`ToolStatusEvent`、`WS_EVENT_TYPES` 增加 `tool.status`；
- `web/src/lib/api.ts`：`listToolTypes()` → `GET /api/tool-types`；normalize 补 `tools`/默认值。
- `web/src/components/AgentForm.tsx`：
  - 拉取/接收 `toolTypes`；顶部选择工具插件类型（显示 label/description）；
  - 按 `descriptor.configFields` **动态渲染**字段（`string` 输入、`text` 文本域、`number`、`boolean`、`select`、`json` 文本域）；`descriptor.presets` 渲染快速预设按钮（Codex CLI / Trae CLI 等）；
  - 已知插件保留更友好的专用布局（`llm` 模型/温度；`cli` 命令/参数/工作目录/超时/env；`http` baseUrl/model/apiKeyEnv/timeout/temperature；`remote` baseUrl/invokePath/capabilities JSON），未知新插件回退通用 `ConfigField` 表单；
  - 编辑时从 `toolConfig` 反填；提交组装 `toolType/toolConfig`；前端校验错误展示；安全提示（CLI 执行本地命令、HTTP/remote 密钥用环境变量名）。
- `web/src/app/agents/page.tsx`：加载 toolTypes 与 agents；卡片展示工具类型 Badge 与配置摘要（命令/模型/host）。
- `web/src/components/MeetingSetup.tsx` + 环境详情页：新增“工具（不占席位，由 Agent 发言时自主调用）”多选；使用全量 Agent 库（环境详情已加载 agents）并显示工具类型 Badge；已选参与人的 Agent 禁选/提示；提交 `toolAgentIds`。
- 会议室页 `/meetings/[id]` + `MessageBubble.tsx` + `labels.ts`：
  - 顶部/侧栏工具面板（名称/角色/工具类型/状态）；
  - `handleServerEvent` 增加 `tool.status`；
  - 工具消息样式/徽标（`senderType==="tool"`，显示“工具”与名称/角色）；兼容 streaming 解析逻辑（工具消息不是流式参与人）；
  - 导出包含 tools；中文文案补充。

### 3.8 未来替换为机器人（设计验证目标）

- **路线 A（零代码/配置接入）**：实现机器人网关服务（HTTP）：
  - `POST /invoke` 请求同上；`capabilities` 例如：
    ```json
    [
      {"name":"get_status","description":"获取机器人当前状态","inputSchema":{"type":"object","properties":{}}},
      {"name":"perform_skill","description":"让机器人执行指定技能","inputSchema":{"type":"object","properties":{"skill":{"type":"string"},"params":{"type":"object"}},"required":["skill"]}}
    ]
    ```
  - 在平台新建 Agent：`toolType: "remote"`，配置 `baseUrl/invokePath/apiKeyEnv/timeoutSeconds/capabilities`；
  - 会议选择该工具 Agent → 发言 LLM 自主调用 `tool_0_get_status` / `tool_0_perform_skill`；引擎/前端/数据库均无需改动。
- **路线 B（新增内置插件）**：实现 `internal/tools/plugins/robot`（如后续接入 WebSocket / MQTT / ROS2 / VDA5050 / Python sidecar），实现 `Plugin` + `Capabilities()`（机器人技能即 capability，JSON Schema 即技能参数）；注册一行；`GET /api/tool-types` 自动出现，前端通用表单可用；**引擎零改动**。
- **Codex / Trae 只是配置**：用 `cli`（预设）或 `http`（OpenAI 兼容）插件；可随时将 Agent 的 `toolType/toolConfig` 改为 `remote`/`robot`；会议快照固定创建时配置；新会议使用新工具。

## 4. 分阶段实施计划

### P8：插件 SPI、内置插件与 Agent 工具接入
- Backend：
  - 新增 `internal/tools/{types,registry}.go`；`internal/tools/plugins/{register,llm,cli,http,remote}.go`（CLI 预设由 Descriptor 返回；remote 通用 HTTP 工具协议）；测试（配置校验、CLI 假脚本 stdin/arg/超时/取消/输出截断/临时目录、HTTP httptest、remote httptest 请求体/鉴权/错误、注册/未知插件、测试插件证明可扩展）。
  - `internal/store/{models,db,agents}.go`：Agent `ToolType/ToolConfig`、`ensureColumn`、CRUD、SeedDemo 默认；store 测试：新字段、旧 schema 迁移、种子。
  - `internal/llm/client.go`：`KindTool` 常量；Mock `KindTool` 回复（tool calling 完整扩展放 P9，可本阶段先不做 `ChatWithTools`）。
  - `internal/server/api/{router,dto,agents}.go`：`Deps.Tools`、`GET /api/tool-types`、Agent 创建/更新校验与响应；测试。
  - `cmd/server/main.go`：构造 registry（`plugins.RegisterAll`）注入 API（引擎注入 P9 或一并注入，建议 P8 即传给引擎构造参数但 P9 使用）。
- Frontend：`protocol.ts`（tool types/Agent 字段）、`api.ts`（`listToolTypes`）、`AgentForm.tsx` 动态插件表单/预设、`agents/page.tsx` 徽标、`labels.ts`。
- 验收/文档：更新 `p1.sh` 表数量 9 与 agents 新列检查；新增 `scripts/acceptance/p8.sh`（tool-types 端点、Agent runtime 字段校验/默认/持久化、CLI 假脚本 runtime 可被 Go 单测覆盖、remote httptest 覆盖、前端 tsc/build + `/agents` DOM 运行时选择/徽标）；更新 PRD/测试计划；`docs/milestone-reports/p8.md`。

### P9：LLM Tool Calling 与会议通用工具调用
- Backend：
  - `internal/llm/{client,mock}.go`：`ToolSpec/ToolCall/Message` 扩展、`ToolCallingClient`、`ChatWithTools` 非流式/流式 tool_calls、Mock 触发策略；测试（httptest SSE 多工具增量、白名单补 `tools`、无 tools 回归、Mock）。
  - `internal/store/{models,db,meetings}.go`：`MeetingTool`、`meeting_tools` 表、`CreateMeeting(..., tools)`、`GetMeetingDetail.tools`、`ListMeetingTools`；store 测试（9 表、迁移、快照、级联、Agent 删除置空）、更新所有 CreateMeeting 调用点。
  - `internal/protocol/messages.go`：`tool.status` 事件与测试。
  - `internal/server/core/{meeting_engine,prompt_builder}.go`：`registry` 注入、通用 capability tool loop、`BuildToolGuidance`、`BuildConsultPrompt`（内置插件 consult 提示）、`phaseHasContent`、失败/停止处理；测试 fake `ToolCallingClient` + 测试插件（自定义 capability 如 `echo`）验证工具调用/失败/多轮/停止/无工具回归。
  - `internal/server/api/{dto,meetings}.go`：`toolAgentIds` 校验/快照、详情/导出 `tools`；测试。
  - `cmd/server/main.go`：registry 注入引擎。
- Frontend：`MeetingSetup.tsx`（工具多选 + 徽标 + 与参与人互斥）、环境详情传全量 agents、会议室工具面板/`tool.status`/工具消息、`protocol.ts`/`labels.ts`/`MessageBubble.tsx`。
- 验收/文档：新增 `scripts/acceptance/p9.sh`（CLI 假脚本工具 Agent + 会议 toolAgentIds + Mock 触发自主调用：工具消息落库/广播、参与人最终发言引用、阶段产物/总结/导出包含、无工具回归、非法配置 400、tool.status 事件、DOM 工具面板/工具消息）；回归 `p4.sh`（无工具会议必须 16 条消息/9 字段不变）；`p8.sh` 回归；更新 PRD/演示剧本/测试计划；`docs/milestone-reports/p9.md`。

### P10：插拔性验证、全量回归与真实冒烟
- 新增 `scripts/acceptance/p10.sh`：`go test ./...`、`go test -race ./internal/tools/... ./internal/llm/... ./internal/server/core/... ./internal/server/ws/...`、`web tsc/build`、`p0.sh`–`p9.sh` 全量回归、文档/报告检查、清理检查。
- 插拔性证明：
  - Go 测试中注册一个**自定义假机器人插件**（自定义 toolType/capability，如 `get_status`/`perform_skill`），只注册即可被 API `/api/tool-types`、会议引擎调用（不修改引擎/数据库/前端）；
  - `remote` 插件 + 本地 httptest 机器人服务走通「配置 capabilities → LLM 调用 → 结果回写」；
  - CLI 假脚本（Codex/Trae 配置形态）走通；前端 DOM 用新插件类型通用表单渲染验证。
- 真实冒烟：
  - HTTP 插件：用 `10.1.88.53:3425/v1` + `ollama/Qwen3.5-397B-A17B`，`apiKeyEnv=LLM_API_KEY`；创建 HTTP 工具 Agent + 会议含工具；议题包含“专家/技术评估/风险”以观察真实模型自主 tool call；验证工具消息/总结；
  - remote 插件：本地临时 HTTP 工具服务（可模拟机器人星态/技能）验证；
  - 真实 Codex/Trae CLI：当前 WSL 未检测到命令；文档给出配置示例与手动验证步骤，不作为自动硬门；如用户提供命令则做手动冒烟并记录。
- 文档：更新 `README.md`（插件体系、工具配置、Codex/Trae CLI 预设、HTTP/remote 示例、`GET /api/tool-types`、安全提示）、`docs/prd.md`（工具概念/页面）、`docs/acceptance-criteria.md`（P8–P10）、`docs/demo-script.md`（工具调用演示）、`docs/test-plan.md`、新增 `docs/tool-plugin-development.md`（SPI、ConfigField、Capability、示例 robot 插件骨架与 remote 协议）、`docs/milestone-reports/p10.md`。

## 5. 关键决策与假设

1. **插件体系替代固定 runtime**：工具类型由 `Registry` 动态提供，Agent 存 `toolType/toolConfig`；Codex/Trae 是 `cli`/`http` 插件的预设，不是独立类型；新增 `remote` 通用插件让机器人网关无需改平台代码即可接入；未来可编写 `robot` 内置插件。
2. **命名统一为 Tool**：`meeting_tools`/`MeetingTool`/`toolAgentIds`/`details.tools`/`export.tools`/`SenderType=tool`/`tool.status`；替代上一版 `meeting_experts/expertAgentIds/expert/expert.status` 方案（上一版未实施，无迁移负担）。
3. **capability 驱动**：工具能力由插件声明（consult 或自定义 JSON Schema capability）；引擎不硬编码 `{question}`，LLM tool 列表由 capability 生成，插件返回 `Result{Text,Data}`；工具调用最多 2 轮/每轮 3 个，结果截断 8KB 回传 LLM；失败写系统消息并继续。
4. **前端由描述符驱动**：`GET /api/tool-types` 返回 `configFields/presets/capabilities`；内置插件可精细定制布局，新插件自动用通用表单；`AgentForm` 不再硬编码工具类型。
5. **安全**：HTTP/remote 只使用 `apiKeyEnv` 环境变量名，不存明文/不回显；CLI 直接 exec 无 shell、超时/取消杀进程组、64KB 输出限制、默认临时 workdir；CLI/remote 的权限边界由用户配置的可信命令/服务决定，平台暂不提供强沙箱，文档明确警告。
6. **向后兼容**：旧 Agent 默认 `llm/{}`；`toolAgentIds` 缺省空；无工具会议完全走原路径（p2/p4/p5/p6/p7 回归硬门）；旧库迁移幂等；导出保留原 9 字段并新增 `tools`。
7. **环境限制**：WSL 无 `codex`/`trae`，网关仅有 Qwen；自动化用 fake CLI + httptest + 测试插件；真实 HTTP 用 Qwen 冒烟；真实 Codex/Trae 手动验证需用户提供命令。
8. **插件边界**：本期不引入动态 `.so` 加载或插件管理器；编译期注册 + `remote` HTTP 外部插件；未来如需动态发现可新增 `remote` manifest 拉取，不影响现有 SPI。

## 6. 验证步骤

1. **单元/集成**：
   - `go test -count=1 ./internal/tools/... ./internal/llm/... ./internal/store/... ./internal/server/...`
   - `go test -count=1 ./...`
   - `go test -race -count=1 ./internal/tools/... ./internal/llm/... ./internal/server/core/... ./internal/server/ws/...`
   - 覆盖：Registry 注册/重复/未知、配置校验、CLI 所有模式、HTTP/remote httptest、ToolCallingClient 流/非流、Mock 触发、Agent 迁移、meeting_tools 快照/级联/SET NULL、capability tool loop（成功/失败/多轮/停止/无工具）、API 校验/导出、测试插件热插证明。
2. **前端**：`cd web && npx tsc --noEmit && npm run build`；`/agents` 动态工具表单与预设、`meeting setup` 工具多选、会议室工具状态/工具消息 DOM；`p5.sh`/`p6.sh` 回归。
3. **验收脚本**：更新 `p1.sh`（9 表/新列）；新增 `p8.sh`、`p9.sh`、`p10.sh`；全量 `p0.sh`–`p10.sh` 通过；`p4.sh` 无工具路径 transcript=16 / 导出 9 字段保持。
4. **真实冒烟**：
   - HTTP 插件使用现有 Qwen 网关作为工具 Agent；验证真实模型自主调用 `consult` capability、工具消息落库、阶段产物/总结包含；
   - `remote` 插件用本地临时机器人模拟服务（`GET_STATUS`/`PERFORM_SKILL` capabilities）验证配置接入全链路（含 LLM 工具调用的 arguments/结果回写）；
   - CLI 假脚本验证 Codex/Trae 预设配置形态；如用户提供真实 `codex`/`trae` 命令则做手动冒烟并记录；否则在报告标注未安装；
   - 无工具 Mock 演示（原流程）保持通过。
5. **人工验收（可选）**：`./start.sh` → `/agents` 新建 `cli`（Codex 预设）/`remote`（模拟机器人）工具 Agent → 环境发起会议选工具 → 观察自主调用与工具消息 → 确认开工；按更新后的 `docs/demo-script.md` 走查。

## 7. 风险与缓解

- **真实 LLM 不主动调工具**：发言 system prompt 添加清晰工具使用指引；Mock 用关键词/工具名确定性触发保证验收；真实冒烟使用包含“专家/技术评估/风险”的议题观察并调优提示词（不硬编码强制）。
- **插件 API 设计僵化**：Capability/ConfigField/Preset 为插件声明，引擎/前端只消费描述符；用测试插件（自定义 capability）与 remote 插件验证新工具无需改核心代码。
- **已有功能回归**：无工具路径保留原 `ChatStream`/prompt 输出；P0–P7 全量脚本硬门；p1 表数量、p4 transcript 数等必然改动的断言同步更新。
- **迁移与数据**：`ensureColumn` 幂等 + 新表 IF NOT EXISTS；store 测试覆盖旧 schema 升级和快照保留（Agent 删除 SET NULL）。
- **工具权限与安全**：CLI/remote 可能执行真实动作；文档与 UI 明确风险，仅配置可信工具；默认临时工作目录/超时/输出限制/环境变量密钥；后续机器人接入应走只读/白名单 capability。
- **范围控制**：本期不实现真实机器人硬件/技能执行；仅提供 `remote`/插件契约与可插拔验证。
