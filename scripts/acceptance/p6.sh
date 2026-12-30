#!/usr/bin/env bash
# P6 一键启动与演示独立验收脚本（QA 维护）
# 覆盖：静态检查（bash -n start.sh / go build ./... / go test -count=1 ./... / README 关键快速开始内容）
#       + Docker Compose 配置校验（docker compose config --quiet；解析输出核对 NEXT_PUBLIC_API_BASE 构建参数；
#         不做 docker build/up，避免耗时与外部网络依赖；docker 不可用时记录 SKIP/说明，不算失败）
#       + 一键启动真实验证：隔离环境变量（临时 DB_PATH、SEED_DEMO=true、LLM_MODE=mock、PORT 默认 18087、WEB_PORT 默认 13003）
#         以独立进程组后台运行真实 ./start.sh（start.sh 自行 go build + 启动 server + 前台 npm run dev）
#       + 等待 /healthz 200 {"status":"ok"} 与 Web 首页 200，核对 start.sh 输出的访问地址
#       + 空库首次种子：4 个种子 Agent、环境「产品周会」（4 名成员）
#       + 按 docs/demo-script.md 通过 API 走通 Mock 全流程：
#           创建会议「Q1 版本上线计划」（自动路由、manual 4 人、host 项目经理、phaseRounds=1）→ 201 断言
#           → start → 轮询 AWAITING_CONFIRMATION（30s）→ 4 阶段 DONE+产物/16 条消息/总结等断言
#           → 修改+删除待办 confirm → CONFIRMED、保留待办 OPEN、GET /api/action-items?status=OPEN 包含
#       + 无头浏览器（chrome-headless-shell / Chromium --dump-dom，同 p5.sh 查找方式）验证 / 客户端渲染出现
#         「产品周会」/总览内容，确认 start.sh 注入的 NEXT_PUBLIC_API_BASE 生效；不可用则说明并退化为 API 联调
#       + 清理：整组终止 start.sh/server/next 子进程、强制清理残留并记录、删除临时 DB/日志、确认端口释放
# 用法：在任意目录执行 /path/to/scripts/acceptance/p6.sh
# 环境变量：PORT（默认 18087）、WEB_PORT（默认 13003）、CHROME_BIN（可选，指定无头浏览器路径）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取/修改仓库 .env 与 data/，不触碰生产代码
set -euo pipefail
set -m # 每个后台任务独立进程组，便于整组清理 start.sh / server / npm / next / node 子进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18087}"
WEB_PORT="${WEB_PORT:-13003}"
export PORT WEB_PORT

API_BASE="http://localhost:${PORT}"
WEB_BASE="http://localhost:${WEB_PORT}"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p6.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/agentplatform.db"
HELPER="$TMP_DIR/check.py"
VARS_FILE="$TMP_DIR/vars.sh"
DOM_DIR="$TMP_DIR/dom"
CONFIRM_PAYLOAD="$LOG_DIR/confirm-payload.json"
mkdir -p "$LOG_DIR" "$DOM_DIR"
: >"$VARS_FILE"

PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
LAST_CODE="000"
LAST_BODY=""
START_PID=""
STARTED_START=0
RESIDUAL_FORCED=0
CLEANED=0
CLEANUP_RC=0
CHROME_BIN=""
DOM_MODE="none"
DOCKER_MODE="skipped"

# 运行时从响应中提取的变量（初始化避免 set -u 未绑定）
ENV_ID=""
HOST_AGENT_ID=""
PRODUCT_AGENT_ID=""
AGENT_IDS_JSON="[]"
MEMBER_IDS_JSON="[]"
MEETING_ID=""
CONFIRM_NEW_TITLE=""
CONFIRM_NEW_ASSIGNEE=""
CONFIRM_ASSIGNEE_NAME=""
ITEM0_ID=""
ITEM1_ID=""
ITEM2_ID=""
ITEM1_TITLE=""
ITEM1_ASSIGNEE=""
ITEM1_PRIORITY=""

section() { printf '\n===== %s =====\n' "$1"; }
info() { printf '[INFO] %s\n' "$1"; }

record_pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  RESULT_LINES+=("PASS  $1")
  printf '[PASS] %s\n' "$1"
}

record_fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  RESULT_LINES+=("FAIL  $1")
  printf '[FAIL] %s\n' "$1" >&2
}

record_skip() {
  SKIP_COUNT=$((SKIP_COUNT + 1))
  RESULT_LINES+=("SKIP  $1")
  printf '[SKIP] %s\n' "$1"
}

dump_log() {
  local file="$1" lines="${2:-25}"
  if [ -f "$file" ]; then
    printf -- '------ %s (last %s lines) ------\n' "$file" "$lines" >&2
    tail -n "$lines" "$file" >&2 || true
    printf -- '------ end ------\n' >&2
  fi
}

# ---------- 进程与端口工具 ----------

group_alive() {
  local pid="${1:-}"
  [ -n "$pid" ] || return 1
  kill -0 -- "-$pid" 2>/dev/null
}

kill_group() {
  local pid="${1:-}"
  [ -n "$pid" ] || return 0
  kill -TERM -- "-$pid" 2>/dev/null || true
  local i
  for i in $(seq 1 40); do
    if ! group_alive "$pid"; then
      wait "$pid" 2>/dev/null || true
      return 0
    fi
    sleep 0.2
  done
  kill -KILL -- "-$pid" 2>/dev/null || true
  sleep 0.4
  wait "$pid" 2>/dev/null || true
  return 0
}

port_in_use() {
  local p="$1"
  if command -v lsof >/dev/null 2>&1; then
    lsof -nP -iTCP:"$p" -sTCP:LISTEN -t >/dev/null 2>&1
    return $?
  fi
  if command -v ss >/dev/null 2>&1; then
    ss -ltn "sport = :$p" 2>/dev/null | tail -n +2 | grep -q .
    return $?
  fi
  if command -v nc >/dev/null 2>&1; then
    nc -z 127.0.0.1 "$p" >/dev/null 2>&1
    return $?
  fi
  return 1
}

wait_port_free() {
  local p="$1" timeout="$2"
  local deadline=$((SECONDS + timeout))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ! port_in_use "$p"; then
      return 0
    fi
    sleep 0.3
  done
  ! port_in_use "$p"
}

force_kill_port() {
  local p="$1" pids=""
  command -v lsof >/dev/null 2>&1 || return 0
  pids="$(lsof -nP -iTCP:"$p" -sTCP:LISTEN -t 2>/dev/null || true)"
  [ -n "$pids" ] || return 0
  # shellcheck disable=SC2086
  kill -TERM $pids 2>/dev/null || true
  sleep 1
  pids="$(lsof -nP -iTCP:"$p" -sTCP:LISTEN -t 2>/dev/null || true)"
  [ -n "$pids" ] || return 0
  # shellcheck disable=SC2086
  kill -KILL $pids 2>/dev/null || true
  sleep 0.5
  return 0
}

cleanup_runtime() {
  if [ "$CLEANED" -eq 1 ]; then
    return "$CLEANUP_RC"
  fi
  CLEANED=1
  local rc=0
  # 关闭作业控制通知，避免清理时输出 "[1]+ Terminated ..." 噪音
  set +m
  if command -v pkill >/dev/null 2>&1; then
    pkill -f -- "user-data-dir=$TMP_DIR" 2>/dev/null || true
  fi
  if [ -n "$START_PID" ]; then
    kill_group "$START_PID"
    START_PID=""
  fi
  if [ "$STARTED_START" -eq 1 ]; then
    if ! wait_port_free "$PORT" 8; then
      info "端口 $PORT 清理后仍被占用，执行强制清理（记录残留）"
      RESIDUAL_FORCED=1
      force_kill_port "$PORT"
      wait_port_free "$PORT" 5 || rc=1
    fi
    port_in_use "$PORT" && rc=1
    if ! wait_port_free "$WEB_PORT" 8; then
      info "端口 $WEB_PORT 清理后仍被占用，执行强制清理（记录残留）"
      RESIDUAL_FORCED=1
      force_kill_port "$WEB_PORT"
      wait_port_free "$WEB_PORT" 5 || rc=1
    fi
    port_in_use "$WEB_PORT" && rc=1
  fi
  CLEANUP_RC="$rc"
  return "$rc"
}

on_exit() {
  local rc=$?
  cleanup_runtime >/dev/null 2>&1 || true
  rm -rf "$TMP_DIR" 2>/dev/null || true
  exit "$rc"
}
trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---------- HTTP 工具 ----------

http_code() {
  local url="$1" body="$2" max_time="${3:-5}" code=""
  code="$(curl -sS -m "$max_time" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  printf '%s' "$code"
}

wait_for_http() {
  # $1 url, $2 timeout sec, $3 body file, $4 pid to guard (optional), $5 curl max time (default 5)
  local url="$1" timeout="$2" body="$3" pid="${4:-}" max_time="${5:-5}"
  local deadline=$((SECONDS + timeout))
  local code="000"
  while [ "$SECONDS" -lt "$deadline" ]; do
    if [ -n "$pid" ] && ! group_alive "$pid"; then
      LAST_HTTP_CODE="000"
      return 2
    fi
    code="$(http_code "$url" "$body" "$max_time")"
    if [ "$code" = "200" ]; then
      LAST_HTTP_CODE="$code"
      return 0
    fi
    sleep 0.5
  done
  LAST_HTTP_CODE="$code"
  return 1
}

api_call() {
  # $1 method, $2 path, $3 data(可空), $4 body output file(可空)
  local method="$1" path="$2" data="${3:-}" body="${4:-$LOG_DIR/last.json}"
  local url="${API_BASE}${path}" code=""
  if [ -n "$data" ]; then
    code="$(curl -sS -m 15 -X "$method" -H 'Content-Type: application/json' -d "$data" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  else
    code="$(curl -sS -m 15 -X "$method" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  fi
  [ -n "$code" ] || code="000"
  LAST_CODE="$code"
  LAST_BODY="$body"
  LAST_HTTP_CODE="$code"
}

api_call_file() {
  # $1 method, $2 path, $3 request body file, $4 body output file(可空)
  local method="$1" path="$2" datafile="$3" body="${4:-$LOG_DIR/last.json}"
  local url="${API_BASE}${path}" code=""
  code="$(curl -sS -m 15 -X "$method" -H 'Content-Type: application/json' --data-binary @"$datafile" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  LAST_CODE="$code"
  LAST_BODY="$body"
  LAST_HTTP_CODE="$code"
}

body_snippet() {
  if [ -f "${LAST_BODY:-}" ]; then
    tr -d '\n' <"$LAST_BODY" | cut -c1-300 || true
  fi
}

expect_status() {
  local desc="$1" want="$2"
  if [ "$LAST_CODE" = "$want" ]; then
    record_pass "$desc（HTTP $want）"
  else
    record_fail "$desc：期望 HTTP $want，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
  fi
}

expect_2xx() {
  local desc="$1"
  if printf '%s' "${LAST_CODE:-000}" | grep -Eq '^2[0-9][0-9]$'; then
    record_pass "$desc（HTTP $LAST_CODE）"
  else
    record_fail "$desc：期望 2xx，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
  fi
}

run_check() {
  # $1 desc, $2 helper subcommand, rest args
  local desc="$1"
  shift
  local out=""
  if out="$(python3 "$HELPER" "$@" 2>&1)"; then
    record_pass "$desc（$out）"
    return 0
  else
    record_fail "$desc：$out"
    return 1
  fi
}

wait_meeting_status() {
  # $1 meetingId, $2 want status, $3 timeout sec, $4 body out file
  local mid="$1" want="$2" timeout="$3" body="$4"
  local deadline=$((SECONDS + timeout))
  local code="000" st=""
  while [ "$SECONDS" -lt "$deadline" ]; do
    code="$(http_code "${API_BASE}/api/meetings/${mid}" "$body" 5)"
    if [ "$code" = "200" ]; then
      st="$(python3 "$HELPER" meeting-status "$body" 2>/dev/null || true)"
      if [ "$st" = "$want" ]; then
        LAST_HTTP_CODE="$code"
        LAST_CODE="$code"
        LAST_BODY="$body"
        return 0
      fi
      if [ "$st" = "FAILED" ]; then
        LAST_HTTP_CODE="$code"
        LAST_CODE="$code"
        LAST_BODY="$body"
        return 2
      fi
    fi
    sleep 0.2
  done
  LAST_HTTP_CODE="$code"
  LAST_CODE="$code"
  LAST_BODY="$body"
  return 1
}

# ---------- 一键启动工具 ----------

start_oneclick() {
  local log="$1"
  (
    cd "$ROOT_DIR"
    exec env -u LLM_API_KEY -u LLM_BASE_URL -u NEXT_PUBLIC_API_BASE -u NEXT_PUBLIC_WS_BASE \
      PORT="$PORT" WEB_PORT="$WEB_PORT" DB_PATH="$DB_PATH" SEED_DEMO=true LLM_MODE=mock \
      NEXT_TELEMETRY_DISABLED=1 ./start.sh
  ) >"$log" 2>&1 </dev/null &
  START_PID=$!
  STARTED_START=1
}

# ---------- 无头浏览器工具 ----------

find_chrome() {
  local cand=""
  if [ -n "${CHROME_BIN:-}" ] && [ -x "${CHROME_BIN:-}" ]; then
    printf '%s' "$CHROME_BIN"
    return 0
  fi
  cand="$(command -v chrome-headless-shell 2>/dev/null || true)"
  if [ -n "$cand" ] && [ -x "$cand" ]; then
    printf '%s' "$cand"
    return 0
  fi
  for name in google-chrome google-chrome-stable chromium chromium-browser chrome; do
    cand="$(command -v "$name" 2>/dev/null || true)"
    if [ -n "$cand" ] && [ -x "$cand" ]; then
      printf '%s' "$cand"
      return 0
    fi
  done
  for cand in \
    "${HOME:-/root}"/.cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux64/chrome-headless-shell \
    "${HOME:-/root}"/.cache/ms-playwright/chromium_headless_shell-*/chrome-linux*/chrome-headless-shell \
    "${HOME:-/root}"/.cache/ms-playwright/chromium-*/chrome-linux*/chrome; do
    if [ -x "$cand" ]; then
      printf '%s' "$cand"
      return 0
    fi
  done
  return 1
}

dump_dom() {
  # $1 url, $2 out file, $3 virtual time budget ms (默认 12000)
  local url="$1" out="$2" budget="${3:-12000}"
  local profile="$TMP_DIR/chrome-profile-$(date +%s%N)-$$"
  mkdir -p "$profile"
  timeout -k 5 60 "$CHROME_BIN" \
    --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
    --disable-extensions --disable-background-networking --disable-sync \
    --no-first-run --no-default-browser-check --hide-scrollbars \
    --user-data-dir="$profile" \
    --virtual-time-budget="$budget" \
    --dump-dom "$url" >"$out" 2>>"$LOG_DIR/chrome.log"
}

# =====================================================================
# 临时 Python 断言辅助脚本（不依赖 jq）
# =====================================================================
cat >"$HELPER" <<'PY'
#!/usr/bin/env python3
import json
import shlex
import sys

PHASE_KEYS = ["frame", "propose", "challenge", "converge"]
PLANNING_CHECKS = ["目标与范围明确", "关键步骤有负责人", "风险与依赖已列出"]
SEED_NAMES = ["项目经理", "产品经理", "研发负责人", "测试负责人"]


def die(msg):
    print(msg)
    sys.exit(1)


def need(cond, msg):
    if not cond:
        die(msg)


def load(path):
    try:
        with open(path, encoding="utf-8") as fh:
            return json.load(fh)
    except Exception as exc:  # noqa: BLE001
        die(f"响应不是合法 JSON: {exc}")


def short(value, limit=180):
    text = json.dumps(value, ensure_ascii=False)
    return text if len(text) <= limit else text[:limit] + "…"


def write_vars(path, mapping):
    with open(path, "a", encoding="utf-8") as fh:
        for key, value in mapping.items():
            fh.write(f"{key}={shlex.quote(str(value))}\n")


def cmd_healthz(args):
    d = load(args[0])
    need(d == {"status": "ok"}, f'期望 {{"status":"ok"}}，实际 {short(d)}')
    print('{"status":"ok"}')


def cmd_seed_agents(args):
    body, vars_path = args
    d = load(body)
    agents = d.get("agents")
    need(isinstance(agents, list), f"响应缺少 agents 数组: {short(d)}")
    need(len(agents) == 4, f"种子 Agent 数量={len(agents)}，期望 4")
    names = []
    ids = []
    by_token = {}
    for a in agents:
        need(isinstance(a, dict), "agents 元素不是对象")
        aid = a.get("id", "")
        name = a.get("name", "")
        role = a.get("role", "")
        need(isinstance(aid, str) and aid.strip() != "", f"Agent 缺少 id: {short(a)}")
        need(isinstance(name, str) and name.strip() != "", f"Agent 缺少 name: {short(a)}")
        need(isinstance(role, str) and role.strip() != "", f"Agent 缺少 role: {short(a)}")
        names.append(name)
        ids.append(aid)
        for token in SEED_NAMES:
            if token in name or token in role:
                by_token.setdefault(token, aid)
    need(len(set(ids)) == 4, f"4 个种子 Agent id 应互不相同: {ids}")
    for token in SEED_NAMES:
        need(token in by_token, f"种子 Agent 缺少名称/角色含「{token}」者，实际名称={names}")
    write_vars(vars_path, {
        "HOST_AGENT_ID": by_token["项目经理"],
        "PRODUCT_AGENT_ID": by_token["产品经理"],
        "AGENT_IDS_JSON": json.dumps(ids),
    })
    print("; ".join(f"{a.get('name')}/{a.get('role')}" for a in agents))


def cmd_seed_env(args):
    body, vars_path = args
    d = load(body)
    envs = d.get("environments")
    need(isinstance(envs, list), f"响应缺少 environments 数组: {short(d)}")
    need(len(envs) == 1, f"种子环境数量={len(envs)}，期望 1")
    env = envs[0]
    need(isinstance(env, dict), "environments[0] 不是对象")
    need(env.get("name") == "产品周会", f"种子环境名称={env.get('name')!r}，期望 '产品周会'")
    eid = env.get("id", "")
    need(isinstance(eid, str) and eid.strip() != "", "种子环境缺少 id")
    write_vars(vars_path, {"ENV_ID": eid})
    print(f"{env['name']}（{eid}）")


def cmd_env_detail(args):
    body, vars_path = args
    d = load(body)
    env = d.get("environment")
    members = d.get("members")
    meetings = d.get("meetings")
    need(isinstance(env, dict) and env.get("name") == "产品周会", f"环境详情 environment 异常: {short(env)}")
    need(isinstance(members, list), "环境详情缺少 members 数组")
    need(isinstance(meetings, list), "环境详情缺少 meetings 数组")
    need(len(members) == 4, f"环境成员数量={len(members)}，期望 4")
    member_ids = []
    member_names = []
    for i, m in enumerate(members):
        need(isinstance(m, dict), f"members[{i}] 不是对象")
        aid = m.get("agentId", "")
        need(isinstance(aid, str) and aid.strip() != "", f"members[{i}].agentId 为空: {short(m)}")
        member_ids.append(aid)
        agent = m.get("agent")
        if isinstance(agent, dict) and isinstance(agent.get("name"), str):
            member_names.append(agent["name"])
    for token in SEED_NAMES:
        need(any(token in n for n in member_names), f"环境成员缺少「{token}」，实际成员名称={member_names}")
    write_vars(vars_path, {"MEMBER_IDS_JSON": json.dumps(member_ids)})
    print(f"members=4({','.join(member_names)}) meetings={len(meetings)}")


def cmd_meeting_created(args):
    body, vars_path, want_host = args
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("topic") == "Q1 版本上线计划", f"topic={d.get('topic')!r}，期望 'Q1 版本上线计划'")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 DRAFT")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    need(d.get("protocolSource") == "auto", f"protocolSource={d.get('protocolSource')!r}，期望 auto")
    reason = d.get("protocolReason")
    need(isinstance(reason, str) and reason.strip() != "", f"protocolReason 为空: {reason!r}")
    need(d.get("phaseRounds") == 1, f"phaseRounds={d.get('phaseRounds')!r}，期望 1")
    phases = d.get("phases")
    need(isinstance(phases, list) and len(phases) == 4, f"phases 数量异常: {short(phases)}")
    need([p.get("phaseKey") for p in phases] == PHASE_KEYS,
         f"phases phaseKey 顺序={[p.get('phaseKey') for p in phases]}，期望 {PHASE_KEYS}")
    need(all(p.get("status") == "PENDING" for p in phases), "phases 初始状态应均为 PENDING")
    participants = d.get("participants")
    need(isinstance(participants, list) and len(participants) == 4, f"participants 数量异常: {short(participants)}")
    need(all(p.get("roleSource") == "agent" for p in participants), "participants roleSource 应均为 agent")
    need(all(isinstance(p.get("agentId"), str) and p["agentId"].strip() != "" for p in participants),
         "participants agentId 应非空")
    need(d.get("hostAgentId") == want_host, f"hostAgentId={d.get('hostAgentId')!r}，期望 {want_host!r}")
    write_vars(vars_path, {"MEETING_ID": mid})
    print(
        f"id={mid} status=DRAFT protocol=planning source=auto phaseRounds=1 "
        f"phases=frame→propose→challenge→converge(PENDING) participants=4 hostAgentId=项目经理"
    )


def cmd_meeting_awaiting(args):
    body, payload_path, vars_path, product_id = args
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}，期望 AWAITING_CONFIRMATION")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    phases = d.get("phases")
    need(isinstance(phases, list) and len(phases) == 4, "phases 数量异常，期望 4")
    need([p.get("phaseKey") for p in phases] == PHASE_KEYS, "phases 顺序异常")
    for i, p in enumerate(phases):
        need(p.get("status") == "DONE", f"phases[{i}] status={p.get('status')!r}，期望 DONE")
        artifact = p.get("artifact")
        need(isinstance(artifact, dict) and isinstance(artifact.get("summary"), str) and artifact["summary"].strip() != "",
             f"phases[{i}] 阶段产物 summary 为空")
        for fld in ("keyFindings", "decisions", "unresolvedIssues"):
            need(isinstance(artifact.get(fld), list), f"phases[{i}] 阶段产物 {fld} 不是数组")
    messages = d.get("messages")
    need(isinstance(messages, list) and len(messages) == 16,
         f"messages 数量={len(messages) if isinstance(messages, list) else 'N/A'}，期望 16")
    summary = d.get("summary")
    need(isinstance(summary, str) and summary.strip() != "", "summary 为空")
    key_points = d.get("keyPoints")
    need(isinstance(key_points, list) and len(key_points) == 3,
         f"keyPoints 数量={len(key_points) if isinstance(key_points, list) else 'N/A'}，期望 3")
    decisions = d.get("decisions")
    need(isinstance(decisions, list) and 1 <= len(decisions) <= 2,
         f"decisions 数量={len(decisions) if isinstance(decisions, list) else 'N/A'}，期望 1–2")
    need(all(isinstance(x, str) and x.strip() != "" for x in decisions), "decisions 含空项")
    issues = d.get("unresolvedIssues")
    need(isinstance(issues, list) and len(issues) >= 1, "unresolvedIssues 为空")
    for it in issues:
        need(isinstance(it, dict) and isinstance(it.get("text"), str) and it["text"].strip() != "",
             f"unresolvedIssues 元素缺少 text: {short(it)}")
        need(it.get("status") == "open", f"unresolvedIssues status={it.get('status')!r}，期望 open")
    checks = d.get("completionCheck")
    need(isinstance(checks, list) and len(checks) == 3, "completionCheck 数量期望 3")
    need([c.get("item") for c in checks] == PLANNING_CHECKS,
         f"completionCheck 项={[c.get('item') for c in checks]}，期望 {PLANNING_CHECKS}")
    for i, c in enumerate(checks):
        need(c.get("passed") is True, f"completionCheck[{i}].passed={c.get('passed')!r}，期望 true")
        need(isinstance(c.get("note"), str) and c["note"].strip() != "", f"completionCheck[{i}].note 为空")

    items = d.get("actionItems")
    need(isinstance(items, list) and len(items) == 3,
         f"actionItems 数量={len(items) if isinstance(items, list) else 'N/A'}，期望 3")
    participants = d.get("participants", [])
    participant_ids = {p.get("agentId") for p in participants if isinstance(p, dict)}
    names_by_id = {p.get("agentId"): p.get("name") for p in participants if isinstance(p, dict)}
    for i, it in enumerate(items):
        need(isinstance(it, dict), f"actionItems[{i}] 不是对象")
        need(isinstance(it.get("id"), str) and it["id"].strip() != "", f"actionItems[{i}] 缺少 id")
        need(it.get("status") == "PENDING_CONFIRM",
             f"actionItems[{i}].status={it.get('status')!r}，期望 PENDING_CONFIRM")
        need(isinstance(it.get("title"), str) and it["title"].strip() != "", f"actionItems[{i}].title 为空")
        need(it.get("priority") in ("high", "medium", "low"), f"actionItems[{i}].priority={it.get('priority')!r} 非法")
        aid = it.get("assigneeAgentId")
        need(isinstance(aid, str) and aid in participant_ids,
             f"actionItems[{i}].assigneeAgentId={aid!r} 不属于参与人")

    item0, item1, item2 = items[0], items[1], items[2]
    old_assignee = item0.get("assigneeAgentId")
    candidates = [aid for aid in participant_ids if aid != old_assignee]
    if product_id in participant_ids and product_id != old_assignee:
        new_assignee = product_id
    elif candidates:
        new_assignee = sorted(candidates)[0]
    else:
        new_assignee = old_assignee
    new_assignee_name = names_by_id.get(new_assignee) or new_assignee
    new_title = "P6验收-自定义任务"

    payload = {
        "summary": summary,
        "keyPoints": key_points,
        "decisions": decisions,
        "unresolvedIssues": issues,
        "actionItems": [
            {
                "id": item0["id"],
                "title": new_title,
                "description": item0.get("description", ""),
                "assigneeAgentId": new_assignee,
                "priority": item0["priority"],
            },
            {
                "id": item1["id"],
                "title": item1["title"],
                "description": item1.get("description", ""),
                "assigneeAgentId": item1["assigneeAgentId"],
                "priority": item1["priority"],
            },
        ],
    }
    with open(payload_path, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, ensure_ascii=False)
    write_vars(vars_path, {
        "CONFIRM_NEW_TITLE": new_title,
        "CONFIRM_NEW_ASSIGNEE": new_assignee,
        "CONFIRM_ASSIGNEE_NAME": new_assignee_name,
        "ITEM0_ID": item0["id"],
        "ITEM1_ID": item1["id"],
        "ITEM2_ID": item2["id"],
        "ITEM1_TITLE": item1["title"],
        "ITEM1_ASSIGNEE": item1["assigneeAgentId"],
        "ITEM1_PRIORITY": item1["priority"],
    })
    print(
        f"status=AWAITING_CONFIRMATION phases=4×DONE+产物 messages=16 总结/要点3/决议{len(decisions)}/未决{len(issues)}/"
        f"完成检查3全通过/待办3 PENDING_CONFIRM；confirm：待办[0] 标题→「{new_title}」并改派 {new_assignee_name}，保留[1]，删除[2]"
    )


def cmd_meeting_confirmed(args):
    (body, item0_id, item1_id, item2_id, new_title, new_assignee,
     item1_title, item1_assignee, item1_priority) = args
    d = load(body)
    need(d.get("status") == "CONFIRMED", f"status={d.get('status')!r}，期望 CONFIRMED")
    items = d.get("actionItems")
    need(isinstance(items, list), "会议详情 actionItems 不是数组")
    need(len(items) == 2, f"actionItems 数量={len(items)}，期望 2（保留 2 条、删除 1 条）")
    ids = [it.get("id") for it in items]
    need(ids == [item0_id, item1_id], f"actionItems ids={ids}，期望 [{item0_id}, {item1_id}]")
    need(item2_id not in ids, "被删除的待办仍然存在")
    for i, it in enumerate(items):
        need(it.get("status") == "OPEN", f"actionItems[{i}].status={it.get('status')!r}，期望 OPEN")
    item0, item1 = items[0], items[1]
    need(item0.get("title") == new_title, f"actionItems[0].title={item0.get('title')!r}，期望 {new_title!r}")
    need(item0.get("assigneeAgentId") == new_assignee,
         f"actionItems[0].assigneeAgentId={item0.get('assigneeAgentId')!r}，期望 {new_assignee!r}")
    need(item1.get("title") == item1_title, f"actionItems[1].title={item1.get('title')!r}，期望不变")
    need(item1.get("assigneeAgentId") == item1_assignee, "actionItems[1].assigneeAgentId 应保持不变")
    need(item1.get("priority") == item1_priority, "actionItems[1].priority 应保持不变")
    print("status=CONFIRMED；保留 2 条待办均为 OPEN；[0] 标题与负责人修改生效；[1] 保持不变；[2] 已删除")


def cmd_action_items_open(args):
    body, item0_id, item1_id, item2_id, new_title, new_assignee = args
    d = load(body)
    items = d.get("actionItems")
    need(isinstance(items, list), f"响应缺少 actionItems 数组: {short(d)}")
    need(len(items) >= 2, f"OPEN 待办数量={len(items)}，期望至少 2")
    need(all(it.get("status") == "OPEN" for it in items), "OPEN 查询结果含非 OPEN 状态项")
    by_id = {it.get("id"): it for it in items}
    need(item0_id in by_id and item1_id in by_id,
         f"OPEN 待办缺少 {item0_id}/{item1_id}；实际 ids={list(by_id.keys())}")
    need(item2_id not in by_id, f"已删除的待办 {item2_id} 不应出现在 OPEN 列表")
    need(by_id[item0_id].get("title") == new_title,
         f"OPEN 待办[0] title={by_id[item0_id].get('title')!r}，期望 {new_title!r}")
    need(by_id[item0_id].get("assigneeAgentId") == new_assignee,
         f"OPEN 待办[0] assigneeAgentId={by_id[item0_id].get('assigneeAgentId')!r}，期望 {new_assignee!r}")
    print(f"GET /api/action-items?status=OPEN 共 {len(items)} 条均 OPEN，包含修改后的标题与负责人（{item0_id}）及保留待办（{item1_id}），不含已删除待办")


def cmd_dom_check(args):
    path, tokens = args[0], args[1:]
    try:
        with open(path, encoding="utf-8") as fh:
            html = fh.read()
    except Exception as exc:  # noqa: BLE001
        die(f"无法读取 DOM 文件: {exc}")
    need(len(html.strip()) > 0, "DOM 为空")
    missing = [t for t in tokens if t not in html]
    need(not missing, f"DOM 缺少关键内容: {missing}（DOM 长度 {len(html)} 字符，片段: {html[:180]!r}）")
    print("含 " + " / ".join(tokens))


def cmd_meeting_status(args):
    d = load(args[0])
    print(d.get("status", ""))


COMMANDS = {
    "healthz": cmd_healthz,
    "seed-agents": cmd_seed_agents,
    "seed-env": cmd_seed_env,
    "env-detail": cmd_env_detail,
    "meeting-created": cmd_meeting_created,
    "meeting-awaiting": cmd_meeting_awaiting,
    "meeting-confirmed": cmd_meeting_confirmed,
    "action-items-open": cmd_action_items_open,
    "dom-check": cmd_dom_check,
    "meeting-status": cmd_meeting_status,
}


def main():
    if len(sys.argv) < 2 or sys.argv[1] not in COMMANDS:
        die(f"未知子命令: {sys.argv[1:2]}；可用: {', '.join(COMMANDS)}")
    COMMANDS[sys.argv[1]](sys.argv[2:])


if __name__ == "__main__":
    main()
PY

# =====================================================================
# 阶段 1：静态检查与回归
# =====================================================================
section "阶段 1：静态检查与回归"
info "项目根目录: $ROOT_DIR"
info "目标端口: PORT=$PORT (后端), WEB_PORT=$WEB_PORT (前端), API_BASE=$API_BASE"

if bash -n "$ROOT_DIR/start.sh" >"$LOG_DIR/start-syntax.log" 2>&1; then
  record_pass "bash -n start.sh 语法检查通过"
else
  record_fail "bash -n start.sh 语法检查失败"
  dump_log "$LOG_DIR/start-syntax.log" 20
fi

if [ -x "$ROOT_DIR/start.sh" ]; then
  record_pass "start.sh 存在且可执行（./start.sh 可一键启动）"
else
  record_fail "start.sh 不存在或不可执行"
fi

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test -count=1 ./...（回归）"
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（回归）"
else
  record_fail "go test -count=1 ./... 失败"
  dump_log "$LOG_DIR/go-test.log" 40
fi

info "核对 README.md 快速开始/配置/演示/脚本等关键内容"
if [ -f "$ROOT_DIR/README.md" ]; then
  record_pass "README.md 存在"
  README_MISSING=()
  for token in "快速开始" "./start.sh" "docker compose up" "LLM_MODE" "LLM_API_KEY" "LLM_BASE_URL" \
    "Mock" "scripts/acceptance/" "docs/demo-script.md" "AgendaFlow" "TaskSink" "产品周会"; do
    if ! grep -qF -- "$token" "$ROOT_DIR/README.md"; then
      README_MISSING+=("$token")
    fi
  done
  if [ "${#README_MISSING[@]}" -eq 0 ]; then
    record_pass "README.md 含关键内容（快速开始/./start.sh/docker compose up/Mock 与 LLM 配置/scripts/acceptance//docs/demo-script.md/AgendaFlow/TaskSink/产品周会）"
  else
    record_fail "README.md 缺少关键内容: ${README_MISSING[*]}"
  fi
else
  record_fail "README.md 不存在"
fi

# =====================================================================
# 阶段 2：Docker Compose 配置校验（不执行 docker build/up）
# =====================================================================
section "阶段 2：Docker Compose 配置校验"
if ! command -v docker >/dev/null 2>&1; then
  DOCKER_MODE="skipped"
  record_skip "本机未安装 docker，跳过 docker compose 配置校验（不计为失败）"
  info "Docker 验证方式: SKIP（docker 命令不可用）"
elif ! docker compose version >"$LOG_DIR/docker-compose-version.log" 2>&1; then
  DOCKER_MODE="skipped"
  record_skip "docker 可用但 docker compose 插件不可用，跳过 compose 配置校验（不计为失败）"
  dump_log "$LOG_DIR/docker-compose-version.log" 10
  info "Docker 验证方式: SKIP（docker compose 插件不可用）"
else
  DOCKER_DAEMON="unavailable"
  if docker info >"$LOG_DIR/docker-info.log" 2>&1; then
    DOCKER_DAEMON="available"
  fi
  info "docker 守护进程状态: $DOCKER_DAEMON（本脚本不执行 docker build/up，避免耗时与外部网络/镜像拉取依赖）"
  if (cd "$ROOT_DIR" && docker compose -f docker-compose.yml config --quiet >"$LOG_DIR/docker-compose-config.log" 2>&1); then
    DOCKER_MODE="config"
    record_pass "docker compose config --quiet 通过（compose 语法与变量解析有效）"
  else
    record_fail "docker compose config --quiet 失败"
    dump_log "$LOG_DIR/docker-compose-config.log" 30
  fi

  if [ "$DOCKER_MODE" = "config" ]; then
    # 清除脚本自身的 PORT/WEB_PORT 环境变量，验证 compose 默认值与显式覆盖解析
    if (cd "$ROOT_DIR" && env -u PORT -u WEB_PORT docker compose -f docker-compose.yml config >"$LOG_DIR/docker-compose-rendered.yml" 2>&1); then
      if grep -qF "NEXT_PUBLIC_API_BASE: http://localhost:8080" "$LOG_DIR/docker-compose-rendered.yml"; then
        record_pass "docker compose config（默认环境）输出 NEXT_PUBLIC_API_BASE=http://localhost:8080 构建参数"
      else
        record_fail "docker compose config（默认环境）输出缺少 NEXT_PUBLIC_API_BASE=http://localhost:8080 构建参数"
        dump_log "$LOG_DIR/docker-compose-rendered.yml" 40
      fi
    else
      record_fail "docker compose config（默认环境）解析失败"
      dump_log "$LOG_DIR/docker-compose-rendered.yml" 40
    fi
    if (cd "$ROOT_DIR" && env -u WEB_PORT PORT=19090 docker compose -f docker-compose.yml config >"$LOG_DIR/docker-compose-rendered-override.yml" 2>&1); then
      if grep -qF "NEXT_PUBLIC_API_BASE: http://localhost:19090" "$LOG_DIR/docker-compose-rendered-override.yml"; then
        record_pass "docker compose config 在 PORT=19090 下输出 NEXT_PUBLIC_API_BASE=http://localhost:19090（构建参数随端口覆盖）"
      else
        record_fail "docker compose config 在 PORT=19090 下未输出对应的 NEXT_PUBLIC_API_BASE=http://localhost:19090"
        dump_log "$LOG_DIR/docker-compose-rendered-override.yml" 40
      fi
    else
      record_fail "PORT=19090 docker compose config 解析失败"
    fi
  fi
  info "Docker 验证方式: compose 配置解析（daemon=$DOCKER_DAEMON；未执行 docker build/up）"
fi

# =====================================================================
# 阶段 3：一键启动真实验证（./start.sh + 临时 DB + Mock 演示全流程）
# =====================================================================
section "阶段 3：一键启动真实验证（./start.sh，临时 DB，Mock 演示流程）"

PORT_BUSY=0
if port_in_use "$PORT"; then
  record_fail "后端端口 $PORT 已被占用，无法进行一键启动验证"
  PORT_BUSY=1
else
  record_pass "后端端口 $PORT 空闲可用"
fi
if port_in_use "$WEB_PORT"; then
  record_fail "前端端口 $WEB_PORT 已被占用，无法进行一键启动验证"
  PORT_BUSY=1
else
  record_pass "前端端口 $WEB_PORT 空闲可用"
fi

if [ "$PORT_BUSY" -eq 1 ]; then
  info "跳过一键启动运行验收（请释放端口 ${PORT}/${WEB_PORT} 或通过 PORT / WEB_PORT 覆盖指定空闲端口后重试）"
  port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
  port_in_use "$WEB_PORT" && info "端口 $WEB_PORT 占用进程: $(lsof -nP -iTCP:"$WEB_PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
else
  info "隔离环境: DB_PATH=$DB_PATH（空库首次启动） SEED_DEMO=true LLM_MODE=mock 无 LLM_API_KEY"
  if [ -f "$ROOT_DIR/.env" ]; then
    info "注意：仓库存在 .env，start.sh 会加载它（可能覆盖脚本传入的环境变量）"
  fi

  info "后台以独立进程组运行 ./start.sh（日志: $LOG_DIR/start.log）"
  start_oneclick "$LOG_DIR/start.log"
  START_PGID="$(ps -o pgid= -p "$START_PID" 2>/dev/null | tr -d ' ' || true)"
  info "start.sh PID=$START_PID（PGID=${START_PGID:-unknown}）"

  # ---- 等待 /healthz ----
  HEALTH_BODY="$LOG_DIR/healthz.json"
  set +e
  wait_for_http "${API_BASE}/healthz" 60 "$HEALTH_BODY" "$START_PID" 5
  WAIT_RC=$?
  set -e
  if [ "$WAIT_RC" -eq 0 ]; then
    record_pass "GET ${API_BASE}/healthz 返回 HTTP 200（start.sh 自动构建并启动 Go server）"
    run_check "/healthz 响应体为有效 JSON 且等于 {\"status\":\"ok\"}" healthz "$HEALTH_BODY" || true
    SERVER_READY=1
  else
    SERVER_READY=0
    if [ "$WAIT_RC" -eq 2 ]; then
      record_fail "GET ${API_BASE}/healthz 失败：start.sh/server 进程提前退出"
    else
      record_fail "GET ${API_BASE}/healthz 未在 60s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
    fi
    dump_log "$LOG_DIR/start.log" 60
  fi

  # ---- 等待 Web 首页 ----
  WEB_HOME_BODY="$LOG_DIR/web-home.body"
  if [ "$SERVER_READY" -eq 1 ]; then
    set +e
    wait_for_http "${WEB_BASE}/" 120 "$WEB_HOME_BODY" "$START_PID" 30
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "GET ${WEB_BASE}/ 返回 HTTP 200（start.sh 启动 npm run dev -- -p ${WEB_PORT}）"
      WEB_READY=1
    else
      WEB_READY=0
      if [ "$WAIT_RC" -eq 2 ]; then
        record_fail "GET ${WEB_BASE}/ 失败：start.sh 进程提前退出"
      else
        record_fail "GET ${WEB_BASE}/ 未在 120s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      fi
      dump_log "$LOG_DIR/start.log" 60
    fi
  else
    WEB_READY=0
  fi

  # ---- start.sh 终端输出访问地址 ----
  if [ "$SERVER_READY" -eq 1 ] && [ "$WEB_READY" -eq 1 ]; then
    if grep -qF "http://localhost:${PORT}/healthz" "$LOG_DIR/start.log" && grep -qF "http://localhost:${WEB_PORT}" "$LOG_DIR/start.log"; then
      record_pass "start.sh 日志输出访问地址（Server: http://localhost:${PORT}/healthz 与 Web: http://localhost:${WEB_PORT}）"
    else
      record_fail "start.sh 日志未输出预期的访问地址（PORT=${PORT} / WEB_PORT=${WEB_PORT}）"
      dump_log "$LOG_DIR/start.log" 30
    fi
  fi

  # ---- 种子与 API 演示流程 ----
  if [ "$SERVER_READY" -eq 1 ]; then
    section "阶段 3a：首次空库种子校验（API）"
    api_call GET "/api/agents" "" "$LOG_DIR/agents.json"
    expect_status "GET /api/agents 种子列表" "200"
    if [ "$LAST_CODE" = "200" ]; then
      if run_check "GET /api/agents 返回 4 个种子 Agent（项目经理/产品经理/研发负责人/测试负责人）" \
        seed-agents "$LOG_DIR/agents.json" "$VARS_FILE"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi

    api_call GET "/api/environments" "" "$LOG_DIR/envs.json"
    expect_status "GET /api/environments 种子列表" "200"
    if [ "$LAST_CODE" = "200" ]; then
      if run_check "GET /api/environments 返回 1 个种子环境「产品周会」" seed-env "$LOG_DIR/envs.json" "$VARS_FILE"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi

    if [ -n "$ENV_ID" ]; then
      api_call GET "/api/environments/${ENV_ID}" "" "$LOG_DIR/env-detail.json"
      expect_status "GET /api/environments/{id} 种子环境详情" "200"
      if [ "$LAST_CODE" = "200" ]; then
        if run_check "种子环境「产品周会」含 4 名种子成员" env-detail "$LOG_DIR/env-detail.json" "$VARS_FILE"; then
          # shellcheck disable=SC1090
          source "$VARS_FILE"
        fi
      fi
    fi

    section "阶段 3b：Mock 演示主链路（创建会议 → start → AWAITING_CONFIRMATION → confirm）"
    if [ -n "$ENV_ID" ] && [ -n "$HOST_AGENT_ID" ] && [ "$MEMBER_IDS_JSON" != "[]" ]; then
      M_BODY="$(printf '{"topic":"Q1 版本上线计划","agenda":"确定 Q1 版本范围、里程碑、风险与各角色待办","roleMode":"manual","participantAgentIds":%s,"hostAgentId":"%s","phaseRounds":1}' "$MEMBER_IDS_JSON" "$HOST_AGENT_ID")"
      api_call POST "/api/environments/${ENV_ID}/meetings" "$M_BODY" "$LOG_DIR/meeting-created.json"
      expect_status "POST /api/environments/{id}/meetings（Q1 版本上线计划，自动路由，manual 4 人，host 项目经理，phaseRounds=1）" "201"
      if [ "$LAST_CODE" = "201" ]; then
        if run_check "创建会议断言（DRAFT/planning/auto/理由非空/4 阶段 PENDING/4 参与人/主持人=项目经理）" \
          meeting-created "$LOG_DIR/meeting-created.json" "$VARS_FILE" "$HOST_AGENT_ID"; then
          # shellcheck disable=SC1090
          source "$VARS_FILE"
        fi
      fi

      if [ -n "$MEETING_ID" ]; then
        api_call POST "/api/meetings/${MEETING_ID}/start" "" "$LOG_DIR/meeting-start.json"
        expect_2xx "POST /api/meetings/{id}/start 启动会议"
        info "轮询 GET /api/meetings/${MEETING_ID} 直至 status=AWAITING_CONFIRMATION（最长 30s）"
        set +e
        wait_meeting_status "$MEETING_ID" "AWAITING_CONFIRMATION" 30 "$LOG_DIR/meeting-awaiting.json"
        WAIT_RC=$?
        set -e
        if [ "$WAIT_RC" -eq 0 ]; then
          record_pass "会议完成四阶段讨论与总结，进入 AWAITING_CONFIRMATION（GET 会议详情 HTTP 200）"
          if run_check "确认前会议断言（4 阶段 DONE+产物/16 条消息/总结/要点3/决议1–2/未决/完成检查3全通过/待办3 PENDING_CONFIRM）" \
            meeting-awaiting "$LOG_DIR/meeting-awaiting.json" "$CONFIRM_PAYLOAD" "$VARS_FILE" "$PRODUCT_AGENT_ID"; then
            # shellcheck disable=SC1090
            source "$VARS_FILE"
          fi
        elif [ "$WAIT_RC" -eq 2 ]; then
          record_fail "会议进入 FAILED，未到达 AWAITING_CONFIRMATION"
          dump_log "$LOG_DIR/start.log" 40
        else
          record_fail "会议未在 30s 内进入 AWAITING_CONFIRMATION（最后一次 HTTP=${LAST_HTTP_CODE:-000}）"
          dump_log "$LOG_DIR/start.log" 40
        fi
      fi

      if [ -n "$MEETING_ID" ] && [ -s "$CONFIRM_PAYLOAD" ]; then
        api_call_file POST "/api/meetings/${MEETING_ID}/confirm" "$CONFIRM_PAYLOAD" "$LOG_DIR/confirm-ok.json"
        expect_2xx "POST /api/meetings/{id}/confirm（修改待办[0]标题与负责人、保留[1]、删除[2]）"
        api_call GET "/api/meetings/${MEETING_ID}" "" "$LOG_DIR/meeting-confirmed.json"
        expect_status "confirm 后 GET 会议详情" "200"
        if [ "$LAST_CODE" = "200" ] && [ -n "$ITEM0_ID" ]; then
          run_check "确认后会议断言（CONFIRMED/保留 2 条 OPEN/修改生效/删除生效）" \
            meeting-confirmed "$LOG_DIR/meeting-confirmed.json" \
            "$ITEM0_ID" "$ITEM1_ID" "$ITEM2_ID" "$CONFIRM_NEW_TITLE" "$CONFIRM_NEW_ASSIGNEE" \
            "$ITEM1_TITLE" "$ITEM1_ASSIGNEE" "$ITEM1_PRIORITY" || true
        fi
        api_call GET "/api/action-items?status=OPEN" "" "$LOG_DIR/action-items-open.json"
        expect_status "GET /api/action-items?status=OPEN" "200"
        if [ "$LAST_CODE" = "200" ] && [ -n "$ITEM0_ID" ]; then
          run_check "OPEN 任务查询包含保留待办及修改后的标题/负责人" \
            action-items-open "$LOG_DIR/action-items-open.json" \
            "$ITEM0_ID" "$ITEM1_ID" "$ITEM2_ID" "$CONFIRM_NEW_TITLE" "$CONFIRM_NEW_ASSIGNEE" || true
        fi
      else
        record_fail "confirm 未执行：缺少会议或确认请求体"
      fi
    else
      record_fail "会议创建未执行：缺少环境/成员/主持人种子数据"
    fi

    # ---- 无头浏览器 DOM 验证首页（确认 start.sh 注入的 NEXT_PUBLIC_API_BASE 生效） ----
    section "阶段 3c：首页客户端渲染验证（无头浏览器 --dump-dom）"
    if CHROME_BIN="$(find_chrome 2>/dev/null)"; then
      DOM_MODE="chrome"
      info "检测到无头浏览器: $CHROME_BIN"
      if [ "$WEB_READY" -eq 1 ]; then
        DOM_TOKENS=("智能体大脑协作平台" "总览" "产品周会" "Agent 数量" "环境数量" "新建环境" "进入环境")
        DOM_OK=0
        for attempt in 1 2; do
          BUDGET=12000
          [ "$attempt" -eq 2 ] && BUDGET=18000
          if dump_dom "${WEB_BASE}/" "$DOM_DIR/home.html" "$BUDGET" 2>>"$LOG_DIR/chrome-run.log"; then
            if OUT="$(python3 "$HELPER" dom-check "$DOM_DIR/home.html" "${DOM_TOKENS[@]}" 2>&1)"; then
              record_pass "DOM ${WEB_BASE}/ 客户端渲染出现「产品周会」/总览内容（NEXT_PUBLIC_API_BASE 注入生效）（$OUT）"
              DOM_OK=1
              break
            fi
            info "第 ${attempt} 次 DOM 断言未通过: $OUT"
          else
            info "第 ${attempt} 次无头浏览器 --dump-dom 执行失败"
          fi
          sleep 1
        done
        if [ "$DOM_OK" -ne 1 ]; then
          record_fail "DOM ${WEB_BASE}/ 未出现「产品周会」/总览内容（start.sh 注入的 NEXT_PUBLIC_API_BASE 或前端渲染异常）"
          dump_log "$LOG_DIR/chrome.log" 15
          dump_log "$LOG_DIR/chrome-run.log" 15
        fi
      else
        record_skip "Web 未就绪，跳过首页 DOM 验证"
      fi
    else
      CHROME_BIN=""
      DOM_MODE="degraded"
      record_skip "未检测到 chrome-headless-shell/Chromium，跳过客户端 DOM 验证（以 API 联调结果为准）"
      info "DOM 验证方式: 未执行（无 chrome-headless-shell/Chromium，以 API 联调为准）"
    fi
  fi

  # ---- 清理与端口释放 ----
  section "清理 start.sh 进程组、端口与临时文件"
  set +e
  cleanup_runtime
  CLEAN_RC=$?
  set -e
  if [ "$CLEAN_RC" -eq 0 ] && [ "$RESIDUAL_FORCED" -eq 0 ]; then
    record_pass "start.sh 进程组（含 server/npm/next 子进程）已整组终止，端口 ${PORT}/${WEB_PORT} 已释放，无残留进程"
  elif [ "$CLEAN_RC" -eq 0 ]; then
    record_pass "存在残留进程，已强制清理并记录；端口 ${PORT}/${WEB_PORT} 已释放"
  else
    record_fail "清理后端口仍被占用 (PORT=$PORT, WEB_PORT=$WEB_PORT)"
    port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
    port_in_use "$WEB_PORT" && info "端口 $WEB_PORT 占用进程: $(lsof -nP -iTCP:"$WEB_PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
  fi
  if port_in_use "$PORT" || port_in_use "$WEB_PORT"; then
    info "残留端口监听进程：$(lsof -nP -iTCP:"$PORT" -iTCP:"$WEB_PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
  fi

  rm -rf "$TMP_DIR" 2>/dev/null || true
  if [ ! -e "$DB_PATH" ] && [ ! -d "$TMP_DIR" ]; then
    record_pass "临时 DB、日志与临时目录已删除（$TMP_DIR）"
  else
    record_fail "临时 DB/日志/目录清理失败: $TMP_DIR"
  fi
fi

# =====================================================================
# 汇总
# =====================================================================
section "P6 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
if [ "$DOCKER_MODE" = "config" ]; then
  printf '\nDocker 验证方式: docker compose config 语法解析 + NEXT_PUBLIC_API_BASE 构建参数检查（未执行 docker build/up）\n'
else
  printf '\nDocker 验证方式: SKIP（docker 或 docker compose 不可用，不计为失败）\n'
fi
if [ "$DOM_MODE" = "chrome" ]; then
  printf 'DOM 验证方式: 无头浏览器（%s --dump-dom，含 --virtual-time-budget）\n' "$CHROME_BIN"
elif [ "$DOM_MODE" = "degraded" ]; then
  printf 'DOM 验证方式: 未执行（无 chrome-headless-shell/Chromium，以 API 联调结果为准）\n'
else
  printf 'DOM 验证方式: 未执行（运行验收被跳过或前端未就绪）\n'
fi
printf '通过: %d，失败: %d，跳过: %d\n' "$PASS_COUNT" "$FAIL_COUNT" "$SKIP_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P6 验收结果: FAIL\n'
  exit 1
fi
printf 'P6 验收结果: PASS\n'
exit 0
