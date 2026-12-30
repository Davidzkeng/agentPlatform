# 智能体大脑协作平台

面向「机器人大脑中的 Agent」的环境与会议协作平台先行模块：**创建 Agent → 创建环境并拉入 Agent → 发起会议 → 按 AgendaFlow 风格四阶段协议自动讨论 → 输出阶段产物 / 总结 / 未决问题 / 完成检查 / 待办 → 人工确认并开工 → 开工任务看板**。

同时提供**可插拔工具插件体系**：Agent 可配置为工具型 Agent（平台模型 / CLI 子进程 / HTTP 模型服务 / 外部工具服务），由参会 Agent 在发言时通过 LLM Tool Calling 自主调用；Codex CLI、Trae CLI 等外部工具以 CLI 预设接入，机器人可先通过 `remote` 通用 HTTP 协议零代码接入，后续再替换为专属 `robot` 插件。

- 后端：Go（chi + gorilla/websocket + SQLite modernc，无 CGO）
- 前端：Next.js 16 App Router + React 19 + TypeScript
- LLM：OpenAI 兼容接口；无 Key 时自动使用 Mock 确定性模拟（离线可演示）
- 工具插件：内置 `llm` / `cli` / `http` / `remote`，`GET /api/tool-types` 描述符驱动前端动态表单
- 默认中文界面，MVP 无鉴权，单实例本地部署

## 快速开始（开箱即用，Mock 模式）

环境要求：Go 1.25+、Node.js 20+（本地验证为 Node 26 / npm 11）。

```bash
cd /home/david/work/agentPlatform
./start.sh
```

`start.sh` 会：构建 Go server（`bin/server`）→ 启动后端（默认 `http://localhost:8080`）→ 首次进入 `web/` 时执行 `npm install` → 启动 Next.js 开发服务（默认 `http://localhost:3000`）。

首次启动且数据库为空（`SEED_DEMO=true`）会自动写入演示数据：

- 4 个演示 Agent：项目经理（主持人/项目经理）、产品经理、研发负责人、测试负责人
- 1 个演示环境：产品周会（4 名成员）

打开 `http://localhost:3000` 即可开始。

自定义端口（可选）：

```bash
PORT=18080 WEB_PORT=13000 ./start.sh
```

`start.sh` 会自动把 `NEXT_PUBLIC_API_BASE` / `NEXT_PUBLIC_WS_BASE` 指向对应后端端口。

停止：终端 `Ctrl+C`（脚本会停止后台 Go server）。

## 配置真实 LLM（可选）

复制示例配置并按需填写：

```bash
cp .env.example .env
```

编辑 `.env`：

```dotenv
LLM_MODE=live             # auto | live | mock；auto 在配置了 key 时走真实 LLM，否则走 Mock
LLM_BASE_URL=https://api.openai.com/v1
LLM_API_KEY=sk-...
LLM_MODEL=gpt-4o-mini
LLM_TIMEOUT=120s
MAX_CONTEXT_MESSAGES=40
SEED_DEMO=true
```

重新执行 `./start.sh`。`LLM_MODE=live` 但未配置 `LLM_API_KEY` 时服务会在启动时明确报错；不配置 `.env` 时默认 Mock 模式。

> WSL 环境提示：若 AI 网关运行在 Windows 宿主上，WSL 内的 `127.0.0.1` 指向 WSL 自身，需改用 WSL 默认网关地址：
> 或使用宿主机可达 IP（例如 `http://10.1.88.53:3425/v1`）。

## Docker Compose（可选）

```bash
docker compose up --build
```

- Web：`http://localhost:3000`，API：`http://localhost:8080`
- 数据持久化：`./data/agentplatform.db`
- 修改端口：`PORT=18080 WEB_PORT=13000 docker compose up --build`（Web 构建参数 `NEXT_PUBLIC_API_BASE` 会随之传入）
- 真实 LLM：在 shell 或 `.env` 中提供 `LLM_API_KEY` 等变量，compose 会透传给 server
- 停止：`docker compose down`

## 演示剧本（Mock 模式）

完整逐步剧本见 [docs/demo-script.md](docs/demo-script.md)。核心流程：

1. 打开「产品周会」环境，点击「发起会议」。
2. 议题填「Q1 版本上线计划」，协议选「自动路由」，角色模式选「手动」并全选 4 个 Agent，主持人选项目经理，每阶段轮数保持 1。
3. 创建后进入会议室：顶部显示自动路由协议 `planning` 与理由、4 个阶段 `frame → propose → challenge → converge`。
4. 点击「开始会议」：实时展示各阶段发言（流式）、每阶段结束生成阶段产物卡片。
5. 全部阶段完成后进入总结确认：展示总结、要点、决议、未决问题、完成检查与待办。可编辑待办标题/描述/负责人/优先级或删除某条。
6. 点击「确认并开工」：会议变为已确认，待办置为 `OPEN`；打开「开工任务」看板按负责人查看。
7. 会议室右上角可「导出 JSON」（AgendaFlow 风格结果）。
8. 可选工具演示：在「Agent 库」新建工具 Agent（如 `cli` 选 Codex CLI 预设或 `remote` 填机器人网关），回到环境「发起会议」勾选该工具；议题包含「专家/技术评估/风险」时观察会议室工具面板、「工具」消息与参与人引用工具意见（详见 [docs/demo-script.md](docs/demo-script.md)）。

## 核心概念与协议

- **Agent**：可复用的智能体（名称、角色、分工、System Prompt、模型参数）；`toolType`/`toolConfig` 决定其作为工具时的接入方式（默认 `llm`/`{}`）。
- **Environment**：对应现实空间/场合的环境，包含成员 Agent。
- **Meeting**：环境内的一次会议，创建时固化协议、参与人快照、工具快照（`meeting_tools`）、4 个阶段定义。
- **MeetingProtocol**：`planning` / `problem_solving` / `verification` / `decision_selection`（自动路由，可手动指定）。
- **四阶段**：`frame`（议题与约束对齐）→ `propose`（观点与方案提出）→ `challenge`（交叉质询与修复）→ `converge`（收敛与产出）；每阶段执行 `phaseRounds` 轮（默认 1，范围 1–3）。
- **角色模式**：`manual` 使用环境成员；`auto` 由 LLM 生成 2–8（默认 4）个互补角色并固化为参与人快照（不写入 Agent 库）。
- **阶段产物**：每阶段结束后生成 `{summary, keyFindings, decisions, unresolvedIssues}` 并落库。
- **总结与开工**：总结输出 `summary/keyPoints/decisions/unresolvedIssues/completionCheck/actionItems`；确认后待办置 `OPEN` 即「开工」。
- **工具（Tool）**：不占会议参与人席位的专家工具快照；参会 Agent 发言时由 LLM 自主决定是否调用，工具结果以 `senderType=tool` 消息落库并广播 `tool.status`。

状态机：

- Meeting：`DRAFT → RUNNING → SUMMARIZING → AWAITING_CONFIRMATION → CONFIRMED`；异常 `SUMMARIZING → FAILED →（重试总结）SUMMARIZING`
- MeetingPhase：`PENDING → RUNNING → DONE / SKIPPED`
- ActionItem：`PENDING_CONFIRM → OPEN`（预留 `IN_PROGRESS → DONE`）

## 工具插件（Codex / Trae / 机器人可插拔接入）

### 概念与链路

- **SPI**：`internal/tools` 定义 `Plugin`（`Descriptor/ValidateConfig/Build`）与 `Tool`（`Capabilities/Invoke`）；内置插件在 `plugins.RegisterAll` 编译期注册。
- **内置类型**：
  - `llm`：平台模型工具，沿用 Agent 顶层模型与温度，能力 `consult`（无额外配置）。
  - `cli`：直接 `exec` 本机命令（不经 shell），支持 `stdin`/`arg` 提示模式、超时/取消杀进程组、输出 64KB 截断、临时 workdir 自动清理；预设含 **Codex CLI**（`codex exec --skip-git-repo-check`，stdin）与 **Trae CLI**（`trae`，stdin）。
  - `http`：调用 OpenAI 兼容的 `/chat/completions` 模型服务，能力 `consult`；`apiKeyEnv` 只保存环境变量名，不存明文密钥。
  - `remote`：通用外部工具/机器人 HTTP 服务，能力由配置 `capabilities` 声明（如 `get_status`、`perform_skill`）；接入机器人网关无需重新编译或改前端。
- **会议工具快照**：创建会议时传 `toolAgentIds`（拒绝参与者重叠，自动去空/去重），固化到 `meeting_tools` 表，后续 Agent 修改不影响历史会议。
- **LLM 自主 Tool Calling**：参与人发言时，引擎将工具 capability 转为 OpenAI `tools` 规格并附工具使用指引；最多 2 轮/每轮最多 3 个工具调用，结果截断 8KB 回灌 LLM 继续生成最终发言；失败写入系统消息并继续会议；工具消息在会议室以「工具」徽标展示，WS 广播 `tool.status`（`running/done/failed`）。
- **前端描述符驱动**：`GET /api/tool-types` 返回 `configFields/presets/defaultConfig/capabilities`；`/agents` 表单按描述符动态渲染字段与预设按钮，新插件类型无需修改前端代码；会议发起页可勾选工具 Agent（已选参与人自动禁选并提示）。

### 配置示例

CLI（Codex 预设形态，Agent 请求体）：

```json
{
  "name": "Codex 代码评审",
  "role": "代码评审专家",
  "responsibilities": "对方案与代码变更做技术评审",
  "systemPrompt": "你是代码评审专家",
  "toolType": "cli",
  "toolConfig": {
    "command": "codex",
    "args": ["exec", "--skip-git-repo-check"],
    "promptMode": "stdin",
    "timeoutSeconds": 120
  }
}
```

也可在 `/agents` 新建表单选择「CLI 子进程（cli）」后点击「Codex CLI」/「Trae CLI」预设自动填充。

remote（机器人网关，外部服务实现 `POST /invoke`）：

```json
{
  "name": "园区巡检机器人",
  "role": "实体机器人执行器",
  "toolType": "remote",
  "toolConfig": {
    "baseUrl": "http://127.0.0.1:9000",
    "invokePath": "/invoke",
    "timeoutSeconds": 30,
    "capabilities": [
      {
        "name": "get_status",
        "description": "查询机器人状态（电量/位置/任务）",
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
}
```

机器人网关需响应：

```json
{ "text": "ROBOT_STATUS_ONLINE battery=87 task=idle", "data": { "battery": 87 } }
```

请求体包含 `capability`、`arguments`、`agent` 与 `context`（`meetingId/topic/agenda/protocol/phaseKey/transcript/priorArtifacts/unresolvedIssues`），可携带 `apiKeyEnv` 对应的 `Authorization: Bearer <API_KEY>`。

### 安全提示

- 仅配置可信的 CLI 命令与 remote/http 服务；CLI 以服务进程同权限执行，平台当前不提供强沙箱。
- `http`/`remote` 的 `apiKeyEnv` 只填写环境变量名（如 `LLM_API_KEY`），不要填写明文密钥；接口不回显环境变量值。
- 机器人接入建议先暴露只读/白名单能力（如 `get_status`），再逐步开放动作类能力（如 `perform_skill`）。

### 接口与 WS 事件补充

- `GET /api/tool-types`：工具插件类型描述符列表（驱动动态表单）。
- `POST /api/environments/{id}/meetings` 新增可选 `toolAgentIds`；会议详情/导出包含 `tools` 快照，导出保留原 9 个顶层字段并新增 `tools`。
- 消息新增 `senderType=tool`；WS 新增 `tool.status` 事件：`{"type":"tool.status","meetingId","phaseKey","agentId","name","toolType","capability","status","error?"}`。

## 接口概览

REST（默认 `http://localhost:8080`）：

- `GET /healthz`
- Agents：`GET/POST /api/agents`、`GET/PUT/DELETE /api/agents/{id}`（含 `toolType` / `toolConfig`）
- Tool Types：`GET /api/tool-types`（内置 `llm`/`cli`/`http`/`remote` 描述符、配置字段、预设与能力）
- Environments：`GET/POST /api/environments`、`GET/PUT/DELETE /api/environments/{id}`、`POST /api/environments/{id}/agents`、`DELETE /api/environments/{id}/agents/{agentId}`
- Meetings：`POST /api/environments/{id}/meetings`（可选 `toolAgentIds`）、`GET /api/environments/{id}/meetings`、`GET/DELETE /api/meetings/{id}`、`GET /api/meetings/{id}/export`（含 `tools`）
- 控制：`POST /api/meetings/{id}/start|stop|confirm|retry-summary`
- Action Items：`GET /api/action-items?status=OPEN|PENDING_CONFIRM|IN_PROGRESS|DONE`

WebSocket：`ws://localhost:8080/ws`

- 客户端：`{"type":"subscribe","meetingId":"..."}` / `unsubscribe`
- 服务端事件：`meeting.status`、`meeting.phase`、`phase.artifact`、`message.delta`、`message.created`（含 `senderType=tool` 工具消息）、`tool.status`、`meeting.summary`、`action_items.updated`、`error`

错误统一结构：`{"error":{"code":"BAD_REQUEST|NOT_FOUND|CONFLICT|INTERNAL|NOT_IMPLEMENTED","message":"..."}}`。

## 测试与验收脚本

```bash
go test ./...
cd web && npx tsc --noEmit && npm run build
```

里程碑验收脚本（独立、可重复、自动清理临时 DB/进程/端口；默认 Mock）：

| 脚本 | 覆盖 |
|---|---|
| `scripts/acceptance/p0.sh` | 脚手架：Go 构建/测试、web 构建、`/healthz`、首页与清理 |
| `scripts/acceptance/p1.sh` | 数据模型与存储：9 张表（含 `meeting_tools`）、`agents` 工具列、种子、幂等 |
| `scripts/acceptance/p2.sh` | LLM 客户端与 Mock：路由/角色/阶段产物/总结/流式/工厂 |
| `scripts/acceptance/p3.sh` | 领域 API 与 WS：CRUD、会议创建与校验、导出、订阅 |
| `scripts/acceptance/p4.sh` | 会议引擎：四阶段讨论、阶段产物、总结、确认开工、WS 实时事件、auto/多轮 |
| `scripts/acceptance/p5.sh` | Web 界面：构建、TS 检查、无头浏览器 DOM、前后端联调全流程 |
| `scripts/acceptance/p6.sh` | 一键启动与演示：`./start.sh` 清洁启动、种子、演示流程、Docker 配置 |
| `scripts/acceptance/p7.sh` | 最终验收：全量单测/race、前端构建、边界用例、文档门、p0–p6 回归、清理 |
| `scripts/acceptance/p8.sh` | 工具插件 SPI：`GET /api/tool-types`、Agent 工具 CRUD/校验、动态表单 DOM、CLI/HTTP/remote 单测 |
| `scripts/acceptance/p9.sh` | LLM Tool Calling：CLI 假脚本 16 次真实调用、WS `tool.status`、32 条消息、详情/导出、无工具回归、DOM+CDP |
| `scripts/acceptance/p10.sh` | 插拔性验证：自定义机器人插件、remote 机器人网关全链路、新插件类型通用表单 DOM、文档门、p0–p9 全量回归 |

产品与验收文档：

- [docs/prd.md](docs/prd.md) — 产品需求与页面规格
- [docs/acceptance-criteria.md](docs/acceptance-criteria.md) — M0 + P0–P10 验收标准
- [docs/demo-script.md](docs/demo-script.md) — 演示剧本
- [docs/test-plan.md](docs/test-plan.md) — 测试计划与各阶段执行记录
- [docs/tool-plugin-development.md](docs/tool-plugin-development.md) — 工具插件开发指南（SPI、ConfigField、Capability、robot 插件骨架与 remote 协议）
- [docs/milestone-reports/](docs/milestone-reports/) — 里程碑报告

## 目录结构

```
.
├── cmd/server/                 # Go 入口（配置、存储、LLM、WS、API、引擎、插件注册接线）
├── internal/
│   ├── config/                 # 环境变量配置与校验
│   ├── store/                  # SQLite 9 张表、迁移、CRUD、种子
│   ├── llm/                    # OpenAI 兼容流式客户端（含 Tool Calling）、Mock、工厂
│   ├── tools/                  # 工具插件 SPI、Registry、ConfigField/Capability/Preset
│   │   └── plugins/            # 内置插件：llm / cli / http / remote
│   ├── protocol/               # WS 事件契约（含 tool.status）
│   └── server/
│       ├── api/                # REST 路由与处理器（含 /api/tool-types）
│       ├── core/               # 协议/路由/角色生成/会议引擎（工具循环）/提示词/产物/总结
│       └── ws/                 # WebSocket Hub
├── web/                        # Next.js 仪表盘（Agent 动态工具表单、会议工具面板）
├── docs/                       # PRD、验收标准、演示剧本、测试计划、插件开发指南、里程碑报告
├── scripts/acceptance/         # p0–p10 独立验收脚本
├── start.sh                    # 一键启动（server + web）
├── docker-compose.yml          # 容器启动
└── .env.example                # 配置示例
```

## 后续扩展

- **专属 robot 插件**：当前机器人可先通过 `remote` 通用 HTTP 协议零代码接入；后续在 `internal/tools/plugins` 增加 `robot` 插件（如 ROS 2 / VDA 5050 / 具身模型能力）并注册，前端与会议引擎无需改动，详见 [docs/tool-plugin-development.md](docs/tool-plugin-development.md)。
- **任务真实执行 / 旧机器人平台**：确认开工后引擎调用 `TaskSink.Publish`；默认 `StoreTaskSink` 仅落库，后续可替换为对接旧计划（`docs/../embodied-agent-platform-plan.md` 中的机器人设备/技能调度）的实现。
- **后续迭代预留**：人类在会议中插话、鉴权与多租户、多实例分布式编排、真实硬件适配（Python sidecar 方案见旧计划）。

## 已知边界（MVP）

- 不执行真实物理任务；「开工」= 待办置为 `OPEN` 并进入看板。
- 人类不在会议中发言，只做会前配置、会中停止总结、会后确认编辑。
- 无鉴权、单用户本地使用；服务重启会把残留 `RUNNING`/`SUMMARIZING` 会议置为 `FAILED`（可重试总结），`RUNNING` 阶段置 `SKIPPED`。
