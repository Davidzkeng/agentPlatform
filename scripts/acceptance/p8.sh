#!/usr/bin/env bash
# P8 可插拔工具插件 SPI 与 Agent 工具接入独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / go test -race -count=1 ./internal/tools/...
#       / go test -count=1 ./internal/tools/plugins/... / web tsc --noEmit / web npm run build
#       + 临时 DB + SEED_DEMO=true + Mock 后端（默认 PORT=18094，可用 PORT 覆盖）
#       + GET /api/tool-types（4 个内置插件 llm/cli/http/remote、Codex/Trae 预设为对象、
#         remote configFields 含 capabilities、llm capabilities 含 consult、数组字段非 null）
#       + GET /api/agents 种子 4 Agent 均 toolType=llm、toolConfig={}
#       + Agent 工具字段 CRUD：
#           默认创建（不传 toolType/toolConfig）→ 201 llm/{} + GET 单个/列表一致
#           Codex CLI 预设配置创建 → 201 持久化；PUT 更新为 http 配置 → 200 持久化
#           remote 合法配置创建 → 201 持久化
#           非法配置 400（未知类型/CLI arg 缺占位符/CLI timeout 越界/HTTP 非 http(s) baseUrl/
#           HTTP 缺 model/remote capabilities 空/能力名非法/重复/llm 非空配置），
#           断言错误体结构 {error:{code,message}} 且失败请求未落库、PUT 失败原值不变
#       + 以 NEXT_PUBLIC_API_BASE=http://localhost:${PORT} 构建并启动 Next.js（默认 WEB_PORT=13006）
#       + curl /agents 200 + 无头浏览器 --dump-dom 验证「新建 Agent」/种子 Agent/工具类型文案/主导航
#         （若环境支持 Node 全局 WebSocket，额外尝试 CDP 点击「新建 Agent」核对工具类型下拉选项；
#          该交互项为尽力而为、非阻塞）
#       + 停止前后端、删除临时 DB/日志、确认端口释放、无残留进程
# 用法：在任意目录执行 /path/to/scripts/acceptance/p8.sh
# 环境变量：PORT（默认 18094）、WEB_PORT（默认 13006）、CHROME_BIN（可选，指定无头浏览器路径）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server / npm / next / node / chrome 子进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18094}"
WEB_PORT="${WEB_PORT:-13006}"
export PORT WEB_PORT

API_BASE="http://localhost:${PORT}"
WEB_BASE="http://localhost:${WEB_PORT}"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p8.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
CDP_JS="$TMP_DIR/cdp_check.js"
VARS_FILE="$TMP_DIR/vars.sh"
DOM_DIR="$TMP_DIR/dom"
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
CDP_PID=""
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
CDP_MODE="none"
INVALID_SEQ=0

# 运行时从响应中提取的变量（初始化避免 set -u 未绑定）
DEFAULT_AGENT_ID=""
CLI_AGENT_ID=""
REMOTE_AGENT_ID=""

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
  if [ -n "$CDP_PID" ]; then
    kill_group "$CDP_PID"
    CDP_PID=""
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

# 点击「新建 Agent」并读取工具类型下拉选项（尽力而为，失败不阻塞验收）
try_cdp_agent_form() {
  if [ -z "$CHROME_BIN" ] || [ "$WEB_READY" -ne 1 ]; then
    CDP_MODE="unavailable"
    return 0
  fi
  if ! command -v node >/dev/null 2>&1; then
    CDP_MODE="unavailable"
    info "未检测到 node，跳过 CDP 交互检查（非阻塞）"
    return 0
  fi
  if ! node -e 'process.exit(typeof WebSocket === "function" ? 0 : 1)' >/dev/null 2>&1; then
    CDP_MODE="unavailable"
    info "当前 node 不支持全局 WebSocket，跳过 CDP 交互检查（非阻塞）"
    return 0
  fi

  cat >"$CDP_JS" <<'JS'
const wsUrl = process.argv[2];
const required = ["平台模型", "CLI 子进程", "HTTP 模型服务", "外部工具服务"];
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function main() {
  const ws = new WebSocket(wsUrl);
  let seq = 0;
  const pending = new Map();
  ws.addEventListener("message", (event) => {
    let msg;
    try {
      msg = JSON.parse(event.data);
    } catch {
      return;
    }
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      if (msg.error) {
        reject(new Error(JSON.stringify(msg.error)));
      } else {
        resolve(msg.result);
      }
    }
  });
  await new Promise((resolve, reject) => {
    ws.addEventListener("open", resolve, { once: true });
    ws.addEventListener("error", () => reject(new Error("CDP websocket error")), { once: true });
    setTimeout(() => reject(new Error("CDP websocket open timeout")), 8000);
  });
  const send = (method, params = {}) =>
    new Promise((resolve, reject) => {
      const id = ++seq;
      pending.set(id, { resolve, reject });
      ws.send(JSON.stringify({ id, method, params }));
      setTimeout(() => {
        if (pending.has(id)) {
          pending.delete(id);
          reject(new Error(`CDP ${method} timeout`));
        }
      }, 10000);
    });
  const evaluate = async (expression) => {
    const result = await send("Runtime.evaluate", {
      expression,
      returnByValue: true,
      awaitPromise: true,
    });
    if (result.exceptionDetails) {
      throw new Error(`evaluate failed: ${JSON.stringify(result.exceptionDetails)}`);
    }
    return result.result ? result.result.value : undefined;
  };

  await send("Runtime.enable");
  // 等待客户端拉取 Agent 列表并渲染「新建 Agent」按钮
  let ready = false;
  for (let i = 0; i < 40; i++) {
    const ok = await evaluate(
      `(() => {
        const text = document.body ? document.body.innerText : "";
        return text.includes("新建 Agent") && text.includes("项目经理");
      })()`,
    );
    if (ok) {
      ready = true;
      break;
    }
    await sleep(300);
  }
  if (!ready) {
    throw new Error("页面未在预期时间内渲染出新建 Agent 按钮");
  }
  const clicked = await evaluate(
    `(() => {
      const btn = Array.from(document.querySelectorAll("button")).find((b) => (b.textContent || "").trim() === "新建 Agent");
      if (!btn) return false;
      btn.click();
      return true;
    })()`,
  );
  if (!clicked) {
    throw new Error("未找到「新建 Agent」按钮");
  }
  let options = [];
  for (let i = 0; i < 30; i++) {
    options = await evaluate(
      `Array.from(document.querySelectorAll("#agent-tool-type option")).map((o) => (o.textContent || "").trim())`,
    );
    if (Array.isArray(options) && options.length >= 4) {
      break;
    }
    await sleep(200);
  }
  if (!Array.isArray(options) || options.length < 4) {
    throw new Error(`工具类型选项不足: ${JSON.stringify(options)}`);
  }
  const joined = options.join(" | ");
  const missing = required.filter((token) => !joined.includes(token));
  if (missing.length > 0) {
    throw new Error(`工具类型选项缺少 ${missing.join("/")}，实际: ${joined}`);
  }
  console.log(joined);
  ws.close();
}

main().catch((err) => {
  console.error(err && err.message ? err.message : String(err));
  process.exit(1);
});
JS

  local cdp_port=""
  cdp_port="$(python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
)"
  local profile="$TMP_DIR/chrome-cdp-profile"
  mkdir -p "$profile"
  "$CHROME_BIN" \
    --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
    --disable-extensions --disable-background-networking --disable-sync \
    --no-first-run --no-default-browser-check --hide-scrollbars \
    --remote-debugging-address=127.0.0.1 \
    --remote-debugging-port="$cdp_port" \
    --user-data-dir="$profile" \
    "${WEB_BASE}/agents" >"$LOG_DIR/chrome-cdp.log" 2>&1 </dev/null &
  CDP_PID=$!

  local ws_url=""
  local deadline=$((SECONDS + 15))
  while [ "$SECONDS" -lt "$deadline" ]; do
    ws_url="$(curl -sS -m 2 "http://127.0.0.1:${cdp_port}/json/list" 2>/dev/null | python3 -c '
import json, sys
try:
    data = json.load(sys.stdin)
except Exception:
    sys.exit(0)
for item in data:
    if item.get("type") == "page" and item.get("webSocketDebuggerUrl"):
        print(item["webSocketDebuggerUrl"])
        break
' || true)"
    if [ -n "$ws_url" ]; then
      break
    fi
    sleep 0.3
  done
  if [ -z "$ws_url" ]; then
    info "CDP 调试端点未就绪，跳过 CDP 交互检查（非阻塞，日志见 chrome-cdp.log）"
    CDP_MODE="failed"
    return 0
  fi
  local out=""
  if out="$(timeout -k 5 40 node "$CDP_JS" "$ws_url" 2>&1)"; then
    CDP_MODE="ok"
    record_pass "CDP 交互：点击「新建 Agent」后工具类型下拉含 平台模型/CLI 子进程/HTTP 模型服务/外部工具服务（$out）"
  else
    CDP_MODE="failed"
    info "CDP 交互检查未完成（非阻塞）：$out"
  fi
  if [ -n "$CDP_PID" ]; then
    kill_group "$CDP_PID"
    CDP_PID=""
  fi
  return 0
}

# =====================================================================
# 临时 Python 断言辅助脚本（不依赖 jq）
# =====================================================================
cat >"$HELPER" <<'PY'
#!/usr/bin/env python3
import json
import shlex
import sys

SEED_NAMES = ["项目经理", "产品经理", "研发负责人", "测试负责人"]
BUILTIN_TYPES = {"llm", "cli", "http", "remote"}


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


def short(value, limit=220):
    text = json.dumps(value, ensure_ascii=False)
    return text if len(text) <= limit else text[:limit] + "…"


def write_vars(path, mapping):
    with open(path, "a", encoding="utf-8") as fh:
        for key, value in mapping.items():
            fh.write(f"{key}={shlex.quote(str(value))}\n")


def cmd_tool_types(args):
    body = args[0]
    d = load(body)
    types = d.get("toolTypes")
    need(isinstance(types, list), f"响应缺少 toolTypes 数组: {short(d)}")
    need(len(types) == 4, f"toolTypes 数量={len(types)}，期望 4")
    by_type = {}
    for item in types:
        need(isinstance(item, dict), f"toolTypes 元素不是对象: {short(item)}")
        t = item.get("type", "")
        need(isinstance(t, str) and t.strip() != "", f"描述符缺少 type: {short(item)}")
        need(t not in by_type, f"工具类型 {t!r} 重复")
        by_type[t] = item
    need(set(by_type) == BUILTIN_TYPES, f"内置类型集合={sorted(by_type)}，期望 {sorted(BUILTIN_TYPES)}")
    for t in sorted(BUILTIN_TYPES):
        desc = by_type[t]
        need(desc.get("builtin") is True, f"{t}.builtin 应为 true: {short(desc)}")
        need(isinstance(desc.get("label"), str) and desc["label"].strip() != "", f"{t}.label 为空")
        need(isinstance(desc.get("description"), str) and desc["description"].strip() != "", f"{t}.description 为空")
        for key in ("configFields", "presets", "capabilities"):
            need(isinstance(desc.get(key), list), f"{t}.{key} 应为数组且非 null: {short(desc.get(key))}")
        need(isinstance(desc.get("defaultConfig"), dict), f"{t}.defaultConfig 应为 JSON 对象: {short(desc.get('defaultConfig'))}")
        for i, preset in enumerate(desc["presets"]):
            need(isinstance(preset, dict), f"{t}.presets[{i}] 不是对象")
            need(isinstance(preset.get("name"), str) and preset["name"].strip() != "", f"{t}.presets[{i}].name 为空")
            need(isinstance(preset.get("config"), dict), f"{t}.presets[{i}].config 应为对象: {short(preset.get('config'))}")
        for i, cap in enumerate(desc["capabilities"]):
            need(isinstance(cap, dict), f"{t}.capabilities[{i}] 不是对象")
            need(isinstance(cap.get("name"), str) and cap["name"].strip() != "", f"{t}.capabilities[{i}].name 为空")
            need(isinstance(cap.get("inputSchema"), dict), f"{t}.capabilities[{i}].inputSchema 应为对象")

    # cli 预设：Codex CLI / Trae CLI 且 config 为对象并含预期字段
    cli = by_type["cli"]
    presets = {}
    for preset in cli["presets"]:
        presets[preset["name"]] = preset["config"]
    need("Codex CLI" in presets, f"cli 预设缺少 Codex CLI，实际={list(presets)}")
    need("Trae CLI" in presets, f"cli 预设缺少 Trae CLI，实际={list(presets)}")
    codex = presets["Codex CLI"]
    need(codex.get("command") == "codex", f"Codex CLI command={codex.get('command')!r}，期望 codex")
    need(codex.get("args") == ["exec", "--skip-git-repo-check"],
         f"Codex CLI args={codex.get('args')!r}，期望 ['exec','--skip-git-repo-check']")
    need(codex.get("promptMode") == "stdin", f"Codex CLI promptMode={codex.get('promptMode')!r}，期望 stdin")
    need(codex.get("timeoutSeconds") == 120, f"Codex CLI timeoutSeconds={codex.get('timeoutSeconds')!r}，期望 120")
    trae = presets["Trae CLI"]
    need(trae.get("command") == "trae", f"Trae CLI command={trae.get('command')!r}，期望 trae")
    need(trae.get("promptMode") == "stdin", f"Trae CLI promptMode={trae.get('promptMode')!r}，期望 stdin")

    # remote configFields 含 capabilities
    remote_keys = {f.get("key") for f in by_type["remote"]["configFields"] if isinstance(f, dict)}
    need("capabilities" in remote_keys, f"remote configFields 缺少 capabilities，实际={sorted(remote_keys)}")

    # llm capabilities 含 consult
    llm_caps = {c.get("name") for c in by_type["llm"]["capabilities"]}
    need("consult" in llm_caps, f"llm capabilities 缺少 consult，实际={sorted(llm_caps)}")

    print(
        "4 内置类型=" + ",".join(sorted(by_type))
        + "；cli presets=Codex CLI/Trae CLI(config 对象)"
        + "；remote configFields 含 capabilities"
        + "；llm capabilities 含 consult"
        + "；configFields/presets/capabilities 均为数组非 null"
    )


def cmd_seed_agents(args):
    body = args[0]
    d = load(body)
    agents = d.get("agents")
    need(isinstance(agents, list), f"响应缺少 agents 数组: {short(d)}")
    need(len(agents) == 4, f"种子 Agent 数量={len(agents)}，期望 4")
    names = []
    for a in agents:
        need(isinstance(a, dict), "agents 元素不是对象")
        need(isinstance(a.get("id"), str) and a["id"].strip() != "", f"Agent 缺少 id: {short(a)}")
        name = a.get("name", "")
        need(isinstance(name, str) and name.strip() != "", f"Agent 缺少 name: {short(a)}")
        names.append(name)
        need(a.get("toolType") == "llm", f"种子 Agent {name!r} toolType={a.get('toolType')!r}，期望 llm")
        cfg = a.get("toolConfig")
        need(isinstance(cfg, dict) and cfg == {}, f"种子 Agent {name!r} toolConfig={short(cfg)}，期望 {{}}")
    for token in SEED_NAMES:
        need(any(token in n for n in names), f"种子 Agent 缺少「{token}」，实际名称={names}")
    print(f"4 个种子 Agent 均 toolType=llm、toolConfig={{}}（{', '.join(names)}）")


def check_agent_obj(agent, want_type, expected, want_name=None):
    need(isinstance(agent, dict), f"Agent 不是对象: {short(agent)}")
    name = agent.get("name")
    if want_name is not None:
        need(name == want_name, f"name={name!r}，期望 {want_name!r}")
    need(agent.get("toolType") == want_type, f"toolType={agent.get('toolType')!r}，期望 {want_type!r}")
    cfg = agent.get("toolConfig")
    need(isinstance(cfg, dict), f"toolConfig 应为 JSON 对象，实际={short(cfg)}")
    if not expected:
        need(cfg == {}, f"toolConfig 应为空对象 {{}}，实际={short(cfg)}")
    else:
        for key, want in expected.items():
            need(key in cfg, f"toolConfig 缺少字段 {key}，实际={short(cfg)}")
            need(cfg[key] == want, f"toolConfig.{key}={short(cfg[key])}，期望 {short(want)}")


def cmd_agent_check(args):
    body, vars_path, var_name, want_type, expected_json = args[:5]
    want_name = args[5] if len(args) > 5 else None
    d = load(body)
    expected = json.loads(expected_json)
    need(isinstance(expected, dict), f"expected JSON 必须是对象: {expected_json}")
    check_agent_obj(d, want_type, expected, want_name)
    aid = d.get("id", "")
    need(isinstance(aid, str) and aid.strip() != "", f"Agent 缺少 id: {short(d)}")
    if var_name and var_name != "-":
        write_vars(vars_path, {var_name: aid})
    print(f"id={aid} name={d.get('name')} toolType={want_type} toolConfig={short(d.get('toolConfig'), 160)}")


def cmd_agent_list_check(args):
    body, aid, want_type, expected_json = args[:4]
    want_name = args[4] if len(args) > 4 else None
    d = load(body)
    agents = d.get("agents")
    need(isinstance(agents, list), f"响应缺少 agents 数组: {short(d)}")
    expected = json.loads(expected_json)
    matches = [a for a in agents if isinstance(a, dict) and a.get("id") == aid]
    need(len(matches) == 1, f"列表中找到 id={aid} 的 Agent 数量={len(matches)}，期望 1")
    check_agent_obj(matches[0], want_type, expected, want_name)
    print(f"列表项 id={aid} name={matches[0].get('name')} toolType={want_type} 与创建/更新一致")


def cmd_agent_count(args):
    body, want = args[0], int(args[1])
    d = load(body)
    agents = d.get("agents")
    need(isinstance(agents, list), f"响应缺少 agents 数组: {short(d)}")
    need(len(agents) == want, f"agents 数量={len(agents)}，期望 {want}（失败请求不应落库）")
    print(f"agents 数量={len(agents)}，符合期望")


def cmd_error_shape(args):
    body = args[0]
    want_code = args[1] if len(args) > 1 else "BAD_REQUEST"
    d = load(body)
    need(isinstance(d, dict), f"错误响应不是对象: {short(d)}")
    err = d.get("error")
    need(isinstance(err, dict), f"错误响应缺少 error 对象: {short(d)}")
    code = err.get("code")
    message = err.get("message")
    need(isinstance(code, str) and code.strip() != "", f"error.code 缺失/非法: {short(d)}")
    need(code == want_code, f"error.code={code!r}，期望 {want_code!r}")
    need(isinstance(message, str) and message.strip() != "", f"error.message 缺失/为空: {short(d)}")
    print(f"error.code={code} message={message[:80]}")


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


COMMANDS = {
    "tool-types": cmd_tool_types,
    "seed-agents": cmd_seed_agents,
    "agent-check": cmd_agent_check,
    "agent-list-check": cmd_agent_list_check,
    "agent-count": cmd_agent_count,
    "error-shape": cmd_error_shape,
    "dom-check": cmd_dom_check,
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

info "执行 go test -race -count=1 ./internal/tools/...（含 plugins 包）"
if (cd "$ROOT_DIR" && go test -race -count=1 ./internal/tools/... >"$LOG_DIR/go-test-race-tools.log" 2>&1); then
  record_pass "go test -race -count=1 ./internal/tools/... 通过（含 plugins 包）"
else
  record_fail "go test -race -count=1 ./internal/tools/... 失败"
  dump_log "$LOG_DIR/go-test-race-tools.log" 40
fi

info "执行 go test -count=1 ./internal/tools/plugins/..."
if (cd "$ROOT_DIR" && go test -count=1 ./internal/tools/plugins/... >"$LOG_DIR/go-test-plugins.log" 2>&1); then
  PLUGIN_PKGS="$(grep -c '^ok' "$LOG_DIR/go-test-plugins.log" 2>/dev/null || true)"
  record_pass "go test -count=1 ./internal/tools/plugins/... 通过（插件单测覆盖 CLI 假脚本/HTTP/remote httptest；ok 包数=${PLUGIN_PKGS:-1}）"
else
  record_fail "go test -count=1 ./internal/tools/plugins/... 失败"
  dump_log "$LOG_DIR/go-test-plugins.log" 40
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
  info "执行 cd web && npx tsc --noEmit"
  if (cd "$ROOT_DIR/web" && npx tsc --noEmit >"$LOG_DIR/web-tsc.log" 2>&1); then
    record_pass "cd web && npx tsc --noEmit 通过"
  else
    record_fail "cd web && npx tsc --noEmit 失败"
    dump_log "$LOG_DIR/web-tsc.log" 40
  fi

  info "执行 cd web && npm run build（标准构建）"
  if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_API_BASE -u NEXT_PUBLIC_WS_BASE NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build.log" 2>&1); then
    record_pass "cd web && npm run build 通过"
    WEB_BUILD_OK=1
  else
    record_fail "cd web && npm run build 失败"
    dump_log "$LOG_DIR/web-build.log" 40
  fi

  if [ "$WEB_BUILD_OK" -eq 1 ]; then
    info "以 NEXT_PUBLIC_API_BASE=$API_BASE 重新构建前端（供 DOM 联调）"
    rm -rf "$ROOT_DIR/web/.next"
    if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_WS_BASE NEXT_PUBLIC_API_BASE="$API_BASE" NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build-runtime.log" 2>&1); then
      record_pass "NEXT_PUBLIC_API_BASE=$API_BASE npm run build 通过"
      WEB_RUNTIME_BUILD_OK=1
    else
      record_fail "NEXT_PUBLIC_API_BASE=$API_BASE npm run build 失败"
      dump_log "$LOG_DIR/web-build-runtime.log" 40
    fi
  else
    record_fail "NEXT_PUBLIC_API_BASE=$API_BASE 前端构建未执行（标准构建失败）"
  fi
else
  record_fail "cd web && npx tsc --noEmit 未执行（依赖不可用）"
  record_fail "cd web && npm run build 未执行（依赖不可用）"
  record_fail "NEXT_PUBLIC_API_BASE=$API_BASE 前端构建未执行（依赖不可用）"
fi

# =====================================================================
# 阶段 2：运行验收（临时 DB + 种子 + Mock LLM + API + 前端 DOM）
# =====================================================================
section "阶段 2：运行验收（后端 Mock + 工具插件 API + 前端 DOM）"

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
    WEB_HOME_BODY="$LOG_DIR/web-agents.body"
    info "启动 Next.js（npm run start -- -p $WEB_PORT）"
    start_web "$LOG_DIR/web.log"
    set +e
    wait_for_http "${WEB_BASE}/agents" 60 "$WEB_HOME_BODY" "$WEB_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动前端后 GET ${WEB_BASE}/agents 返回 HTTP 200"
      WEB_READY=1
    else
      record_fail "GET ${WEB_BASE}/agents 未返回 HTTP 200（rc=$WAIT_RC，最后一次状态码: ${LAST_HTTP_CODE:-000}）"
      dump_log "$LOG_DIR/web.log" 30
    fi
  else
    record_fail "前端服务未启动（NEXT_PUBLIC_API_BASE 构建未通过）"
  fi

  if [ "$SERVER_READY" -eq 1 ]; then
    # ---- tool-types ----
    section "阶段 2a：GET /api/tool-types 插件描述"
    api_call GET "/api/tool-types" "" "$LOG_DIR/tool-types.json"
    expect_status "GET /api/tool-types" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "tool-types 描述符（4 内置/Codex&Trae 预设/configFields/capabilities/数组非 null）" \
        tool-types "$LOG_DIR/tool-types.json" || true
    fi

    # ---- 种子 Agent ----
    section "阶段 2b：GET /api/agents 种子 Agent 工具字段"
    api_call GET "/api/agents" "" "$LOG_DIR/agents-seed.json"
    expect_status "GET /api/agents 种子列表" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "种子 4 Agent 均 toolType=llm、toolConfig={} " seed-agents "$LOG_DIR/agents-seed.json" || true
    fi

    # ---- Agent 工具字段 CRUD ----
    section "阶段 2c：Agent 工具字段 CRUD（默认/CLI 预设→HTTP/remote）"

    # 1) 默认创建：不传 toolType/toolConfig
    DEFAULT_REQ='{"name":"P8默认Agent","role":"验收角色","responsibilities":"默认工具字段","systemPrompt":"你是验收默认工具 Agent"}'
    api_call POST "/api/agents" "$DEFAULT_REQ" "$LOG_DIR/agent-default.json"
    expect_status "POST /api/agents（不传 toolType/toolConfig）" "201"
    if [ "$LAST_CODE" = "201" ]; then
      if run_check "默认创建响应为 toolType=llm、toolConfig={}" \
        agent-check "$LOG_DIR/agent-default.json" "$VARS_FILE" "DEFAULT_AGENT_ID" "llm" "{}" "P8默认Agent"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi
    if [ -n "$DEFAULT_AGENT_ID" ]; then
      api_call GET "/api/agents/${DEFAULT_AGENT_ID}" "" "$LOG_DIR/agent-default-get.json"
      expect_status "GET /api/agents/{默认Agent}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "默认创建 Agent GET 单个一致（llm/{}）" \
          agent-check "$LOG_DIR/agent-default-get.json" "-" "-" "llm" "{}" "P8默认Agent" || true
      fi
      api_call GET "/api/agents" "" "$LOG_DIR/agents-after-default.json"
      expect_status "GET /api/agents（默认创建后列表）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "默认创建 Agent 列表项一致（llm/{}）" \
          agent-list-check "$LOG_DIR/agents-after-default.json" "$DEFAULT_AGENT_ID" "llm" "{}" "P8默认Agent" || true
      fi
    fi

    # 2) Codex CLI 预设配置创建
    CLI_REQ='{"name":"P8CodexCLI","role":"CLI 工具 Agent","responsibilities":"通过 Codex CLI 预设接入","systemPrompt":"你是 CLI 工具 Agent","toolType":"cli","toolConfig":{"command":"codex","args":["exec","--skip-git-repo-check"],"promptMode":"stdin","timeoutSeconds":120}}'
    CLI_EXPECT='{"command":"codex","args":["exec","--skip-git-repo-check"],"promptMode":"stdin","timeoutSeconds":120}'
    api_call POST "/api/agents" "$CLI_REQ" "$LOG_DIR/agent-cli.json"
    expect_status "POST /api/agents（Codex CLI 预设配置）" "201"
    if [ "$LAST_CODE" = "201" ]; then
      if run_check "CLI 创建响应含命令/参数/提示模式/超时" \
        agent-check "$LOG_DIR/agent-cli.json" "$VARS_FILE" "CLI_AGENT_ID" "cli" "$CLI_EXPECT" "P8CodexCLI"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi
    if [ -n "$CLI_AGENT_ID" ]; then
      api_call GET "/api/agents/${CLI_AGENT_ID}" "" "$LOG_DIR/agent-cli-get.json"
      expect_status "GET /api/agents/{CLI Agent}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "CLI Agent 持久化（GET 单个一致）" \
          agent-check "$LOG_DIR/agent-cli-get.json" "-" "-" "cli" "$CLI_EXPECT" "P8CodexCLI" || true
      fi

      # 3) PUT 更新为 http 配置
      HTTP_REQ='{"name":"P8CodexCLI","role":"HTTP 工具 Agent","responsibilities":"更新为 HTTP 模型服务","systemPrompt":"你是 HTTP 工具 Agent","toolType":"http","toolConfig":{"baseUrl":"http://127.0.0.1:9/v1","model":"test-model","apiKeyEnv":"LLM_API_KEY"}}'
      HTTP_EXPECT='{"baseUrl":"http://127.0.0.1:9/v1","model":"test-model","apiKeyEnv":"LLM_API_KEY"}'
      api_call PUT "/api/agents/${CLI_AGENT_ID}" "$HTTP_REQ" "$LOG_DIR/agent-http.json"
      expect_status "PUT /api/agents/{CLI Agent} 更新为 http 配置" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "PUT 更新响应为 http baseUrl/model/apiKeyEnv" \
          agent-check "$LOG_DIR/agent-http.json" "-" "-" "http" "$HTTP_EXPECT" "P8CodexCLI" || true
      fi
      api_call GET "/api/agents/${CLI_AGENT_ID}" "" "$LOG_DIR/agent-http-get.json"
      expect_status "GET /api/agents/{更新后 HTTP Agent}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "HTTP 更新持久化（GET 单个一致）" \
          agent-check "$LOG_DIR/agent-http-get.json" "-" "-" "http" "$HTTP_EXPECT" "P8CodexCLI" || true
      fi
      api_call GET "/api/agents" "" "$LOG_DIR/agents-after-http.json"
      expect_status "GET /api/agents（HTTP 更新后列表）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "HTTP 更新列表项一致" \
          agent-list-check "$LOG_DIR/agents-after-http.json" "$CLI_AGENT_ID" "http" "$HTTP_EXPECT" "P8CodexCLI" || true
      fi
    else
      record_fail "PUT 更新为 http 未执行：缺少 CLI Agent id"
    fi

    # 4) remote 合法配置创建
    REMOTE_REQ='{"name":"P8RemoteBot","role":"外部机器人工具","responsibilities":"通过 remote 协议接入","systemPrompt":"你是外部工具 Agent","toolType":"remote","toolConfig":{"baseUrl":"http://127.0.0.1:9","capabilities":[{"name":"get_status","description":"获取机器人当前状态","inputSchema":{"type":"object","properties":{}}}]}}'
    REMOTE_EXPECT='{"baseUrl":"http://127.0.0.1:9","capabilities":[{"name":"get_status","description":"获取机器人当前状态","inputSchema":{"type":"object","properties":{}}}]}'
    api_call POST "/api/agents" "$REMOTE_REQ" "$LOG_DIR/agent-remote.json"
    expect_status "POST /api/agents（remote 合法配置）" "201"
    if [ "$LAST_CODE" = "201" ]; then
      if run_check "remote 创建响应含 baseUrl 与 capabilities[get_status]" \
        agent-check "$LOG_DIR/agent-remote.json" "$VARS_FILE" "REMOTE_AGENT_ID" "remote" "$REMOTE_EXPECT" "P8RemoteBot"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi
    if [ -n "$REMOTE_AGENT_ID" ]; then
      api_call GET "/api/agents/${REMOTE_AGENT_ID}" "" "$LOG_DIR/agent-remote-get.json"
      expect_status "GET /api/agents/{remote Agent}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "remote Agent 持久化（GET 单个一致）及列表" \
          agent-check "$LOG_DIR/agent-remote-get.json" "-" "-" "remote" "$REMOTE_EXPECT" "P8RemoteBot" || true
      fi
      api_call GET "/api/agents" "" "$LOG_DIR/agents-before-invalid.json"
      expect_status "GET /api/agents（非法用例前列表）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "创建 3 个 Agent 后总数为 7（4 种子 + 3 新建）" agent-count "$LOG_DIR/agents-before-invalid.json" "7" || true
      fi
    fi

    # ---- 非法配置 400 与不落库 ----
    section "阶段 2d：非法工具配置 400、错误体结构与不落库"
    invalid_agent_post() {
      local desc="$1" payload="$2"
      INVALID_SEQ=$((INVALID_SEQ + 1))
      local body="$LOG_DIR/invalid-${INVALID_SEQ}.json"
      api_call POST "/api/agents" "$payload" "$body"
      if [ "$LAST_CODE" != "400" ]; then
        record_fail "$desc：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
        return 0
      fi
      run_check "$desc（HTTP 400 + 错误体结构）" error-shape "$body" "BAD_REQUEST" || true
      return 0
    }

    invalid_agent_post "未知 toolType=robot-xyz" \
      '{"name":"P8非法未知类型","role":"角色","toolType":"robot-xyz","toolConfig":{}}'
    invalid_agent_post "cli promptMode=arg 但 args 无 {{prompt}}" \
      '{"name":"P8非法CLI-Arg","role":"角色","toolType":"cli","toolConfig":{"command":"codex","promptMode":"arg","args":["exec"]}}'
    invalid_agent_post "cli timeoutSeconds=0 越界" \
      '{"name":"P8非法CLI-Timeout0","role":"角色","toolType":"cli","toolConfig":{"command":"codex","timeoutSeconds":0}}'
    invalid_agent_post "cli timeoutSeconds=601 越界" \
      '{"name":"P8非法CLI-Timeout601","role":"角色","toolType":"cli","toolConfig":{"command":"codex","timeoutSeconds":601}}'
    invalid_agent_post "http baseUrl 非 http(s)（ftp://）" \
      '{"name":"P8非法HTTP-Scheme","role":"角色","toolType":"http","toolConfig":{"baseUrl":"ftp://example.com/v1","model":"m"}}'
    invalid_agent_post "http 缺少 model" \
      '{"name":"P8非法HTTP-Model","role":"角色","toolType":"http","toolConfig":{"baseUrl":"https://example.com/v1"}}'
    invalid_agent_post "remote capabilities 为空数组" \
      '{"name":"P8非法Remote-Empty","role":"角色","toolType":"remote","toolConfig":{"baseUrl":"http://127.0.0.1:9","capabilities":[]}}'
    invalid_agent_post "remote capability 名称非法（含空格）" \
      '{"name":"P8非法Remote-Name","role":"角色","toolType":"remote","toolConfig":{"baseUrl":"http://127.0.0.1:9","capabilities":[{"name":"bad name","description":"x","inputSchema":{"type":"object","properties":{}}}]}}'
    invalid_agent_post "remote capability 名称重复" \
      '{"name":"P8非法Remote-Dup","role":"角色","toolType":"remote","toolConfig":{"baseUrl":"http://127.0.0.1:9","capabilities":[{"name":"get_status","description":"a","inputSchema":{"type":"object","properties":{}}},{"name":"get_status","description":"b","inputSchema":{"type":"object","properties":{}}}]}}'
    invalid_agent_post "llm 带非空 toolConfig" \
      '{"name":"P8非法LLM-Config","role":"角色","toolType":"llm","toolConfig":{"model":"gpt-4o"}}'

    api_call GET "/api/agents" "" "$LOG_DIR/agents-after-invalid.json"
    expect_status "GET /api/agents（非法创建后列表）" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "非法创建请求未落库（agents 数量仍为 7）" \
        agent-count "$LOG_DIR/agents-after-invalid.json" "7" || true
    fi

    # PUT 非法配置：400 且原值不变
    if [ -n "$REMOTE_AGENT_ID" ]; then
      INVALID_SEQ=$((INVALID_SEQ + 1))
      PUT_BAD='{"name":"P8RemoteBot","role":"外部机器人工具","toolType":"remote","toolConfig":{"baseUrl":"http://127.0.0.1:9","capabilities":[]}}'
      api_call PUT "/api/agents/${REMOTE_AGENT_ID}" "$PUT_BAD" "$LOG_DIR/invalid-put.json"
      if [ "$LAST_CODE" != "400" ]; then
        record_fail "PUT 非法 remote 配置：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
      else
        run_check "PUT 非法 remote 配置（capabilities 为空）返回 400 + 错误体结构" \
          error-shape "$LOG_DIR/invalid-put.json" "BAD_REQUEST" || true
      fi
      api_call GET "/api/agents/${REMOTE_AGENT_ID}" "" "$LOG_DIR/agent-remote-after-invalid-put.json"
      expect_status "GET /api/agents/{remote Agent}（非法 PUT 后）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "非法 PUT 未改变原值（remote 配置保持有效）" \
          agent-check "$LOG_DIR/agent-remote-after-invalid-put.json" "-" "-" "remote" "$REMOTE_EXPECT" "P8RemoteBot" || true
      fi
    else
      record_fail "POST 非法配置不落库检查未执行：缺少 remote Agent id"
    fi

    # ---- 无头浏览器可用性检测 ----
    if CHROME_BIN="$(find_chrome 2>/dev/null)"; then
      DOM_MODE="chrome"
      info "检测到无头浏览器: $CHROME_BIN"
    else
      CHROME_BIN=""
      DOM_MODE="degraded"
      info "未检测到 chrome-headless-shell / Chromium，退化为 curl 页面壳 + API 验证；未执行客户端 DOM 检查"
      record_pass "退化模式：无头浏览器不可用，跳过客户端 DOM 检查（仅完成 curl 页面壳与 API 验证）"
    fi

    # ---- 前端页面壳与 DOM ----
    if [ "$WEB_READY" -eq 1 ]; then
      section "阶段 2e：前端 /agents 页面壳与客户端 DOM"
      AGENTS_HTML="$LOG_DIR/shell-agents.html"
      code="$(http_code "${WEB_BASE}/agents" "$AGENTS_HTML" 10)"
      if [ "$code" = "200" ]; then
        record_pass "GET ${WEB_BASE}/agents 返回 HTTP 200（页面壳）"
      else
        record_fail "GET ${WEB_BASE}/agents 期望 HTTP 200，实际 HTTP $code"
      fi

      if [ "$DOM_MODE" = "chrome" ]; then
        DOM_AGENTS="$DOM_DIR/agents.html"
        dump_dom_and_check "DOM /agents 出现「新建 Agent」、4 个种子 Agent 名称、工具类型/平台模型 与主导航" \
          "${WEB_BASE}/agents" "$DOM_AGENTS" 9000 \
          "智能体大脑协作平台" "总览" "Agent 库" "开工任务" "新建 Agent" \
          "项目经理" "产品经理" "研发负责人" "测试负责人" \
          "工具类型" "平台模型" "P8CodexCLI" "P8RemoteBot" "HTTP 模型服务" "外部工具服务" || true

        if grep -Eq "Application error|Unhandled Runtime Error|Internal Server Error" "$DOM_AGENTS" 2>/dev/null; then
          record_fail "DOM /agents 出现运行时错误文案（页面可能崩溃）"
        else
          record_pass "DOM /agents 无 Application error / Unhandled Runtime Error 等崩溃文案"
        fi

        try_cdp_agent_form
      fi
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
  RESIDUAL="$(pgrep -af -- "$TMP_DIR" 2>/dev/null | grep -v "pgrep -af" || true)"
  if [ -z "$RESIDUAL" ]; then
    record_pass "无残留验收后台进程（临时目录/临时二进制相关进程为空）"
  else
    record_fail "发现残留验收后台进程: $RESIDUAL"
  fi
  rm -rf "$TMP_DIR"
  if [ ! -e "$TMP_DIR" ]; then
    record_pass "临时目录（临时 DB、日志、临时二进制、DOM 快照、Chrome profile）已清理"
  else
    record_fail "临时目录未清理: $TMP_DIR"
  fi
fi

# =====================================================================
# 汇总
# =====================================================================
section "P8 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
if [ "$DOM_MODE" = "chrome" ]; then
  printf '\nDOM 验证方式: 无头浏览器（%s --dump-dom 静态快照，含客户端 JS 渲染）' "$CHROME_BIN"
  if [ "$CDP_MODE" = "ok" ]; then
    printf ' + CDP 点击「新建 Agent」交互验证工具类型下拉选项'
  elif [ "$CDP_MODE" = "failed" ]; then
    printf ' + CDP 交互验证未完成（非阻塞，工具类型选项由 /api/tool-types 与前端源码覆盖）'
  else
    printf '（CDP 交互验证不可用，工具类型选项由 /api/tool-types 与前端源码覆盖）'
  fi
  printf '\n'
elif [ "$DOM_MODE" = "degraded" ]; then
  printf '\nDOM 验证方式: 未执行（无 chrome-headless-shell/Chromium，已退化为 curl 页面壳 + API 验证）\n'
else
  printf '\nDOM 验证方式: 未执行（运行验收被跳过或后端/前端未就绪）\n'
fi
printf '通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P8 验收结果: FAIL\n'
  exit 1
fi
printf 'P8 验收结果: PASS\n'
exit 0
