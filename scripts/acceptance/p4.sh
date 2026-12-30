#!/usr/bin/env bash
# P4 会议编排引擎独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / core 引擎·阶段产物·总结·提示词单测通过校验
#       + 临时 DB（种子数据）+ Mock LLM 启动 server
#       + WS 实时验证（先 subscribe 再触发 start，收集事件至 AWAITING_CONFIRMATION）
#       + 手动模式 planning 会议全链路：4 阶段 DONE + 产物、16 条发言、总结/要点/决议/未决/完成检查/待办
#       + 导出 JSON 完整性 / confirm 编辑与删除生效 / action-items 按状态查询
#       + auto 角色 + phaseRounds=2：problem_solving、32 条发言、待办负责人为空
#       + 异常与状态校验（重复 start/stop/confirm 返回 4xx、不存在 404、参数错误不产生脏数据）
#       + 进程、端口、临时目录与临时 Go 程序清理
# 用法：在任意目录执行 /path/to/scripts/acceptance/p4.sh
# 环境变量：PORT（默认 18084，可覆盖）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server 进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18084}"
export PORT

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p4.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
VARS_FILE="$TMP_DIR/vars.sh"
CONFIRM_PAYLOAD="$LOG_DIR/confirm-payload.json"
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
OTHER_AGENT_ID=""
SEED_AGENT_IDS_JSON="[]"
MEETING_ID=""
MEETING2_ID=""
CONFIRM_NEW_TITLE=""
CONFIRM_NEW_ASSIGNEE=""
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
  local url="http://localhost:${PORT}${path}" code=""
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

expect_4xx() {
  local desc="$1"
  if printf '%s' "${LAST_CODE:-000}" | grep -Eq '^4[0-9][0-9]$'; then
    record_pass "$desc（HTTP $LAST_CODE）"
  else
    record_fail "$desc：期望 4xx（非 5xx），实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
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
    code="$(http_code "http://localhost:${PORT}/api/meetings/${mid}" "$body" 5)"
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
PROBLEM_SOLVING_CHECKS = ["根因假设有证据支撑", "至少比较 2 个方案", "修复步骤可执行"]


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


def check_phases_pending(phases, label):
    need(isinstance(phases, list), f"{label} phases 不是数组: {type(phases).__name__}")
    need(len(phases) == 4, f"{label} phases 数量={len(phases)}，期望 4")
    keys = [p.get("phaseKey") if isinstance(p, dict) else None for p in phases]
    need(keys == PHASE_KEYS, f"{label} phaseKey 顺序={keys}，期望 {PHASE_KEYS}")
    for i, p in enumerate(phases):
        need(isinstance(p, dict), f"{label} phases[{i}] 不是对象")
        need(p.get("orderIndex") == i, f"{label} phases[{i}].orderIndex={p.get('orderIndex')!r}，期望 {i}")
        need(p.get("status") == "PENDING", f"{label} phases[{i}].status={p.get('status')!r}，期望 PENDING")
        need(isinstance(p.get("phaseName"), str) and p["phaseName"].strip() != "", f"{label} phases[{i}].phaseName 为空")


def check_phases_done(phases, label):
    need(isinstance(phases, list), f"{label} phases 不是数组")
    need(len(phases) == 4, f"{label} phases 数量={len(phases)}，期望 4")
    keys = [p.get("phaseKey") for p in phases]
    need(keys == PHASE_KEYS, f"{label} phaseKey 顺序={keys}，期望 {PHASE_KEYS}")
    for i, p in enumerate(phases):
        need(p.get("status") == "DONE", f"{label} phases[{i}]({p.get('phaseKey')}).status={p.get('status')!r}，期望 DONE")
        artifact = p.get("artifact")
        need(isinstance(artifact, dict), f"{label} phases[{i}] 缺少 artifact 对象: {short(p)}")
        need(isinstance(artifact.get("summary"), str) and artifact["summary"].strip() != "",
             f"{label} phases[{i}].artifact.summary 为空: {short(artifact)}")
        for key in ["keyFindings", "decisions", "unresolvedIssues"]:
            need(isinstance(artifact.get(key), list), f"{label} phases[{i}].artifact.{key} 不是数组: {short(artifact)}")
        need(not artifact.get("error"), f"{label} phases[{i}].artifact 含错误标记: {short(artifact)}")


def check_summary_fields(d, label, checks_template, want_key_points, want_decisions):
    summary = d.get("summary")
    need(isinstance(summary, str) and summary.strip() != "", f"{label} summary 为空")
    key_points = d.get("keyPoints")
    need(isinstance(key_points, list), f"{label} keyPoints 不是数组")
    need(len(key_points) == want_key_points, f"{label} keyPoints 数量={len(key_points)}，期望 {want_key_points}")
    for kp in key_points:
        need(isinstance(kp, str) and kp.strip() != "", f"{label} keyPoints 含空项: {short(key_points)}")
    decisions = d.get("decisions")
    need(isinstance(decisions, list), f"{label} decisions 不是数组")
    need(len(decisions) == want_decisions, f"{label} decisions 数量={len(decisions)}，期望 {want_decisions}")
    for dc in decisions:
        need(isinstance(dc, str) and dc.strip() != "", f"{label} decisions 含空项: {short(decisions)}")
    issues = d.get("unresolvedIssues")
    need(isinstance(issues, list), f"{label} unresolvedIssues 不是数组")
    need(len(issues) >= 1, f"{label} unresolvedIssues 数量={len(issues)}，期望 >=1")
    seen_ids, seen_texts = set(), set()
    for it in issues:
        need(isinstance(it, dict), f"{label} unresolvedIssues 元素不是对象: {short(it)}")
        text = it.get("text")
        need(isinstance(text, str) and text.strip() != "", f"{label} unresolvedIssues 含空 text: {short(it)}")
        need(it.get("status") == "open", f"{label} unresolvedIssues status={it.get('status')!r}，期望 open: {short(it)}")
        iid = it.get("id")
        need(isinstance(iid, str) and iid.strip() != "", f"{label} unresolvedIssues 缺少 id: {short(it)}")
        need(text not in seen_texts, f"{label} unresolvedIssues 存在重复文本: {text!r}")
        need(iid not in seen_ids, f"{label} unresolvedIssues 存在重复 id: {iid!r}")
        seen_ids.add(iid)
        seen_texts.add(text)
    checks = d.get("completionCheck")
    need(isinstance(checks, list), f"{label} completionCheck 不是数组")
    need(len(checks) == 3, f"{label} completionCheck 数量={len(checks)}，期望 3")
    items = [c.get("item") if isinstance(c, dict) else None for c in checks]
    need(items == checks_template, f"{label} completionCheck 项={items}，期望 {checks_template}")
    for i, c in enumerate(checks):
        need(isinstance(c, dict), f"{label} completionCheck[{i}] 不是对象")
        need(c.get("passed") is True, f"{label} completionCheck[{i}].passed={c.get('passed')!r}，期望 true")
        need(isinstance(c.get("note"), str) and c["note"].strip() != "", f"{label} completionCheck[{i}].note 为空")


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
    other = next((aid for aid in ids if aid != host), "")
    need(other != "", "未找到非主持人参与人 Agent")
    write_vars(vars_path, {
        "HOST_AGENT_ID": host,
        "OTHER_AGENT_ID": other,
        "SEED_AGENT_IDS_JSON": json.dumps(ids),
    })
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


def cmd_planning_created(args):
    body, vars_path, want_host = args
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("topic") == "Q1 版本上线计划", f"topic={d.get('topic')!r}，期望 'Q1 版本上线计划'")
    need(d.get("agenda") == "确定上线范围与分工", f"agenda={d.get('agenda')!r}，期望 '确定上线范围与分工'")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 DRAFT")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    need(d.get("protocolSource") == "auto", f"protocolSource={d.get('protocolSource')!r}，期望 auto")
    reason = d.get("protocolReason")
    need(isinstance(reason, str) and reason.strip() != "", f"protocolReason 为空: {reason!r}")
    need(d.get("phaseRounds") == 1, f"phaseRounds={d.get('phaseRounds')!r}，期望 1")
    check_phases_pending(d.get("phases"), "Q1 计划会议")
    participants = d.get("participants")
    need(isinstance(participants, list), "会议响应缺少 participants 数组")
    need(len(participants) == 4, f"participants 数量={len(participants)}，期望 4")
    pids = []
    for i, p in enumerate(participants):
        need(isinstance(p, dict), f"participants[{i}] 不是对象")
        need(p.get("roleSource") == "agent", f"participants[{i}].roleSource={p.get('roleSource')!r}，期望 agent")
        aid = p.get("agentId")
        need(isinstance(aid, str) and aid.strip() != "", f"participants[{i}].agentId 为空")
        need(isinstance(p.get("name"), str) and p["name"].strip() != "", f"participants[{i}].name 为空")
        pids.append(aid)
    need(len(set(pids)) == 4, f"participants agentId 应互不相同: {pids}")
    host = d.get("hostAgentId")
    need(host == want_host, f"hostAgentId={host!r}，期望 {want_host!r}")
    need(want_host in pids, "hostAgentId 不在参与人中")
    write_vars(vars_path, {"MEETING_ID": mid})
    print(
        f"id={mid} protocol={d.get('protocol')} source={d.get('protocolSource')} status=DRAFT "
        f"phases={[p.get('phaseKey') for p in d['phases']]} participants={len(participants)} "
        f"roleSource=agent hostAgentId={host} reason={reason}"
    )


def cmd_meeting_completed_manual(args):
    body, vars_path, payload_path, want_host = args
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}，期望 AWAITING_CONFIRMATION")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    check_phases_done(d.get("phases"), "Q1 计划会议")

    participants = d.get("participants")
    need(isinstance(participants, list) and len(participants) == 4, f"participants 数量={len(participants) if isinstance(participants, list) else 'N/A'}，期望 4")
    ordered = sorted(participants, key=lambda p: p.get("speakOrder", 0))
    participant_ids = [p.get("agentId", "") for p in ordered]
    need(all(isinstance(pid, str) and pid.strip() != "" for pid in participant_ids), f"参与人 agentId 异常: {participant_ids}")
    need(want_host in participant_ids, f"主持人 {want_host} 不在参与人中: {participant_ids}")

    # 主持人排到最后发言
    speak_order_ids = [pid for pid in participant_ids if pid != want_host] + [want_host]
    valid_msgs = [m for m in d.get("messages", []) if m.get("senderType") == "agent"]
    msgs = d.get("messages")
    need(isinstance(msgs, list), "会议详情 messages 不是数组")
    need(len(msgs) == 16, f"messages 数量={len(msgs)}，期望 16（4 阶段 × 4 人 × 1 轮）")
    need(len(valid_msgs) == 16, f"agent 发言数量={len(valid_msgs)}，期望 16")
    expected_phase_indexes = [0] * 4 + [1] * 4 + [2] * 4 + [3] * 4
    actual_phase_indexes = [m.get("phaseIndex") for m in msgs]
    need(actual_phase_indexes == expected_phase_indexes,
         f"messages phaseIndex 顺序={actual_phase_indexes}，期望 {expected_phase_indexes}")
    for i, m in enumerate(msgs):
        need(m.get("phaseKey") == PHASE_KEYS[m.get("phaseIndex", -1)], f"messages[{i}] phaseKey 与 phaseIndex 不一致: {short(m)}")
        need(m.get("round") == 1, f"messages[{i}].round={m.get('round')!r}，期望 1")
        need(isinstance(m.get("content"), str) and m["content"].strip() != "", f"messages[{i}].content 为空")
        need(isinstance(m.get("senderAgentId"), str) and m["senderAgentId"].strip() != "", f"messages[{i}].senderAgentId 为空")
        need(isinstance(m.get("senderName"), str) and m["senderName"].strip() != "", f"messages[{i}].senderName 为空")
    for phase_idx in range(4):
        chunk = msgs[phase_idx * 4:(phase_idx + 1) * 4]
        ids = [m.get("senderAgentId") for m in chunk]
        need(ids == speak_order_ids, f"阶段 {PHASE_KEYS[phase_idx]} 发言顺序={ids}，期望 {speak_order_ids}（主持人最后）")
        last = chunk[-1]
        need(last.get("senderAgentId") == want_host, f"阶段 {PHASE_KEYS[phase_idx]} 最后一条发言不是主持人: {last.get('senderName')!r}")

    check_summary_fields(d, "Q1 计划会议", PLANNING_CHECKS, 3, 2)

    items = d.get("actionItems")
    need(isinstance(items, list), "会议详情 actionItems 不是数组")
    need(len(items) == 3, f"actionItems 数量={len(items)}，期望 3")
    for i, it in enumerate(items):
        need(isinstance(it, dict), f"actionItems[{i}] 不是对象")
        need(it.get("status") == "PENDING_CONFIRM", f"actionItems[{i}].status={it.get('status')!r}，期望 PENDING_CONFIRM")
        need(isinstance(it.get("title"), str) and it["title"].strip() != "", f"actionItems[{i}].title 为空")
        need(it.get("priority") in ("high", "medium", "low"), f"actionItems[{i}].priority={it.get('priority')!r} 非法")
        aid = it.get("assigneeAgentId")
        need(isinstance(aid, str) and aid.strip() != "", f"actionItems[{i}].assigneeAgentId 为空")
        need(aid in participant_ids, f"actionItems[{i}].assigneeAgentId={aid!r} 不属于参与人 {participant_ids}")
        expected = ordered[i % len(ordered)].get("agentId")
        need(aid == expected, f"actionItems[{i}].assigneeAgentId={aid!r}，按参与人轮询期望 {expected!r}")
        need(isinstance(it.get("id"), str) and it["id"].strip() != "", f"actionItems[{i}] 缺少 id")

    # 生成确认开工请求体：修改第 1 条标题与负责人、保留第 2 条、删除第 3 条
    item0, item1, item2 = items[0], items[1], items[2]
    new_title = f"【已修订】{item0['title']}"
    need(new_title != item0["title"], "修订标题未变化")
    new_assignee = next((pid for pid in participant_ids if pid != item0["assigneeAgentId"]), "")
    need(new_assignee != "", "未找到可用于改派的其他参与人")
    payload = {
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
        ]
    }
    with open(payload_path, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, ensure_ascii=False)
    write_vars(vars_path, {
        "CONFIRM_NEW_TITLE": new_title,
        "CONFIRM_NEW_ASSIGNEE": new_assignee,
        "ITEM0_ID": item0["id"],
        "ITEM1_ID": item1["id"],
        "ITEM2_ID": item2["id"],
        "ITEM1_TITLE": item1["title"],
        "ITEM1_ASSIGNEE": item1["assigneeAgentId"],
        "ITEM1_PRIORITY": item1["priority"],
    })
    print(
        f"status=AWAITING_CONFIRMATION phases=4×DONE messages=16(主持人最后) "
        f"summary/keyPoints=3/decisions=2/unresolved={len(d['unresolvedIssues'])}/completionCheck=3 全通过 "
        f"actionItems=3 PENDING_CONFIRM 轮询负责人；待办[0]改派 {item0['assigneeAgentId']}→{new_assignee}、删除待办[2]"
    )


def cmd_export_complete(args):
    export_body, detail_body = args
    exp = load(export_body)
    det = load(detail_body)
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
    missing = [k for k in top if k not in exp]
    need(not missing, f"导出缺少顶层字段 {missing}；实际字段={sorted(exp.keys())}")
    need(exp.get("protocol") == det.get("protocol") == "planning", f"导出 protocol={exp.get('protocol')!r} 与会议不一致")
    need(exp.get("routingJustification") == det.get("protocolReason") and isinstance(exp.get("routingJustification"), str)
         and exp["routingJustification"].strip() != "", "导出 routingJustification 与会议 protocolReason 不一致或为空")
    task = exp.get("task")
    need(isinstance(task, dict) and task.get("topic") == det.get("topic") and task.get("agenda") == det.get("agenda"),
         f"导出 task 与会议不一致: {short(task)}")

    roles = exp.get("roles")
    need(isinstance(roles, list) and len(roles) == 4, f"导出 roles 数量={len(roles) if isinstance(roles, list) else 'N/A'}，期望 4")

    phase_artifacts = exp.get("phaseArtifacts")
    need(isinstance(phase_artifacts, list) and len(phase_artifacts) == 4,
         f"导出 phaseArtifacts 数量={len(phase_artifacts) if isinstance(phase_artifacts, list) else 'N/A'}，期望 4")
    keys = [a.get("phaseKey") for a in phase_artifacts]
    need(keys == PHASE_KEYS, f"导出 phaseArtifacts phaseKey 顺序={keys}，期望 {PHASE_KEYS}")
    for i, a in enumerate(phase_artifacts):
        need(a.get("status") == "DONE", f"导出 phaseArtifacts[{i}].status={a.get('status')!r}，期望 DONE")
        artifact = a.get("artifact")
        need(isinstance(artifact, dict) and isinstance(artifact.get("summary"), str) and artifact["summary"].strip() != "",
             f"导出 phaseArtifacts[{i}].artifact 为空: {short(a)}")
        need(artifact.get("summary") == det["phases"][i].get("artifact", {}).get("summary"),
             f"导出 phaseArtifacts[{i}].artifact 与会议详情不一致")

    issues = exp.get("unresolvedIssues")
    need(isinstance(issues, list) and len(issues) >= 1, f"导出 unresolvedIssues 数量异常: {len(issues) if isinstance(issues, list) else 'N/A'}")
    checks = exp.get("completionCheck")
    need(isinstance(checks, list) and len(checks) == 3, f"导出 completionCheck 数量={len(checks) if isinstance(checks, list) else 'N/A'}，期望 3")
    need(all(c.get("passed") is True for c in checks if isinstance(c, dict)), "导出 completionCheck 存在未通过项")

    transcript = exp.get("transcript")
    need(isinstance(transcript, list), "导出 transcript 不是数组")
    need(len(transcript) == 16, f"导出 transcript 数量={len(transcript)}，期望 16")
    need([m.get("id") for m in transcript] == [m.get("id") for m in det.get("messages", [])],
         "导出 transcript 与会议详情 messages 不一致")

    final = exp.get("finalAnswer")
    need(isinstance(final, dict), f"导出 finalAnswer 不是对象: {short(final)}")
    need(final.get("summary") == det.get("summary"), "导出 finalAnswer.summary 与会议 summary 不一致")
    need(final.get("keyPoints") == det.get("keyPoints"), "导出 finalAnswer.keyPoints 与会议不一致")
    need(final.get("decisions") == det.get("decisions"), "导出 finalAnswer.decisions 与会议不一致")
    fa_items = final.get("actionItems")
    need(isinstance(fa_items, list), "导出 finalAnswer.actionItems 不是数组")
    need([it.get("id") for it in fa_items] == [it.get("id") for it in det.get("actionItems", [])],
         "导出 finalAnswer.actionItems 与会议待办不一致")
    need(len(fa_items) == 3, f"导出 finalAnswer.actionItems 数量={len(fa_items)}，期望 3")
    print(
        f"9 个顶层字段齐全；task/protocol/routingJustification/roles(4) 与会议一致；"
        f"phaseArtifacts=4 且 artifact 非空；transcript=16；finalAnswer 与会议 summary/keyPoints(3)/decisions(2)/actionItems(3) 一致"
    )


def cmd_still_awaiting(args):
    body, want_items = args[0], int(args[1])
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}，期望仍为 AWAITING_CONFIRMATION（未产生脏状态）")
    items = d.get("actionItems")
    need(isinstance(items, list) and len(items) == want_items, f"actionItems 数量={len(items) if isinstance(items, list) else 'N/A'}，期望 {want_items}")
    need(all(it.get("status") == "PENDING_CONFIRM" for it in items), "actionItems 状态不应被非法请求修改")
    print(f"status=AWAITING_CONFIRMATION 且 actionItems={want_items} 仍为 PENDING_CONFIRM（参数错误未产生脏数据）")


def cmd_meeting_confirmed(args):
    (body, item0_id, item1_id, item2_id, new_title, new_assignee,
     item1_title, item1_assignee, item1_priority) = args
    d = load(body)
    need(d.get("status") == "CONFIRMED", f"status={d.get('status')!r}，期望 CONFIRMED")
    items = d.get("actionItems")
    need(isinstance(items, list), "会议详情 actionItems 不是数组")
    need(len(items) == 2, f"actionItems 数量={len(items)}，期望 2（保留 2 条、删除 1 条）")
    ids = [it.get("id") for it in items]
    need(ids == [item0_id, item1_id], f"actionItems ids={ids}，期望 [{item0_id}, {item1_id}]（删除的 {item2_id} 不应存在）")
    need(item2_id not in ids, "被删除的待办仍然存在")
    for i, it in enumerate(items):
        need(it.get("status") == "OPEN", f"actionItems[{i}].status={it.get('status')!r}，期望 OPEN")
    item0, item1 = items[0], items[1]
    need(item0.get("title") == new_title, f"actionItems[0].title={item0.get('title')!r}，期望修订后的 {new_title!r}")
    need(item0.get("assigneeAgentId") == new_assignee,
         f"actionItems[0].assigneeAgentId={item0.get('assigneeAgentId')!r}，期望改派后的 {new_assignee!r}")
    need(item1.get("title") == item1_title, f"actionItems[1].title={item1.get('title')!r}，期望保持 {item1_title!r}")
    need(item1.get("assigneeAgentId") == item1_assignee,
         f"actionItems[1].assigneeAgentId={item1.get('assigneeAgentId')!r}，期望保持 {item1_assignee!r}")
    need(item1.get("priority") == item1_priority,
         f"actionItems[1].priority={item1.get('priority')!r}，期望保持 {item1_priority!r}")
    print(f"status=CONFIRMED；保留 2 条待办均为 OPEN；[0] 标题与负责人修改生效；[1] 保持不变；[2] 已删除")


def cmd_action_items_open(args):
    body, item0_id, item1_id, new_title, new_assignee = args
    d = load(body)
    items = d.get("actionItems")
    need(isinstance(items, list), "响应缺少 actionItems 数组")
    need(len(items) == 2, f"OPEN 待办数量={len(items)}，期望 2（仅本次已确认保留的 2 条）")
    need(all(it.get("status") == "OPEN" for it in items), "OPEN 查询结果含非 OPEN 状态项")
    by_id = {it.get("id"): it for it in items}
    need(item0_id in by_id and item1_id in by_id, f"OPEN 待办缺少 {item0_id}/{item1_id}；实际 ids={list(by_id.keys())}")
    need(by_id[item0_id].get("title") == new_title, f"OPEN 待办[0] title={by_id[item0_id].get('title')!r}，期望 {new_title!r}")
    need(by_id[item0_id].get("assigneeAgentId") == new_assignee,
         f"OPEN 待办[0] assigneeAgentId={by_id[item0_id].get('assigneeAgentId')!r}，期望 {new_assignee!r}")
    print(f"GET /api/action-items?status=OPEN 恰好 2 条，包含修改后的标题与负责人（{item0_id}、{item1_id}）")


def cmd_action_items_excludes(args):
    body, ids = args[0], args[1:]
    d = load(body)
    items = d.get("actionItems")
    need(isinstance(items, list), "响应缺少 actionItems 数组")
    present = [it.get("id") for it in items if it.get("id") in ids]
    need(not present, f"PENDING_CONFIRM 查询不应包含已确认待办 {present}")
    need(all(it.get("status") == "PENDING_CONFIRM" for it in items), "PENDING_CONFIRM 查询结果含非 PENDING_CONFIRM 项")
    print(f"GET /api/action-items?status=PENDING_CONFIRM 不包含已确认待办（当前共 {len(items)} 条）")


def cmd_auto_created(args):
    body, vars_path = args
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("topic") == "诊断上线超时故障", f"topic={d.get('topic')!r}，期望 '诊断上线超时故障'")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 DRAFT")
    need(d.get("protocol") == "problem_solving", f"protocol={d.get('protocol')!r}，期望 problem_solving")
    need(d.get("protocolSource") == "auto", f"protocolSource={d.get('protocolSource')!r}，期望 auto")
    reason = d.get("protocolReason")
    need(isinstance(reason, str) and reason.strip() != "", f"protocolReason 为空: {reason!r}")
    need(d.get("roleMode") == "auto", f"roleMode={d.get('roleMode')!r}，期望 auto")
    need(d.get("autoRoleCount") == 4, f"autoRoleCount={d.get('autoRoleCount')!r}，期望 4")
    need(d.get("phaseRounds") == 2, f"phaseRounds={d.get('phaseRounds')!r}，期望 2")
    host = d.get("hostAgentId", "")
    need(host in ("", None), f"hostAgentId={host!r}，期望为空")
    check_phases_pending(d.get("phases"), "诊断故障会议")
    participants = d.get("participants")
    need(isinstance(participants, list), "会议响应缺少 participants 数组")
    need(len(participants) == 4, f"participants 数量={len(participants)}，期望 4")
    names = []
    for i, p in enumerate(participants):
        need(isinstance(p, dict), f"participants[{i}] 不是对象")
        need(p.get("roleSource") == "generated", f"participants[{i}].roleSource={p.get('roleSource')!r}，期望 generated")
        need(p.get("agentId") == "", f"participants[{i}].agentId={p.get('agentId')!r}，期望空字符串")
        need(isinstance(p.get("name"), str) and p["name"].strip() != "", f"participants[{i}].name 为空")
        names.append(p["name"])
    need(len(set(names)) == 4, f"4 个 generated 参与人名称应互不相同: {names}")
    write_vars(vars_path, {"MEETING2_ID": mid})
    print(
        f"id={mid} protocol={d.get('protocol')} source={d.get('protocolSource')} status=DRAFT "
        f"roleMode=auto autoRoleCount=4 phaseRounds=2 participants=4 roleSource=generated "
        f"names={names} hostAgentId='' reason={reason}"
    )


def cmd_meeting_completed_auto(args):
    body, want_topic = args
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}，期望 AWAITING_CONFIRMATION")
    need(d.get("topic") == want_topic, f"topic={d.get('topic')!r}，期望 {want_topic!r}")
    need(d.get("protocol") == "problem_solving", f"protocol={d.get('protocol')!r}，期望 problem_solving")
    need(d.get("phaseRounds") == 2, f"phaseRounds={d.get('phaseRounds')!r}，期望 2")
    check_phases_done(d.get("phases"), "诊断故障会议")

    participants = d.get("participants")
    need(isinstance(participants, list) and len(participants) == 4, f"participants 数量异常，期望 4")
    ordered = sorted(participants, key=lambda p: p.get("speakOrder", 0))
    ordered_names = [p.get("name", "") for p in ordered]
    need(all(n.strip() != "" for n in ordered_names), f"参与人 name 异常: {ordered_names}")

    msgs = d.get("messages")
    need(isinstance(msgs, list), "会议详情 messages 不是数组")
    need(len(msgs) == 32, f"messages 数量={len(msgs)}，期望 32（4 阶段 × 4 人 × 2 轮）")
    expected_phase_indexes = [0] * 8 + [1] * 8 + [2] * 8 + [3] * 8
    actual_phase_indexes = [m.get("phaseIndex") for m in msgs]
    need(actual_phase_indexes == expected_phase_indexes,
         f"messages phaseIndex 顺序={actual_phase_indexes}，期望 {expected_phase_indexes}")
    for i, m in enumerate(msgs):
        need(m.get("phaseKey") == PHASE_KEYS[m.get("phaseIndex", -1)], f"messages[{i}] phaseKey 与 phaseIndex 不一致: {short(m)}")
        need(m.get("round") in (1, 2), f"messages[{i}].round={m.get('round')!r}，期望 1 或 2")
        need(m.get("senderType") == "agent", f"messages[{i}].senderType={m.get('senderType')!r}，期望 agent")
        need(isinstance(m.get("content"), str) and m["content"].strip() != "", f"messages[{i}].content 为空")
        need(isinstance(m.get("senderName"), str) and m["senderName"].strip() != "", f"messages[{i}].senderName 为空")
    for phase_idx in range(4):
        chunk = msgs[phase_idx * 8:(phase_idx + 1) * 8]
        rounds = [m.get("round") for m in chunk]
        need(rounds == [1, 1, 1, 1, 2, 2, 2, 2], f"阶段 {PHASE_KEYS[phase_idx]} 轮次序列={rounds}，期望 [1,1,1,1,2,2,2,2]")
        for r in (1, 2):
            names = [m.get("senderName") for m in chunk if m.get("round") == r]
            need(names == ordered_names, f"阶段 {PHASE_KEYS[phase_idx]} 第 {r} 轮发言顺序={names}，期望 {ordered_names}")

    check_summary_fields(d, "诊断故障会议", PROBLEM_SOLVING_CHECKS, 3, 2)

    items = d.get("actionItems")
    need(isinstance(items, list), "会议详情 actionItems 不是数组")
    need(len(items) == 3, f"actionItems 数量={len(items)}，期望 3")
    for i, it in enumerate(items):
        need(isinstance(it, dict), f"actionItems[{i}] 不是对象")
        need(it.get("status") == "PENDING_CONFIRM", f"actionItems[{i}].status={it.get('status')!r}，期望 PENDING_CONFIRM")
        need(isinstance(it.get("title"), str) and it["title"].strip() != "", f"actionItems[{i}].title 为空")
        need(it.get("priority") in ("high", "medium", "low"), f"actionItems[{i}].priority={it.get('priority')!r} 非法")
        aid = it.get("assigneeAgentId")
        need(aid in ("", None), f"actionItems[{i}].assigneeAgentId={aid!r}，auto 角色无真实 Agent ID 应为空")
    print(
        f"status=AWAITING_CONFIRMATION phases=4×DONE messages=32(4×4×2) "
        f"summary/keyPoints=3/decisions=2/unresolved={len(d['unresolvedIssues'])}/completionCheck=3 全通过 "
        f"actionItems=3 PENDING_CONFIRM 且 assigneeAgentId 为空"
    )


def cmd_meetings_count(args):
    body, want_count, id1, id2 = args[0], int(args[1]), args[2], args[3]
    d = load(body)
    meetings = d.get("meetings")
    need(isinstance(meetings, list), f"响应缺少 meetings 数组: {short(d)}")
    need(len(meetings) == want_count, f"会议列表数量={len(meetings)}，期望 {want_count}（参数错误不应创建会议）；实际 ids={[m.get('id') for m in meetings]}")
    ids = [m.get("id") for m in meetings]
    need(id1 in ids and id2 in ids, f"会议列表缺少 {id1} 或 {id2}；实际 ids={ids}")
    print(f"会议列表共 {len(meetings)} 个，包含 M1/M2 且无脏数据")


def cmd_meeting_status(args):
    d = load(args[0])
    print(d.get("status", ""))


def cmd_error_code(args):
    body, want_code = args
    code, message = error_envelope(load(body))
    need(code == want_code, f"error.code={code!r}，期望 {want_code!r}（message={message}）")
    print(f"code={code} message={message}")


def cmd_error_shape(args):
    body = args[0]
    code, message = error_envelope(load(body))
    print(f"code={code} message={message}")


COMMANDS = {
    "healthz": cmd_healthz,
    "seed-agents": cmd_seed_agents,
    "seed-env": cmd_seed_env,
    "planning-created": cmd_planning_created,
    "meeting-completed-manual": cmd_meeting_completed_manual,
    "export-complete": cmd_export_complete,
    "still-awaiting": cmd_still_awaiting,
    "meeting-confirmed": cmd_meeting_confirmed,
    "action-items-open": cmd_action_items_open,
    "action-items-excludes": cmd_action_items_excludes,
    "auto-created": cmd_auto_created,
    "meeting-completed-auto": cmd_meeting_completed_auto,
    "meetings-count": cmd_meetings_count,
    "meeting-status": cmd_meeting_status,
    "error-code": cmd_error_code,
    "error-shape": cmd_error_shape,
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

CORE_TESTS=(
  TestGetProtocolAllFour
  TestRouteProtocolKeywordFallbackWithNilClient
  TestGenerateRolesWithMockClient
  TestParsePhaseArtifactValid
  TestMergeUnresolvedIssuesDedupAndAppend
  TestNormalizeCompletionCheck
  TestParseSummaryBareAndFenced
  TestNormalizeSummaryActionItems
  TestBuildSpeechPromptContainsIdentityAndContext
  TestBuildSpeechPromptTruncatesContextMessages
  TestBuildPhaseArtifactPrompt
  TestBuildSummaryPrompt
  TestMeetingEngineFullFlowManualWithHost
  TestMeetingEnginePhaseRoundsTwo
  TestMeetingEngineSpeechFailureRetryAndSystemMessage
  TestMeetingEnginePhaseArtifactFailure
  TestMeetingEngineSummaryFailureAndRetry
  TestMeetingEngineStopMidRun
  TestMeetingEngineConfirm
  TestMeetingEngineRecoverInterrupted
  TestMeetingEngineAutoRoleParticipants
  TestMeetingEngineStartAndStateValidation
)
info "执行 go test -count=1 -v ./internal/server/core/... ./internal/server/ws/... ./internal/protocol/..."
if (cd "$ROOT_DIR" && go test -count=1 -v ./internal/server/core/... ./internal/server/ws/... ./internal/protocol/... >"$LOG_DIR/go-test-core.log" 2>&1); then
  MISSING_CORE=()
  for t in "${CORE_TESTS[@]}"; do
    if ! grep -q -- "--- PASS: ${t} " "$LOG_DIR/go-test-core.log"; then
      MISSING_CORE+=("$t")
    fi
  done
  if [ "${#MISSING_CORE[@]}" -eq 0 ]; then
    record_pass "core 引擎/阶段产物/总结/提示词与 ws/protocol 单测通过，且以下 ${#CORE_TESTS[@]} 个关键用例均 PASS：${CORE_TESTS[*]}"
  else
    record_fail "core 单测缺少预期用例通过记录: ${MISSING_CORE[*]}"
    dump_log "$LOG_DIR/go-test-core.log" 60
  fi
  WS_MISSING=()
  for t in TestSubscribeReceivesBroadcast TestUnsubscribeStopsBroadcast TestBroadcastOnlyToSubscribedMeeting TestConcurrentBroadcast; do
    if ! grep -q -- "--- PASS: ${t} " "$LOG_DIR/go-test-core.log"; then
      WS_MISSING+=("$t")
    fi
  done
  if [ "${#WS_MISSING[@]}" -eq 0 ]; then
    record_pass "go test ./internal/server/ws/... 通过（订阅/退订/定向广播/并发广播用例 PASS）"
  else
    record_fail "WS 单测缺少预期用例通过记录: ${WS_MISSING[*]}"
  fi
  PROTO_MISSING=()
  for t in TestEventTypesAndCamelCase TestPhaseArtifactEventRoundTrip TestMessageCreatedEventRoundTrip TestClientMessageDecode; do
    if ! grep -q -- "--- PASS: ${t} " "$LOG_DIR/go-test-core.log"; then
      PROTO_MISSING+=("$t")
    fi
  done
  if [ "${#PROTO_MISSING[@]}" -eq 0 ]; then
    record_pass "go test ./internal/protocol/... 通过（事件编解码与状态校验用例 PASS）"
  else
    record_fail "protocol 单测缺少预期用例通过记录: ${PROTO_MISSING[*]}"
  fi
else
  record_fail "go test -count=1 ./internal/server/core/... ./internal/server/ws/... ./internal/protocol/... 失败"
  dump_log "$LOG_DIR/go-test-core.log" 60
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

  # -------- 阶段 2b：创建 planning 会议 + WS 实时验证 + 全链路断言 --------
  section "阶段 2b：创建 planning 会议（manual 4 人 + 主持人）+ WS 实时验证 + 4 阶段完成"

  M1_BODY="$(printf '{"topic":"Q1 版本上线计划","agenda":"确定上线范围与分工","roleMode":"manual","participantAgentIds":%s,"hostAgentId":"%s","phaseRounds":1}' "$SEED_AGENT_IDS_JSON" "$HOST_AGENT_ID")"
  api_call POST "/api/environments/${ENV_ID}/meetings" "$M1_BODY" "$LOG_DIR/m1-created.json"
  expect_status "POST /api/environments/{id}/meetings 创建 planning 会议（自动路由/手动角色/1 轮）" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "创建会议断言（DRAFT/planning/auto/理由非空/4 阶段 PENDING/4 参与人 agent/主持人/phaseRounds=1）" \
      planning-created "$LOG_DIR/m1-created.json" "$VARS_FILE" "$HOST_AGENT_ID"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  if [ -n "$MEETING_ID" ]; then
    VERIFY_DIR="$(mktemp -d "$ROOT_DIR/p4verify.XXXXXX")"
    info "生成临时 WS 验证程序: $VERIFY_DIR/main.go（trap 清理）"
    cat >"$VERIFY_DIR/main.go" <<'GO'
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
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

func snapshot(mu *sync.Mutex, counts map[string]int) map[string]int {
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]int, len(counts))
	for k, v := range counts {
		out[k] = v
	}
	return out
}

func main() {
	if len(os.Args) < 4 {
		fail("用法: ws verify <ws-url> <meetingId> <http-base-url>")
	}
	wsURL, meetingID := os.Args[1], strings.TrimSpace(os.Args[2])
	baseURL := strings.TrimRight(os.Args[3], "/")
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

	var mu sync.Mutex
	counts := map[string]int{}
	statuses := map[string]bool{}
	done := make(chan struct{})
	readErr := make(chan error, 1)

	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				select {
				case readErr <- err:
				default:
				}
				return
			}
			var ev map[string]any
			if err := json.Unmarshal(data, &ev); err != nil {
				continue
			}
			typ, _ := ev["type"].(string)
			mu.Lock()
			counts[typ]++
			if typ == "meeting.status" {
				if st, ok := ev["status"].(string); ok {
					statuses[st] = true
					if st == "AWAITING_CONFIRMATION" {
						mu.Unlock()
						close(done)
						return
					}
				}
			}
			mu.Unlock()
		}
	}()

	payload, err := json.Marshal(map[string]string{"type": "subscribe", "meetingId": meetingID})
	if err != nil {
		fail("序列化 subscribe 消息失败: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
		fail("发送 subscribe 消息失败: %v", err)
	}
	pass("已发送 subscribe 消息（meetingId=%s）", meetingID)

	// 等待服务端完成订阅注册后再触发 start，避免漏掉开头的状态事件
	time.Sleep(300 * time.Millisecond)

	startURL := fmt.Sprintf("%s/api/meetings/%s/start", baseURL, meetingID)
	httpClient := &http.Client{Timeout: 10 * time.Second}
	startResp, err := httpClient.Post(startURL, "application/json", bytes.NewReader(nil))
	if err != nil {
		fail("POST /api/meetings/{id}/start 失败: %v", err)
	}
	_ = startResp.Body.Close()
	if startResp.StatusCode < 200 || startResp.StatusCode >= 300 {
		fail("POST /api/meetings/{id}/start 返回非 2xx: HTTP %d", startResp.StatusCode)
	}
	pass("POST /api/meetings/{id}/start 返回 HTTP %d", startResp.StatusCode)

	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-done:
		pass("WS 收到 meeting.status=AWAITING_CONFIRMATION（30s 内完成）")
	case err := <-readErr:
		fail("WS 读取中断: %v（已收到事件计数: %v）", err, snapshot(&mu, counts))
	case <-timer.C:
		fail("等待 meeting.status=AWAITING_CONFIRMATION 超时 30s（已收到事件计数: %v）", snapshot(&mu, counts))
	}

	mu.Lock()
	required := []string{
		"meeting.status",
		"meeting.phase",
		"phase.artifact",
		"message.delta",
		"message.created",
		"meeting.summary",
		"action_items.updated",
	}
	missing := []string{}
	for _, t := range required {
		if counts[t] == 0 {
			missing = append(missing, t)
		}
	}
	gotCounts := make(map[string]int, len(counts))
	for k, v := range counts {
		gotCounts[k] = v
	}
	gotStatuses := make([]string, 0, len(statuses))
	for st := range statuses {
		gotStatuses = append(gotStatuses, st)
	}
	sort.Strings(gotStatuses)
	mu.Unlock()

	if len(missing) > 0 {
		fail("缺少事件类型 %v；实际事件计数=%v", missing, gotCounts)
	}
	pass("WS 事件类型覆盖齐全：meeting.status=%d meeting.phase=%d phase.artifact=%d message.delta=%d message.created=%d meeting.summary=%d action_items.updated=%d",
		gotCounts["meeting.status"], gotCounts["meeting.phase"], gotCounts["phase.artifact"],
		gotCounts["message.delta"], gotCounts["message.created"], gotCounts["meeting.summary"],
		gotCounts["action_items.updated"])
	pass("WS 观察到会议状态序列: %s", strings.Join(gotStatuses, ","))
}
GO

    WS_URL="ws://localhost:${PORT}/ws"
    BASE_URL="http://localhost:${PORT}"
    set +e
    (cd "$VERIFY_DIR" && go run . "$WS_URL" "$MEETING_ID" "$BASE_URL") >"$LOG_DIR/ws.log" 2>"$LOG_DIR/ws.err"
    WS_RC=$?
    set -e

    WS_PARSED=0
    if [ -f "$LOG_DIR/ws.log" ]; then
      while IFS=$'\t' read -r kind rest || [ -n "${kind:-}" ]; do
        [ -n "${kind:-}" ] || continue
        case "$kind" in
          PASS)
            record_pass "WS 实时验证：$rest"
            WS_PARSED=$((WS_PARSED + 1))
            ;;
          FAIL)
            record_fail "WS 实时验证：$rest"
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
        record_fail "WS 验证程序编译/执行失败（退出码 $WS_RC）"
      fi
      dump_log "$LOG_DIR/ws.err" 30
      dump_log "$LOG_DIR/ws.log" 30
    fi

    info "轮询 GET /api/meetings/${MEETING_ID} 直至 status=AWAITING_CONFIRMATION（最长 30s）"
    set +e
    wait_meeting_status "$MEETING_ID" "AWAITING_CONFIRMATION" 30 "$LOG_DIR/m1-detail.json"
    POLL_RC=$?
    set -e
    if [ "$POLL_RC" -eq 0 ]; then
      record_pass "会议进入 AWAITING_CONFIRMATION（GET /api/meetings/{id} HTTP 200）"
      run_check "会议详情全链路断言（4 阶段 DONE+产物/16 条发言含 phaseKey·phaseIndex·round/主持人最后/总结·3 要点·2 决议·未决≥1·完成检查 3 项全通过/3 条 PENDING_CONFIRM 待办轮询负责人）" \
        meeting-completed-manual "$LOG_DIR/m1-detail.json" "$VARS_FILE" "$CONFIRM_PAYLOAD" "$HOST_AGENT_ID" || true
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    elif [ "$POLL_RC" -eq 2 ]; then
      record_fail "会议进入 FAILED 状态，未达到 AWAITING_CONFIRMATION"
      dump_log "$LOG_DIR/m1-detail.json" 5
      dump_log "$LOG_DIR/server.log" 40
    else
      record_fail "会议未在 30s 内进入 AWAITING_CONFIRMATION（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      dump_log "$LOG_DIR/m1-detail.json" 5
      dump_log "$LOG_DIR/server.log" 40
    fi
  else
    record_fail "WS 实时验证与会议链路未执行：会议创建失败，缺少 meetingId"
  fi

  # -------- 阶段 2c：导出接口断言 --------
  section "阶段 2c：导出 JSON 断言（phaseArtifacts=4 / transcript=16 / finalAnswer 与会议一致）"
  if [ -n "$MEETING_ID" ] && [ -f "$LOG_DIR/m1-detail.json" ]; then
    api_call GET "/api/meetings/${MEETING_ID}/export" "" "$LOG_DIR/m1-export.json"
    expect_status "GET /api/meetings/{id}/export 导出" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "导出断言（9 个顶层字段齐全/phaseArtifacts 4 条且 artifact 非空/transcript 16 条/finalAnswer 与会议一致）" \
        export-complete "$LOG_DIR/m1-export.json" "$LOG_DIR/m1-detail.json" || true
    fi
  else
    record_fail "导出断言未执行：缺少会议详情"
  fi

  # -------- 阶段 2d：异常参数 confirm 不产生脏数据 + 正常 confirm --------
  section "阶段 2d：确认开工（非法参数不产生脏数据 → 编辑/删除待办 → CONFIRMED / OPEN 任务）"
  if [ -n "$MEETING_ID" ]; then
    api_call POST "/api/meetings/${MEETING_ID}/confirm" '{"actionItems":[{"id":"not-exist-item-p4","title":"非法待办","description":"","assigneeAgentId":"","priority":"medium"}]}' "$LOG_DIR/confirm-invalid.json"
    if [ "$LAST_CODE" = "400" ]; then
      record_pass "confirm 提交不存在的待办 ID 返回 HTTP 400"
      run_check "confirm 非法待办 ID 错误体结构为 {\"error\":{\"code\":...}}" error-shape "$LOG_DIR/confirm-invalid.json" || true
    else
      record_fail "confirm 提交不存在的待办 ID：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
    fi
    api_call GET "/api/meetings/${MEETING_ID}" "" "$LOG_DIR/m1-after-invalid.json"
    expect_status "非法 confirm 后 GET 会议详情" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "非法 confirm 后会议状态与 3 条待办保持不变（无脏数据）" \
        still-awaiting "$LOG_DIR/m1-after-invalid.json" "3" || true
    fi

    if [ -s "$CONFIRM_PAYLOAD" ]; then
      api_call_file POST "/api/meetings/${MEETING_ID}/confirm" "$CONFIRM_PAYLOAD" "$LOG_DIR/confirm-ok.json"
      expect_2xx "POST /api/meetings/{id}/confirm（修改第 1 条标题与负责人、删除第 3 条）"
      api_call GET "/api/meetings/${MEETING_ID}" "" "$LOG_DIR/m1-confirmed.json"
      expect_status "confirm 后 GET 会议详情" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "确认开工断言（CONFIRMED / 保留 2 条均 OPEN / 标题与负责人修改生效 / 删除生效）" \
          meeting-confirmed "$LOG_DIR/m1-confirmed.json" "$ITEM0_ID" "$ITEM1_ID" "$ITEM2_ID" \
          "$CONFIRM_NEW_TITLE" "$CONFIRM_NEW_ASSIGNEE" "$ITEM1_TITLE" "$ITEM1_ASSIGNEE" "$ITEM1_PRIORITY" || true
      fi

      api_call GET "/api/action-items?status=OPEN" "" "$LOG_DIR/action-items-open.json"
      expect_status "GET /api/action-items?status=OPEN" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "OPEN 任务查询包含本次保留的 2 条待办及修改后的标题/负责人" \
          action-items-open "$LOG_DIR/action-items-open.json" "$ITEM0_ID" "$ITEM1_ID" \
          "$CONFIRM_NEW_TITLE" "$CONFIRM_NEW_ASSIGNEE" || true
      fi

      api_call GET "/api/action-items?status=PENDING_CONFIRM" "" "$LOG_DIR/action-items-pending.json"
      expect_status "GET /api/action-items?status=PENDING_CONFIRM" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "PENDING_CONFIRM 任务查询不包含已确认待办" \
          action-items-excludes "$LOG_DIR/action-items-pending.json" "$ITEM0_ID" "$ITEM1_ID" || true
      fi
    else
      record_fail "正常 confirm 未执行：缺少确认请求体（会议详情断言失败）"
    fi
  else
    record_fail "确认开工断言未执行：缺少 meetingId"
  fi

  # -------- 阶段 2e：auto 角色 + phaseRounds=2 --------
  section "阶段 2e：auto 角色 + phaseRounds=2（problem_solving / 32 条发言 / 待办负责人为空）"
  M2_BODY='{"topic":"诊断上线超时故障","agenda":"排查上线超时根因并给出修复方案","roleMode":"auto","autoRoleCount":4,"phaseRounds":2}'
  api_call POST "/api/environments/${ENV_ID}/meetings" "$M2_BODY" "$LOG_DIR/m2-created.json"
  expect_status "POST /api/environments/{id}/meetings 创建 auto 角色 + 2 轮会议" "201"
  if [ "$LAST_CODE" = "201" ]; then
    if run_check "auto 会议创建断言（DRAFT/problem_solving/auto/autoRoleCount=4/phaseRounds=2/4 个 generated 参与人/无主持人）" \
      auto-created "$LOG_DIR/m2-created.json" "$VARS_FILE"; then
      # shellcheck disable=SC1090
      source "$VARS_FILE"
    fi
  fi

  if [ -n "$MEETING2_ID" ]; then
    api_call POST "/api/meetings/${MEETING2_ID}/start" "" "$LOG_DIR/m2-start.json"
    expect_status "POST /api/meetings/{id}/start（auto 角色 + 2 轮）" "200"
    if [ "$LAST_CODE" = "200" ]; then
      info "轮询 GET /api/meetings/${MEETING2_ID} 直至 status=AWAITING_CONFIRMATION（最长 30s）"
      set +e
      wait_meeting_status "$MEETING2_ID" "AWAITING_CONFIRMATION" 30 "$LOG_DIR/m2-detail.json"
      POLL_RC=$?
      set -e
      if [ "$POLL_RC" -eq 0 ]; then
        record_pass "auto 会议进入 AWAITING_CONFIRMATION"
        run_check "auto 会议完成断言（4 阶段 DONE+产物/messages 32 条含 phaseKey·phaseIndex·round/messages 轮次 1→2/待办 3 条 PENDING_CONFIRM 且 assigneeAgentId 为空）" \
          meeting-completed-auto "$LOG_DIR/m2-detail.json" "诊断上线超时故障" || true
      elif [ "$POLL_RC" -eq 2 ]; then
        record_fail "auto 会议进入 FAILED 状态，未达到 AWAITING_CONFIRMATION"
        dump_log "$LOG_DIR/m2-detail.json" 5
        dump_log "$LOG_DIR/server.log" 40
      else
        record_fail "auto 会议未在 30s 内进入 AWAITING_CONFIRMATION（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
        dump_log "$LOG_DIR/m2-detail.json" 5
        dump_log "$LOG_DIR/server.log" 40
      fi
    fi
  else
    record_fail "auto 会议链路未执行：会议创建失败，缺少 meetingId"
  fi

  # -------- 阶段 2f：异常与状态校验 --------
  section "阶段 2f：异常与状态校验（重复 start/stop 4xx、不存在 404、参数错误不产生脏数据）"
  if [ -n "$MEETING_ID" ]; then
    api_call POST "/api/meetings/${MEETING_ID}/start" "" "$LOG_DIR/dup-start-confirmed.json"
    expect_4xx "对已 CONFIRMED 会议再次 start 返回 4xx"
    if printf '%s' "${LAST_CODE:-000}" | grep -Eq '^4[0-9][0-9]$'; then
      run_check "重复 start 错误体结构正确" error-shape "$LOG_DIR/dup-start-confirmed.json" || true
    fi
    api_call POST "/api/meetings/${MEETING_ID}/stop" "" "$LOG_DIR/stop-confirmed.json"
    expect_4xx "对已 CONFIRMED 会议调用 stop 返回 4xx"
    api_call POST "/api/meetings/${MEETING_ID}/confirm" "{}" "$LOG_DIR/dup-confirm.json"
    expect_4xx "对已 CONFIRMED 会议再次 confirm 返回 4xx"
  else
    record_fail "已确认会议状态校验未执行：缺少 meetingId"
  fi

  if [ -n "$MEETING2_ID" ]; then
    api_call POST "/api/meetings/${MEETING2_ID}/start" "" "$LOG_DIR/dup-start-awaiting.json"
    expect_4xx "对已 AWAITING_CONFIRMATION 会议再次 start 返回 4xx"
    if printf '%s' "${LAST_CODE:-000}" | grep -Eq '^4[0-9][0-9]$'; then
      run_check "AWAITING_CONFIRMATION 重复 start 错误体结构正确" error-shape "$LOG_DIR/dup-start-awaiting.json" || true
    fi
    api_call POST "/api/meetings/${MEETING2_ID}/stop" "" "$LOG_DIR/stop-awaiting.json"
    expect_4xx "对已 AWAITING_CONFIRMATION 会议调用 stop 返回 4xx"
  else
    record_fail "等待确认会议状态校验未执行：缺少 meeting2Id"
  fi

  api_call POST "/api/meetings/meeting-not-exist-p4/start" "" "$LOG_DIR/start-not-found.json"
  expect_status "对不存在的会议调用 start 返回 404" "404"
  if [ "$LAST_CODE" = "404" ]; then
    run_check "不存在会议 start 错误体含 error.code=NOT_FOUND" error-code "$LOG_DIR/start-not-found.json" "NOT_FOUND" || true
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

  api_call GET "/api/environments/${ENV_ID}/meetings" "" "$LOG_DIR/meetings-list.json"
  expect_status "参数错误后 GET 会议列表" "200"
  if [ "$LAST_CODE" = "200" ] && [ -n "$MEETING_ID" ] && [ -n "$MEETING2_ID" ]; then
    run_check "会议列表仍仅包含 M1/M2 共 2 个会议（参数类错误未产生脏数据）" \
      meetings-count "$LOG_DIR/meetings-list.json" "2" "$MEETING_ID" "$MEETING2_ID" || true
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
section "P4 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P4 验收结果: FAIL\n'
  exit 1
fi
printf 'P4 验收结果: PASS\n'
exit 0
