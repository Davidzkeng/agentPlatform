#!/usr/bin/env bash
# P1 数据模型与存储独立验收脚本（QA 维护）
# 覆盖：go build ./... / store 单测 / 临时 SQLite 迁移 9 表（含 meeting_tools 表与 agents 的 tool_type/tool_config 列）/ 种子数据 / 幂等重启 / 进程与临时文件清理
# 用法：在任意目录执行 /path/to/scripts/acceptance/p1.sh
# 环境变量：PORT（默认 18081，可覆盖）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server 进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18081}"
export PORT

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p1.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
mkdir -p "$LOG_DIR"

PASS_COUNT=0
FAIL_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
SERVER_PID=""
STARTED_SERVER=0
CLEANED=0
CLEANUP_RC=0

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

validate_healthz_json() {
  local body="$1"
  python3 - "$body" <<'PY'
import json
import sys

path = sys.argv[1]
try:
    with open(path, encoding="utf-8") as fh:
        data = json.load(fh)
except Exception as exc:  # noqa: BLE001
    print(f"invalid json: {exc}")
    sys.exit(1)
if data != {"status": "ok"}:
    print(f'expected {{"status":"ok"}}, got: {data!r}')
    sys.exit(1)
print(json.dumps(data, ensure_ascii=False, separators=(",", ":")))
PY
}

# ---------- SQLite 断言（python3 内置 sqlite3） ----------

check_tables() {
  local db="$1"
  python3 - "$db" <<'PY'
import sqlite3
import sys

db = sys.argv[1]
expected = {
    "agents",
    "environments",
    "environment_members",
    "meetings",
    "meeting_participants",
    "meeting_tools",
    "meeting_phases",
    "messages",
    "action_items",
}
conn = sqlite3.connect(db)
try:
    rows = conn.execute(
        "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"
    ).fetchall()
finally:
    conn.close()
actual = {row[0] for row in rows}
if actual != expected:
    missing = sorted(expected - actual)
    extra = sorted(actual - expected)
    print(f"实际表={sorted(actual)}，缺失={missing}，多余={extra}")
    sys.exit(1)
print(", ".join(sorted(actual)))
PY
}

check_seed_counts() {
  local db="$1" exp_agents="$2" exp_envs="$3" exp_members="$4"
  python3 - "$db" "$exp_agents" "$exp_envs" "$exp_members" <<'PY'
import sqlite3
import sys

db, exp_agents, exp_envs, exp_members = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), int(sys.argv[4])
conn = sqlite3.connect(db)
try:
    actual = {
        "agents": conn.execute("SELECT COUNT(*) FROM agents").fetchone()[0],
        "environments": conn.execute("SELECT COUNT(*) FROM environments").fetchone()[0],
        "environment_members": conn.execute("SELECT COUNT(*) FROM environment_members").fetchone()[0],
    }
finally:
    conn.close()
expected = {
    "agents": exp_agents,
    "environments": exp_envs,
    "environment_members": exp_members,
}
summary = "agents={agents}, environments={environments}, environment_members={environment_members}".format(**actual)
if actual != expected:
    print(f"行数不符，期望 agents={exp_agents}, environments={exp_envs}, environment_members={exp_members}；实际 {summary}")
    sys.exit(1)
print(summary)
PY
}

check_environment_name() {
  local db="$1"
  python3 - "$db" <<'PY'
import sqlite3
import sys

db = sys.argv[1]
conn = sqlite3.connect(db)
try:
    names = [row[0] for row in conn.execute("SELECT name FROM environments ORDER BY created_at, id").fetchall()]
finally:
    conn.close()
if names != ["产品周会"]:
    print(f"环境名称不符，实际: {names!r}，期望: ['产品周会']")
    sys.exit(1)
print(names[0])
PY
}

check_agents_tool_columns() {
  local db="$1"
  python3 - "$db" <<'PY'
import sqlite3
import sys

db = sys.argv[1]
conn = sqlite3.connect(db)
try:
    rows = conn.execute("PRAGMA table_info(agents)").fetchall()
finally:
    conn.close()
cols = {row[1]: row for row in rows}
required = ("tool_type", "tool_config")
missing = [name for name in required if name not in cols]
if missing:
    print(f"agents 表缺少列 {missing}，实际列={sorted(cols)}")
    sys.exit(1)
print("; ".join(
    f"{name}(type={cols[name][2]}, notnull={cols[name][3]}, default={cols[name][4]})"
    for name in required
))
PY
}

check_seed_agents() {
  local db="$1"
  python3 - "$db" <<'PY'
import sqlite3
import sys

db = sys.argv[1]
expected = ["项目经理", "产品经理", "研发负责人", "测试负责人"]
conn = sqlite3.connect(db)
try:
    rows = conn.execute("SELECT name, role FROM agents ORDER BY created_at, id").fetchall()
finally:
    conn.close()
if len(rows) != len(expected):
    print(f"Agent 数量不符，实际={len(rows)}，期望={len(expected)}")
    sys.exit(1)
missing = []
for token in expected:
    if not any(token in name for name, _ in rows):
        missing.append(f"name 不含 {token}")
    if not any(token in role for _, role in rows):
        missing.append(f"role 不含 {token}")
if missing:
    print(f"Agent 名称/角色缺失: {missing}；实际: {rows}")
    sys.exit(1)
print("; ".join(f"{name}/{role}" for name, role in rows))
PY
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

info "执行 go test -count=1 ./internal/store/..."
if (cd "$ROOT_DIR" && go test -count=1 ./internal/store/... >"$LOG_DIR/go-test-store.log" 2>&1); then
  record_pass "go test -count=1 ./internal/store/... 通过"
else
  record_fail "go test -count=1 ./internal/store/... 失败"
  dump_log "$LOG_DIR/go-test-store.log" 40
fi

info "执行 go test -count=1 ./...（回归）"
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test-all.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（回归）"
else
  record_fail "go test -count=1 ./... 失败（回归）"
  dump_log "$LOG_DIR/go-test-all.log" 40
fi

# =====================================================================
# 阶段 2：运行与数据验证
# =====================================================================
section "阶段 2：运行与数据验证"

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
    HEALTH_BODY="$LOG_DIR/healthz-first.body"

    info "首次启动 Go server（LLM_MODE=mock, SEED_DEMO=true, DB_PATH=$DB_PATH）"
    start_server "$LOG_DIR/server-first.log"
    set +e
    wait_for_http "$HEALTH_URL" 30 "$HEALTH_BODY" "$SERVER_PID"
    WAIT_RC=$?
    set -e

    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "首次启动 GET $HEALTH_URL 返回 HTTP 200（回归 P0）"
      if HEALTH_OUT="$(validate_healthz_json "$HEALTH_BODY" 2>&1)"; then
        record_pass "/healthz 响应体为有效 JSON 且等于 {\"status\":\"ok\"}（实际: $HEALTH_OUT）"
      else
        record_fail "/healthz 响应体不符合 {\"status\":\"ok\"}（实际: $(tr -d '\n' <"$HEALTH_BODY" | head -c 200)）"
      fi
    else
      if [ "$WAIT_RC" -eq 2 ]; then
        record_fail "首次启动 GET $HEALTH_URL 失败：server 进程提前退出"
      else
        record_fail "首次启动 GET $HEALTH_URL 未在 30s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      fi
      dump_log "$LOG_DIR/server-first.log" 30
    fi

    if [ -f "$DB_PATH" ]; then
      if OUT="$(check_tables "$DB_PATH" 2>&1)"; then
        record_pass "临时库迁移后恰有 9 张业务表（$OUT）"
      else
        record_fail "临时库业务表集合不符（$OUT）"
      fi

      if OUT="$(check_seed_counts "$DB_PATH" 4 1 4 2>&1)"; then
        record_pass "种子数据行数正确（$OUT）"
      else
        record_fail "种子数据行数不符（$OUT）"
      fi

      if OUT="$(check_environment_name "$DB_PATH" 2>&1)"; then
        record_pass "种子环境名称为「产品周会」（实际: $OUT）"
      else
        record_fail "种子环境名称不符（$OUT）"
      fi

      if OUT="$(check_seed_agents "$DB_PATH" 2>&1)"; then
        record_pass "4 个种子 Agent 名称/角色包含项目经理、产品经理、研发负责人、测试负责人（$OUT）"
      else
        record_fail "4 个种子 Agent 名称/角色不符（$OUT）"
      fi

      if OUT="$(check_agents_tool_columns "$DB_PATH" 2>&1)"; then
        record_pass "agents 表包含 P8 工具列 tool_type、tool_config（$OUT）"
      else
        record_fail "agents 表缺少 P8 工具列（$OUT）"
      fi
    else
      record_fail "临时 SQLite 库不存在（$DB_PATH），跳过表与种子数据校验"
    fi

    # ---- 停止后使用同一 DB 再次启动，验证种子幂等 ----
    info "停止首次启动的 server，准备使用同一 DB 再次启动验证种子幂等"
    if stop_server; then
      record_pass "首次 server 已停止且端口 $PORT 已释放"
      STOP_OK=1
    else
      record_fail "首次 server 停止失败或端口 $PORT 仍被占用"
      STOP_OK=0
      port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
    fi

    if [ "$STOP_OK" -eq 1 ]; then
      HEALTH_BODY2="$LOG_DIR/healthz-second.body"
      info "使用同一 DB 二次启动 Go server（SEED_DEMO=true）"
      start_server "$LOG_DIR/server-second.log"
      set +e
      wait_for_http "$HEALTH_URL" 30 "$HEALTH_BODY2" "$SERVER_PID"
      WAIT_RC2=$?
      set -e
      if [ "$WAIT_RC2" -eq 0 ]; then
        record_pass "同一 DB 二次启动 GET $HEALTH_URL 返回 HTTP 200"
        if OUT="$(check_seed_counts "$DB_PATH" 4 1 4 2>&1)"; then
          record_pass "种子幂等：二次启动后行数仍为 agents=4, environments=1, environment_members=4（$OUT）"
        else
          record_fail "种子幂等失败：二次启动后行数不符（$OUT）"
        fi
      else
        if [ "$WAIT_RC2" -eq 2 ]; then
          record_fail "同一 DB 二次启动 GET $HEALTH_URL 失败：server 进程提前退出"
        else
          record_fail "同一 DB 二次启动 GET $HEALTH_URL 未在 30s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
        fi
        dump_log "$LOG_DIR/server-second.log" 30
        record_fail "种子幂等未验证（二次启动失败）"
      fi
    fi
  fi
fi

# =====================================================================
# 阶段 3：清理
# =====================================================================
section "阶段 3：清理后台进程与临时文件"
if cleanup_runtime; then
  record_pass "后台 server 已停止且端口 $PORT 已释放"
else
  record_fail "后台 server 清理后端口 $PORT 仍被占用"
  port_in_use "$PORT" && info "端口 $PORT 占用进程: $(lsof -nP -iTCP:"$PORT" -sTCP:LISTEN 2>/dev/null | tail -n +2 || true)"
fi
rm -rf "$TMP_DIR"
if [ ! -e "$TMP_DIR" ]; then
  record_pass "临时目录（含临时 DB、临时二进制与日志）已清理"
else
  record_fail "临时目录未清理: $TMP_DIR"
fi

# =====================================================================
# 汇总
# =====================================================================
section "P1 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P1 验收结果: FAIL\n'
  exit 1
fi
printf 'P1 验收结果: PASS\n'
exit 0
