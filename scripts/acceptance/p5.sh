#!/usr/bin/env bash
# P5 Web 界面独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / web tsc --noEmit / npm run build
#       + 临时 DB + 种子数据 + Mock 后端（默认 PORT=18086）
#       + 以 NEXT_PUBLIC_API_BASE=http://localhost:${PORT} 构建并启动 Next.js（默认 WEB_PORT=13001）
#       + 页面壳 curl 检查（/、/agents、/tasks）
#       + 无头浏览器 DOM 检查（chrome-headless-shell / Chromium --dump-dom）：
#           /agents 种子 4 Agent；/ 环境「产品周会」与统计/快捷入口
#           API 创建完整会议（Q1 版本上线计划，自动路由，manual 4 人，host 项目经理，phaseRounds=1）→ start → AWAITING_CONFIRMATION
#           /environments/{id} 产品周会/成员/会议/发起会议
#           /meetings/{id} 总结确认/完成检查/待办/确认并开工/阶段产物（确认前）
#           API confirm（改一条待办标题为「P5验收-自定义任务」、改派产品经理、删除一条）
#           /meetings/{id} 已确认开工/开工任务清单/查看开工任务（确认后）
#           /tasks 出现「P5验收-自定义任务」、负责人分组与已开工状态
#       + 若浏览器不可用则退化：curl 页面壳 + API 全流程验证，并明确标注未做客户端 DOM 验证
#       + 进程、端口、临时目录清理（不删除仓库 node_modules，保留 .next 构建产物）
# 用法：在任意目录执行 /path/to/scripts/acceptance/p5.sh
# 环境变量：PORT（默认 18086）、WEB_PORT（默认 13001）、CHROME_BIN（可选，指定无头浏览器路径）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server / npm / next / node 子进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18086}"
WEB_PORT="${WEB_PORT:-13001}"
export PORT WEB_PORT

API_BASE="http://localhost:${PORT}"
WEB_BASE="http://localhost:${WEB_PORT}"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p5.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
VARS_FILE="$TMP_DIR/vars.sh"
DOM_DIR="$TMP_DIR/dom"
CONFIRM_PAYLOAD="$LOG_DIR/confirm-payload.json"
mkdir -p "$LOG_DIR" "$DOM_DIR"
: >"$VARS_FILE"

PASS_COUNT=0
FAIL_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
LAST_CODE="000"
LAST_BODY=""
SERVER_PID=""
WEB_PID=""
STARTED_SERVER=0
STARTED_WEB=0
CLEANED=0
CLEANUP_RC=0
SERVER_READY=0
WEB_READY=0
WEB_DEPS_OK=1
WEB_BUILD_OK=0
WEB_RUNTIME_BUILD_OK=0
CHROME_BIN=""
DOM_MODE="none"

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
  for i in $(seq 1 30); do
    if ! group_alive "$pid"; then
      wait "$pid" 2>/dev/null || true
      return 0
    fi
    sleep 0.2
  done
  kill -KILL -- "-$pid" 2>/dev/null || true
  sleep 0.3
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
  if [ -n "$WEB_PID" ]; then
    kill_group "$WEB_PID"
    WEB_PID=""
  fi
  if [ -n "$SERVER_PID" ]; then
    kill_group "$SERVER_PID"
    SERVER_PID=""
  fi
  if [ "$STARTED_WEB" -eq 1 ]; then
    if ! wait_port_free "$WEB_PORT" 8; then
      force_kill_port "$WEB_PORT"
      wait_port_free "$WEB_PORT" 5 || rc=1
    fi
    port_in_use "$WEB_PORT" && rc=1
  fi
  if [ "$STARTED_SERVER" -eq 1 ]; then
    if ! wait_port_free "$PORT" 8; then
      force_kill_port "$PORT"
      wait_port_free "$PORT" 5 || rc=1
    fi
    port_in_use "$PORT" && rc=1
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
  # $1 url, $2 timeout sec, $3 body file, $4 pid to guard (optional)
  local url="$1" timeout="$2" body="$3" pid="${4:-}"
  local deadline=$((SECONDS + timeout))
  local code="000"
  while [ "$SECONDS" -lt "$deadline" ]; do
    if [ -n "$pid" ] && ! group_alive "$pid"; then
      LAST_HTTP_CODE="000"
      return 2
    fi
    code="$(http_code "$url" "$body" 5)"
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

# ---------- 启动工具 ----------

start_server() {
  local log="$1"
  (
    cd "$ROOT_DIR"
    exec env -u LLM_API_KEY -u LLM_BASE_URL \
      PORT="$PORT" LLM_MODE=mock DB_PATH="$DB_PATH" SEED_DEMO=true \
      "$SERVER_BIN"
  ) >"$log" 2>&1 </dev/null &
  SERVER_PID=$!
  STARTED_SERVER=1
}

start_web() {
  local log="$1"
  (
    cd "$ROOT_DIR/web"
    exec env -u NEXT_PUBLIC_WS_BASE NEXT_TELEMETRY_DISABLED=1 \
      npm run start -- -p "$WEB_PORT"
  ) >"$log" 2>&1 </dev/null &
  WEB_PID=$!
  STARTED_WEB=1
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
  # $1 url, $2 out file, $3 virtual time budget ms (默认 8000)
  local url="$1" out="$2" budget="${3:-8000}"
  local profile="$TMP_DIR/chrome-profile-$(date +%s%N)-$$"
  mkdir -p "$profile"
  timeout -k 5 45 "$CHROME_BIN" \
    --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
    --disable-extensions --disable-background-networking --disable-sync \
    --no-first-run --no-default-browser-check --hide-scrollbars \
    --user-data-dir="$profile" \
    --virtual-time-budget="$budget" \
    --dump-dom "$url" >"$out" 2>>"$LOG_DIR/chrome.log"
}

dump_dom_and_check() {
  # $1 desc, $2 url, $3 dom file, $4 budget, rest: required tokens
  local desc="$1" url="$2" out="$3" budget="$4"
  shift 4
  if ! dump_dom "$url" "$out" "$budget"; then
    record_fail "$desc：无头浏览器 --dump-dom 失败（url=$url，日志见 chrome.log）"
    dump_log "$LOG_DIR/chrome.log" 15
    return 1
  fi
  if [ ! -s "$out" ]; then
    record_fail "$desc：无头浏览器返回空 DOM（url=$url）"
    return 1
  fi
  run_check "$desc" dom-check "$out" "$@"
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
    print("; ".join(f"{n}/{r}" for n, r in [(a.get('name'), a.get('role')) for a in agents]))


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
    body, payload_path, vars_path, product_id, product_name = args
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
    messages = d.get("messages")
    need(isinstance(messages, list) and len(messages) == 16, f"messages 数量={len(messages) if isinstance(messages, list) else 'N/A'}，期望 16")
    summary = d.get("summary")
    need(isinstance(summary, str) and summary.strip() != "", "summary 为空")
    key_points = d.get("keyPoints")
    need(isinstance(key_points, list) and len(key_points) == 3, f"keyPoints 数量={len(key_points) if isinstance(key_points, list) else 'N/A'}，期望 3")
    decisions = d.get("decisions")
    need(isinstance(decisions, list) and len(decisions) == 2, f"decisions 数量={len(decisions) if isinstance(decisions, list) else 'N/A'}，期望 2")
    issues = d.get("unresolvedIssues")
    need(isinstance(issues, list) and len(issues) >= 1, "unresolvedIssues 为空")
    checks = d.get("completionCheck")
    need(isinstance(checks, list) and len(checks) == 3, "completionCheck 数量期望 3")
    need([c.get("item") for c in checks] == PLANNING_CHECKS, f"completionCheck 项={[c.get('item') for c in checks]}，期望 {PLANNING_CHECKS}")
    need(all(c.get("passed") is True for c in checks), "completionCheck 应全部 passed=true")

    items = d.get("actionItems")
    need(isinstance(items, list) and len(items) == 3, f"actionItems 数量={len(items) if isinstance(items, list) else 'N/A'}，期望 3")
    for i, it in enumerate(items):
        need(isinstance(it, dict), f"actionItems[{i}] 不是对象")
        need(it.get("status") == "PENDING_CONFIRM", f"actionItems[{i}].status={it.get('status')!r}，期望 PENDING_CONFIRM")
        need(isinstance(it.get("title"), str) and it["title"].strip() != "", f"actionItems[{i}].title 为空")
        need(it.get("priority") in ("high", "medium", "low"), f"actionItems[{i}].priority={it.get('priority')!r} 非法")

    participant_ids = {p.get("agentId") for p in d.get("participants", []) if isinstance(p, dict)}
    new_title = "P5验收-自定义任务"
    new_assignee = product_id if product_id in participant_ids else next(iter(participant_ids), "")
    need(new_assignee != "", "未找到可用待办负责人")
    for it in items:
        need(it.get("assigneeAgentId") in participant_ids, f"待办负责人 {it.get('assigneeAgentId')!r} 不属于参与人")

    item0, item1, item2 = items[0], items[1], items[2]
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
        "CONFIRM_ASSIGNEE_NAME": product_name,
        "ITEM0_ID": item0["id"],
        "ITEM1_ID": item1["id"],
        "ITEM2_ID": item2["id"],
        "ITEM1_TITLE": item1["title"],
        "ITEM1_ASSIGNEE": item1["assigneeAgentId"],
        "ITEM1_PRIORITY": item1["priority"],
    })
    print(
        f"status=AWAITING_CONFIRMATION phases=4×DONE messages=16 总结/要点3/决议2/未决{len(issues)}/完成检查3全通过 "
        f"actionItems=3 PENDING_CONFIRM；确认请求：待办[0] 标题改为「{new_title}」并改派 {product_name}，删除待办[2]"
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
    "seed-agents": cmd_seed_agents,
    "seed-env": cmd_seed_env,
    "env-detail": cmd_env_detail,
    "meeting-created": cmd_meeting_created,
    "meeting-awaiting": cmd_meeting_awaiting,
    "meeting-confirmed": cmd_meeting_confirmed,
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
# 阶段 1：静态检查与构建
# =====================================================================
section "阶段 1：静态检查与构建"
info "项目根目录: $ROOT_DIR"
info "目标端口: PORT=$PORT (后端), WEB_PORT=$WEB_PORT (前端), API_BASE=$API_BASE"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test -count=1 ./..."
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（回归）"
else
  record_fail "go test -count=1 ./... 失败"
  dump_log "$LOG_DIR/go-test.log" 40
fi

# web 依赖检查
if [ ! -d "$ROOT_DIR/web/node_modules" ]; then
  info "web/node_modules 不存在，尝试安装依赖"
  if [ -f "$ROOT_DIR/web/package-lock.json" ]; then
    if (cd "$ROOT_DIR/web" && npm ci --prefer-offline --no-audit --no-fund >"$LOG_DIR/npm-install.log" 2>&1); then
      record_pass "web 依赖安装 (npm ci) 通过"
    else
      record_fail "web 依赖安装 (npm ci) 失败"
      dump_log "$LOG_DIR/npm-install.log" 30
      WEB_DEPS_OK=0
    fi
  else
    if (cd "$ROOT_DIR/web" && npm install --prefer-offline --no-audit --no-fund >"$LOG_DIR/npm-install.log" 2>&1); then
      record_pass "web 依赖安装 (npm install) 通过"
    else
      record_fail "web 依赖安装 (npm install) 失败"
      dump_log "$LOG_DIR/npm-install.log" 30
      WEB_DEPS_OK=0
    fi
  fi
else
  info "web/node_modules 已存在，跳过依赖安装"
fi

if [ "$WEB_DEPS_OK" -eq 1 ]; then
  info "执行 cd web && npm run build（标准构建）"
  if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_API_BASE -u NEXT_PUBLIC_WS_BASE NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build.log" 2>&1); then
    record_pass "cd web && npm run build 通过（TypeScript 类型检查与生产构建）"
    WEB_BUILD_OK=1
  else
    record_fail "cd web && npm run build 失败"
    dump_log "$LOG_DIR/web-build.log" 40
  fi

  info "执行 cd web && npx tsc --noEmit"
  if (cd "$ROOT_DIR/web" && npx tsc --noEmit >"$LOG_DIR/web-tsc.log" 2>&1); then
    record_pass "cd web && npx tsc --noEmit 通过"
  else
    record_fail "cd web && npx tsc --noEmit 失败"
    dump_log "$LOG_DIR/web-tsc.log" 40
  fi

  if [ "$WEB_BUILD_OK" -eq 1 ]; then
    info "以 NEXT_PUBLIC_API_BASE=$API_BASE 重新构建前端（next build 内联 API base）"
    rm -rf "$ROOT_DIR/web/.next"
    if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_WS_BASE NEXT_PUBLIC_API_BASE="$API_BASE" NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build-runtime.log" 2>&1); then
      record_pass "NEXT_PUBLIC_API_BASE=$API_BASE npm run build 通过（前端使用与后端一致的 API base）"
      WEB_RUNTIME_BUILD_OK=1
    else
      record_fail "NEXT_PUBLIC_API_BASE=$API_BASE npm run build 失败"
      dump_log "$LOG_DIR/web-build-runtime.log" 40
    fi
  else
    record_fail "NEXT_PUBLIC_API_BASE=$API_BASE 前端构建未执行（标准构建失败）"
  fi
else
  record_fail "cd web && npm run build 未执行（依赖不可用）"
  record_fail "cd web && npx tsc --noEmit 未执行（依赖不可用）"
  record_fail "NEXT_PUBLIC_API_BASE=$API_BASE 前端构建未执行（依赖不可用）"
fi

# =====================================================================
# 阶段 2：运行验收（临时 DB + 种子 + Mock LLM + Next.js + 无头 DOM）
# =====================================================================
section "阶段 2：运行验收（后端 Mock + 前端 + DOM）"

PORT_BUSY=0
if port_in_use "$PORT"; then
  record_fail "后端端口 $PORT 已被占用，无法进行运行验收"
  PORT_BUSY=1
else
  record_pass "后端端口 $PORT 空闲可用"
fi
if port_in_use "$WEB_PORT"; then
  record_fail "前端端口 $WEB_PORT 已被占用，无法进行运行验收"
  PORT_BUSY=1
else
  record_pass "前端端口 $WEB_PORT 空闲可用"
fi

if [ "$PORT_BUSY" -eq 1 ]; then
  info "跳过运行验收（请释放端口 ${PORT}/${WEB_PORT} 或通过 PORT / WEB_PORT 覆盖指定空闲端口后重试）"
  port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
  port_in_use "$WEB_PORT" && info "端口 $WEB_PORT 占用进程: $(lsof -nP -iTCP:"$WEB_PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
else
  # ---- 后端 ----
  BIN_OK=0
  info "构建临时 server 二进制: $SERVER_BIN"
  if (cd "$ROOT_DIR" && go build -o "$SERVER_BIN" ./cmd/server >"$LOG_DIR/go-build-server.log" 2>&1); then
    record_pass "go build -o <临时目录>/server ./cmd/server 通过"
    BIN_OK=1
  else
    record_fail "go build -o <临时目录>/server ./cmd/server 失败"
    dump_log "$LOG_DIR/go-build-server.log" 30
  fi

  if [ "$BIN_OK" -eq 1 ]; then
    HEALTH_URL="${API_BASE}/healthz"
    HEALTH_BODY="$LOG_DIR/healthz.body"
    info "启动 Go server（LLM_MODE=mock, SEED_DEMO=true, DB_PATH=$DB_PATH）"
    start_server "$LOG_DIR/server.log"
    set +e
    wait_for_http "$HEALTH_URL" 30 "$HEALTH_BODY" "$SERVER_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动后端后 GET $HEALTH_URL 返回 HTTP 200"
      SERVER_READY=1
    else
      if [ "$WAIT_RC" -eq 2 ]; then
        record_fail "GET $HEALTH_URL 失败：server 进程提前退出"
      else
        record_fail "GET $HEALTH_URL 未在 30s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      fi
      dump_log "$LOG_DIR/server.log" 40
    fi
  fi

  # ---- 前端 ----
  if [ "$WEB_RUNTIME_BUILD_OK" -eq 1 ]; then
    WEB_HOME_BODY="$LOG_DIR/web-home.body"
    info "启动 Next.js（npm run start -- -p $WEB_PORT）"
    start_web "$LOG_DIR/web.log"
    set +e
    wait_for_http "${WEB_BASE}/" 60 "$WEB_HOME_BODY" "$WEB_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动前端后 GET ${WEB_BASE}/ 返回 HTTP 200"
      WEB_READY=1
    else
      record_fail "GET ${WEB_BASE}/ 未返回 HTTP 200（rc=$WAIT_RC，最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      dump_log "$LOG_DIR/web.log" 30
    fi
  else
    record_fail "前端服务未启动（NEXT_PUBLIC_API_BASE 构建未通过）"
  fi

  # ---- 页面壳检查 ----
  if [ "$WEB_READY" -eq 1 ]; then
    section "阶段 2a：页面壳检查（curl SSR HTML）"
    for page in "/" "/agents" "/tasks"; do
      case "$page" in
        "/") out="$LOG_DIR/shell-home.html" ;;
        "/agents") out="$LOG_DIR/shell-agents.html" ;;
        "/tasks") out="$LOG_DIR/shell-tasks.html" ;;
      esac
      code="$(http_code "${WEB_BASE}${page}" "$out" 10)"
      if [ "$code" = "200" ]; then
        record_pass "GET ${WEB_BASE}${page} 返回 HTTP 200（页面壳）"
      else
        record_fail "GET ${WEB_BASE}${page} 期望 HTTP 200，实际 HTTP ${code}"
      fi
      if [ "$code" = "200" ]; then
        missing=()
        for token in "智能体大脑协作平台" "总览" "Agent 库" "开工任务"; do
          if ! grep -qF "$token" "$out"; then
            missing+=("$token")
          fi
        done
        if [ "${#missing[@]}" -eq 0 ]; then
          record_pass "页面 ${page} 含产品名与中文导航（智能体大脑协作平台/总览/Agent 库/开工任务）"
        else
          record_fail "页面 ${page} 缺少文案: ${missing[*]}"
        fi
      fi
    done
  fi

  # ---- API 种子与基础资源 ----
  if [ "$SERVER_READY" -eq 1 ]; then
    section "阶段 2b：Agent 种子数据、环境与会议（API 全流程）"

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
      if run_check "GET /api/environments 返回种子环境「产品周会」" seed-env "$LOG_DIR/envs.json" "$VARS_FILE"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi

    if [ -n "$ENV_ID" ]; then
      api_call GET "/api/environments/${ENV_ID}" "" "$LOG_DIR/env-detail.json"
      expect_status "GET /api/environments/{id} 环境详情" "200"
      if [ "$LAST_CODE" = "200" ]; then
        if run_check "环境「产品周会」含 4 名种子成员与会议列表" env-detail "$LOG_DIR/env-detail.json" "$VARS_FILE"; then
          # shellcheck disable=SC1090
          source "$VARS_FILE"
        fi
      fi
    fi

    # ---- 无头浏览器可用性检测 ----
    if CHROME_BIN="$(find_chrome 2>/dev/null)"; then
      DOM_MODE="chrome"
      info "检测到无头浏览器: $CHROME_BIN"
    else
      CHROME_BIN=""
      DOM_MODE="degraded"
      info "未检测到 chrome-headless-shell / Chromium，退化为 curl 页面壳 + API 全流程验证；未执行客户端 DOM 检查"
      record_pass "退化模式：无头浏览器不可用，跳过客户端 DOM 检查（仅完成 curl 页面壳与 API 全流程验证）"
    fi

    # ---- DOM：/agents 与 / ----
    if [ "$DOM_MODE" = "chrome" ] && [ "$WEB_READY" -eq 1 ]; then
      section "阶段 2c：客户端 DOM 检查（/agents、/）"
      dump_dom_and_check "DOM /agents 出现 4 个种子 Agent 名称与「新建 Agent」" \
        "${WEB_BASE}/agents" "$DOM_DIR/agents.html" 8000 \
        "智能体大脑协作平台" "Agent 库" "新建 Agent" "项目经理" "产品经理" "研发负责人" "测试负责人" || true

      dump_dom_and_check "DOM / 出现环境「产品周会」、统计与快捷入口" \
        "${WEB_BASE}/" "$DOM_DIR/home.html" 8000 \
        "智能体大脑协作平台" "产品周会" "Agent 数量" "环境数量" "待确认任务" "开工任务" "新建环境" "进入环境" || true
    fi

    # ---- 创建完整会议并跑到 AWAITING_CONFIRMATION ----
    section "阶段 2d：API 创建会议「Q1 版本上线计划」→ start → AWAITING_CONFIRMATION"
    if [ -n "$ENV_ID" ] && [ -n "$HOST_AGENT_ID" ] && [ "$MEMBER_IDS_JSON" != "[]" ]; then
      M_BODY="$(printf '{"topic":"Q1 版本上线计划","agenda":"确定上线范围与分工","roleMode":"manual","participantAgentIds":%s,"hostAgentId":"%s","phaseRounds":1}' "$MEMBER_IDS_JSON" "$HOST_AGENT_ID")"
      api_call POST "/api/environments/${ENV_ID}/meetings" "$M_BODY" "$LOG_DIR/meeting-created.json"
      expect_status "POST /api/environments/{id}/meetings（Q1 版本上线计划，自动路由，manual 4 人，host 项目经理，phaseRounds=1）" "201"
      if [ "$LAST_CODE" = "201" ]; then
        if run_check "创建会议断言（DRAFT/planning/auto/理由非空/4 阶段 PENDING/4 参与人/主持人）" \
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
          if run_check "确认前会议断言（4 阶段 DONE+产物/16 条发言/总结与要点3/决议2/未决/完成检查3/待办3 PENDING_CONFIRM）" \
            meeting-awaiting "$LOG_DIR/meeting-awaiting.json" "$CONFIRM_PAYLOAD" "$VARS_FILE" "$PRODUCT_AGENT_ID" "产品经理"; then
            # shellcheck disable=SC1090
            source "$VARS_FILE"
          fi
        elif [ "$WAIT_RC" -eq 2 ]; then
          record_fail "会议进入 FAILED，未到达 AWAITING_CONFIRMATION"
          dump_log "$LOG_DIR/server.log" 30
        else
          record_fail "会议未在 30s 内进入 AWAITING_CONFIRMATION（最后一次 HTTP=${LAST_HTTP_CODE:-000}）"
          dump_log "$LOG_DIR/server.log" 30
        fi
      fi
    else
      record_fail "会议创建未执行：缺少环境/成员/主持人种子数据"
    fi

    # ---- DOM：/environments/{id}、/meetings/{id}（确认前） ----
    if [ "$DOM_MODE" = "chrome" ] && [ "$WEB_READY" -eq 1 ] && [ -n "$ENV_ID" ]; then
      section "阶段 2e：客户端 DOM 检查（环境详情、会议室-待确认）"
      dump_dom_and_check "DOM /environments/{id} 出现「产品周会」、成员/会议/发起会议入口" \
        "${WEB_BASE}/environments/${ENV_ID}" "$DOM_DIR/env.html" 8000 \
        "产品周会" "成员" "共 4 人" "会议历史" "发起会议" "Q1 版本上线计划" "进入会议室" || true

      if [ -n "$MEETING_ID" ]; then
        dump_dom_and_check "DOM /meetings/{id}（确认前）出现总结确认/完成检查/待办/确认并开工/阶段产物，前后端联调正常" \
          "${WEB_BASE}/meetings/${MEETING_ID}" "$DOM_DIR/meeting-awaiting.html" 9000 \
          "Q1 版本上线计划" "待确认 AWAITING_CONFIRMATION" "planning" "讨论记录" "第 1 轮" "阶段产物" \
          "总结确认" "完成检查" "目标与范围明确" "待办" "确认并开工" || true

        if grep -qF "实时连接已连接" "$DOM_DIR/meeting-awaiting.html" 2>/dev/null; then
          record_pass "DOM /meetings/{id} 显示「实时连接已连接」（NEXT_PUBLIC_API_BASE 推导 ws://localhost:${PORT}/ws 连接成功）"
        else
          record_fail "DOM /meetings/{id} 未显示「实时连接已连接」（WS 连接或 API base 推导异常）"
        fi
      fi
    fi

    # ---- API confirm（修改一条标题并删除一条） ----
    section "阶段 2f：API confirm（改标题「P5验收-自定义任务」+ 改派产品经理 + 删除一条）"
    if [ -n "$MEETING_ID" ] && [ -s "$CONFIRM_PAYLOAD" ]; then
      api_call_file POST "/api/meetings/${MEETING_ID}/confirm" "$CONFIRM_PAYLOAD" "$LOG_DIR/confirm-ok.json"
      expect_2xx "POST /api/meetings/{id}/confirm（编辑并删除待办）"
      api_call GET "/api/meetings/${MEETING_ID}" "" "$LOG_DIR/meeting-confirmed.json"
      expect_status "confirm 后 GET 会议详情" "200"
      if [ "$LAST_CODE" = "200" ] && [ -n "$ITEM0_ID" ]; then
        run_check "确认后会议断言（CONFIRMED/保留 2 条 OPEN/修改生效/删除生效）" \
          meeting-confirmed "$LOG_DIR/meeting-confirmed.json" \
          "$ITEM0_ID" "$ITEM1_ID" "$ITEM2_ID" "$CONFIRM_NEW_TITLE" "$CONFIRM_NEW_ASSIGNEE" \
          "$ITEM1_TITLE" "$ITEM1_ASSIGNEE" "$ITEM1_PRIORITY" || true
      fi
    else
      record_fail "confirm 未执行：缺少会议或确认请求体"
    fi

    # ---- DOM：/meetings/{id}（确认后）、/tasks ----
    if [ "$DOM_MODE" = "chrome" ] && [ "$WEB_READY" -eq 1 ] && [ -n "$MEETING_ID" ] && [ -n "$ITEM0_ID" ]; then
      section "阶段 2g：客户端 DOM 检查（会议室-已确认、开工任务看板）"
      dump_dom_and_check "DOM /meetings/{id}（确认后）出现已确认开工/开工任务清单/查看开工任务与修改后的待办标题" \
        "${WEB_BASE}/meetings/${MEETING_ID}" "$DOM_DIR/meeting-confirmed.html" 9000 \
        "已确认开工" "开工任务清单" "查看开工任务" "$CONFIRM_NEW_TITLE" "已开工 CONFIRMED" \
        "阶段产物" "完成检查" "总结" || true

      TASK_TOKENS=("开工任务看板" "$CONFIRM_NEW_TITLE" "负责人：${CONFIRM_ASSIGNEE_NAME}" "已开工 OPEN" "项任务" "查看所属会议" "待确认 PENDING_CONFIRM")
      if [ -n "$ITEM1_TITLE" ]; then
        TASK_TOKENS+=("$ITEM1_TITLE")
      fi
      dump_dom_and_check "DOM /tasks 出现「${CONFIRM_NEW_TITLE}」、按负责人分组（${CONFIRM_ASSIGNEE_NAME}）与已开工状态" \
        "${WEB_BASE}/tasks" "$DOM_DIR/tasks.html" 9000 "${TASK_TOKENS[@]}" || true
    fi
  fi

  # ---- 清理与端口释放 ----
  section "清理后台进程与端口检查"
  set +e
  cleanup_runtime
  CLEAN_RC=$?
  set -e
  if [ "$CLEAN_RC" -eq 0 ]; then
    record_pass "后台进程已清理且端口已释放 (PORT=$PORT, WEB_PORT=$WEB_PORT)"
  else
    record_fail "后台进程清理后端口仍被占用 (PORT=$PORT, WEB_PORT=$WEB_PORT)"
    port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
    port_in_use "$WEB_PORT" && info "端口 $WEB_PORT 占用进程: $(lsof -nP -iTCP:"$WEB_PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
  fi
fi

# =====================================================================
# 汇总
# =====================================================================
section "P5 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
if [ "$DOM_MODE" = "chrome" ]; then
  printf '\nDOM 验证方式: 无头浏览器（%s --dump-dom，含 --virtual-time-budget）\n' "$CHROME_BIN"
elif [ "$DOM_MODE" = "degraded" ]; then
  printf '\nDOM 验证方式: 未执行（无 chrome-headless-shell/Chromium，已退化为 curl 页面壳 + API 全流程验证）\n'
else
  printf '\nDOM 验证方式: 未执行（运行验收被跳过或后端/前端未就绪）\n'
fi
printf '通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P5 验收结果: FAIL\n'
  exit 1
fi
printf 'P5 验收结果: PASS\n'
exit 0
