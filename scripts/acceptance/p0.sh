#!/usr/bin/env bash
# P0 脚手架独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test ./... / web npm run build / Go server /healthz / Next.js 首页（总览页） / 进程与端口清理
# 用法：在任意目录执行 /path/to/scripts/acceptance/p0.sh
# 环境变量：PORT（默认 8080）、WEB_PORT（默认 3000）
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server / npm / next / node 子进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-8080}"
WEB_PORT="${WEB_PORT:-3000}"
export PORT WEB_PORT

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p0.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
mkdir -p "$LOG_DIR"

PASS_COUNT=0
FAIL_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
SERVER_PID=""
WEB_PID=""
STARTED_SERVER=0
STARTED_WEB=0
CLEANED=0
CLEANUP_RC=0
WEB_BUILD_OK=0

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

validate_healthz_json() {
  local body="$1"
  if command -v python3 >/dev/null 2>&1; then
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
if not isinstance(data, dict):
    print(f"payload is not a JSON object: {data!r}")
    sys.exit(1)
if data.get("status") != "ok":
    print(f"status != ok: {data!r}")
    sys.exit(1)
PY
  else
    grep -Eq '"status"[[:space:]]*:[[:space:]]*"ok"' "$body"
  fi
}

# ---------- 启动工具 ----------

start_server() {
  local log="$LOG_DIR/server.log"
  (
    cd "$ROOT_DIR"
    exec env -u LLM_API_KEY -u LLM_BASE_URL \
      PORT="$PORT" LLM_MODE=mock DB_PATH="$TMP_DIR/agentplatform.db" SEED_DEMO=false \
      ./bin/server
  ) >"$log" 2>&1 </dev/null &
  SERVER_PID=$!
  STARTED_SERVER=1
}

start_web() {
  # $1: start | dev
  local mode="$1"
  local log="$LOG_DIR/web-${mode}.log"
  if [ "$mode" = "start" ]; then
    (
      cd "$ROOT_DIR/web"
      exec env NEXT_TELEMETRY_DISABLED=1 npm run start -- -p "$WEB_PORT"
    ) >"$log" 2>&1 </dev/null &
  else
    (
      cd "$ROOT_DIR/web"
      exec env NEXT_TELEMETRY_DISABLED=1 npm run dev -- -p "$WEB_PORT"
    ) >"$log" 2>&1 </dev/null &
  fi
  WEB_PID=$!
  STARTED_WEB=1
}

# =====================================================================
# 阶段 1：静态检查与构建
# =====================================================================
section "阶段 1：静态检查与构建"
info "项目根目录: $ROOT_DIR"
info "目标端口: PORT=$PORT, WEB_PORT=$WEB_PORT"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test ./..."
if (cd "$ROOT_DIR" && go test ./... >"$LOG_DIR/go-test.log" 2>&1); then
  record_pass "go test ./... 通过"
else
  record_fail "go test ./... 失败"
  dump_log "$LOG_DIR/go-test.log" 40
fi

# web 依赖
WEB_DEPS_OK=1
if [ ! -d "$ROOT_DIR/web/node_modules" ]; then
  info "web/node_modules 不存在，安装依赖"
  if [ -f "$ROOT_DIR/web/package-lock.json" ]; then
    if (cd "$ROOT_DIR/web" && npm ci >"$LOG_DIR/npm-install.log" 2>&1); then
      record_pass "web 依赖安装 (npm ci) 通过"
    else
      record_fail "web 依赖安装 (npm ci) 失败"
      dump_log "$LOG_DIR/npm-install.log" 30
      WEB_DEPS_OK=0
    fi
  else
    if (cd "$ROOT_DIR/web" && npm install >"$LOG_DIR/npm-install.log" 2>&1); then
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

# 清理 .next 缓存，避免旧构建产物掩盖构建失败
if [ -d "$ROOT_DIR/web/.next" ]; then
  info "清理 web/.next 缓存后重新构建"
  rm -rf "$ROOT_DIR/web/.next"
fi

if [ "$WEB_DEPS_OK" -eq 1 ]; then
  info "执行 cd web && npm run build"
  if (cd "$ROOT_DIR/web" && npm run build >"$LOG_DIR/web-build.log" 2>&1); then
    record_pass "cd web && npm run build 通过"
    WEB_BUILD_OK=1
  else
    record_fail "cd web && npm run build 失败"
    dump_log "$LOG_DIR/web-build.log" 40
  fi
else
  record_fail "cd web && npm run build 未执行（依赖安装失败）"
fi

# =====================================================================
# 阶段 2：运行验收
# =====================================================================
section "阶段 2：运行验收"

PORT_BUSY=0
if port_in_use "$PORT"; then
  record_fail "Go server 端口 $PORT 已被占用，无法进行运行验收"
  PORT_BUSY=1
fi
if port_in_use "$WEB_PORT"; then
  record_fail "Web 端口 $WEB_PORT 已被占用，无法进行运行验收"
  PORT_BUSY=1
fi

if [ "$PORT_BUSY" -eq 1 ]; then
  info "跳过运行验收（请释放端口后重试）"
else
  # ---- Go server ----
  info "构建并启动 Go server (PORT=$PORT, LLM_MODE=mock)"
  mkdir -p "$ROOT_DIR/bin"
  SERVER_BIN_OK=1
  if (cd "$ROOT_DIR" && go build -o bin/server ./cmd/server >"$LOG_DIR/go-build-bin.log" 2>&1); then
    record_pass "go build -o bin/server ./cmd/server 通过"
  else
    record_fail "go build -o bin/server ./cmd/server 失败"
    dump_log "$LOG_DIR/go-build-bin.log" 30
    SERVER_BIN_OK=0
  fi

  if [ "$SERVER_BIN_OK" -eq 1 ]; then
    start_server
    HEALTH_URL="http://localhost:${PORT}/healthz"
    HEALTH_BODY="$LOG_DIR/healthz.body"
    set +e
    wait_for_http "$HEALTH_URL" 30 "$HEALTH_BODY" "$SERVER_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "GET $HEALTH_URL 返回 HTTP 200"
      if grep -q 'ok' "$HEALTH_BODY"; then
        record_pass "/healthz 响应体包含 ok"
      else
        record_fail "/healthz 响应体不包含 ok（实际: $(tr -d '\n' <"$HEALTH_BODY" | head -c 200)）"
      fi
      if validate_healthz_json "$HEALTH_BODY" >/dev/null 2>&1; then
        record_pass "/healthz 响应体为有效 JSON 且 status=ok（实际: $(tr -d '\n' <"$HEALTH_BODY" | head -c 200)）"
      else
        record_fail "/healthz 响应体不是有效 JSON 或 status!=ok（实际: $(tr -d '\n' <"$HEALTH_BODY" | head -c 200)）"
      fi
    else
      if [ "$WAIT_RC" -eq 2 ]; then
        record_fail "GET $HEALTH_URL 失败：server 进程提前退出"
      else
        record_fail "GET $HEALTH_URL 未在 30s 内返回 HTTP 200（最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      fi
      dump_log "$LOG_DIR/server.log" 30
    fi
  else
    record_fail "GET http://localhost:${PORT}/healthz 未验证（server 构建失败）"
  fi

  # ---- Next.js web ----
  if [ "$WEB_DEPS_OK" -eq 1 ]; then
    WEB_URL="http://localhost:${WEB_PORT}/"
    WEB_BODY="$LOG_DIR/web.body"
    WEB_RUNNING=0

    if [ "$WEB_BUILD_OK" -eq 1 ]; then
      info "启动 Next.js (npm run start -- -p $WEB_PORT)"
      start_web start
      set +e
      wait_for_http "$WEB_URL" 30 "$WEB_BODY" "$WEB_PID"
      WAIT_RC=$?
      set -e
      if [ "$WAIT_RC" -eq 0 ]; then
        WEB_RUNNING=1
      else
        info "npm run start 启动失败或不可用（rc=$WAIT_RC, HTTP=${LAST_HTTP_CODE:-000}），清理后回退 npm run dev"
        dump_log "$LOG_DIR/web-start.log" 15
        kill_group "$WEB_PID"
        WEB_PID=""
      fi
    else
      info "web 构建未通过，跳过 npm run start，直接尝试 npm run dev"
    fi

    if [ "$WEB_RUNNING" -eq 0 ]; then
      info "启动 Next.js (npm run dev -- -p $WEB_PORT)"
      start_web dev
      set +e
      wait_for_http "$WEB_URL" 90 "$WEB_BODY" "$WEB_PID"
      WAIT_RC=$?
      set -e
      if [ "$WAIT_RC" -eq 0 ]; then
        WEB_RUNNING=1
      else
        info "web 进程未能提供 HTTP 200（rc=$WAIT_RC, HTTP=${LAST_HTTP_CODE:-000}）"
        dump_log "$LOG_DIR/web-dev.log" 30
      fi
    fi

    if [ "$WEB_RUNNING" -eq 1 ]; then
      record_pass "GET $WEB_URL 返回 HTTP 200"
      HOME_MISSING=()
      for token in '智能体大脑协作平台' '总览' 'Agent 库' '开工任务'; do
        if ! grep -qF "$token" "$WEB_BODY"; then
          HOME_MISSING+=("$token")
        fi
      done
      if [ "${#HOME_MISSING[@]}" -eq 0 ]; then
        record_pass "Web 首页（总览页）包含产品名与中文导航（智能体大脑协作平台/总览/Agent 库/开工任务）"
      else
        record_fail "Web 首页（总览页）缺少预期文案: ${HOME_MISSING[*]}（实际片段: $(tr -d '\n' <"$WEB_BODY" | head -c 300)）"
      fi
    else
      record_fail "GET $WEB_URL 未返回 HTTP 200"
    fi
  else
    record_fail "GET http://localhost:${WEB_PORT}/ 未验证（web 依赖安装失败）"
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
section "P0 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P0 验收结果: FAIL\n'
  exit 1
fi
printf 'P0 验收结果: PASS\n'
exit 0
