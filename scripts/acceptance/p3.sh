#!/usr/bin/env bash
# P3 领域 API 与 WS 独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / WS 单元测试存在且通过
#       + 临时 DB（种子数据）+ Mock LLM 启动 server
#       + Agents CRUD / Environments 与成员 / Meetings 创建（自动路由、手动协议、auto 角色）
#       + 参数校验 400 与错误体结构 / 会议列表、详情、导出 / ActionItems
#       + WS 订阅冒烟（临时 Go 程序，trap 清理） / 进程、端口与临时目录清理
# 说明：P4 起引擎已接入，原「Engine 为 nil 时 start/confirm 返回 501」断言已移除；
#       start/stop/confirm/retry-summary 的真实引擎行为由 scripts/acceptance/p4.sh 覆盖。
# 用法：在任意目录执行 /path/to/scripts/acceptance/p3.sh
# 环境变量：PORT（默认 18083，可覆盖）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server 进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18083}"
export PORT

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p3.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
VARS_FILE="$TMP_DIR/vars.sh"
VERIFY_DIR=""
mkdir -p "$LOG_DIR"
: >"$VARS_FILE"

PASS_COUNT=0
FAIL_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
LAST_CODE="000"
LAST_BODY=""
SERVER_PID=""
STARTED_SERVER=0
CLEANED=0
CLEANUP_RC=0
SERVER_READY=0

# 运行时从响应中提取的变量（初始化避免 set -u 未绑定）
ENV_ID=""
HOST_AGENT_ID=""
SEED_AGENT_IDS_JSON="[]"
NEW_AGENT_ID=""
MEMBER_AGENT_ID=""
MEETING_ID=""
MEETING2_ID=""
MEETING3_ID=""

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

stop_server() {
  if [ -n "$SERVER_PID" ]; then
    kill_group "$SERVER_PID"
    SERVER_PID=""
  fi
  if ! wait_port_free "$PORT" 8; then
    force_kill_port "$PORT"
    wait_port_free "$PORT" 5 || return 1
  fi
  port_in_use "$PORT" && return 1
  return 0
}

cleanup_runtime() {
  if [ "$CLEANED" -eq 1 ]; then
    return "$CLEANUP_RC"
  fi
  CLEANED=1
  local rc=0
  set +m
  if [ -n "$SERVER_PID" ]; then
    kill_group "$SERVER_PID"
    SERVER_PID=""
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
  if [ -n "${VERIFY_DIR:-}" ] && [ -d "$VERIFY_DIR" ]; then
    rm -rf "$VERIFY_DIR" 2>/dev/null || true
  fi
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
  # $1 url, $2 timeout sec, $3 body file, $4 pid to guard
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
  local url="http://localhost:${PORT}${path}" code=""
  if [ -n "$data" ]; then
    code="$(curl -sS -m 10 -X "$method" -H 'Content-Type: application/json' -d "$data" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  else
    code="$(curl -sS -m 10 -X "$method" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  fi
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

# =====================================================================
# 临时 Python 断言辅助脚本（不依赖 jq）
# =====================================================================
cat >"$HELPER" <<'PY'
#!/usr/bin/env python3
import json
import shlex
import sys

PHASE_KEYS = ["frame", "propose", "challenge", "converge"]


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


def error_envelope(d):
    need(isinstance(d, dict), f"错误响应不是 JSON 对象: {type(d).__name__}")
    need("error" in d and isinstance(d["error"], dict), f"错误响应缺少 error 对象: {short(d)}")
    err = d["error"]
    code = err.get("code")
    need(isinstance(code, str) and code.strip() != "", f"error.code 缺失或为空: {short(err)}")
    message = err.get("message")
    need(isinstance(message, str), f"error.message 缺失或非字符串: {short(err)}")
    return code, message


def check_phases(phases, label):
    need(isinstance(phases, list), f"{label} phases 不是数组: {type(phases).__name__}")
    need(len(phases) == 4, f"{label} phases 数量={len(phases)}，期望 4")
    keys = [p.get("phaseKey") if isinstance(p, dict) else None for p in phases]
    need(keys == PHASE_KEYS, f"{label} phaseKey 顺序={keys}，期望 {PHASE_KEYS}")
    for i, p in enumerate(phases):
        need(isinstance(p, dict), f"{label} phases[{i}] 不是对象")
        need(p.get("status") == "PENDING", f"{label} phases[{i}].status={p.get('status')!r}，期望 PENDING")
        need(isinstance(p.get("phaseName"), str) and p["phaseName"].strip() != "", f"{label} phases[{i}].phaseName 为空")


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
    names, roles, ids = [], [], []
    for a in agents:
        need(isinstance(a, dict), "agents 元素不是对象")
        aid = a.get("id", "")
        need(isinstance(aid, str) and aid.strip() != "", f"Agent 缺少 id: {short(a)}")
        name = a.get("name", "")
        role = a.get("role", "")
        need(isinstance(name, str) and name.strip() != "", f"Agent 缺少 name: {short(a)}")
        need(isinstance(role, str) and role.strip() != "", f"Agent 缺少 role: {short(a)}")
        names.append(name)
        roles.append(role)
        ids.append(aid)
    need(len(set(ids)) == 4, f"4 个种子 Agent id 应互不相同: {ids}")
    for token in ["项目经理", "产品经理", "研发负责人", "测试负责人"]:
        need(any(token in n for n in names), f"种子 Agent 缺少名称含「{token}」者，实际名称={names}")
        need(any(token in r for r in roles), f"种子 Agent 缺少角色含「{token}」者，实际角色={roles}")
    host = next((a["id"] for a in agents if "项目经理" in a.get("name", "") or "项目经理" in a.get("role", "")), "")
    need(host != "", f"未找到可作主持人的项目经理 Agent，实际={names}/{roles}")
    write_vars(vars_path, {"HOST_AGENT_ID": host, "SEED_AGENT_IDS_JSON": json.dumps(ids)})
    print("; ".join(f"{n}/{r}" for n, r in zip(names, roles)))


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


def cmd_agent_created(args):
    body, vars_path, var_key, want_name, want_role = args
    d = load(body)
    need(isinstance(d, dict), "创建 Agent 响应不是对象")
    aid = d.get("id", "")
    need(isinstance(aid, str) and aid.strip() != "", f"创建 Agent 响应缺少 id: {short(d)}")
    need(d.get("name") == want_name, f"Agent name={d.get('name')!r}，期望 {want_name!r}")
    need(d.get("role") == want_role, f"Agent role={d.get('role')!r}，期望 {want_role!r}")
    write_vars(vars_path, {var_key: aid})
    print(f"id={aid} name={want_name} role={want_role}")


def cmd_agent_fields(args):
    body, want_name, want_role = args
    d = load(body)
    need(isinstance(d, dict), "Agent 响应不是对象")
    need(isinstance(d.get("id"), str) and d["id"].strip() != "", f"Agent 响应缺少 id: {short(d)}")
    need(d.get("name") == want_name, f"Agent name={d.get('name')!r}，期望 {want_name!r}")
    need(d.get("role") == want_role, f"Agent role={d.get('role')!r}，期望 {want_role!r}")
    print(f"id={d['id']} name={want_name} role={want_role}")


def cmd_error_code(args):
    body, want_code = args
    code, message = error_envelope(load(body))
    need(code == want_code, f"error.code={code!r}，期望 {want_code!r}（message={message}）")
    print(f"code={code} message={message}")


def cmd_error_shape(args):
    body = args[0]
    code, message = error_envelope(load(body))
    print(f"code={code} message={message}")


def cmd_env_members(args):
    body, want_count = args[0], int(args[1])
    d = load(body)
    env = d.get("environment")
    need(isinstance(env, dict), f"环境详情缺少 environment 对象: {short(d)}")
    need(isinstance(env.get("id"), str) and env["id"].strip() != "", "环境详情 environment.id 缺失")
    members = d.get("members")
    need(isinstance(members, list), f"环境详情缺少 members 数组: {short(d)}")
    need(len(members) == want_count, f"环境成员数量={len(members)}，期望 {want_count}")
    meetings = d.get("meetings")
    need(isinstance(meetings, list), f"环境详情缺少 meetings 数组: {short(d)}")
    names = []
    for m in members:
        if isinstance(m, dict) and isinstance(m.get("agent"), dict):
            names.append(m["agent"].get("name", ""))
        elif isinstance(m, dict):
            names.append(m.get("agentId", ""))
    print(f"环境「{env.get('name')}」成员 {len(members)} 人（{'、'.join(names)}），会议 {len(meetings)} 个")


def cmd_member_created(args):
    body, want_agent, want_role = args
    d = load(body)
    need(isinstance(d, dict), "添加成员响应不是对象")
    need(d.get("agentId") == want_agent, f"member.agentId={d.get('agentId')!r}，期望 {want_agent!r}")
    need(d.get("roleInEnv") == want_role, f"member.roleInEnv={d.get('roleInEnv')!r}，期望 {want_role!r}")
    need(isinstance(d.get("environmentId"), str) and d["environmentId"].strip() != "", "member.environmentId 缺失")
    print(f"agentId={want_agent} roleInEnv={want_role}")


def cmd_meeting_manual_auto(args):
    body, vars_path = args[0], args[1]
    want_host = args[2] if len(args) > 2 else ""
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 'planning'")
    need(d.get("protocolSource") == "auto", f"protocolSource={d.get('protocolSource')!r}，期望 'auto'")
    reason = d.get("protocolReason")
    need(isinstance(reason, str) and reason.strip() != "", f"protocolReason 为空: {reason!r}")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 'DRAFT'")
    check_phases(d.get("phases"), "手动路由会议")
    participants = d.get("participants")
    need(isinstance(participants, list), "会议响应缺少 participants 数组")
    need(len(participants) == 4, f"participants 数量={len(participants)}，期望 4")
    for i, p in enumerate(participants):
        need(isinstance(p, dict), f"participants[{i}] 不是对象")
        need(p.get("roleSource") == "agent", f"participants[{i}].roleSource={p.get('roleSource')!r}，期望 'agent'")
        need(isinstance(p.get("agentId"), str) and p["agentId"].strip() != "", f"participants[{i}].agentId 为空")
        need(isinstance(p.get("name"), str) and p["name"].strip() != "", f"participants[{i}].name 为空")
    host = d.get("hostAgentId")
    need(isinstance(host, str) and host.strip() != "", f"hostAgentId 为空: {host!r}")
    if want_host:
        need(host == want_host, f"hostAgentId={host!r}，期望 {want_host!r}")
    for key in ["keyPoints", "decisions", "unresolvedIssues", "completionCheck"]:
        need(isinstance(d.get(key), list), f"{key} 应为数组（非 null），实际={type(d.get(key)).__name__}")
    write_vars(vars_path, {"MEETING_ID": mid})
    print(
        f"id={mid} protocol={d.get('protocol')} source={d.get('protocolSource')} "
        f"reason={reason} status={d.get('status')} phases={[p.get('phaseKey') for p in d['phases']]} "
        f"participants={len(participants)} roleSource=agent hostAgentId={host}"
    )


def cmd_meeting_manual_protocol(args):
    body, vars_path = args
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("protocol") == "decision_selection", f"protocol={d.get('protocol')!r}，期望 'decision_selection'")
    need(d.get("protocolSource") == "manual", f"protocolSource={d.get('protocolSource')!r}，期望 'manual'")
    need(isinstance(d.get("protocolReason"), str) and d["protocolReason"].strip() != "", "protocolReason 为空")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 'DRAFT'")
    check_phases(d.get("phases"), "手动协议会议")
    write_vars(vars_path, {"MEETING2_ID": mid})
    print(f"id={mid} protocol=decision_selection protocolSource=manual status=DRAFT phases=4")


def cmd_meeting_auto_roles(args):
    body, vars_path = args
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("protocol") == "problem_solving", f"protocol={d.get('protocol')!r}，期望 'problem_solving'")
    need(d.get("protocolSource") == "auto", f"protocolSource={d.get('protocolSource')!r}，期望 'auto'")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 'DRAFT'")
    check_phases(d.get("phases"), "自动角色会议")
    participants = d.get("participants")
    need(isinstance(participants, list), "会议响应缺少 participants 数组")
    need(len(participants) == 4, f"participants 数量={len(participants)}，期望 4")
    for i, p in enumerate(participants):
        need(isinstance(p, dict), f"participants[{i}] 不是对象")
        need(p.get("roleSource") == "generated", f"participants[{i}].roleSource={p.get('roleSource')!r}，期望 'generated'")
        need(p.get("agentId") == "", f"participants[{i}].agentId={p.get('agentId')!r}，期望空字符串")
        need(isinstance(p.get("name"), str) and p["name"].strip() != "", f"participants[{i}].name 为空")
    host = d.get("hostAgentId", "")
    need(host in ("", None), f"hostAgentId={host!r}，期望为空")
    write_vars(vars_path, {"MEETING3_ID": mid})
    print(
        f"id={mid} protocol={d.get('protocol')} source={d.get('protocolSource')} status=DRAFT "
        f"participants={len(participants)} roleSource=generated agentId='' hostAgentId=''"
    )


def cmd_meetings_list(args):
    body, want_ids = args[0], args[1:]
    d = load(body)
    meetings = d.get("meetings")
    need(isinstance(meetings, list), f"响应缺少 meetings 数组: {short(d)}")
    ids = [m.get("id") for m in meetings if isinstance(m, dict)]
    missing = [wid for wid in want_ids if wid not in ids]
    need(not missing, f"会议列表缺少会议 id {missing}；实际 ids={ids}")
    need(len(meetings) == len(want_ids), f"会议列表数量={len(meetings)}，期望 {len(want_ids)}（校验失败的创建请求不应创建会议）；实际 ids={ids}")
    print(f"会议列表共 {len(meetings)} 个，包含全部 {len(want_ids)} 个新建会议 id")


def cmd_meeting_detail(args):
    body, want_id = args
    d = load(body)
    need(isinstance(d, dict), "会议详情不是 JSON 对象")
    need(d.get("id") == want_id, f"会议详情 id={d.get('id')!r}，期望 {want_id!r}")
    for key in ["participants", "phases", "messages", "actionItems"]:
        need(key in d, f"会议详情缺少字段 {key}；实际字段={sorted(d.keys())}")
        need(isinstance(d.get(key), list), f"会议详情 {key} 应为数组")
    need(len(d["participants"]) == 4, f"会议详情 participants 数量={len(d['participants'])}，期望 4")
    need(len(d["phases"]) == 4, f"会议详情 phases 数量={len(d['phases'])}，期望 4")
    print(
        f"id={want_id} participants={len(d['participants'])} phases={len(d['phases'])} "
        f"messages={len(d['messages'])} actionItems={len(d['actionItems'])}"
    )


def cmd_meeting_export(args):
    body = args[0]
    d = load(body)
    need(isinstance(d, dict), "导出响应不是 JSON 对象")
    top = [
        "task",
        "protocol",
        "routingJustification",
        "roles",
        "phaseArtifacts",
        "unresolvedIssues",
        "completionCheck",
        "finalAnswer",
        "transcript",
    ]
    missing = [k for k in top if k not in d]
    need(not missing, f"导出缺少顶层字段 {missing}；实际字段={sorted(d.keys())}")
    final = d.get("finalAnswer")
    need(isinstance(final, dict), f"finalAnswer 不是对象: {short(final)}")
    fa_keys = ["summary", "keyPoints", "decisions", "actionItems"]
    fa_missing = [k for k in fa_keys if k not in final]
    need(not fa_missing, f"finalAnswer 缺少字段 {fa_missing}；实际字段={sorted(final.keys())}")
    for key in ["roles", "phaseArtifacts", "unresolvedIssues", "completionCheck", "transcript"]:
        need(isinstance(d[key], list), f"导出 {key} 应为数组")
    need(isinstance(d.get("task"), dict), "导出 task 应为对象")
    need(isinstance(final.get("summary"), str), "finalAnswer.summary 应为字符串")
    for key in ["keyPoints", "decisions", "actionItems"]:
        need(isinstance(final.get(key), list), f"finalAnswer.{key} 应为数组")
    print(f"顶层字段齐全: {', '.join(top)}；finalAnswer 字段齐全: {', '.join(fa_keys)}")


def cmd_action_items(args):
    d = load(args[0])
    items = d.get("actionItems")
    need(isinstance(items, list), f"响应缺少 actionItems 数组: {short(d)}")
    print(f"actionItems 为数组，数量={len(items)}")


COMMANDS = {
    "healthz": cmd_healthz,
    "seed-agents": cmd_seed_agents,
    "seed-env": cmd_seed_env,
    "agent-created": cmd_agent_created,
    "agent-fields": cmd_agent_fields,
    "error-code": cmd_error_code,
    "error-shape": cmd_error_shape,
    "env-members": cmd_env_members,
    "member-created": cmd_member_created,
    "meeting-manual-auto": cmd_meeting_manual_auto,
    "meeting-manual-protocol": cmd_meeting_manual_protocol,
    "meeting-auto-roles": cmd_meeting_auto_roles,
    "meetings-list": cmd_meetings_list,
    "meeting-detail": cmd_meeting_detail,
    "meeting-export": cmd_meeting_export,
    "action-items": cmd_action_items,
}

if __name__ == "__main__":
    if len(sys.argv) < 2 or sys.argv[1] not in COMMANDS:
        die("未知检查命令")
    COMMANDS[sys.argv[1]](sys.argv[2:])
PY

# =====================================================================
# 阶段 1：静态检查与单元测试
# =====================================================================
section "阶段 1：静态检查与单元测试"
info "项目根目录: $ROOT_DIR"
info "目标端口: PORT=$PORT"
info "临时目录: $TMP_DIR（DB_PATH=$DB_PATH）"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test -count=1 ./..."
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test-all.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过"
else
  record_fail "go test -count=1 ./... 失败"
  dump_log "$LOG_DIR/go-test-all.log" 60
fi

WS_TEST_FILE="internal/server/ws/hub_test.go"
WS_TESTS=(
  TestSubscribeReceivesBroadcast
  TestUnsubscribeStopsBroadcast
  TestBroadcastOnlyToSubscribedMeeting
  TestClientErrorMessages
  TestDisconnectCleansUpSubscriptions
  TestConcurrentBroadcast
)
if [ -f "$ROOT_DIR/$WS_TEST_FILE" ]; then
  WS_CASE_COUNT="$(grep -c '^func Test' "$ROOT_DIR/$WS_TEST_FILE" || true)"
  if [ "$WS_CASE_COUNT" -ge "${#WS_TESTS[@]}" ]; then
    record_pass "WS 单元测试存在：$WS_TEST_FILE（含 $WS_CASE_COUNT 个 Test 用例）"
  else
    record_fail "WS 单元测试用例数量不足：$WS_TEST_FILE 仅有 $WS_CASE_COUNT 个 Test，期望至少 ${#WS_TESTS[@]} 个"
  fi
else
  record_fail "WS 单元测试文件不存在：$WS_TEST_FILE"
fi

info "执行 go test -count=1 -v ./internal/server/ws/..."
if (cd "$ROOT_DIR" && go test -count=1 -v ./internal/server/ws/... >"$LOG_DIR/go-test-ws.log" 2>&1); then
  MISSING_WS=()
  for t in "${WS_TESTS[@]}"; do
    if ! grep -q -- "--- PASS: ${t} " "$LOG_DIR/go-test-ws.log"; then
      MISSING_WS+=("$t")
    fi
  done
  if [ "${#MISSING_WS[@]}" -eq 0 ]; then
    record_pass "go test ./internal/server/ws/... 通过，且以下用例均 PASS：${WS_TESTS[*]}"
  else
    record_fail "WS 单测缺少预期用例通过记录: ${MISSING_WS[*]}"
  fi
else
  record_fail "go test -count=1 ./internal/server/ws/... 失败"
  dump_log "$LOG_DIR/go-test-ws.log" 60
fi

# =====================================================================
# 阶段 2：运行验收（临时 DB + 种子 + Mock LLM）
# =====================================================================
section "阶段 2：运行验收（临时 DB + 种子数据 + Mock LLM）"

PORT_BUSY=0
if port_in_use "$PORT"; then
  record_fail "端口 $PORT 已被占用，无法进行运行验收"
  PORT_BUSY=1
else
  record_pass "端口 $PORT 空闲可用"
fi

if [ "$PORT_BUSY" -eq 1 ]; then
  info "跳过运行验收（请释放端口 ${PORT} 或通过 PORT 覆盖指定空闲端口后重试）"
  port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
else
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
    HEALTH_URL="http://localhost:${PORT}/healthz"
    HEALTH_BODY="$LOG_DIR/healthz.body"
    info "启动 Go server（LLM_MODE=mock, SEED_DEMO=true, DB_PATH=$DB_PATH）"
    start_server "$LOG_DIR/server.log"
    set +e
    wait_for_http "$HEALTH_URL" 30 "$HEALTH_BODY" "$SERVER_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动 server 后 GET $HEALTH_URL 返回 HTTP 200"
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
fi

# -------- 阶段 2a：基础资源（健康检查 / 种子 Agent / 种子环境） --------
if [ "$SERVER_READY" -eq 1 ]; then
  section "阶段 2a：基础资源（/healthz、种子 Agent、种子环境）"

  run_check "/healthz 响应体为有效 JSON 且等于 {\"status\":\"ok\"}" healthz "$LOG_DIR/healthz.body" || true

  api_call GET "/api/agents" "" "$LOG_DIR/agents.json"
  expect_status "GET /api/agents 初始列表" "200"
  if [ "$LAST_CODE" = "200" ]; then
    if run_check "GET /api/agents 初始为 4 个种子 Agent（项目经理/产品经理/研发负责人/测试负责人）" \
      seed-agents "$LOG_DIR/agents.json" "$VARS_FILE"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  api_call GET "/api/environments" "" "$LOG_DIR/envs.json"
  expect_status "GET /api/environments 初始列表" "200"
  if [ "$LAST_CODE" = "200" ]; then
    if run_check "GET /api/environments 初始有 1 个种子环境「产品周会」" seed-env "$LOG_DIR/envs.json" "$VARS_FILE"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  # -------- 阶段 2b：Agents CRUD --------
  section "阶段 2b：Agents CRUD"

  AGENT_CREATE_BODY='{"name":"QA 临时 Agent","role":"质量保障","responsibilities":"独立验收 P3 领域 API CRUD","systemPrompt":"你是 QA 工程师，负责独立验收。","model":"mock","temperature":0.2}'
  api_call POST "/api/agents" "$AGENT_CREATE_BODY" "$LOG_DIR/agent-created.json"
  expect_status "POST /api/agents 新建 Agent" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "POST /api/agents 返回新建 Agent（含 id/name/role）" \
      agent-created "$LOG_DIR/agent-created.json" "$VARS_FILE" NEW_AGENT_ID "QA 临时 Agent" "质量保障"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  api_call GET "/api/agents/${NEW_AGENT_ID}" "" "$LOG_DIR/agent-get.json"
  expect_status "GET /api/agents/{id} 查询单个 Agent" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "GET /api/agents/{id} 返回字段与新建一致" agent-fields "$LOG_DIR/agent-get.json" "QA 临时 Agent" "质量保障" || true
  fi

  AGENT_UPDATE_BODY='{"name":"QA 临时 Agent（已更新）","role":"高级质量保障","responsibilities":"更新后的分工说明","systemPrompt":"更新后的 System Prompt","model":"mock","temperature":0.5}'
  api_call PUT "/api/agents/${NEW_AGENT_ID}" "$AGENT_UPDATE_BODY" "$LOG_DIR/agent-updated.json"
  expect_status "PUT /api/agents/{id} 更新 Agent" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "PUT /api/agents/{id} 更新后的字段生效" agent-fields "$LOG_DIR/agent-updated.json" "QA 临时 Agent（已更新）" "高级质量保障" || true
  fi

  api_call DELETE "/api/agents/${NEW_AGENT_ID}" "" "$LOG_DIR/agent-deleted.json"
  expect_status "DELETE /api/agents/{id} 删除 Agent" "204"

  api_call GET "/api/agents/${NEW_AGENT_ID}" "" "$LOG_DIR/agent-after-delete.json"
  expect_status "再次 GET 已删除的 Agent 返回 404" "404"
  if [ "$LAST_CODE" = "404" ]; then
    run_check "已删除 Agent 的错误体含 error.code=NOT_FOUND" error-code "$LOG_DIR/agent-after-delete.json" "NOT_FOUND" || true
  fi

  # -------- 阶段 2c：Environments 与成员 --------
  section "阶段 2c：Environments 与成员"

  api_call GET "/api/environments/${ENV_ID}" "" "$LOG_DIR/env-detail-4.json"
  expect_status "GET /api/environments/{id} 环境详情" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "环境详情含 4 名成员与 meetings 列表" env-members "$LOG_DIR/env-detail-4.json" "4" || true
  fi

  MEMBER_CREATE_BODY='{"name":"QA 成员 Agent","role":"观察员","responsibilities":"用于验收环境成员添加与移除","systemPrompt":"你是观察员。"}'
  api_call POST "/api/agents" "$MEMBER_CREATE_BODY" "$LOG_DIR/member-agent-created.json"
  expect_status "POST /api/agents 新建用于入会的 Agent" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "新建入会 Agent 返回 id/name/role" \
      agent-created "$LOG_DIR/member-agent-created.json" "$VARS_FILE" MEMBER_AGENT_ID "QA 成员 Agent" "观察员"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  ADD_MEMBER_BODY="$(printf '{"agentId":"%s","roleInEnv":"临时观察员"}' "$MEMBER_AGENT_ID")"
  api_call POST "/api/environments/${ENV_ID}/agents" "$ADD_MEMBER_BODY" "$LOG_DIR/member-added.json"
  expect_status "POST /api/environments/{id}/agents 添加成员" "201"
  if [ "$LAST_CODE" = "201" ]; then
    run_check "添加成员响应含 agentId 与 roleInEnv 且非空 environmentId" \
      member-created "$LOG_DIR/member-added.json" "$MEMBER_AGENT_ID" "临时观察员" || true
  fi

  api_call GET "/api/environments/${ENV_ID}" "" "$LOG_DIR/env-detail-5.json"
  expect_status "添加成员后 GET 环境详情" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "添加成员后环境详情为 5 名成员" env-members "$LOG_DIR/env-detail-5.json" "5" || true
  fi

  api_call DELETE "/api/environments/${ENV_ID}/agents/${MEMBER_AGENT_ID}" "" "$LOG_DIR/member-removed.json"
  expect_status "DELETE /api/environments/{id}/agents/{agentId} 移除成员" "204"

  api_call GET "/api/environments/${ENV_ID}" "" "$LOG_DIR/env-detail-back4.json"
  expect_status "移除成员后 GET 环境详情" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "移除成员后环境详情恢复 4 名成员" env-members "$LOG_DIR/env-detail-back4.json" "4" || true
  fi

  api_call GET "/api/environments/env-not-exist-p3" "" "$LOG_DIR/env-not-found.json"
  expect_status "GET 不存在的环境详情返回 404" "404"
  if [ "$LAST_CODE" = "404" ]; then
    run_check "不存在环境错误体含 error.code=NOT_FOUND" error-code "$LOG_DIR/env-not-found.json" "NOT_FOUND" || true
  fi

  api_call GET "/api/environments/env-not-exist-p3/meetings" "" "$LOG_DIR/env-meetings-not-found.json"
  expect_status "GET 不存在环境的会议列表返回 404" "404"
  if [ "$LAST_CODE" = "404" ]; then
    run_check "不存在环境会议列表错误体含 error.code=NOT_FOUND" error-code "$LOG_DIR/env-meetings-not-found.json" "NOT_FOUND" || true
  fi

  # -------- 阶段 2d：Meetings 创建与参数校验 --------
  section "阶段 2d：Meetings 创建（自动路由 / 手动协议 / auto 角色）与参数校验"

  M1_BODY="$(printf '{"topic":"Q1 版本上线计划","agenda":"确定上线范围与分工","roleMode":"manual","participantAgentIds":%s,"hostAgentId":"%s","phaseRounds":1}' "$SEED_AGENT_IDS_JSON" "$HOST_AGENT_ID")"
  api_call POST "/api/environments/${ENV_ID}/meetings" "$M1_BODY" "$LOG_DIR/meeting-m1.json"
  expect_status "POST /api/environments/{id}/meetings 手动模式 + 自动协议路由创建会议" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "自动路由会议断言（planning/auto/理由非空/DRAFT/4 阶段 PENDING/4 参与人 agent/主持人/数组字段）" \
      meeting-manual-auto "$LOG_DIR/meeting-m1.json" "$VARS_FILE" "$HOST_AGENT_ID"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  M2_BODY="$(printf '{"topic":"Q1 版本技术方案选型","agenda":"对比候选方案并形成选择","protocol":"decision_selection","roleMode":"manual","participantAgentIds":%s,"hostAgentId":"%s","phaseRounds":1}' "$SEED_AGENT_IDS_JSON" "$HOST_AGENT_ID")"
  api_call POST "/api/environments/${ENV_ID}/meetings" "$M2_BODY" "$LOG_DIR/meeting-m2.json"
  expect_status "POST /api/environments/{id}/meetings 手动指定 protocol=decision_selection 创建会议" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "手动指定协议会议断言（decision_selection/manual/DRAFT/4 阶段 PENDING）" \
      meeting-manual-protocol "$LOG_DIR/meeting-m2.json" "$VARS_FILE"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  M3_BODY='{"topic":"诊断上线超时故障","agenda":"排查上线超时根因并给出修复方案","roleMode":"auto","autoRoleCount":4,"phaseRounds":1}'
  api_call POST "/api/environments/${ENV_ID}/meetings" "$M3_BODY" "$LOG_DIR/meeting-m3.json"
  expect_status "POST /api/environments/{id}/meetings auto 角色模式创建会议" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "auto 角色会议断言（problem_solving/4 个 generated 参与人/agentId 为空/无主持人）" \
      meeting-auto-roles "$LOG_DIR/meeting-m3.json" "$VARS_FILE"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  check_bad_request() {
    local desc="$1" payload="$2"
    api_call POST "/api/environments/${ENV_ID}/meetings" "$payload" "$LOG_DIR/bad-request.json"
    if [ "$LAST_CODE" = "400" ]; then
      record_pass "$desc 返回 HTTP 400"
      local out=""
      if out="$(python3 "$HELPER" error-shape "$LOG_DIR/bad-request.json" 2>&1)"; then
        record_pass "$desc 错误体结构为 {\"error\":{\"code\":...}}（$out）"
      else
        record_fail "$desc 错误体结构不符：$out"
      fi
    else
      record_fail "$desc：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
    fi
  }

  check_bad_request "空 topic 创建会议" '{"topic":"   ","roleMode":"manual"}'
  check_bad_request "非法 protocol 创建会议" '{"topic":"协议非法校验","protocol":"invalid_protocol","roleMode":"manual"}'
  check_bad_request "phaseRounds=4 越界创建会议" '{"topic":"轮数越界校验","roleMode":"manual","phaseRounds":4}'
  check_bad_request "auto 模式带 hostAgentId 创建会议" "$(printf '{"topic":"自动角色带主持人校验","roleMode":"auto","autoRoleCount":4,"hostAgentId":"%s"}' "$HOST_AGENT_ID")"
  check_bad_request "非法 roleMode 创建会议" '{"topic":"角色模式非法校验","roleMode":"invalid_mode"}'
  check_bad_request "autoRoleCount=1 越界创建会议" '{"topic":"角色数越界校验","roleMode":"auto","autoRoleCount":1}'
  check_bad_request "手动模式非法参与人创建会议" '{"topic":"参与人非法校验","roleMode":"manual","participantAgentIds":["agent-not-in-env"]}'

  # -------- 阶段 2e：会议列表/详情/导出、ActionItems --------
  section "阶段 2e：会议列表/详情/导出、ActionItems（真实引擎行为由 p4.sh 覆盖）"

  api_call GET "/api/environments/${ENV_ID}/meetings" "" "$LOG_DIR/meetings-list.json"
  expect_status "GET /api/environments/{id}/meetings 会议列表" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "会议列表包含全部新建会议（且校验失败的创建未产生会议）" \
      meetings-list "$LOG_DIR/meetings-list.json" "$MEETING_ID" "$MEETING2_ID" "$MEETING3_ID" || true
  fi

  api_call GET "/api/meetings/${MEETING_ID}" "" "$LOG_DIR/meeting-detail.json"
  expect_status "GET /api/meetings/{id} 会议详情" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "会议详情含 participants/phases/messages/actionItems（4 参与人、4 阶段）" \
      meeting-detail "$LOG_DIR/meeting-detail.json" "$MEETING_ID" || true
  fi

  api_call GET "/api/meetings/${MEETING_ID}/export" "" "$LOG_DIR/meeting-export.json"
  expect_status "GET /api/meetings/{id}/export 导出" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "导出 JSON 含 9 个顶层字段且 finalAnswer 含 summary/keyPoints/decisions/actionItems" \
      meeting-export "$LOG_DIR/meeting-export.json" || true
  fi

  api_call GET "/api/action-items" "" "$LOG_DIR/action-items-all.json"
  expect_status "GET /api/action-items 列表" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "GET /api/action-items 返回 actionItems 数组" action-items "$LOG_DIR/action-items-all.json" || true
  fi

  api_call GET "/api/action-items?status=OPEN" "" "$LOG_DIR/action-items-open.json"
  expect_status "GET /api/action-items?status=OPEN" "200"
  if [ "$LAST_CODE" = "200" ]; then
    run_check "GET /api/action-items?status=OPEN 返回 actionItems 数组" action-items "$LOG_DIR/action-items-open.json" || true
  fi

  api_call GET "/api/action-items?status=NOT_A_STATUS" "" "$LOG_DIR/action-items-bad.json"
  expect_status "GET /api/action-items 非法 status 返回 400" "400"
  if [ "$LAST_CODE" = "400" ]; then
    run_check "非法 status 错误体结构为 {\"error\":{\"code\":...}}" error-shape "$LOG_DIR/action-items-bad.json" || true
  fi

  # -------- 阶段 2f：WS 冒烟（临时 Go 程序） --------
  section "阶段 2f：WS 冒烟（连接 /ws + subscribe）"
  if [ -n "$MEETING_ID" ]; then
    VERIFY_DIR="$(mktemp -d "$ROOT_DIR/p3verify.XXXXXX")"
    info "生成临时 WS 验证程序: $VERIFY_DIR/main.go（trap 清理）"
    cat >"$VERIFY_DIR/main.go" <<'GO'
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func fail(format string, args ...any) {
	fmt.Printf("FAIL\t%s\n", fmt.Sprintf(format, args...))
	os.Exit(1)
}

func pass(format string, args ...any) {
	fmt.Printf("PASS\t%s\n", fmt.Sprintf(format, args...))
}

func main() {
	if len(os.Args) < 3 {
		fail("用法: ws smoke <ws-url> <meetingId>")
	}
	wsURL, meetingID := os.Args[1], strings.TrimSpace(os.Args[2])
	if meetingID == "" {
		fail("meetingId 为空")
	}

	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err != nil {
		status := ""
		if resp != nil {
			status = resp.Status
		}
		fail("连接 %s 失败: %v（HTTP %s）", wsURL, err, status)
	}
	defer func() { _ = conn.Close() }()
	pass("WS 连接 %s 建立成功（HTTP 101 升级）", wsURL)

	payload, err := json.Marshal(map[string]string{"type": "subscribe", "meetingId": meetingID})
	if err != nil {
		fail("序列化 subscribe 消息失败: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
		fail("发送 subscribe 消息失败: %v", err)
	}
	pass("已发送 subscribe 消息（meetingId=%s）", meetingID)

	// 订阅后等待：若服务端异常断开会立即返回非超时错误；若返回错误事件则失败；超时说明连接保持存活。
	_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	_, data, err := conn.ReadMessage()
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			pass("subscribe 后连接保持存活 500ms，服务端未异常断开、未返回错误事件")
			return
		}
		fail("subscribe 后连接被服务端关闭/异常中断: %v", err)
	}
	fail("subscribe 后收到非预期消息: %s", string(data))
}
GO

    WS_URL="ws://localhost:${PORT}/ws"
    set +e
    (cd "$VERIFY_DIR" && go run . "$WS_URL" "$MEETING_ID") >"$LOG_DIR/ws.log" 2>"$LOG_DIR/ws.err"
    WS_RC=$?
    set -e

    WS_PARSED=0
    if [ -f "$LOG_DIR/ws.log" ]; then
      while IFS=$'\t' read -r kind rest || [ -n "${kind:-}" ]; do
        [ -n "${kind:-}" ] || continue
        case "$kind" in
          PASS)
            record_pass "WS 冒烟：$rest"
            WS_PARSED=$((WS_PARSED + 1))
            ;;
          FAIL)
            record_fail "WS 冒烟：$rest"
            WS_PARSED=$((WS_PARSED + 1))
            ;;
          *)
            info "ws: $kind ${rest:-}"
            ;;
        esac
      done <"$LOG_DIR/ws.log"
    fi
    if [ "$WS_RC" -ne 0 ]; then
      if [ "$WS_PARSED" -eq 0 ]; then
        record_fail "WS 冒烟程序编译/执行失败（退出码 $WS_RC）"
      fi
      dump_log "$LOG_DIR/ws.err" 30
      dump_log "$LOG_DIR/ws.log" 30
    fi
  else
    record_fail "WS 冒烟未执行：会议创建失败，缺少 meetingId"
  fi
fi

# =====================================================================
# 阶段 3：清理
# =====================================================================
section "阶段 3：清理后台进程、端口与临时文件"
if cleanup_runtime; then
  record_pass "后台 server 已停止且端口 $PORT 已释放"
else
  record_fail "后台 server 清理后端口 $PORT 仍被占用"
  port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
fi

if [ -n "$VERIFY_DIR" ] && [ -d "$VERIFY_DIR" ]; then
  rm -rf "$VERIFY_DIR"
fi
if [ -z "$VERIFY_DIR" ] || [ ! -e "$VERIFY_DIR" ]; then
  record_pass "临时 WS 验证程序目录已清理（未修改任何现有源码/测试）"
else
  record_fail "临时 WS 验证程序目录未清理: $VERIFY_DIR"
fi

rm -rf "$TMP_DIR"
if [ ! -e "$TMP_DIR" ]; then
  record_pass "临时目录（含临时 DB、日志、临时二进制与辅助脚本）已清理"
else
  record_fail "临时目录未清理: $TMP_DIR"
fi

# =====================================================================
# 汇总
# =====================================================================
section "P3 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P3 验收结果: FAIL\n'
  exit 1
fi
printf 'P3 验收结果: PASS\n'
exit 0
