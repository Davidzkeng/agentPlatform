# 智能体协作平台 — AI 子代理团队执行计划

## 1. 目标与范围（Summary）

基于实施计划 [agent-brain-environment-plan.md](file:///home/david/work/agentPlatform/.trae/documents/agent-brain-environment-plan.md)（P0–P7），组建一个 **AI 子代理团队**执行开发，由主代理担任 Tech Lead，团队包含**产品、后端、前端、测试**四类角色；**用户只负责按阶段验收**。

- **团队形态**：AI 子代理团队（已确认）。
- **团队角色**：产品 + 后端 + 前端 + 测试（已确认）。
- **验收节奏**：按阶段验收（已确认）——M0 产品定义 + P0–P7 共 9 个验收门；每个里程碑交付**可运行增量 + 验收报告**，用户回复"通过"后才进入下一阶段。
- **执行范围**：仅执行 `agent-brain-environment-plan.md` 的 MVP（Agent 库 / 环境 / 会议 / AgendaFlow 四阶段协议 / 阶段产物 / 总结确认 / 开工任务 / Web 界面）；旧机器人计划 `embodied-agent-platform-plan.md` 不在此次范围。
- **用户职责**：只做验收（运行验收命令或按浏览器步骤走查，回复通过/不通过及问题），不参与需求细化、编码、写测试。

## 2. 当前状态分析（Current State Analysis）

- 工作目录 `/home/david/work/agentPlatform` 目前**只有两份计划文档**（`.trae/documents/agent-brain-environment-plan.md`、`.trae/documents/embodied-agent-platform-plan.md`），**无源码、无构建配置**。
- 实施计划已确定：Go + Next.js + SQLite、领域模型（8 张表）、AgendaFlow 四阶段会议协议、API/WS 协议、LLM Live/Mock、P0–P7 路线图与验证清单。
- 本次不需要重新设计功能，只需把 P0–P7 拆成可派发给子代理的任务，并建立角色分工、并行规则、质量门与用户验收门。
- 可用子代理能力：`general-purpose`（编码/文档/测试）、`Explore`（代码探索）、`Plan`（规划）；子代理不能再创建子代理，由 Tech Lead 统一调度。

## 3. 团队编制与职责（Team & RACI）

| 角色 | 充当者 | 核心职责 | 主要交付物 | 权限边界 |
|---|---|---|---|---|
| **Tech Lead / 集成负责人** | 主代理（我） | 架构与契约冻结、任务拆解与派发、代码评审、集成、跑全量验证、向用户提交验收报告、裁决技术分歧 | 计划文档、接口契约（`internal/protocol`、`web/src/lib/protocol.ts`）、`start.sh`/`docker-compose.yml`/`.env.example`/`README.md`、里程碑报告 | 可修改任意文件；对最终质量负责 |
| **产品经理（Product）** | 产品子代理 | 从实施计划提炼 PRD、角色/流程/页面/状态/异常定义、P0–P7 验收标准与演示剧本；评审每个里程碑是否满足 PRD | `docs/prd.md`、`docs/acceptance-criteria.md`、`docs/demo-script.md` | 只写文档，不写生产代码、不改接口契约 |
| **后端开发（Backend）** | 后端子代理 | 实现 `cmd/server` 与 `internal/{protocol,config,store,llm,server}`：SQLite 8 张表、协议路由/角色生成/四阶段引擎、阶段产物/总结、REST/WS、Live/Mock LLM；补包级单元测试 | Go 代码、`*_test.go`、验收脚本 `scripts/acceptance/p0–p4.sh` | 只改后端目录；接口/表结构变更须经 Tech Lead；不改 `web/` |
| **前端开发（Frontend）** | 前端子代理 | 实现 `web/`：Agent 库、环境与成员、会议设置、会议室（阶段进度/流式发言/阶段产物/未决问题/完成检查/待办编辑）、任务看板、WS 封装 | Next.js 页面/组件/`lib/{api,ws,protocol}.ts`、`npm run build` 通过 | 只改 `web/`；按冻结契约消费 API/WS |
| **测试 / QA（Test）** | 测试子代理 | 依据 PRD/验收标准编写独立验收脚本、边界/异常测试、端到端走查；执行全量回归并出具质量报告；不替开发修复（只报告缺陷） | `scripts/acceptance/p0–p6.sh` 复核、`docs/test-plan.md`、`docs/milestone-reports/pX.md` 中测试结论 | 可新增测试与脚本；不改生产代码逻辑 |
| **用户（验收人）** | 你 | 逐里程碑验收：运行验收命令或按步骤走查，回复"通过/不通过 + 问题"；决定是否进入下一阶段 | 验收结论 | 不参与编码/测试；可提需求变更，由 Tech Lead 评估后改计划 |

**RACI 摘要**：

| 活动 | 负责(R) | 审批(A) | 咨询(C) | 知会(I) |
|---|---|---|---|---|
| PRD / 验收标准 | 产品 | Tech Lead（用户终审） | 测试 | 后端、前端 |
| 接口与数据契约 | Tech Lead | Tech Lead | 后端、前端、测试 | 用户 |
| 后端实现（P0–P4） | 后端 | Tech Lead | 产品、测试 | 用户 |
| 前端实现（P5） | 前端 | Tech Lead | 产品、后端 | 用户 |
| 自动化测试/回归 | 测试（后端补包级单测） | Tech Lead | 产品 | 用户 |
| 里程碑验收 | Tech Lead 提交材料 | **用户** | — | 全体 |

## 4. 协作机制与工作流（How）

### 4.1 流程总览

```
产品定义(PRD/验收标准) → 用户验收 M0
        ↓
Tech Lead 冻结契约 + 拆任务 → 子代理实现 → 包级/独立测试 → QA 验收 → Tech Lead 评审+全量回归
        ↓
提交里程碑报告 → 用户验收（通过/不通过）
        ↓ 通过
下一阶段（不通过：缺陷清单 → 责任角色修复 → 重新验收同一里程碑）
```

### 4.2 关键规则

1. **契约先行**：P0/P1 后由 Tech Lead 冻结 REST/WS/DB/TS 类型契约（`internal/protocol/messages.go` 与 `web/src/lib/protocol.ts` 镜像）；此后任何契约变更须 Tech Lead 同意并同步双方与测试。
2. **任务派发**：Tech Lead 为每个子任务编写自包含的 Task Brief（角色、目标、输入文档、仅可改的文件、契约约束、验收命令、输出格式）；子代理无法访问对话历史，Brief 必须给出具体路径与上下文。
3. **并行规则**：
   - 文件集不重叠才并行：产品文档、测试脚本、后端 Go、前端 `web/` 互相独立。
   - P0：后端骨架与前端骨架可并行；P4 期间前端可按契约先搭 UI 组件，P5 做集成。
   - 同一文件同一时间只允许一个子代理修改；契约文件由 Tech Lead 终审。
4. **产出验收**：子代理完成后必须返回 `summary / files changed / commands run + results / open issues`；Tech Lead **读实际文件并重跑命令**（不轻信摘要）后才算该任务完成。
5. **质量门（每个里程碑必过）**：
   - G1 编译/构建通过；
   - G2 `go test ./...`（含新增测试）通过；
   - G3 对应 `scripts/acceptance/pX.sh` 通过（全绿）；
   - G4 回归：重跑之前所有里程碑验收脚本；
   - G5 QA 出具通过/失败清单；
   - G6 Tech Lead 代码评审通过；
   - G7 用户验收通过。
6. **用户验收门**：Tech Lead 提交 `.trae` 外的 `docs/milestone-reports/pX.md`（含"你只需做 3 步"：运行命令、预期结果、回复格式）；用户回复"通过"才进入下一里程碑；"不通过"则按缺陷清单回修，仍由同一里程碑重新验收。
7. **变更控制**：新增需求或范围变化，由产品更新 PRD 经 Tech Lead 评估、用户确认后改实施计划；不允许子代理自行扩范围或引入未约定依赖。
8. **文档与记录**：所有验收报告、缺陷清单、测试计划落盘到 `docs/`，用于跨子代理/跨上下文传递状态；里程碑报告不删改，问题修复追加。
9. **Git 约束**：执行期间不做自动 commit/push（除非用户明确要求）。

### 4.3 子代理 Task Brief 模板

```
角色：产品 / 后端 / 前端 / 测试
本轮目标：
输入文档（必读）：
  - .trae/documents/agent-brain-environment-plan.md（相关章节）
  - docs/prd.md / docs/acceptance-criteria.md（如已存在）
  - docs/milestone-reports/p{前序}.md（如存在）
需新建/修改文件（仅限）：
契约/约束：
验收命令（必须执行并贴出结果）：
输出要求：summary / files changed / commands+results / open issues
禁止事项：修改范围外文件、跳过测试、变更契约、引入未约定依赖
```

## 5. 团队产出物与目录约定

```
agentPlatform/
├── docs/
│   ├── prd.md                      # 产品：概念模型、角色、页面流程、状态、异常、文案
│   ├── acceptance-criteria.md      # 产品：M0、P0–P7 验收标准（用户验收依据）
│   ├── demo-script.md              # 产品：演示剧本（Mock 模式）
│   ├── test-plan.md                # 测试：测试策略、用例矩阵、边界清单
│   └── milestone-reports/
│       └── p0.md … p7.md           # Tech Lead 汇总 + QA 结论 + 用户验收记录
├── scripts/
│   └── acceptance/
│       ├── p0.sh                   # 脚手架/健康检查/构建
│       ├── p1.sh                   # 存储迁移与 CRUD 冒烟
│       ├── p2.sh                   # LLM/Mock 冒烟
│       ├── p3.sh                   # REST/WS 冒烟
│       ├── p4.sh                   # Mock 会议四阶段→总结→开工 端到端
│       ├── p5.sh                   # 前端构建 + 依赖检查（浏览器步骤见报告）
│       └── p6.sh                   # 一键启动 + 种子 + 演示流程
├── cmd/server/ …                   # 后端（Backend 负责）
├── internal/ …                     # 后端（Backend 负责；internal/protocol 契约 Tech Lead 终审）
└── web/ …                          # 前端（Frontend 负责；lib/protocol.ts 镜像契约）
```

**文件所有权**：`docs/prd.md`、`docs/acceptance-criteria.md`、`docs/demo-script.md` 归产品；`docs/test-plan.md`、验收脚本审查归测试；`cmd/`、`internal/`（除契约）归后端；`web/` 归前端；契约文件、`start.sh`、`docker-compose.yml`、`.env.example`、`README.md`、`docs/milestone-reports/` 归 Tech Lead。

## 6. 里程碑与验收门（Milestones & Gates）

| 里程碑 | 对应计划 | 负责角色 | 交付物 | 用户验收方式（通过标准） |
|---|---|---|---|---|
| **M0 产品定义** | 前置 | 产品（Tech Lead 审核） | `docs/prd.md`、`docs/acceptance-criteria.md`、`docs/demo-script.md` | 审阅 PRD/页面流程/验收标准/演示剧本，回复"通过"或修改点 |
| **P0 脚手架** | P0 | Tech Lead + 后端 + 前端 + 测试 | Go module、`cmd/server/main.go`、`/healthz`、Next.js 占位页、`.env.example`、`start.sh`、`docker-compose.yml`、`p0.sh` | 运行 `scripts/acceptance/p0.sh`：构建通过、`/healthz` 返回 ok、web 启动、`go test ./...` 通过 |
| **P1 数据模型与存储** | P1 | 后端 + 测试 | 8 张表迁移、`internal/store/*` CRUD、`store_test.go`、`p1.sh` | 运行 `p1.sh`：临时库迁移出 8 张表、CRUD/快照/级联/删除通过；`go test ./internal/store/...` 通过 |
| **P2 LLM 客户端与 Mock** | P2 | 后端 + 测试 | `internal/llm/*`（Live SSE + Mock 模板 + factory）、`client_test.go`、`p2.sh` | 运行 `p2.sh`：Mock 模式输出协议路由/角色/阶段产物/总结样例；`go test ./internal/llm/...`（SSE 流解析/取消）通过 |
| **P3 领域 API 与 WS** | P3 | 后端 + 测试（前端审契约） | `internal/server/api/*`、`ws/hub.go`、`web/src/lib/protocol.ts`、API/WS 测试、`p3.sh` | 运行 `p3.sh`：Agent/环境/成员/会议 CRUD、WS 订阅推送、导出接口通过；`go test ./...` 通过 |
| **P4 会议编排引擎** | P4 | 后端 + 测试（产品评审协议/Prompt） | `internal/server/core/{protocols,protocol_router,role_generator,meeting_engine,prompt_builder,phase_artifact,summary,task_sink}.go` + 测试、`p4.sh` | 运行 `p4.sh`（Mock）：创建 Agent→环境→会议（自动路由 `planning`）→ start→4 阶段发言+阶段产物→总结/未决/完成检查/待办→confirm→`/api/action-items?status=OPEN` 全通过；`go test ./...` 通过 |
| **P5 Web 界面** | P5 | 前端 + 后端支持 + 测试 + 产品 | `web/src/app/*`、`components/*`、`lib/{api,ws}.ts`、`p5.sh`、QA 浏览器走查清单 | 按报告步骤打开浏览器走通：Agent 库→环境成员→发起会议（协议/角色模式/每阶段轮数）→会议室实时 4 阶段+阶段产物→总结/未决/完成检查/编辑待办→确认开工→`/tasks`；刷新持久化；`npm run build` 通过 |
| **P6 一键启动与演示** | P6 | Tech Lead + 后端 + 前端 + 测试 | 种子数据（4 Agent + 产品周会）、`start.sh`、`docker-compose.yml`、`README.md`、`p6.sh` | 清空 `data/` 后 `./start.sh`（或 `docker compose up`）一键启动，自动种子；按 README 演示剧本走通 Mock 全流程；`p6.sh` 通过 |
| **P7 最终验收** | P7 | 测试（主）+ Tech Lead + 各开发修复 | `docs/milestone-reports/p7.md`（逐条验收证据）、全量回归结果、最终走查 | 对照 `docs/acceptance-criteria.md` 逐条全绿；`go test ./...`、`npm run build`、`p0.sh–p6.sh` 全通过；无未解决 P0/P1 缺陷；用户最终验收 |

**每阶段固定动作（Tech Lead 执行）**：
1. 派发 Task Brief → 子代理执行；
2. Tech Lead 审阅实际变更并运行 G1–G4；
3. 测试子代理独立验收并给出通过/失败清单；
4. 生成 `docs/milestone-reports/pX.md`（交付摘要、启动/验收命令、证据、已知问题、需用户确认项）；
5. 通知用户验收；用户答复"通过"后，才启动下一里程碑。

**P5/P6 用户走查最小步骤**（写入报告）：`./start.sh` → 打开 `http://localhost:3000` → 按"产品周会"演示剧本逐步点击 → 核对报告中的预期现象清单。Mock 模式无需配置 LLM key。

## 7. 假设与决策（Assumptions & Decisions）

1. **团队形态 = AI 子代理团队**：主代理任 Tech Lead；产品/后端/前端/测试用 `general-purpose` 子代理，必要时用 `Explore` 做代码探索；子代理不互相直连，统一由 Tech Lead 派发与汇总。
2. **角色 = 产品 + 后端 + 前端 + 测试**：前端独立配置（因交付包含 Next.js Web 界面）。
3. **验收节奏 = 按阶段验收**：M0 + P0–P7 共 9 个验收门；每门必须用户明确"通过"后才继续；不通过则缺陷回修后原门重新验收。
4. **用户只验收**：用户不参与编码、测试编写、技术决策；需要用户拍板的阻塞项由 Tech Lead 用简洁选项询问。
5. **范围锁定**：只执行 `agent-brain-environment-plan.md` 的 MVP；不顺手实现旧机器人计划、不增加未列入计划的功能；需求变更走 PRD/计划修订 + 用户确认。
6. **契约先行、测试独立**：Tech Lead 冻结接口/数据契约；后端写包级单元测试，测试子代理写独立验收脚本与端到端走查，避免"自己考自己"。
7. **验收默认 Mock 模式**：不要求用户配置 LLM key；真实 LLM 冒烟作为 P7 的可选增强项（用户可跳过）。
8. **文档为验收载体**：PRD、验收标准、测试计划、里程碑报告落盘 `docs/`；每个里程碑报告必须包含用户可直接执行的命令/步骤与预期结果。
9. **不做自动 Git 提交**：除非用户明确要求，不执行 commit/push。
10. **上下文传递**：子代理每次任务为独立上下文，依赖 Task Brief + 磁盘文档（计划、PRD、契约、前序报告）；Tech Lead 在上下文压缩后从磁盘恢复状态。

## 8. 验证步骤（Verification）

**用户侧统一验收流程**（每个里程碑相同）：
1. 打开 `docs/milestone-reports/pX.md` 的"你只需做 3 步"；
2. 运行报告中的验收命令（如 `./scripts/acceptance/p4.sh`）或在浏览器按步骤走查；
3. 对照"预期现象"确认；回复"通过"或"不通过 + 具体问题"。

**自动验证（Tech Lead/测试执行，验收前必须全绿）**：
- `go test ./...` 通过（含 store/llm/protocol/engine/summary 等全部单测）；
- `cd web && npm run build` 通过；
- `scripts/acceptance/p0.sh`～`p6.sh` 全部通过（每个新里程碑验收前重跑历史脚本做回归）；
- `scripts/acceptance/p4.sh` 覆盖 Mock 会议全链路（含阶段产物、未决问题、完成检查、确认开工）；
- P6 清洁启动验证：删除 `data/` 后一键启动 → 种子数据 → 演示剧本；
- P7 边界验证：无参与人/topic 为空、`phaseRounds`/`autoRoleCount` 越界、自动模式带 `hostAgentId`、LLM 失败重试与 `FAILED` 重试总结、重启恢复、导出 JSON。

**最终验收标准（P7）**：
- `docs/acceptance-criteria.md` 中 P0–P7 全部条目有通过证据（命令输出或浏览器步骤截图/记录）；
- 无未解决的 P0/P1 缺陷；
- 用户按 `docs/demo-script.md` 独立走通一次完整会议闭环（Mock 模式）；
- 用户回复最终验收通过。

## 9. 风险与应对

| 风险 | 应对 |
|---|---|
| 子代理各自为政、接口不一致 | 契约先行并冻结；文件所有权；Tech Lead 终审契约与集成 |
| 子代理超范围/擅自加功能 | Task Brief 限定文件与目标；变更控制；Tech Lead 评审 diff |
| 测试自己考自己 | 测试子代理独立写验收脚本/走查；后端仅写包级单测；QA 出具独立报告 |
| 上下文丢失/子代理失忆 | Brief 自包含 + 磁盘文档（计划/PRD/报告）；Task Brief 附具体路径 |
| 里程碑拖期或验收反复 | 每门固定 7 步质量门；缺陷清单一次列全；不通过仅回修当前门 |
| LLM 费用/不可用阻塞验收 | 验收默认 Mock；Live LLM 仅作 P7 可选冒烟 |
| 用户验收成本高 | 每份报告提供"3 步走查"与一键脚本；预期结果明确可核对 |
