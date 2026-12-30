# 工具插件开发指南

本文档面向需要接入新的外部工具 / 机器人执行器的开发者，说明平台工具插件 SPI、内置插件、`remote` HTTP 协议、如何编写自定义 `robot` 插件以及验证方式。

## 1. 概述

平台采用「编译期注册 + 通用外部协议」的可插拔工具体系：

- **Go SPI**：`internal/tools` 定义 `Plugin` 与 `Tool` 两个接口，插件通过 `tools.Registry` 注册。
- **内置插件**：`llm`（平台模型）、`cli`（Codex/Trae 等 CLI 子进程）、`http`（OpenAI 兼容模型服务）、`remote`（通用外部工具/机器人 HTTP 服务）。
- **零代码 / 零改核心**：新增工具类型只需实现 `Plugin` + `Tool` 并注册；`GET /api/tool-types`、Agent 表单动态渲染、会议 `toolAgentIds` 校验/快照、会议引擎 LLM Tool Calling 循环都只消费描述符与 `Capability`，无需修改引擎、数据库或前端。
- **机器人优先**：机器人在未确定专属协议前，可直接用 `remote` 插件以 HTTP 服务形式接入；确定协议后可实现专属 `robot` 插件（如 ROS 2 / VDA 5050 / 具身模型能力）。

## 2. SPI 定义

```go
// internal/tools/types.go
type Plugin interface {
    Descriptor() Descriptor
    ValidateConfig(raw json.RawMessage) (normalized json.RawMessage, err error)
    Build(spec AgentSpec) (Tool, error)
}

type Tool interface {
    Capabilities() []Capability
    Invoke(ctx context.Context, req Invocation) (Result, error)
}
```

关键数据结构（简化）：

```go
type Descriptor struct {
    Type          string          // 工具类型唯一标识（如 llm/cli/http/remote/robot）
    Label         string          // 前端下拉展示名称
    Description   string          // 说明文案
    Builtin       bool            // 内置 true，第三方 false
    ConfigFields  []ConfigField   // 驱动前端动态表单
    DefaultConfig json.RawMessage // 默认配置 JSON 对象
    Presets       []Preset        // 快速预设（如 Codex CLI / Trae CLI）
    Capabilities  []Capability    // 工具能力声明（也可由配置动态声明，如 remote）
}

type ConfigField struct {
    Key         string   `json:"key"`
    Label       string   `json:"label"`
    Kind        string   `json:"kind"` // string|text|number|boolean|select|json
    Placeholder string   `json:"placeholder,omitempty"`
    Help        string   `json:"help,omitempty"`
    Required    bool     `json:"required,omitempty"`
    Default     any      `json:"default,omitempty"`
    Options     []string `json:"options,omitempty"`
}

type Capability struct {
    Name        string         `json:"name"`        // 如 consult/get_status/perform_skill
    Description string         `json:"description"`
    InputSchema map[string]any `json:"inputSchema"` // JSON Schema（至少 {"type":"object","properties":{...}}）
}

type Invocation struct {
    Capability string          // 被调用的能力名
    Arguments  json.RawMessage // LLM 生成的 JSON 参数
    Agent      AgentSpec       // 工具 Agent 快照
    Context    CallContext     // 会议上下文（会议/阶段/最近发言/前序产物/未决问题）
}

type Result struct {
    Text string          // 回传 LLM 的文本（超 8KB 由引擎截断）
    Data json.RawMessage // 可选结构化数据
}
```

## 3. 注册与配置校验

在 `internal/tools/plugins/register.go` 中注册：

```go
func RegisterAll(r *tools.Registry, client llm.Client) error {
    builtins := []tools.Plugin{
        NewLLMPlugin(client),
        NewCLIPlugin(),
        NewHTTPPlugin(),
        NewRemotePlugin(),
        // NewRobotPlugin(), // 新增专属 robot 插件时追加
    }
    for _, p := range builtins {
        if err := r.Register(p); err != nil {
            return err
        }
    }
    return nil
}
```

`Registry` 负责：类型唯一性校验、按类型查找插件、调用 `ValidateConfig` 规范化配置（Agent 创建/更新返回 400 时携带插件错误信息）、按 Agent 快照 `Build` 工具实例。`ValidateConfig` 应返回**规范化后的 JSON 对象**（补默认值、去掉首尾空白等），不要在其中执行真实外部调用。

## 4. 内置插件说明

### 4.1 `llm`

- 能力：`consult`（参数 `question: string`）。
- 配置：无（保存为 `{}`），模型/温度沿用 Agent 顶层字段。
- 用途：把平台模型自身作为专家工具被参会 Agent 咨询。

### 4.2 `cli`（Codex CLI / Trae CLI）

配置字段：

| key | 说明 |
|---|---|
| `command` | 可执行文件路径或命令名（必填） |
| `args` | 参数数组；`promptMode=arg` 时须包含 `{{prompt}}` 占位符 |
| `promptMode` | `stdin`（默认）或 `arg` |
| `workdir` | 可选工作目录；为空时使用临时目录并在调用后清理 |
| `timeoutSeconds` | 1–600，默认 120 |
| `env` | 可选附加环境变量对象（`KEY: VALUE`） |

预设：

- **Codex CLI**：`command=codex`、`args=["exec","--skip-git-repo-check"]`、`promptMode=stdin`、`timeoutSeconds=120`。
- **Trae CLI**：`command=trae`、`promptMode=stdin`、`timeoutSeconds=120`。

安全行为：直接 `exec` 无 shell；超时/取消杀进程组；stdout 超过 64KB 截断；默认临时 workdir 自动清理；stderr 摘要用于错误信息。

### 4.3 `http`

配置字段：`baseUrl`（OpenAI 兼容 `/chat/completions` 根地址）、`model`、`apiKeyEnv`（环境变量名）、`timeoutSeconds`（1–600，默认 120）。能力：`consult`。`apiKeyEnv` 为空时可不携带鉴权；平台不会存储/回显明文密钥。

### 4.4 `remote`（推荐机器人先接入方式）

能力由配置 `capabilities` 动态声明，示例：

```json
{
  "baseUrl": "http://127.0.0.1:9000",
  "invokePath": "/invoke",
  "apiKeyEnv": "REMOTE_TOOL_API_KEY",
  "timeoutSeconds": 30,
  "capabilities": [
    {
      "name": "get_status",
      "description": "查询机器人状态",
      "inputSchema": { "type": "object", "properties": {} }
    },
    {
      "name": "perform_skill",
      "description": "下发机器人技能",
      "inputSchema": {
        "type": "object",
        "properties": { "skill": { "type": "string" } },
        "required": ["skill"]
      }
    }
  ]
}
```

约束：

- `baseUrl` 必须以 `http://` 或 `https://` 开头；`invokePath` 默认 `/invoke`。
- `capabilities` 至少 1 项；`name` 匹配 `^[a-zA-Z0-9_-]{1,64}$` 且不重复；每项必须有 JSON 对象 `inputSchema`。
- 启用 `apiKeyEnv` 时，环境变量必须存在于服务进程，否则调用失败并给出明确错误（不会发送空 Bearer）。

## 5. remote 协议

请求：`POST {baseUrl}{invokePath}`，`Content-Type: application/json`，可选 `Authorization: Bearer <API_KEY>`。

```json
{
  "capability": "get_status",
  "arguments": {},
  "agent": {
    "agentId": "agent-id",
    "name": "园区巡检机器人",
    "role": "实体机器人执行器",
    "responsibilities": "查询状态与下发技能",
    "systemPrompt": "...",
    "toolType": "remote",
    "model": "..."
  },
  "context": {
    "meetingId": "meeting-id",
    "topic": "P10 机器人网关专家接入评估",
    "agenda": "...",
    "protocol": "planning",
    "phaseKey": "propose",
    "phaseName": "方案提出",
    "goal": "...",
    "instructions": "...",
    "transcript": [
      { "senderType": "agent", "senderName": "产品经理", "role": "...", "content": "...", "phaseKey": "frame", "round": 1 }
    ],
    "priorArtifacts": [
      { "phaseKey": "frame", "phaseName": "议题与约束对齐", "summary": "...", "keyFindings": [], "decisions": [], "unresolvedIssues": [] }
    ],
    "unresolvedIssues": []
  }
}
```

响应（HTTP 2xx，JSON）：

```json
{ "text": "ROBOT_STATUS_ONLINE battery=87 task=idle", "data": { "battery": 87 } }
```

`text` 与 `data` 至少一个非空；响应体上限 1MB；非 2xx/网络错误/超时（上下文取消优先识别）会转为工具失败并让会议继续（写入系统消息）。

最小 Python 机器人网关示例：

```python
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json

class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        if self.path != "/invoke":
            self.send_response(404); self.end_headers(); return
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        if body.get("capability") == "get_status":
            out = {"text": "ROBOT_STATUS_ONLINE battery=87 task=idle"}
        elif body.get("capability") == "perform_skill":
            out = {"text": "ROBOT_SKILL_ACCEPTED"}
        else:
            out = {"text": "ROBOT_UNKNOWN_CAPABILITY"}
        data = json.dumps(out).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

ThreadingHTTPServer(("127.0.0.1", 9000), Handler).serve_forever()
```

## 6. 编写自定义 `robot` 插件骨架

当机器人能力需要原生协议（ROS 2 / VDA 5050 / 私有 SDK）时，新增编译期插件，例如 `internal/tools/plugins/robot.go`：

```go
package plugins

import (
    "context"
    "encoding/json"
    "fmt"
    "strings"

    "agentplatform/internal/tools"
)

type RobotPlugin struct{}

var _ tools.Plugin = (*RobotPlugin)(nil)

func NewRobotPlugin() *RobotPlugin { return &RobotPlugin{} }

func (p *RobotPlugin) Descriptor() tools.Descriptor {
    return tools.Descriptor{
        Type:        "robot",
        Label:       "内置机器人插件",
        Description: "通过机器人网关/SDK 执行状态查询与技能下发",
        Builtin:     true,
        ConfigFields: []tools.ConfigField{
            {Key: "endpoint", Label: "机器人网关地址", Kind: tools.ConfigFieldKindString, Required: true, Placeholder: "http://127.0.0.1:9000"},
            {Key: "robotId", Label: "机器人 ID", Kind: tools.ConfigFieldKindString, Placeholder: "robot-001"},
            {Key: "timeoutSeconds", Label: "超时（秒）", Kind: tools.ConfigFieldKindNumber, Default: 30},
        },
        DefaultConfig: json.RawMessage(`{"endpoint":"","robotId":"","timeoutSeconds":30}`),
        Capabilities: []tools.Capability{
            {Name: "get_status", Description: "查询机器人状态", InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}},
            {Name: "perform_skill", Description: "下发机器人技能", InputSchema: map[string]any{
                "type": "object",
                "properties": map[string]any{"skill": map[string]any{"type": "string"}},
                "required":   []string{"skill"},
            }},
        },
    }
}

type robotConfig struct {
    Endpoint       string `json:"endpoint"`
    RobotID        string `json:"robotId"`
    TimeoutSeconds int    `json:"timeoutSeconds"`
}

func parseRobotConfig(raw json.RawMessage) (robotConfig, error) {
    var cfg robotConfig
    if err := tools.DecodeConfig(raw, &cfg); err != nil {
        return robotConfig{}, fmt.Errorf("robot 配置格式错误: %w", err)
    }
    cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
    if cfg.Endpoint == "" {
        return robotConfig{}, fmt.Errorf("endpoint 不能为空")
    }
    if cfg.TimeoutSeconds == 0 {
        cfg.TimeoutSeconds = 30
    }
    if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 600 {
        return robotConfig{}, fmt.Errorf("timeoutSeconds 必须在 1 到 600 之间")
    }
    return cfg, nil
}

func (p *RobotPlugin) ValidateConfig(raw json.RawMessage) (json.RawMessage, error) {
    cfg, err := parseRobotConfig(raw)
    if err != nil {
        return nil, err
    }
    return tools.MarshalConfig(cfg)
}

func (p *RobotPlugin) Build(spec tools.AgentSpec) (tools.Tool, error) {
    cfg, err := parseRobotConfig(spec.ToolConfig)
    if err != nil {
        return nil, err
    }
    return &robotTool{cfg: cfg, spec: spec}, nil
}

type robotTool struct {
    cfg  robotConfig
    spec tools.AgentSpec
}

func (t *robotTool) Capabilities() []tools.Capability { return NewRobotPlugin().Descriptor().Capabilities }

func (t *robotTool) Invoke(ctx context.Context, inv tools.Invocation) (tools.Result, error) {
    // 在此接入 ROS 2 / VDA 5050 / 机器人 SDK；以下为伪代码：
    // resp, err := t.client.Do(ctx, inv.Capability, inv.Arguments)
    // return tools.Result{Text: resp.Text, Data: resp.Data}, err
    return tools.Result{}, fmt.Errorf("robot 插件尚未实现能力 %s（robotId=%s）", inv.Capability, t.cfg.RobotID)
}
```

注册后即可：

1. `GET /api/tool-types` 自动出现 `robot` 描述符，`/agents` 通用表单自动渲染 `endpoint/robotId/timeoutSeconds`（内置 `llm/cli/http/remote` 之外新类型走通用表单分支）。
2. Agent 创建/更新时 `ValidateConfig` 自动生效，非法配置返回 400。
3. 会议创建时 `toolAgentIds` 选择该 Agent，`meeting_tools` 固化快照。
4. 会议引擎发言时把 `get_status/perform_skill` 作为 OpenAI tools 下发，由模型自主调用，结果落库为 `senderType=tool` 消息并广播 `tool.status`。

## 7. 工具调用语义（引擎保证）

- 每次参与人发言最多 **2 轮** 工具调用，每轮最多 **3 个** 工具调用（工具消息计为当轮发言记录的一部分，不重复占用参与人轮次）。
- 工具结果截断 **8KB** 回灌 LLM 生成最终发言；参与人最终发言仍作为 `senderType=agent` 消息落入同一轮。
- 工具调用失败：写入 `senderType=system` 的失败说明消息并继续，不中断会议；`tool.status` 的 `failed` 事件携带 `error`。
- 会议停止（`POST /stop`）会取消正在进行的工具调用（CLI 杀进程组、HTTP/remote 取消请求上下文）。
- 无工具会议（`toolAgentIds` 为空/缺省）完全走原有路径，消息数、导出结构（原 9 字段）、前端展示与回归脚本保持不变（导出仅新增 `tools: []`）。

## 8. 测试与验证清单

新增插件时至少补充：

1. **单测**：`Descriptor` 字段完整、`ValidateConfig` 正常/异常、`Build`、`Invoke` 成功/失败/超时/取消/参数非法。
2. **API 插拔测试**：参考 `internal/server/api/tool_pluggability_test.go`（自定义 `robot-gateway` 插件：`/api/tool-types` 出现描述符、Agent 校验与会议快照无需改代码）。
3. **引擎插拔测试**：参考 `internal/server/core/robot_pluggability_test.go`（自定义能力 `get_status`/`perform_skill`，验证工具规格、调用、消息落库、WS 事件、上下文透传）。
4. **运行时冒烟**：`scripts/acceptance/p10.sh` 演示了 `remote` 插件 + 本地模拟机器人网关的完整链路（16 次 `/invoke` 请求、32 条消息、WS 事件、详情/导出、通用表单 DOM）。
5. **回归**：`go test ./...`、`go test -race`、`go vet` 以及 `p0.sh`–`p10.sh`。

## 9. 手动验证 Codex / Trae CLI（可选）

当前验收环境未安装 `codex` / `trae` 命令，自动化使用 CLI 假脚本验证同等配置形态。若本机已安装：

```bash
# 1) 启动（Mock 或真实 LLM 均可）
./start.sh

# 2) 在 /agents 新建 Agent：
#    工具类型选择「CLI 子进程（cli）」→ 点击「Codex CLI」或「Trae CLI」预设 → 保存
#    确认 command 为 codex/trae（必要时填绝对路径与 args）

# 3) 在环境「发起会议」勾选该工具 Agent，议题示例：
#    「请专家评估本次改动方案的技术风险（使用代码评审工具）」

# 4) 进入会议室点击「开始会议」，观察：
#    - 工具面板出现该工具与调用状态（调用中/已完成/已调用 N 次）
#    - 发言中出现「工具」徽标消息（内容来自 CLI 输出）
#    - 参与人后续发言引用工具意见
#    - 结束后导出 JSON 的 tools/transcript 字段完整
```

可通过 API 验证同样流程：

```bash
curl -s http://localhost:8080/api/tool-types | python3 -m json.tool | grep -A 20 '"cli"'
```

## 10. 安全与最佳实践

- 仅注册可信插件；CLI 与 remote 动作可能触达真实系统/机器人，平台当前不提供强沙箱。
- 密钥只通过环境变量名引用（`apiKeyEnv`），不要写入 Agent 配置、会议快照或导出文件。
- 面向机器人的 capability 优先提供只读能力并限制参数（JSON Schema `required`/`enum`），动作类能力需配合业务侧权限与急停策略。
- `Result.Text` 面向 LLM，应简洁、结构化、避免超过 8KB；大对象放 `Result.Data`。
- 插件应尊重 `ctx` 取消与超时，避免阻塞会议停止/重试总结。
