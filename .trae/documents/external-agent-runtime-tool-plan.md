# 外部 Agent 运行时接入计划（Codex / Trae 专家工具）

> 面向问题：「创建 Agent 的时候，是否可以直接连接 Codex、Trae，把这些也当作机器人来处理？」
> 结论：**可以**。新增统一的 Agent Runtime 适配层（`llm` / `cli` / `http`），创建 Agent 时选择运行时并配置 Codex/Trae 的 CLI 命令或 OpenAI 兼容 HTTP 服务；这些 Agent 复用 Agent 库/环境/角色体系，**不占会议参与人席位**，由会议中的参与人或主持人通过 **LLM Tool Calling 自主调用**，结果作为专家消息回写会议，并进入阶段产物、总结与导出。

## 1. 用户决策与范围

- **接入方式（已确认）**：通用适配器，同时支持 **CLI 子进程** 与 **OpenAI 兼容 HTTP**。
- **职责边界（已确认）**：仅作为「专家工具」被调用，不占参与人席位，不做确认开工后的任务执行。
- **调用时机（已确认）**：**Agent 自主工具调用**——参与人/主持人在发言时由 LLM 决定是否调用专家工具（不是引擎每阶段强制调用）。
- **不在本次范围**：MCP/A2A 接入、外部 Agent 直接作为会议参与人发言、确认开工后由 Codex/Trae 执行代码任务、多 Agent 分布式调度、权限沙箱平台化。
- **当前环境事实**：WSL 内未检测到 `codex` / `trae` 命令；当前 `10.1.88.53:3425` 网关仅暴露 `ollama/Qwen3.5-397B-A17B`，未暴露 Codex/Trae 模型。自动化验收使用 **fake CLI 脚本 + httptest HTTP 服务**；真实 HTTP 使用现有 Qwen 网关冒烟；真实 Codex/Trae CLI 需用户提供已安装的命令路径（或后续接入对应 CLI 后配置）。

## 2. 现状分析（只读探索结论）

### 2.1 Agent 与存储
- `internal/store/models.go:77-87`：`Agent{ID,Name,Role,Responsibilities,SystemPrompt,Model,Temperature,CreatedAt,UpdatedAt}`，无运行时/类型/配置字段。
- `internal/store/db.go:67-77`：`agents` 表 9 列；`Migrate`（L184-200）只有 `CREATE TABLE IF NOT EXISTS`/索引，**没有版本化或 ALTER 迁移机制**；向已有库加列必须补 `ensureColumn`。
- `internal/store/agents.go`：`agentColumns`（L11）、`insertAgent`、`scanAgent`、`UpdateAgent` 均为固定列。
- `internal/server/api/dto.go:17-24` / `agents.go:24-97`：创建/更新只校验 `name/role` 非空，其余透传；`web/src/components/AgentForm.tsx` 表单只有名称/角色/分工/System Prompt/模型/温度。
- 会议参与人快照 `MeetingParticipant`（`models.go:157-167`）只固化 `AgentID/Name/Role/Responsibilities/SystemPrompt/SpeakOrder/RoleSource`，不含 `Model/Temperature`，更无运行时配置。

### 2.2 LLM 调用链
- `internal/llm/client.go:54-57`：`Client` 仅 `Chat` / `ChatStream` 返回纯文本；`ChatRequest`（L44-51）无 `Tools`；`Message`（L26-29）只有 `role/content`，不支持 `tool` 消息与 `tool_calls`。
- `OpenAIClient`（L60 起）流式解析 `choices[0].delta.content`；未处理 `delta.tool_calls`。
- `MockClient`（`mock.go`）按 `Kind` 生成确定性文本；无工具调用模拟策略。
- `MeetingEngine`（`internal/server/core/meeting_engine.go`）持有唯一 `llm.Client`；`speak`（L341-386）调 `BuildSpeechPrompt` + `ChatStream`；`synthesizeArtifact`（L389-418）与 `runSummary`（L524-647）调 `Chat`；`runMeeting` 阶段循环（L226-338）负责阶段/轮次/停止/产物。
- `BuildSpeechPrompt`（`prompt_builder.go:43-111`）只把参与人快照拼入 system prompt，不设置 `ChatRequest.Model/Temperature`。
- 协议路由/角色生成（`protocol_router.go`、`role_generator.go`）也使用同一个 `llm.Client`。

### 2.3 可扩展点与空白
- 全仓库无 `adapter/runner/provider/codex/trae/mcp/os/exec` 相关实现；唯一运行时抽象是 `llm.Client`。
- `TaskSink`（`core/task_sink.go`）是确认开工后的待办发布钩子，不是外部 Agent 调用抽象。
- WS 事件见 `internal/protocol/messages.go`；当前无专家状态事件。
- 测试/验收：
  - `internal/server/core/meeting_engine_test.go` 用 `engineFakeLLM` 实现 `llm.Client`（可扩展为 tool-calling fake）；
  - `scripts/acceptance/p1.sh` 断言数据库**恰有 8 张业务表**（新增 `meeting_experts` 后需改 9）；
  - `scripts/acceptance/p3.sh`/`p4.sh` 校验 Agent/会议/导出字段；新增字段需扩展断言但不破坏旧请求（新字段可选、默认值兼容）。

## 3. 总体设计

### 3.1 核心概念
1. **Agent 增加运行时**：`runtimeType` 为 `llm | cli | http`，`runtimeConfig` 为 JSON：
   - `llm`（默认）：保持现状（平台 LLM）；作为专家时使用 Agent 自己的 `model/temperature`（未填则回退全局配置）。
   - `cli`：Codex/Trae/自定义命令行子进程。
   - `http`：OpenAI 兼容 HTTP 服务（`/chat/completions`）。
2. **会议增加专家工具快照**：创建会议可选 `expertAgentIds`，快照到新表 `meeting_experts`（含 runtime 配置），不写入 `meeting_participants`，不参与发言顺序/主持人校验/待办负责人。
3. **自主工具调用**：`speak` 阶段把会议专家暴露为 LLM tools（每个专家一个 function tool）；模型在发言中自行决定是否调用；引擎执行对应 runtime，把结果作为 `expert` 消息落库/广播，并以 `tool` 消息回传给模型继续生成最终发言。
4. **可追溯**：专家消息进入 transcript、阶段产物、总结、导出；新增 WS `expert.status` 事件展示调用中/成功/失败。

### 3.2 数据模型与迁移

`internal/store/models.go`：
```go
type Agent struct {
    // 既有字段...
    RuntimeType   string          `json:"runtimeType"`   // llm|cli|http
    RuntimeConfig json.RawMessage `json:"runtimeConfig"` // 默认 {}
}

type MeetingExpert struct {
    ID               string          `json:"id"`
    MeetingID        string          `json:"meetingId"`
    AgentID          string          `json:"agentId"` // 可空：Agent 删除后置空，快照保留
    Name             string          `json:"name"`
    Role             string          `json:"role"`
    Responsibilities string          `json:"responsibilities"`
    SystemPrompt     string          `json:"systemPrompt"`
    RuntimeType      string          `json:"runtimeType"`
    RuntimeConfig    json.RawMessage `json:"runtimeConfig"`
    Model            string          `json:"model"`
    Temperature      float64         `json:"temperature"`
    OrderIndex       int             `json:"orderIndex"`
    CreatedAt        time.Time       `json:"createdAt"`
}
```
- `MeetingDetail` 增加 `Experts []MeetingExpert`（JSON `experts`）。
- `Message.SenderType` 新增常量 `SenderTypeExpert = "expert"`（表已有 `sender_type TEXT`，无需改列）。
- `ExportResponse` 增加 `experts` 字段（保留原有 9 个顶层字段不变）。

`internal/store/db.go` 迁移：
- `agents` 表新增列（`CREATE TABLE` 定义更新 + 老库迁移）：
  ```sql
  ALTER TABLE agents ADD COLUMN runtime_type TEXT NOT NULL DEFAULT 'llm';
  ALTER TABLE agents ADD COLUMN runtime_config TEXT NOT NULL DEFAULT '{}';
  ```
  新增 `ensureColumn(ctx, db, table, column, ddl)`：查 `PRAGMA table_info(<table>)`，缺列才执行 `ALTER`；在 `Migrate` 中调用，幂等、不丢现有数据。
- 新表（`CREATE TABLE IF NOT EXISTS`，老库自动补建）：
  ```sql
  CREATE TABLE IF NOT EXISTS meeting_experts (
      id TEXT PRIMARY KEY,
      meeting_id TEXT NOT NULL REFERENCES meetings(id) ON DELETE CASCADE,
      agent_id TEXT REFERENCES agents(id) ON DELETE SET NULL,
      name TEXT NOT NULL,
      role TEXT NOT NULL,
      responsibilities TEXT NOT NULL DEFAULT '',
      system_prompt TEXT NOT NULL DEFAULT '',
      runtime_type TEXT NOT NULL DEFAULT 'llm',
      runtime_config TEXT NOT NULL DEFAULT '{}',
      model TEXT NOT NULL DEFAULT '',
      temperature REAL NOT NULL DEFAULT 0,
      order_index INTEGER NOT NULL,
      created_at TEXT NOT NULL,
      UNIQUE(meeting_id, order_index)
  );
  CREATE INDEX IF NOT EXISTS idx_meeting_experts_meeting
      ON meeting_experts(meeting_id, order_index);
  ```
- Store 变更：
  - `agents.go`：读写新列；`CreateAgent/UpdateAgent` 为空时归一化 `runtime_type='llm'`、`runtime_config='{}'`。
  - `meetings.go`：`CreateMeeting(ctx, m, participants, phases, experts []MeetingExpert) error` 单事务写入 experts；`GetMeetingDetail` 读取 experts（按 `order_index`）；新增 `ListMeetingExperts(ctx, meetingID)`；更新测试辅助与调用点。
  - `SeedDemo`：种子 Agent 显式写 `runtime_type='llm'`, `runtime_config='{}'`。

### 3.3 运行时配置格式与校验（`internal/runtime` 新包）

#### CLI 配置
```json
{
  "command": "codex",
  "args": ["exec", "--skip-git-repo-check"],
  "promptMode": "stdin",
  "workdir": "",
  "timeoutSeconds": 120,
  "env": {}
}
```
- 校验：`command` 非空；`args` 字符串数组；`promptMode` 仅 `stdin|arg`（`arg` 模式 `args` 中必须含 `{{prompt}}` 占位）；`timeoutSeconds` 1–600，默认 120；`workdir` 可空；`env` 值字符串。
- 执行：`exec.CommandContext` 直接执行，**不经过 shell**；`stdin` 模式把完整 prompt 写入 stdin；`arg` 模式将 `{{prompt}}` 替换为 prompt；`workdir` 为空时每次调用创建临时目录并在结束后清理；继承服务进程环境变量（用于 CLI 自身登录态）并合并 `env`；超时或取消时杀**进程组**；stdout 上限 64KB（超出截断并标注）；非零退出返回含 stderr 摘要的错误。
- 预设（前端可选模板，用户可编辑）：Codex CLI → `command: "codex"`, `args: ["exec", "--skip-git-repo-check"]`, `promptMode: "stdin"`；Trae CLI → `command: "trae"`, `args: []`, `promptMode: "stdin"`（如实际 CLI 不同，用户在表单中改命令/参数；不假设已安装）。

#### HTTP 配置
```json
{
  "baseUrl": "http://10.1.88.53:3425/v1",
  "model": "ollama/Qwen3.5-397B-A17B",
  "apiKeyEnv": "LLM_API_KEY",
  "timeoutSeconds": 120,
  "temperature": 0.2
}
```
- 校验：`baseUrl` 必须 `http://` 或 `https://`；`model` 非空；`timeoutSeconds` 1–600 默认 120；`temperature` 可选 0–2；`apiKeyEnv` 可选（默认 `LLM_API_KEY`），**不支持明文 apiKey 字段**；调用时从进程环境变量取值（缺失返回明确错误）。
- 调用：OpenAI 兼容 `POST {baseUrl}/chat/completions`（非流式），`Authorization: Bearer <env value>`（非空时），解析 `choices[0].message.content`；复用现有 `llm.NewOpenAIClient` 或等价实现；超时/取消/非 200 错误与现有一致。

#### 校验与工厂
- `runtime.ValidateConfig(runtimeType string, raw json.RawMessage) (normalized json.RawMessage, err error)`：
  - 空 `runtimeType` → `llm`；`llm` 仅允许空/`{}` 配置（非空返回 400）；
  - `cli`/`http` 严格按上面字段校验并规范化输出；未知字段忽略或拒绝（决定：使用 `json.Decoder.DisallowUnknownFields` 拒绝未知字段，避免配置错误静默）。
- `runtime.Manager{client llm.Client, env func(string) string}`（`env` 默认 `os.Getenv`，便于测试）：
  - `NewManager(client llm.Client) *Manager`；
  - `Resolve(spec AgentSpec) (Runtime, error)`；
  - `Invoke(ctx, spec, InvokeRequest) (InvokeResult, error)`。

#### Runtime 接口
```go
type AgentSpec struct {
    AgentID, Name, Role, Responsibilities, SystemPrompt string
    RuntimeType string
    RuntimeConfig json.RawMessage
    Model string
    Temperature float64
}
type InvokeRequest struct {
    Kind         string // 目前为 "expert_consult"
    SystemPrompt string
    UserPrompt   string
    Topic, Agenda, Protocol, PhaseKey, PhaseName string
    Question     string
}
type InvokeResult struct { Text string; Raw string; Duration time.Duration }
type Runtime interface { Invoke(ctx context.Context, req InvokeRequest) (InvokeResult, error) }
```
- `llm.go`：LLMRuntime 调全局 `llm.Client.Chat`（`KindExpert`，带 `spec.Model/Temperature`；未填则空/=0 回退全局默认）；
- `cli.go`：CLIRuntime；
- `http.go`：HTTPRuntime；
- `types.go` / `validate.go` / `manager.go`：配置类型、校验、解析。
- 测试：配置校验表；CLI 用临时可执行脚本验证 stdin/arg/超时/取消/非零退出/输出截断/临时 workdir 清理；HTTP 用 `httptest` 验证路径/鉴权/响应/错误/超时；LLM runtime 用 Mock；Manager 解析。

### 3.4 LLM Tool Calling 扩展（`internal/llm`）

保持 `Client` 接口不变（避免破坏所有既有 fake），新增可选接口：
```go
type ToolSpec struct {
    Name        string         `json:"name"`
    Description string         `json:"description"`
    Parameters  map[string]any `json:"parameters"`
}
type ToolCall struct {
    ID        string `json:"id"`
    Name      string `json:"name"`
    Arguments string `json:"arguments"`
}
type Message struct {
    Role       string     `json:"role"` // system|user|assistant|tool
    Content    string     `json:"content"`
    ToolCallID string     `json:"toolCallId,omitempty"`
    ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
}
type ChatRequest struct {
    // 既有字段...
    Tools []ToolSpec `json:"-"`
}
type AssistantTurn struct {
    Content      string
    ToolCalls    []ToolCall
    FinishReason string
}
type ToolCallingClient interface {
    Client
    // onDelta 流式回调文本增量（可 nil）；返回完整文本、工具调用与结束原因
    ChatWithTools(ctx context.Context, req ChatRequest, onDelta func(delta string) error) (AssistantTurn, error)
}
```
- 常量新增 `KindExpert = "expert"`。
- `OpenAIClient` 实现 `ChatWithTools`：
  - 请求体增加 `tools: [{type:"function", function:{name, description, parameters}}]`（仅非空时）；`Message` 序列化支持 `tool_calls`（assistant）与 `tool_call_id`（tool）；
  - 非流式解析 `choices[0].message.tool_calls`；
  - 流式解析 `choices[0].delta.tool_calls`（按 `index` 聚合 `id/function.name/function.arguments` 增量）与 `delta.content`（继续走 `onDelta`），结束返回完整 `AssistantTurn`；
  - 错误/取消/超时语义保持。
- `MockClient` 实现 `ChatWithTools`：
  - 当 `Tools` 非空且最后一条消息为 `user`，且用户内容包含任一工具名、工具描述中的专家名、`@专家` 或关键词（`专家/技术评估/风险评估/代码评审/咨询`）时，返回第一个匹配工具调用（`arguments: {"question": "<topic+phase+问题摘要>"}`），`Content` 为空；
  - 当最后一条消息为 `tool` 时，返回引用工具结果的最终发言（`结合专家意见...`），保证 Mock 演示可稳定触发自主调用；
  - 否则按现有 Mock speech 逻辑返回文本。
- `KindExpert` 的 Mock `Chat` 输出简洁专家意见（供 `llm` runtime 专家）。
- 测试：`httptest` SSE 多工具增量/非流式/Message 序列化/无 tools 回归；Mock 触发/工具结果回传/不触发；Factory 不受影响。

### 3.5 会议自主专家调用链（`internal/server/core`）

1. **会议创建**：`POST /api/environments/{id}/meetings` 请求新增可选 `expertAgentIds []string`：
   - 校验：每个 ID 存在；按传入顺序去重；manual 模式下不允许与参与人重复（400「专家工具不能同时作为参与人」）；auto 模式允许专家（专家与生成角色无关）。
   - 快照写入 `meeting_experts`（name/role/responsibilities/systemPrompt/runtimeType/runtimeConfig/model/temperature）。
   - 不传/空数组时行为与当前完全一致。
2. **会议详情/导出**：`GET /api/meetings/{id}` 返回 `experts`；导出增加 `experts` 数组（保留原字段）。
3. **引擎注入**：`MeetingEngine` 新增依赖 `ExpertInvoker`（接口由 `runtime.Manager` 实现，便于测试 fake）与 `runtimes` 管理器：
   ```go
   type ExpertInvoker interface {
       Invoke(ctx context.Context, spec runtime.AgentSpec, req runtime.InvokeRequest) (runtime.InvokeResult, error)
   }
   ```
   构造函数调整为 `NewMeetingEngine(st, client, hub, maxContextMessages, sink, experts ExpertInvoker)`；`cmd/server/main.go` 构造 `runtime.NewManager(llmClient)` 并注入；api 创建 Agent/会议时调用 `runtime.ValidateConfig`。
4. **speak 工具循环**（`meeting_engine.go` 的 `speak`，仅当 `len(experts)>0` 且 `client` 实现 `llm.ToolCallingClient` 时启用；无专家走原路径确保回归）：
   - 专家工具列表（每个专家一个 function）：
     - 名称：`consult_expert_<orderIndex>`（符合 OpenAI function 名规则；引擎维护 name→expert 映射）；
     - 描述：`专家工具：<name>（<role>）。<responsibilities>`；
     - 参数 schema：`{"type":"object","properties":{"question":{"type":"string","description":"向该专家提出的具体问题或任务"}},"required":["question"]}`。
   - 发言 system prompt 追加专家工具使用指引（`BuildSpeechPrompt` 增加可选专家列表参数或追加 system 消息）：需要代码/技术/外部视角时可调用专家工具；工具结果仅作参考，最终发言需综合并给出结论；最多调用 2 轮、每轮最多 3 个工具调用。
   - 调用 `ChatWithTools`（`KindSpeech`，流式 content 仍通过同一 `messageID` 广播 `message.delta`）：
     - 若返回 `ToolCalls`：将 assistant 消息（含 `tool_calls`）加入会话；对每个工具调用：
       - 找 expert；未知工具名 → 追加 tool 结果「未知专家工具」；
       - 广播 `expert.status`(running)；构造专家 prompt（`BuildExpertPrompt`：专家身份/SystemPrompt/职责 + 会议/阶段上下文 + 用户问题 + 最近发言）→ `ExpertInvoker.Invoke`；
       - 成功：创建 `Message{SenderType: "expert", SenderAgentID: expert.AgentID, SenderName: expert.Name, Role: expert.Role, Content: output, PhaseKey, PhaseIndex, Round=当前 round}`；落库 + 广播 `message.created`；追加到 `messages`/`phaseMessages`；广播 `expert.status`(done)；向 LLM 会话追加 `Message{Role:"tool", ToolCallID: call.ID, Content: output}`；
       - 失败/超时：广播 `expert.status`(failed, error)；写系统消息 `[专家工具调用失败: <name>: <err>]`（落库/广播）；向 LLM 会话追加 tool 结果错误文本；继续循环（不中断会议）；ctx 取消则按停止处理；
     - 追加 assistant 消息后再次调用 `ChatWithTools`（最多 2 轮工具调用）；最终 content 为空按现有 `speak` 重试逻辑处理。
   - `expert` 消息落库顺序在调用它的参与人最终消息之前；阶段产物/总结/导出自然包含专家消息；`phaseHasAgent` 改为 `phaseHasContent`（参与人或专家消息均算有内容），保证停止收尾时不会误 SKIP。
   - Host 与普通参与人同路径，可自主调用专家；阶段产物/总结不暴露专家工具（保持稳定）。
5. **WS 事件**：`internal/protocol/messages.go` 新增：
   - `TypeExpertStatus = "expert.status"`；`ExpertStatusEvent{Type, MeetingID, PhaseKey, AgentID, Name, Status, Error}`，`status: running|done|failed`；
   - 广播在专家调用前后；前端处理并展示。
6. **Prompt 构建**（`prompt_builder.go`）：
   - 新增 `BuildExpertPrompt(meeting, phase, expert, question, phaseMessages, priorArtifacts, unresolvedIssues, maxContextMessages) (systemPrompt, userPrompt string)`；
   - 新增 `BuildExpertToolGuidance(experts)` 供发言 system prompt 追加；
   - 现有 `BuildSpeechPrompt` 保持无专家时输出不变（测试回归）。
7. **停止/恢复/失败**：
   - 停止/取消时 `runCtx` 传递到 tool loop/CLI/HTTP，CLI 杀进程组；当前阶段有参与人或专家消息则补产物 DONE，否则 SKIPPED；后续 SKIPPED 后总结；
   - 专家失败不使会议失败；总结失败逻辑不变；
   - 重启恢复逻辑不变（`meeting_experts` 随会议保留）。

### 3.6 API 与前端变更

- **API DTO/校验**：
  - `agentRequest` 增加 `runtimeType`（空默认 `llm`）、`runtimeConfig`（`json.RawMessage`，空默认 `{}`）；`handleCreateAgent/handleUpdateAgent` 调 `runtime.ValidateConfig`，失败 400；响应 Agent 带两字段；
  - 创建会议请求增加 `expertAgentIds`；校验与快照见 3.5；
  - `GET /api/meetings/{id}`、导出响应增加 `experts`；
  - 无新端点（自主工具调用由引擎在会议执行中完成）。
- **`web/src/lib/protocol.ts`**：
  - `Agent` 增加 `runtimeType`、`runtimeConfig`；`AgentRequest` 增加可选字段；新增 `RuntimeType`、`CLIConfig`、`HTTPConfig`、`MeetingExpert`、`ExpertStatusEvent`、`SenderType` 增加 `"expert"`、`CreateMeetingRequest.expertAgentIds?`、`MeetingDetail.experts`、`ExportResponse.experts`；
  - `WS_EVENT_TYPES` 增加 `expert.status`；`ServerEvent` 联合增加 `ExpertStatusEvent`。
- **`web/src/components/AgentForm.tsx`**：
  - 新增运行时类型选择（平台模型 / CLI 子进程 / OpenAI 兼容 HTTP）；
  - CLI 表单：预设按钮（Codex CLI / Trae CLI / 自定义）、command、args（每行一个参数）、promptMode、workdir、timeoutSeconds、env（KEY=VALUE 每行）；提示“将执行本机命令，请确认安全与工作目录”；
  - HTTP 表单：baseUrl、model、apiKeyEnv（默认 LLM_API_KEY）、temperature、timeoutSeconds；
  - `llm` 保留原模型/温度字段；编辑时从 `runtimeConfig` 反解析；前端校验与后端一致（必填、数字范围、URL 方案）。
- **`web/src/app/agents/page.tsx`**：卡片展示运行时徽标与摘要（如 `CLI: codex exec` / `HTTP: model @ host`）。
- **`web/src/components/MeetingSetup.tsx`、环境详情页**：新增可选“专家工具（不占参与人席位，由 Agent 发言时自主调用）”多选（从 Agent 库加载，显示运行时徽标；已选为参与人的 Agent 禁选/提示）；提交 `expertAgentIds`。
- **会议室页 `web/src/app/meetings/[id]/page.tsx` + `MessageBubble.tsx`**：
  - 顶部/侧栏展示专家工具列表（名称/角色/运行时/当前状态）；
  - 处理 `expert.status` 事件显示“调用中/完成/失败”；
  - 专家消息特殊样式与徽标（“专家工具”），与参与人/系统消息区分；导出包含 experts。
- **`web/src/lib/labels.ts`**：补充运行时类型、专家状态、senderType 中文文案。

## 4. 分阶段实施计划

### P8：运行时适配层 + Agent 运行时接入
- **Backend**：
  - 新增 `internal/runtime/{types,validate,manager,llm,cli,http}.go` 及测试；
  - `internal/store/{models,db,agents}.go`：Agent 新字段、`ensureColumn` 迁移、CRUD 读写、SeedDemo 默认值；store 测试补旧库迁移用例；
  - `internal/llm/`：新增 `KindExpert`、Mock 专家回复（tool 扩展留到 P9 一起实现，避免两次改接口；或 P8 先做 `KindExpert`）；
  - `internal/server/api/{dto,agents}.go`：runtime 字段校验/持久化；API 测试补 runtime 校验与默认值；
  - `cmd/server/main.go`：构造 `runtime.Manager`（P9 注入引擎；P8 先供 API 校验，或直接传引擎留接口）。
- **Frontend**：`protocol.ts` 类型、`AgentForm.tsx` 运行时表单、`agents/page.tsx` 徽标、`labels.ts`。
- **Docs/验收**：更新 `p1.sh`（9 张表 + agents 新列检查）、新增 `scripts/acceptance/p8.sh`（Agent runtime CRUD 校验、旧请求默认 llm、CLI 假脚本可被 runtime 单元测试覆盖、前端 tsc/build + `/agents` DOM 运行时徽标）；更新 PRD/测试计划；写 `docs/milestone-reports/p8.md`。

### P9：LLM Tool Calling + 会议专家工具自主调用
- **Backend**：
  - `internal/llm/{client,mock}.go`：`ToolSpec/ToolCall/AssistantTurn/ToolCallingClient/ChatWithTools`、OpenAI 非流式/流式 tool_calls 解析、Message 序列化、Mock 触发策略、测试；
  - `internal/store/{models,db,meetings}.go`：`MeetingExpert`、`meeting_experts` 表、`CreateMeeting` experts 参数、`GetMeetingDetail`/`ListMeetingExperts`、导出 experts；
  - `internal/protocol/messages.go`：`expert.status` 事件与测试；
  - `internal/server/core/{meeting_engine,prompt_builder}.go`：`ExpertInvoker` 注入、speak 工具循环、专家 prompt、`phaseHasContent`、停止/失败处理；
  - `internal/server/api/{dto,meetings,router}.go`：`expertAgentIds` 校验/快照、详情/导出 experts；API 测试；
  - `cmd/server/main.go`：`runtime.Manager` 注入引擎；
  - 测试：`meeting_engine_test.go` fake `ToolCallingClient` + fake `ExpertInvoker`（成功/失败/多工具/最多 2 轮/停止/无专家回归）；runtime CLI/HTTP 已测；Mock 端到端工具调用。
- **Frontend**：`MeetingSetup.tsx` 专家多选、会议室专家面板/`expert.status`/专家消息样式、`protocol.ts` 更新、`labels.ts`；tsc/build。
- **Docs/验收**：新增 `scripts/acceptance/p9.sh`（创建 CLI 假脚本专家 Agent + 会议选专家 + Mock 触发自主调用：断言专家消息落库/广播、参与人最终发言引用专家结果、阶段产物/总结/导出包含、无专家回归、非法专家校验 400、UI DOM 专家区）；更新 `p4.sh` 回归（无专家路径必须保持通过）；更新 PRD/演示剧本/测试计划；`docs/milestone-reports/p9.md`。

### P10：全量回归、真实冒烟与文档
- 新增 `scripts/acceptance/p10.sh`：`go test ./...`、`go test -race ./internal/runtime/... ./internal/server/core/... ./internal/server/ws/...`、`web tsc/build`、`p0.sh`–`p9.sh` 全量回归、文档/报告检查、清理检查；
- 真实冒烟：
  - **HTTP 专家**：配置 `runtimeType=http`、`baseUrl=http://10.1.88.53:3425/v1`、`model=ollama/Qwen3.5-397B-A17B`、`apiKeyEnv=LLM_API_KEY`；创建会议（议题含“技术风险/专家评估”以触发工具调用）观察真实模型是否自主调用专家；若模型未主动调用，调整发言系统提示中的工具使用指引并复测（不硬编码强制调用）；
  - **CLI 专家**：自动化使用 `/bin/sh` fake 脚本；真实 Codex/Trae 需用户在 WSL/宿主提供可执行命令与参数（当前 `command -v codex/trae` 均不存在），文档给出配置示例与手动验证步骤，不作为自动化硬门槛；
- 更新 `README.md`（Agent 运行时配置、Codex/Trae CLI 示例、HTTP 示例、安全提示、演示专家流程）、`docs/prd.md`、`docs/acceptance-criteria.md`（新增 P8–P10 门）、`docs/demo-script.md`、`docs/test-plan.md`、`docs/milestone-reports/p10.md`；
- 最终验收矩阵：P0–P10 全绿，给出已知限制（真实 Codex/Trae CLI 未安装、CLI 具有本机执行权限、仅 OpenAI 兼容 HTTP）。

## 5. 关键决策与假设

1. **通用适配器**：`runtimeType=llm|cli|http`；Codex/Trae 通过 CLI 预设或 HTTP 兼容服务接入，不绑定具体厂商 SDK。
2. **专家不占席位**：单独 `meeting_experts` 快照表，不修改 `meeting_participants` 语义；不参与 speakOrder/主持人/待办负责人。
3. **自主调用**：通过 OpenAI 兼容 tool calling 实现；`speak` 的 LLM 决定调用；Mock 提供确定性触发策略便于离线验收。
4. **工具调用上限**：每次发言最多 2 轮工具调用、每轮最多 3 个调用；专家输出进入 transcript/阶段产物/总结；失败写系统消息并继续，不使会议失败。
5. **密钥**：HTTP runtime 只保存 `apiKeyEnv`（环境变量名），不存明文 key、不返回 key；CLI 继承服务进程环境（用于 CLI 登录态），额外 env 可配置但会存 DB（文档警告不要放敏感值）。
6. **安全边界**：CLI 无 shell、超时/取消杀进程组、输出截断、默认临时 workdir；但外部 CLI 自身可能读写其工作目录/网络，MVP 由用户配置可信命令与目录，平台不提供强沙箱。
7. **向后兼容**：`runtimeType` 缺省 `llm`、`runtimeConfig` 缺省 `{}`、`expertAgentIds` 缺省空；无专家会议完全走现有路径；旧库通过 `ensureColumn`/`CREATE TABLE IF NOT EXISTS` 升级。
8. **环境限制**：当前 WSL 未安装 codex/trae；真实 CLI 验证需用户提供命令；当前网关仅 Qwen，HTTP 专家可用 Qwen 冒烟验证适配层。

## 6. 验证步骤

1. **单元/集成**：
   - `go test -count=1 ./internal/runtime/... ./internal/llm/... ./internal/store/... ./internal/server/...`
   - `go test -count=1 ./...`
   - `go test -race -count=1 ./internal/runtime/... ./internal/server/core/... ./internal/server/ws/...`
   - 覆盖：配置校验、CLI stdin/arg/超时/失败/取消/临时目录清理/输出截断、HTTP httptest、LLM tool_call 非流式/流式解析、Mock 触发策略、Agent runtime CRUD/迁移、meeting_experts 快照/级联/SET NULL、speak 工具循环/失败/停止/无专家回归、API 校验、导出。
2. **前端**：`cd web && npx tsc --noEmit && npm run build`；`p5.sh`/`p6.sh` 回归；新增 p8/p9 含 `/agents` 运行时徽标、会议设置专家多选、会议室专家消息/状态的 DOM 断言（无头 Chromium）。
3. **验收脚本**：更新 `p1.sh`（9 表 + 新列）；新增 `p8.sh`、`p9.sh`、`p10.sh`；回归 `p0.sh`–`p7.sh` 全部通过；p10 全量执行约需更长（p0–p9）。
4. **真实冒烟**：
   - HTTP 专家：用 `10.1.88.53:3425` + `ollama/Qwen3.5-397B-A17B` 作为 HTTP runtime，验证自主 tool call、专家消息落库、总结包含专家意见；
   - CLI 专家：自动化用 fake CLI；若用户提供 `codex`/`trae` 命令，配置表单填入 command/args/promptMode 做手动冒烟并记录；
   - 现有 Mock 演示（无专家）保持可用。
5. **人工验收（可选）**：`./start.sh` 后在 `/agents` 新建 CLI/HTTP 专家 Agent → 环境发起会议选择专家工具 → 开始会议观察专家调用状态与专家消息 → 确认开工；按更新后的 `docs/demo-script.md` 走查。

## 7. 风险与缓解

- **模型不主动调用工具**：在发言 system prompt 中明确专家工具适用场景；Mock 用确定触发策略保证可验收；真实 LLM 行为通过真实冒烟观察与调优提示词。
- **Codex/Trae CLI 形态差异**：generic CLI config + 可编辑预设；不硬编码参数；真实接入时按实际 CLI 调整；若某产品无 CLI，则用 HTTP/OpenAI 兼容服务接入。
- **已有数据迁移**：`ensureColumn` 幂等 + 新表 `IF NOT EXISTS`；p1/store 测试覆盖旧 schema 升级；不破坏现有会议/Agent。
- **安全性**：CLI 直接 exec 无 shell、超时杀进程组、输出限制、默认临时目录；HTTP 密钥只读环境变量；文档明确外部 CLI 权限风险。
- **兼容性回归**：无专家会议路径完全复用现有测试；`p0`–`p7` 全量回归作为硬门。
