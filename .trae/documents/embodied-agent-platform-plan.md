# 具身智能体管理平台 — 实施计划

## 1. 背景与目标（Summary）

来源：用户与 DeepSeek 的对话（分享链接）确定了想法。核心诉求可归结为：

> 在一个 **开箱即用** 的管理平台上，通过 **图形界面** 纳管多台异构机器人，为每台机器人注册它当前具备的 **技能**，从界面 **下发任务**（结构化指令或自然语言，例如"让某台机器人去拖地"），平台按技能清单与设备状态 **自动分解并分配** 到合适的设备执行，执行过程 **可视化回传**，失败时能 **人工介入 / 降级**。

对话中得出的关键结论（本计划应吸收）：
- 现有开源项目各有缺口：RLark 有图形界面与多设备调度但不管技能层；quackd / APYROBO 有技能编排与 LLM 规划但无图形管理界面；Open-RMF 面向移动机器人交通管理。**"图形化多设备管理 + 高层任务下发 + 技能注册与编排" 是空白交叉点。**
- "拖地"这类**具体技能在任何项目中都不是开箱即用的**，因此平台定位不是"机器人什么都会"，而是：**把能做的管好，把做不了的暴露出来让人介入**（契合 2027 产业验证期能力底座不成熟的现实）。
- 平台的价值取决于接入的技能数量与质量 → 必须设计一个 **足够简单的技能注册协议**（类似 quackd 的 manifest / APYROBO 的 capability adapter）。

本计划的目标产物：一个 **可运行的 MVP**，跑通完整闭环——

**Web 下发任务 → 自然语言/结构化解析 → 技能匹配与任务分配 → 机器人执行 → 实时状态回传 → 失败人工介入**。

机器人侧先用 **仿真机器人** 演示（内置"导航/抓取/清洁(拖地)/拍照"等技能），同时预留统一的 **真实机器人适配器协议**（ROS 2 / VDA 5050 / MQTT 后续可接入）。

> **变更记录**：
> - 后端由 Node/TypeScript 改为 **Go**（控制面 `server` 与执行器 `robot-agent` 均为 Go）；前端保留 Next.js + React + TypeScript。
> - 执行器采用 **方案 A：Go 执行器壳 + Python 适配 sidecar**——壳负责连接/心跳/技能注册/任务生命周期；机器人适配（ROS 2 / VDA 5050 / VLA 等）由 Python sidecar 承接；MVP 先用 Go 内置模拟器，sidecar 接口预留。职责边界、JSON-RPC 协议与配置项见 3.1 节。

## 2. 当前状态分析（Current State Analysis）

- 工作目录 `/home/david/work/agentPlatform` **为空**，是全新（greenfield）项目，无既有代码、约定或记忆可继承。
- 无 `go.mod` / `package.json` / 构建配置 / CI，一切从零搭建。
- 因此本计划包含 **脚手架搭建** 环节，且所有路径、模块均为本计划新定义，需在实现时创建。

## 3. 总体架构（Architecture）

采用对话中反复出现的 **"中心控制面 + 分布式执行器"** 架构：

```
┌─────────────────────────────┐
│  Web Dashboard (Next.js)     │  浏览器：机器人列表/技能注册/任务下发/看板/介入
└──────────────┬──────────────┘
               │ REST + WebSocket(实时推送)
┌──────────────▼──────────────┐
│  Control Plane / API Server  │  设备注册表 · 技能注册表 · 任务管理器
│  (Go: HTTP + WS Hub)         │  调度器(分解+匹配+分配) · NL 解析 · 持久化(SQLite)
└──────────────┬──────────────┘
               │ WebSocket(设备主动拨入，无需入站端口)
   ┌───────────┼───────────┐
┌──▼───┐   ┌───▼──┐   ┌────▼───┐
│Robot │   │Robot │   │Robot   │  执行器壳(每台机器人/设备一个, Go 二进制)
│Agent │   │Agent │   │Agent   │  注册技能 · 心跳 · 任务生命周期 · 进度上报
└──┬───┘   └──┬───┘   └──┬─────┘
   └──────────┴──────────┘  本地 stdio JSON-RPC 2.0(预留)
              │
      ┌───────▼────────┐
      │ Python sidecar │  ROS 2(rclpy) / VDA 5050 / VLA·LeRobot 适配
      └────────────────┘
  内置 Simulator（虚拟机器人）用于开箱即用演示；MVP 默认走内置模拟器
```

关键机制：
- **设备主动拨入（dial-in）**：执行器主动连服务器，无需为机器人开放入站端口（贴合 gofer 的轻量思路）。
- **技能 manifest 协议**：机器人在注册时声明自己具备的技能及参数 schema，平台据此做任务匹配。
- **任务状态机**：`PENDING → ASSIGNED → RUNNING → SUCCEEDED | FAILED → NEEDS_INTERVENTION`（后者可人工"接管/重试/取消/降级"）。
- **NL 解析**：自然语言先经 LLM 转结构化任务，无 LLM key 时用 **关键词规则表** 兜底，保证离线可用。

### 技术选型（决策见第 6 节）
- **工程结构**：单一 Go module（`cmd/server` 控制面 + `cmd/robot-agent` 执行器，共享 `internal/*`）；`adapters/python/` 为独立 Python sidecar 工程；`web/` 为 Next.js 前端独立工程。
- **后端（控制面）**：Go + `chi`（HTTP 路由）+ `gorilla/websocket`（WS Hub）；单二进制部署。
- **执行器壳**：Go 独立二进制（`cmd/robot-agent`）；负责 WS 拨入、心跳、技能 manifest 上报/转发、任务生命周期、进度上报；内置模拟器与内置技能；单二进制、低内存、适合部署在设备端。
- **机器人适配 sidecar**：Python 子进程（`adapters/python/`），通过本地 stdio JSON-RPC 2.0（预留）与执行器壳通信；承接 ROS 2（rclpy）、VDA 5050、VLA/LeRobot 等机器人生态；底层实时控制节点用 C++。MVP 默认使用 Go 内置模拟器，sidecar 接口预留。
- **前端**：Next.js + React + TypeScript；实时用 WebSocket 订阅；前端类型与 Go 协议对齐（`web/src/lib/protocol.ts` 镜像）。
- **持久化**：SQLite（`modernc.org/sqlite` 纯 Go 驱动，**无需 CGO**）+ `database/sql` + 轻量迁移（**零外部依赖，开箱即用**）。
- **一键启动**：`start.sh`（`go build` → 启动 server / web / N 个 robot-agent）/ `docker-compose.yml`（容器）；预置 3 台模拟机器人与演示脚本。
- **LLM（可选）**：OpenAI 兼容接口（Go HTTP 客户端调用），环境变量配置；缺失时自动降级为规则解析。

### 3.1 Go / Python 职责边界与 sidecar 协议（方案 A）

**职责边界表**

| 能力 | Go（控制面 `server` / 执行器壳 `robot-agent`） | Python sidecar（`adapters/python/`） | C++ |
|---|---|---|---|
| 控制面：设备/技能注册表、调度、任务状态机、NL 解析（LLM）、持久化、Web API/WS | ✓ | — | — |
| 执行器壳：WS 拨入、心跳、技能 manifest 上报、任务生命周期、进度/结果上报、重连 | ✓ | — | — |
| 模拟器与内置技能（MVP） | ✓ `internal/agent/simulator.go` + `internal/skills` | — | — |
| 真实机器人适配：ROS 2、VDA 5050/MQTT、厂商 SDK | 仅 JSON-RPC 转发，不含机器人逻辑 | ✓ `adapters/python` | — |
| 真实技能 manifest 与技能执行 | 转发/注册 | ✓ 启动上报 manifest，执行并流式回报 progress/result | — |
| 电量/位置等状态 | 上报控制面 | ✓ 采集并通过 `state.get` 提供 | — |
| 实时控制/硬件驱动 | — | 调用 ROS 2 Action/Service | ✓ 实时节点 |
| 任务规划/LLM | ✓ 控制面 | 不参与（VLA 仅作为技能实现） | — |

**边界规则**
- 真实机器人技能实现**只在 Python sidecar**；`internal/skills/*.go` 仅服务 MVP 模拟器，不被真实适配器复用。
- 控制面与机器人侧的唯一入口是执行器壳：Python sidecar **不直接连控制面**，也不直接接收 Web/API 请求。
- LLM 规划/自然语言解析**只在控制面 Go**；sidecar 不参与任务分解与调度；VLA/LeRobot 推理作为技能实现留在 sidecar。
- sidecar 与 Go 壳同机部署（子进程），不暴露网络端口；实时控制由 sidecar 调用 ROS 2 Action/Service，最终落到 C++ 实时节点。
- 人工介入链路：控制面 `intervene` → Go 壳 → sidecar `skill.cancel`（或重试/降级重新下发）。

**Sidecar JSON-RPC 协议**
- 传输：**stdio JSON-RPC 2.0**（单机子进程，最简、无端口；后续如需远程可换本地 HTTP/Unix socket，消息不变）。
- 方法（Go 壳 → Python sidecar）：
  - `manifest.get` → 返回 `SkillManifest[]`（真实机器人技能清单）
  - `skill.execute`（`task_id`, `skill`, `params`）→ 执行技能，期间以通知回报进度，最终返回 result
  - `skill.cancel`（`task_id`）→ 取消运行中技能
  - `state.get` → 返回 `RobotState`（电量、位置、在线状态等）
  - `ping` → 健康检查
- 通知（Python sidecar → Go 壳）：
  - `skill.progress`（`task_id`, `progress`, `message`）
  - `skill.result`（`task_id`, `status`, `error`）
- 关联与超时：`task_id` 贯穿 execute/progress/result/cancel；`SIDECAR_TIMEOUT` 为单次 RPC 超时；任务级超时由控制面/执行器壳控制。
- 错误语义：JSON-RPC error（code/message）+ `skill.result` 的 `status=failed` 与 `error`；sidecar 进程崩溃视为当前任务失败，由壳上报 `FAILED`/`NEEDS_INTERVENTION`。

**进程与配置**
- `ADAPTER_MODE=sim|sidecar`（默认 `sim`）：
  - `sim`：使用 Go 内置模拟器与 `internal/skills`，不启动 Python sidecar（MVP 默认）。
  - `sidecar`：Go 壳按 `SIDECAR_CMD` 拉起 Python sidecar 子进程并监管（崩溃自动重启、退出清理）；manifest 与状态经 sidecar 获取。
- `SIDECAR_CMD`：启动命令，默认 `python adapters/python/main.py`。
- `SIDECAR_TIMEOUT`：单次 RPC 超时（默认 `10s`）。
- `start.sh` / `docker-compose.yml` 默认不启动 sidecar；`ADAPTER_MODE=sidecar` 时随 `robot-agent` 一起启动（同机子进程；容器部署时置于同一容器或由 compose 配置独立 sidecar 容器）。
- `.env.example` 需包含上述三个变量及默认值说明。

**Go Adapter 接口**

```go
type Adapter interface {
    Manifest(ctx context.Context) ([]protocol.SkillManifest, error)
    Execute(ctx context.Context, taskID, skill string, params map[string]any, onProgress func(Progress)) (Result, error)
    Cancel(ctx context.Context, taskID string) error
    State(ctx context.Context) (protocol.RobotState, error)
    Close() error
}
```

- 两个实现：`SimAdapter`（Go 内置模拟器，MVP 默认）与 `SidecarAdapter`（JSON-RPC 客户端 + 子进程监管）。
- 真实机器人适配逻辑只在 Python sidecar；Go 壳不直接接触 ROS 2 / VDA 5050 / 厂商 SDK。

## 4. 目录结构（拟新建文件）

```
agentPlatform/
├── go.mod                          # Go module 根（server + robot-agent 共享）
├── go.sum
├── .env.example                    # 端口、LLM key/base url、模拟机器人数量、ADAPTER_MODE/SIDECAR_*
├── start.sh                        # 一键启动：go build→server→web→N 个模拟机器人→提示打开浏览器
├── docker-compose.yml              # server + web + robot-agent(×N) 一键容器启动（sidecar 模式可选）
├── README.md                       # 快速开始、架构、技能注册协议说明
├── cmd/
│   ├── server/main.go              # 控制面入口：HTTP + WS
│   └── robot-agent/main.go         # 执行器入口：连接控制面、注册、心跳、执行循环
├── internal/
│   ├── protocol/                   # 共享协议（Go 结构体 = 线协议事实源）
│   │   ├── messages.go             # WS 消息: register / heartbeat / task.assign / task.progress / task.result / intervene
│   │   ├── skill.go                # SkillManifest 结构 + 校验（技能注册协议）
│   │   ├── task.go                 # Task / TaskEvent 结构 + 状态机转换规则
│   │   ├── sidecar.go              # sidecar JSON-RPC 消息: manifest.get / skill.execute / skill.cancel / state.get / ping / skill.progress / skill.result
│   │   ├── skill_test.go           # SkillManifest 校验测试
│   │   └── task_test.go            # 状态机非法转换测试
│   ├── config/config.go            # 读取 env
│   ├── store/                      # SQLite 持久化（modernc.org/sqlite，无 CGO）
│   │   ├── db.go                   # 打开/迁移
│   │   └── models.go               # Robot / Skill / Task / TaskEvent 模型
│   ├── server/                     # 中心控制面
│   │   ├── api/                    # chi 路由 handlers
│   │   │   ├── robots.go           # GET 列表/详情、POST 注册技能
│   │   │   ├── skills.go           # 全局技能清单
│   │   │   ├── tasks.go            # POST 下发任务、GET 列表/详情
│   │   │   └── intervene.go        # 人工介入：接管/重试/取消/降级
│   │   ├── ws/hub.go               # 设备连接池、心跳、消息路由、广播给前端
│   │   └── core/
│   │       ├── registry.go         # 设备与技能注册表（内存 + 落库）
│   │       ├── task_manager.go     # 任务生命周期与状态机
│   │       ├── scheduler.go        # 任务分解 + 技能匹配 + 设备选择（打分）
│   │       ├── scheduler_test.go   # 调度器单元测试
│   │       ├── nl_parser.go        # 自然语言→结构化任务（LLM + 规则兜底）
│   │       └── nl_parser_test.go   # 规则命中与 LLM 降级测试
│   ├── agent/
│   │   ├── runner.go               # 经 Adapter 调度技能执行（Sim/Sidecar）、进度/结果上报
│   │   ├── adapter.go              # Adapter 接口 + SimAdapter（MVP 默认）
│   │   ├── sidecar.go              # SidecarAdapter（JSON-RPC 客户端）+ 子进程拉起/监管/重启
│   │   └── simulator.go            # 生成虚拟机器人、状态演化（如电量/位置）
│   └── skills/                     # 内置技能定义与实现（仅 MVP 模拟器使用）
│       ├── skills.go               # 技能注册入口
│       ├── navigate.go             # 导航到指定位置
│       ├── grab.go                 # 抓取
│       ├── clean.go                # 清洁/拖地（演示用）
│       ├── capture.go              # 拍照
│       └── wait.go                 # 等待/占位
├── adapters/
│   └── python/                     # 机器人适配 sidecar（Python，预留）
│       ├── pyproject.toml          # 依赖：rclpy / paho-mqtt 等（按需）
│       ├── main.py                 # sidecar 入口：处理 JSON-RPC 方法、上报 progress/result
│       ├── ros2_adapter.py         # ROS 2 适配（rclpy，预留）
│       └── vda5050_adapter.py      # VDA 5050/MQTT 适配（预留）
└── web/                            # Next.js 仪表盘（TypeScript）
    ├── package.json
    └── src/
        ├── app/
        │   ├── page.tsx            # 总览/机器人列表
        │   ├── tasks/page.tsx      # 任务看板
        │   └── dispatch/page.tsx   # 任务下发（自然语言 + 结构化表单）
        ├── components/             # 机器人卡片、技能编辑器、任务卡片、状态时间线、介入控件
        └── lib/
            ├── ws.ts               # 实时订阅封装
            └── protocol.ts         # 与 Go internal/protocol 对齐的前端类型（镜像）
```

## 5. 实施步骤（计划表 / Roadmap）

| 阶段 | 目标 | 主要产出 | 依赖 |
|---|---|---|---|
| P0 脚手架 | 可编译、可启动的空壳工程 | `go.mod`、`cmd/server`/`cmd/robot-agent` 骨架、`web` Next.js 骨架、`start.sh`/`docker-compose.yml`、`.env.example` | 无 |
| P1 协议与数据模型 | 统一消息、技能注册协议、sidecar JSON-RPC 协议、持久化模型 | `internal/protocol/{messages,skill,task,sidecar}.go`；`internal/store/{db,models}.go`（Robot/Skill/Task/TaskEvent 迁移）；`web/src/lib/protocol.ts` 镜像类型 | P0 |
| P2 控制面后端 | 设备/技能注册、任务管理、调度、实时通信 | `internal/server/{ws/hub.go,core/registry.go,core/task_manager.go,core/scheduler.go,api/*}` | P1 |
| P3 执行器壳与模拟器 | 机器人可注册、可执行技能、可上报；Adapter 接口双实现（Sim/Sidecar）预留 | `cmd/robot-agent/main.go` + `internal/agent/{runner,adapter,sidecar,simulator}.go` + `internal/skills/*.go` + `adapters/python/` 骨架 | P1、P2 |
| P4 自然语言解析 | "让机器人去拖地"→结构化任务 | `internal/server/core/nl_parser.go`（LLM + 关键词规则兜底） | P2 |
| P5 Web 仪表盘 | 图形化纳管、下发、看板、介入 | `web/src/*`（机器人列表、技能编辑器、下发页、任务看板、状态时间线） | P2、P4 |
| P6 一键启动与演示 | 开箱即用 | `start.sh`、`docker-compose.yml`、预置 3 台模拟机器人 + 拖地演示脚本、`README.md` | P0–P5 |
| P7 验收与验证 | 端到端跑通并验证 | 见第 7 节验证清单；`go test ./...` | P6 |

各阶段详细内容：

**P2 控制面后端（重点）**
- `registry.go`：维护 `robotId → {info, skills[], status(online/idle/busy/battery/location), lastHeartbeat}`；心跳超时（默认 15s）判定离线并触发相关任务的介入流转。
- `scheduler.go`：入参为结构化任务 `{skill, params, constraints}`；流程 = 校验技能存在 → 过滤在线且技能匹配的设备 → 打分排序（技能匹配度 > 空闲 > 电量 > 位置距离 > 当前负载）→ 选中设备并分配；无匹配设备时置 `NEEDS_INTERVENTION` 或进入 `PENDING` 队列。
- `task_manager.go`：实现状态机与事件记录（每次流转写 `TaskEvent`），向 Web 与执行器双向广播。
- `ws/hub.go`：设备连接池、消息路由、心跳、断线重连与离线处理；前端订阅通道。
- `api/*`：`POST /api/tasks`（结构化）、`POST /api/tasks/nl`（自然语言）、`GET /api/robots`、`POST /api/robots/:id/skills`、`POST /api/tasks/:id/intervene`。

**P3 执行器壳与模拟器**
- `cmd/robot-agent/main.go`：启动即连 WS → 发送 `register`（设备信息 + 技能 manifest）→ 周期 `heartbeat` → 监听 `task.assign`。
- `internal/agent/runner.go`：按技能 manifest 执行技能，分阶段上报 `task.progress`，结束上报 `task.result`（成功/失败原因）。
- `internal/agent/simulator.go`：一次性拉起 N 台虚拟机器人（默认 3 台，覆盖不同技能组合，如"清洁机器人/搬运机器人/巡检机器人"），模拟电量与位置演化，让"拖地"演示可跑通。
- `internal/agent/adapter.go`：定义 `Adapter` 接口（`Manifest` / `Execute` / `Cancel` / `State` / `Close`，见 3.1 节）与 `SimAdapter`（Go 内置模拟器，MVP 默认）。
- `internal/agent/sidecar.go`：`SidecarAdapter`（stdio JSON-RPC 2.0 客户端）+ 子进程拉起/监管/崩溃重启/退出清理；仅在 `ADAPTER_MODE=sidecar` 时启用。
- `internal/skills/*.go`：内置技能实现，**仅服务 MVP 模拟器**，不被真实适配器复用。
- `adapters/python/`：Python 适配 sidecar 骨架（`main.py` + `ros2_adapter.py` / `vda5050_adapter.py`），处理 `manifest.get` / `skill.execute` / `skill.cancel` / `state.get` / `ping` 并上报 `skill.progress` / `skill.result`；MVP 不启用，真实接入时按需实现。

**P4 自然语言解析**
- 输入如"让机器人去拖地""把 3 号机器人开到 A 区拍张照" → 输出 `{skill, params, constraints}`。
- 优先调用 LLM（OpenAI 兼容，函数调用/schema 约束输出）；无 key 或调用失败 → 用关键词规则表兜底（拖地/清洁→`clean`，导航/过去→`navigate`，抓取→`grab`，拍照→`capture`）。

**P5 Web 仪表盘**
- 总览页：机器人卡片（在线状态、电量、位置、当前任务、具备技能）。
- 技能编辑器：为某台机器人勾选/新增技能并配置参数 schema。
- 下发页：自然语言输入框 + 结构化表单（选技能/填参数/选约束）双通道。
- 任务看板：列视图展示任务状态流转，实时更新。
- 介入控件：对 `NEEDS_INTERVENTION`/`FAILED` 任务提供"接管 / 重试 / 取消 / 降级到其他设备"。

## 6. 假设与决策（Assumptions & Decisions）

因用户跳过澄清提问，以下采用默认决策（实现时可调整，调整会显著改变计划则需重新对齐）：

1. **交付目标 = 可运行的 MVP**：模拟机器人 + Web 界面跑通闭环，真实硬件通过适配器协议预留，不做真实驱动。
2. **技术栈 = Go 后端 + Next.js 前端**：控制面 `server` 为 Go；执行器 `robot-agent` 为 Go 执行器壳（单一 `go.mod`、单二进制部署）；前端 Next.js + React + TypeScript，前后端通过 REST/WS JSON 通信。
3. **执行器 = Go 执行器壳 + Python 适配 sidecar（方案 A）**：职责边界、sidecar JSON-RPC 协议与配置见 3.1 节；`internal/skills/*.go` 仅服务 MVP 模拟器，真实机器人技能只在 Python sidecar 实现；LLM 规划只在控制面 Go，sidecar 不参与调度；MVP 默认 `ADAPTER_MODE=sim`，`adapter.go` 与 `adapters/python/` 预留接口。选型依据：Go 的 `rclgo` 需 CGO + ROS 2 安装且不成熟，VDA 5050 的 Go/Rust 库仅有类型定义，成熟实现集中在 C++/ROS 2/Python。
4. **持久化 = SQLite（纯 Go 驱动 `modernc.org/sqlite`，无需 CGO）+ `database/sql`/轻量迁移**，无需外部数据库，符合"开箱即用"。
5. **LLM 可选**：默认支持 OpenAI 兼容接口；无 key 时规则解析兜底，保证离线可演示。
6. **MVP 不含鉴权/多租户**：单用户本地部署；鉴权、权限模型、审计为后续迭代（在 README 中标注）。
7. **界面语言 = 中文**。
8. 平台**不实现真实物理动作**（如真实拖地）；**MVP 阶段**只提供 **技能抽象 + 仿真技能实现 + 技能注册协议**（真实技能实现由 Python sidecar 预留）；这正对应对话中"技能层缺口"的判断——把能做的管好、把做不了的暴露出来让人介入。

## 7. 验证步骤（Verification）

端到端（开箱即用）：
1. 执行 `./start.sh`（或 `docker compose up`），自动 `go build` 并启动 `server`、`web`、N 台模拟机器人，提示打开浏览器。
2. 浏览器打开仪表盘。
3. 功能验证：
   - **纳管**：总览页看到 3 台模拟机器人及其技能、在线状态、电量。
   - **技能注册**：通过 UI/API 为某台机器人新增/移除技能，界面与注册表同步更新。
   - **结构化下发**：在下发页选择 `clean` 技能并填参数 → 生成任务 → 被分配到具备 `clean` 的机器人 → 状态从 `PENDING` 流转到 `RUNNING`（带进度）→ `SUCCEEDED`。
   - **自然语言下发**：输入"让机器人去拖地" → 解析为 `{skill:"clean"}` → 同上跑通。
   - **实时回传**：看板与机器人卡片随 WS 推送实时更新，无需刷新。
   - **失败介入**：手动停止某台机器人进程 → 其运行中任务转为 `FAILED`/`NEEDS_INTERVENTION` → UI 出现介入控件 → 点击"重试/降级"后可分配给其他具备该技能的机器人。
   - **调度兜底**：下发一个无任何在线机器人具备的技能 → 任务进入 `NEEDS_INTERVENTION` 而非静默失败。
   - **适配 sidecar（可选）**：设置 `ADAPTER_MODE=sidecar` 启动 `robot-agent`，验证 Go 壳自动拉起 Python sidecar、经 `manifest.get` 注册技能、`skill.execute` 执行并收到 `skill.progress`/`skill.result`，以及 `skill.cancel` 可中断任务（MVP 不强制）。

单元/集成测试（`go test ./...`）：
- `scheduler`（`internal/server/core/scheduler_test.go`）：给定设备集合与任务，验证过滤与打分排序结果正确、无匹配时进入介入分支。
- `protocol`（`internal/protocol/*_test.go`）：技能 manifest 校验（合法/非法输入）与任务状态机非法转换被拒绝。
- `nlParser`（`internal/server/core/nl_parser_test.go`）：关键词规则命中与 LLM 降级路径。
- `adapters/python`（可选，`pytest`）：sidecar JSON-RPC 协议与适配器 mock 测试。

README 需包含：一键启动命令、架构图、**技能注册协议（SkillManifest）说明**、如何新增技能、如何接入真实机器人适配器（Go `Adapter` 接口 + Python sidecar JSON-RPC 协议）的指引。

## 8. 风险与说明

- **范围风险**：真实机器人能力底座不成熟（对话中提及中国信通院判断 2029 前才能规模进产线），故本 MVP 以仿真为准、真实接入留接口，避免被硬件拖累。
- **技能生态风险**：平台价值取决于接入技能的数量与质量 → 计划把"技能注册协议"做成核心可扩展点（P1/P3），并在 README 明确接入指南。
- **LLM 依赖风险**：已用规则兜底，无 key 亦可完整演示。
