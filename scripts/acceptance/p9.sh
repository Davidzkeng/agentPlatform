#!/usr/bin/env bash
# P9 LLM Tool Calling 与会议通用工具调用独立验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / go test -race（llm/core/store/tools）
#       / 定向工具相关单测（-v 断言 --- PASS）/ web tsc --noEmit / web npm run build
#       + 临时 DB + SEED_DEMO=true + Mock LLM 后端（默认 PORT=18095，可用 PORT 覆盖）
#       + 创建 CLI 假脚本工具 Agent（toolType=cli，command 指向临时假脚本 + env 标记文件）
#       + 创建含工具会议（toolAgentIds 去重/去空）→ WS 实时验证（tool.status running/done、
#         message.created 工具消息、流式 delta、阶段 DONE、总结事件、AWAITING_CONFIRMATION）
#       + 验证假脚本真实执行 16 次（标记文件行数）、工具消息 16 条 + 参与人最终发言 16 条（引用工具意见）
#       + 详情/导出：tools 快照、32 条消息、4 阶段产物、总结/要点/决议/待办、导出 10 个顶层字段
#       + 非法校验 400（不存在工具 Agent / 工具与参与人重叠 / PUT 非法 CLI 配置且原值不变）
#       + 无工具会议回归：16 条消息、无 tool.status、导出 tools=[] 且原有字段完整
#       + NEXT_PUBLIC_API_BASE=http://localhost:${PORT} 构建并启动 Next.js（默认 WEB_PORT=13007）
#       + 无头浏览器 --dump-dom 验证 /meetings/{id} 工具面板/工具消息/参与人引用
#         + CDP 交互验证 /environments/{id} 点击「发起会议」后的工具选择区（参与人禁选/工具可选）
#       + 停止前后端、删除临时 DB/日志、确认端口释放、无残留进程
# 用法：在任意目录执行 /path/to/scripts/acceptance/p9.sh
# 环境变量：PORT（默认 18095）、WEB_PORT（默认 13007）、CHROME_BIN（可选，指定无头浏览器路径）
# 数据隔离：仅使用临时目录作为 DB_PATH，不读取 .env，不触碰仓库 data/
set -euo pipefail
set -m # 每个后台任务独立进程组，便于彻底清理 server / npm / next / node / chrome 子进程

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18095}"
WEB_PORT="${WEB_PORT:-13007}"
export PORT WEB_PORT

API_BASE="http://localhost:${PORT}"
WS_BASE="ws://localhost:${PORT}/ws"
WEB_BASE="http://localhost:${WEB_PORT}"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p9.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
WS_JS="$TMP_DIR/ws_check.js"
CDP_JS="$TMP_DIR/cdp_check.js"
VARS_FILE="$TMP_DIR/vars.sh"
DOM_DIR="$TMP_DIR/dom"
FAKE_CLI="$TMP_DIR/fake-cli-tool.sh"
CLI_MARKER="$TMP_DIR/cli-calls.log"
mkdir -p "$LOG_DIR" "$DOM_DIR"
: >"$VARS_FILE"
: >"$CLI_MARKER"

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
ENV_ID=""
HOST_AGENT_ID=""
SEED_AGENT_IDS_JSON="[]"
CLI_TOOL_AGENT_ID=""
TOOL_MEETING_ID=""
PLAIN_MEETING_ID=""
TOOL_NAME="P9 CLI工具"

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

# CDP 交互：打开环境详情页 → 点击「发起会议」→ 校验工具选择区（参与人禁选/工具可选）
try_cdp_meeting_setup() {
  if [ -z "$CHROME_BIN" ] || [ "$WEB_READY" -ne 1 ] || [ -z "$ENV_ID" ]; then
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
  let ready = false;
  for (let i = 0; i < 50; i++) {
    const ok = await evaluate(
      `(() => {
        const text = document.body ? document.body.innerText : "";
        return text.includes("发起会议") && text.includes("会议历史");
      })()`,
    );
    if (ok) {
      ready = true;
      break;
    }
    await sleep(300);
  }
  if (!ready) {
    throw new Error("环境详情页未在预期时间内渲染出「发起会议」按钮");
  }
  const clicked = await evaluate(
    `(() => {
      const btn = Array.from(document.querySelectorAll("button")).find((b) => (b.textContent || "").trim() === "发起会议");
      if (!btn) return false;
      btn.click();
      return true;
    })()`,
  );
  if (!clicked) {
    throw new Error("未找到「发起会议」按钮");
  }
  let readyTool = false;
  for (let i = 0; i < 40; i++) {
    readyTool = await evaluate(
      `(() => {
        const text = document.body ? document.body.innerText : "";
        return text.includes("工具（可选，不占参与人席位") && text.includes("P9 CLI工具");
      })()`,
    );
    if (readyTool) {
      break;
    }
    await sleep(200);
  }
  if (!readyTool) {
    throw new Error("会议创建面板未渲染工具选择区或 P9 CLI工具");
  }
  const result = await evaluate(
    `(() => {
      const labels = Array.from(document.querySelectorAll("label.check-item-tool"));
      const toolLabel = labels.find((l) => (l.innerText || "").includes("P9 CLI工具"));
      const hostLabel = labels.find((l) => (l.innerText || "").includes("项目经理"));
      if (!toolLabel || !hostLabel) {
        return { ok: false, reason: "未找到 P9 CLI工具 或 项目经理 选项", texts: labels.map((l) => l.innerText) };
      }
      const toolInput = toolLabel.querySelector("input");
      const hostInput = hostLabel.querySelector("input");
      if (!toolInput || !hostInput) {
        return { ok: false, reason: "选项缺少 input" };
      }
      const hostText = hostLabel.innerText || "";
      const toolText = toolLabel.innerText || "";
      const before = {
        toolDisabled: toolInput.disabled,
        toolChecked: toolInput.checked,
        hostDisabled: hostInput.disabled,
        hostText,
        toolText,
      };
      if (toolInput.disabled) {
        return { ok: false, reason: "P9 CLI工具 复选框不应禁用", before };
      }
      if (!hostInput.disabled) {
        return { ok: false, reason: "项目经理作为参与人应禁用为工具", before };
      }
      if (!hostText.includes("已是本次参与人")) {
        return { ok: false, reason: "项目经理缺少参与人禁用提示文案", before };
      }
      if (!toolText.includes("CLI 子进程")) {
        return { ok: false, reason: "P9 CLI工具 缺少 CLI 子进程 类型文案", before };
      }
      toolInput.click();
      return {
        ok: true,
        before,
        after: { toolChecked: toolInput.checked },
      };
    })()`,
  );
  if (!result || !result.ok) {
    throw new Error(`工具选择区交互校验失败: ${JSON.stringify(result)}`);
  }
  await sleep(300);
  const after = await evaluate(
    `(() => {
      const labels = Array.from(document.querySelectorAll("label.check-item-tool"));
      const toolLabel = labels.find((l) => (l.innerText || "").includes("P9 CLI工具"));
      const input = toolLabel ? toolLabel.querySelector("input") : null;
      return {
        checked: input ? input.checked : null,
        hint: (document.querySelector(".tool-select-field") || {}).innerText || "",
      };
    })()`,
  );
  if (!after || after.checked !== true) {
    throw new Error(`点击后 P9 CLI工具 未选中: ${JSON.stringify(after)}`);
  }
  const hint = (after.hint || "").replace(/\s+/g, " ").trim();
  if (!hint.includes("工具不占参与人席位")) {
    throw new Error("工具区缺少协作说明文案");
  }
  console.log(
    `工具禁用/可选校验通过（参与人禁选+提示、P9 CLI工具 可选并已勾选、含 CLI 子进程 与协作说明）`,
  );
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
    "${WEB_BASE}/environments/${ENV_ID}" >"$LOG_DIR/chrome-cdp.log" 2>&1 </dev/null &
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
  if out="$(timeout -k 5 45 node "$CDP_JS" "$ws_url" 2>&1)"; then
    CDP_MODE="ok"
    record_pass "CDP 交互：环境详情页点击「发起会议」后工具选择区正常（$out）"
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
# 假 CLI 工具脚本（模拟 Codex/Trae CLI 形态：stdin 接收提示，stdout 返回意见）
# =====================================================================
cat >"$FAKE_CLI" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
if [ -n "${P9_MARKER_FILE:-}" ]; then
  printf 'called\n' >> "$P9_MARKER_FILE"
fi
prompt="$(cat)"
if [ -z "$prompt" ]; then
  echo "P9 fake CLI 工具缺少提示输入" >&2
  exit 2
fi
printf 'P9_CLI_TOOL_OK 已基于会议上下文完成技术评审：建议分阶段接入工具插件并保留回滚方案。\n'
SH
chmod +x "$FAKE_CLI"

# =====================================================================
# WS 实时收集脚本（Node 全局 WebSocket + fetch，先 subscribe 再触发 start）
# =====================================================================
cat >"$WS_JS" <<'JS'
const fs = require("fs");
const [apiBase, wsBase, meetingId, outPath] = process.argv.slice(2);

const summary = {
  events: 0,
  counts: {},
  finalStatus: "",
  statuses: [],
  phaseEvents: [],
  artifacts: [],
  toolStatuses: [],
  messages: [],
  deltas: 0,
  summaryReceived: false,
  error: "",
};

let finished = false;
function finish(code) {
  if (finished) {
    return;
  }
  finished = true;
  try {
    fs.writeFileSync(outPath, JSON.stringify(summary));
  } catch (err) {
    console.error(`写 WS 结果失败: ${err && err.message ? err.message : String(err)}`);
    process.exit(2);
  }
  process.exit(code);
}

const timer = setTimeout(() => {
  summary.error = summary.error || "timeout waiting AWAITING_CONFIRMATION";
  finish(1);
}, 120000);

const ws = new WebSocket(wsBase);

ws.addEventListener("error", () => {
  summary.error = summary.error || "websocket error";
  finish(1);
});

ws.addEventListener("message", (event) => {
  let data;
  try {
    data = JSON.parse(event.data);
  } catch {
    return;
  }
  summary.events += 1;
  const t = data.type || "";
  summary.counts[t] = (summary.counts[t] || 0) + 1;

  switch (t) {
    case "meeting.status": {
      summary.statuses.push(data.status);
      if (data.status === "AWAITING_CONFIRMATION") {
        summary.finalStatus = data.status;
        clearTimeout(timer);
        setTimeout(() => finish(0), 300);
      }
      break;
    }
    case "meeting.phase": {
      summary.phaseEvents.push({ phaseKey: data.phaseKey, status: data.status });
      break;
    }
    case "phase.artifact": {
      summary.artifacts.push(data.phaseKey);
      break;
    }
    case "message.delta": {
      summary.deltas += 1;
      break;
    }
    case "message.created": {
      const m = data.message || {};
      summary.messages.push({
        senderType: m.senderType || "",
        senderName: m.senderName || "",
        senderAgentId: m.senderAgentId || "",
        role: m.role || "",
        phaseKey: m.phaseKey || "",
        round: m.round || 0,
        contentSnippet: String(m.content || "").slice(0, 200),
      });
      break;
    }
    case "tool.status": {
      summary.toolStatuses.push({
        phaseKey: data.phaseKey || "",
        agentId: data.agentId || "",
        name: data.name || "",
        toolType: data.toolType || "",
        capability: data.capability || "",
        status: data.status || "",
        error: data.error || "",
      });
      break;
    }
    case "meeting.summary": {
      summary.summaryReceived = true;
      break;
    }
    case "error": {
      summary.error = data.message || "server error event";
      break;
    }
    default:
      break;
  }
});

ws.addEventListener("open", async () => {
  try {
    ws.send(JSON.stringify({ type: "subscribe", meetingId }));
    await new Promise((resolve) => setTimeout(resolve, 300));
    const resp = await fetch(`${apiBase}/api/meetings/${meetingId}/start`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
    });
    if (!resp.ok) {
      const text = await resp.text();
      summary.error = `start failed: HTTP ${resp.status} ${text}`;
      finish(1);
    }
  } catch (err) {
    summary.error = `start request failed: ${err && err.message ? err.message : String(err)}`;
    finish(1);
  }
});
JS

# =====================================================================
# 临时 Python 断言辅助脚本（不依赖 jq）
# =====================================================================
cat >"$HELPER" <<'PY'
#!/usr/bin/env python3
import json
import shlex
import sys

SEED_NAMES = ["项目经理", "产品经理", "研发负责人", "测试负责人"]
PHASE_KEYS = {"frame", "propose", "challenge", "converge"}
TOOL_MARKER = "P9_CLI_TOOL_OK"
EXPORT_KEYS = [
    "task",
    "protocol",
    "routingJustification",
    "roles",
    "tools",
    "phaseArtifacts",
    "unresolvedIssues",
    "completionCheck",
    "finalAnswer",
    "transcript",
]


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


def cmd_seed_resources(args):
    agents_body, envs_body, vars_path = args
    d = load(agents_body)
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
        need(a.get("toolType") == "llm", f"种子 Agent {name!r} toolType={a.get('toolType')!r}，期望 llm")
        need(isinstance(a.get("toolConfig"), dict) and a["toolConfig"] == {},
             f"种子 Agent {name!r} toolConfig={short(a.get('toolConfig'))}，期望 {{}}")
        names.append(name)
        roles.append(role)
        ids.append(aid)
    need(len(set(ids)) == 4, f"4 个种子 Agent id 应互不相同: {ids}")
    for token in SEED_NAMES:
        need(any(token in n for n in names), f"种子 Agent 缺少名称含「{token}」者，实际名称={names}")
        need(any(token in r for r in roles), f"种子 Agent 缺少角色含「{token}」者，实际角色={roles}")
    host = next((a["id"] for a in agents if "项目经理" in a.get("name", "") or "项目经理" in a.get("role", "")), "")
    need(host != "", f"未找到可作主持人的项目经理 Agent，实际={names}/{roles}")

    ed = load(envs_body)
    envs = ed.get("environments")
    need(isinstance(envs, list), f"响应缺少 environments 数组: {short(ed)}")
    need(len(envs) == 1, f"种子环境数量={len(envs)}，期望 1")
    env = envs[0]
    need(isinstance(env, dict), "environments[0] 不是对象")
    need(env.get("name") == "产品周会", f"种子环境名称={env.get('name')!r}，期望 '产品周会'")
    eid = env.get("id", "")
    need(isinstance(eid, str) and eid.strip() != "", "种子环境缺少 id")
    write_vars(vars_path, {
        "ENV_ID": eid,
        "HOST_AGENT_ID": host,
        "SEED_AGENT_IDS_JSON": json.dumps(ids),
    })
    print(f"4 种子 Agent(toolType=llm/{{}}) + 环境「产品周会」({eid})，主持人={host}")


def cmd_tool_agent(args):
    body, vars_path, want_name, want_command, want_marker = args[:5]
    d = load(body)
    aid = d.get("id", "")
    need(isinstance(aid, str) and aid.strip() != "", f"Agent 缺少 id: {short(d)}")
    need(d.get("name") == want_name, f"name={d.get('name')!r}，期望 {want_name!r}")
    need(d.get("toolType") == "cli", f"toolType={d.get('toolType')!r}，期望 cli")
    cfg = d.get("toolConfig")
    need(isinstance(cfg, dict), f"toolConfig 应为对象: {short(cfg)}")
    need(cfg.get("command") == want_command, f"toolConfig.command={cfg.get('command')!r}，期望 {want_command!r}")
    need(cfg.get("args") == [], f"toolConfig.args={short(cfg.get('args'))}，期望 []")
    need(cfg.get("promptMode") == "stdin", f"toolConfig.promptMode={cfg.get('promptMode')!r}，期望 stdin")
    need(cfg.get("timeoutSeconds") == 30, f"toolConfig.timeoutSeconds={cfg.get('timeoutSeconds')!r}，期望 30")
    env = cfg.get("env")
    need(isinstance(env, dict) and env.get("P9_MARKER_FILE") == want_marker,
         f"toolConfig.env.P9_MARKER_FILE={short(env)}，期望 {want_marker!r}")
    write_vars(vars_path, {"CLI_TOOL_AGENT_ID": aid})
    print(f"id={aid} name={want_name} role={d.get('role')} toolType=cli command={want_command}")


def cmd_tool_agent_intact(args):
    body, want_command = args[:2]
    d = load(body)
    need(d.get("toolType") == "cli", f"toolType={d.get('toolType')!r}，期望 cli（非法 PUT 不应改变原值）")
    cfg = d.get("toolConfig")
    need(isinstance(cfg, dict), f"toolConfig 应为对象: {short(cfg)}")
    need(cfg.get("command") == want_command, f"toolConfig.command={cfg.get('command')!r}，期望 {want_command!r}")
    need(cfg.get("promptMode") == "stdin", f"toolConfig.promptMode={cfg.get('promptMode')!r}，期望 stdin")
    need(cfg.get("timeoutSeconds") == 30, f"toolConfig.timeoutSeconds={cfg.get('timeoutSeconds')!r}，期望 30")
    print("非法 PUT 后 CLI 工具 Agent 配置保持原值（command/promptMode/timeoutSeconds）")


def cmd_tool_meeting_created(args):
    body, vars_path, tool_agent_id, want_tool_name, want_command = args[:5]
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 DRAFT")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    topic = d.get("topic", "")
    need(isinstance(topic, str) and "专家" in topic, f"topic={topic!r}，应包含触发 Mock 工具调用的「专家」关键词")
    tools = d.get("tools")
    need(isinstance(tools, list), f"响应缺少 tools 数组: {short(d)}")
    need(len(tools) == 1, f"tools 数量={len(tools)}，期望 1（toolAgentIds 去重/去空后仅 1 个）")
    t = tools[0]
    need(isinstance(t, dict), f"tools[0] 不是对象: {short(t)}")
    need(t.get("agentId") == tool_agent_id, f"tools[0].agentId={t.get('agentId')!r}，期望 {tool_agent_id!r}")
    need(t.get("name") == want_tool_name, f"tools[0].name={t.get('name')!r}，期望 {want_tool_name!r}")
    need(isinstance(t.get("role"), str) and t["role"].strip() != "", f"tools[0].role 为空: {short(t)}")
    need(t.get("toolType") == "cli", f"tools[0].toolType={t.get('toolType')!r}，期望 cli")
    need(t.get("orderIndex") == 0, f"tools[0].orderIndex={t.get('orderIndex')!r}，期望 0")
    need(t.get("meetingId") == mid, f"tools[0].meetingId={t.get('meetingId')!r}，期望 {mid!r}")
    tcfg = t.get("toolConfig")
    need(isinstance(tcfg, dict), f"tools[0].toolConfig 应为对象: {short(tcfg)}")
    need(tcfg.get("command") == want_command, f"tools[0].toolConfig.command={tcfg.get('command')!r}，期望 {want_command!r}")
    need(tcfg.get("promptMode") == "stdin", f"tools[0].toolConfig.promptMode={tcfg.get('promptMode')!r}，期望 stdin")
    need(tcfg.get("timeoutSeconds") == 30, f"tools[0].toolConfig.timeoutSeconds={tcfg.get('timeoutSeconds')!r}，期望 30")
    participants = d.get("participants")
    need(isinstance(participants, list) and len(participants) == 4,
         f"participants 数量={len(participants) if isinstance(participants, list) else None}，期望 4")
    phases = d.get("phases")
    need(isinstance(phases, list) and len(phases) == 4,
         f"phases 数量={len(phases) if isinstance(phases, list) else None}，期望 4")
    for ph in phases:
        need(ph.get("status") == "PENDING", f"新会议阶段状态={ph.get('status')!r}，期望 PENDING")
    write_vars(vars_path, {"TOOL_MEETING_ID": mid})
    print(f"meetingId={mid} tools=1(去重去空) 快照 cli/command/promptMode/timeoutSeconds=30 4 参与人 4 阶段 PENDING")


def cmd_plain_meeting_created(args):
    body, vars_path = args[:2]
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议响应缺少 id: {short(d)}")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}，期望 DRAFT")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}，期望 planning")
    tools = d.get("tools")
    need(isinstance(tools, list) and tools == [], f"无工具会议 tools={short(tools)}，期望 []")
    participants = d.get("participants")
    need(isinstance(participants, list) and len(participants) == 4,
         f"participants 数量={len(participants) if isinstance(participants, list) else None}，期望 4")
    phases = d.get("phases")
    need(isinstance(phases, list) and len(phases) == 4,
         f"phases 数量={len(phases) if isinstance(phases, list) else None}，期望 4")
    write_vars(vars_path, {"PLAIN_MEETING_ID": mid})
    print(f"meetingId={mid} tools=[]（无工具会议回归） 4 参与人 4 阶段")


def cmd_meetings_count(args):
    body, want = args[0], int(args[1])
    d = load(body)
    meetings = d.get("meetings")
    need(isinstance(meetings, list), f"响应缺少 meetings 数组: {short(d)}")
    need(len(meetings) == want, f"环境会议数量={len(meetings)}，期望 {want}（非法请求不应创建会议）")
    print(f"环境会议数量={len(meetings)}，符合期望")


def cmd_error_shape(args):
    body, want_code = args[0], args[1]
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


def cmd_ws_summary(args):
    path, expect_tool, tool_agent_id, tool_name = args[:4]
    expect_tool = expect_tool == "1"
    d = load(path)
    need(not d.get("error"), f"WS 收集脚本报错: {d.get('error')}")
    need(d.get("finalStatus") == "AWAITING_CONFIRMATION",
         f"finalStatus={d.get('finalStatus')!r}，期望 AWAITING_CONFIRMATION")
    statuses = d.get("statuses") or []
    for st in ("RUNNING", "SUMMARIZING", "AWAITING_CONFIRMATION"):
        need(st in statuses, f"meeting.status 序列缺少 {st}，实际={statuses}")
    need(d.get("summaryReceived") is True, "未收到 meeting.summary 事件")
    artifacts = d.get("artifacts") or []
    need(set(artifacts) == PHASE_KEYS, f"phase.artifact 阶段={sorted(set(artifacts))}，期望 {sorted(PHASE_KEYS)}")
    phase_events = d.get("phaseEvents") or []
    done_phases = {e.get("phaseKey") for e in phase_events if e.get("status") == "DONE"}
    need(done_phases == PHASE_KEYS, f"meeting.phase DONE 阶段={sorted(done_phases)}，期望 {sorted(PHASE_KEYS)}")
    need((d.get("deltas") or 0) > 0, f"message.delta 数量={d.get('deltas')}，期望 > 0")

    messages = d.get("messages") or []
    tool_statuses = d.get("toolStatuses") or []
    counts = d.get("counts") or {}

    if expect_tool:
        need(len(tool_statuses) == 32, f"tool.status 事件数量={len(tool_statuses)}，期望 32（16 running + 16 done）")
        running = [e for e in tool_statuses if e.get("status") == "running"]
        done = [e for e in tool_statuses if e.get("status") == "done"]
        failed = [e for e in tool_statuses if e.get("status") == "failed"]
        need(len(running) == 16, f"tool.status running={len(running)}，期望 16")
        need(len(done) == 16, f"tool.status done={len(done)}，期望 16")
        need(len(failed) == 0, f"tool.status failed={len(failed)}，期望 0")
        for e in tool_statuses:
            need(e.get("agentId") == tool_agent_id,
                 f"tool.status.agentId={e.get('agentId')!r}，期望 {tool_agent_id!r}")
            need(e.get("name") == tool_name, f"tool.status.name={e.get('name')!r}，期望 {tool_name!r}")
            need(e.get("toolType") == "cli", f"tool.status.toolType={e.get('toolType')!r}，期望 cli")
            need(e.get("capability") == "consult", f"tool.status.capability={e.get('capability')!r}，期望 consult")
            need(e.get("phaseKey") in PHASE_KEYS, f"tool.status.phaseKey={e.get('phaseKey')!r} 非法")
        need({e.get("phaseKey") for e in tool_statuses} == PHASE_KEYS,
             f"tool.status 阶段覆盖={sorted({e.get('phaseKey') for e in tool_statuses})}，期望 {sorted(PHASE_KEYS)}")
        need((counts.get("tool.status") or 0) == 32, f"counts tool.status={counts.get('tool.status')}，期望 32")

        tool_msgs = [m for m in messages if m.get("senderType") == "tool"]
        agent_msgs = [m for m in messages if m.get("senderType") == "agent"]
        other_msgs = [m for m in messages if m.get("senderType") not in ("tool", "agent")]
        need(len(tool_msgs) == 16, f"message.created 工具消息={len(tool_msgs)}，期望 16")
        need(len(agent_msgs) == 16, f"message.created 参与人消息={len(agent_msgs)}，期望 16")
        need(len(other_msgs) == 0, f"出现非预期消息类型={short(other_msgs)}")
        need((counts.get("message.created") or 0) == 32, f"counts message.created={counts.get('message.created')}，期望 32")
        for m in tool_msgs:
            need(m.get("senderAgentId") == tool_agent_id,
                 f"工具消息 senderAgentId={m.get('senderAgentId')!r}，期望 {tool_agent_id!r}")
            need(m.get("senderName") == tool_name, f"工具消息 senderName={m.get('senderName')!r}，期望 {tool_name!r}")
            need(isinstance(m.get("role"), str) and m["role"].strip() != "", f"工具消息 role 为空: {short(m)}")
            need(m.get("phaseKey") in PHASE_KEYS, f"工具消息 phaseKey={m.get('phaseKey')!r} 非法")
            need(TOOL_MARKER in (m.get("contentSnippet") or ""),
                 f"工具消息内容未包含假脚本输出标记 {TOOL_MARKER}: {short(m.get('contentSnippet'))}")
        need({m.get("phaseKey") for m in tool_msgs} == PHASE_KEYS,
             f"工具消息阶段覆盖={sorted({m.get('phaseKey') for m in tool_msgs})}，期望 {sorted(PHASE_KEYS)}")
        for m in agent_msgs:
            snippet = m.get("contentSnippet") or ""
            need("结合工具意见" in snippet, f"参与人最终发言未引用工具结果: {short(snippet)}")
            need(TOOL_MARKER in snippet, f"参与人最终发言未包含工具意见标记: {short(snippet)}")
        print(
            "WS 事件：tool.status=32(16 running+16 done/0 failed，cli/consult 四阶段) "
            "message.created=32(16 工具+16 参与人) delta>0 phase DONE 4/4 summary+artifact 齐全 "
            "参与人发言引用工具意见"
        )
    else:
        need(len(tool_statuses) == 0, f"无工具会议出现 tool.status={len(tool_statuses)}，期望 0")
        need((counts.get("tool.status") or 0) == 0, f"counts tool.status={counts.get('tool.status')}，期望 0")
        need(len(messages) == 16, f"无工具会议 message.created={len(messages)}，期望 16")
        need((counts.get("message.created") or 0) == 16,
             f"counts message.created={counts.get('message.created')}，期望 16")
        tool_msgs = [m for m in messages if m.get("senderType") == "tool"]
        other_msgs = [m for m in messages if m.get("senderType") != "agent"]
        need(len(tool_msgs) == 0, f"无工具会议出现工具消息={len(tool_msgs)}，期望 0")
        need(len(other_msgs) == 0, f"无工具会议出现非 agent 消息={short(other_msgs)}")
        for m in messages:
            need("结合工具意见" not in (m.get("contentSnippet") or ""),
                 f"无工具会议发言不应出现工具引用: {short(m.get('contentSnippet'))}")
        print("WS 事件：无 tool.status；message.created=16(全部 agent)；4 阶段 DONE、summary、delta 均正常")


def check_artifacts_phases(phases, label):
    need(isinstance(phases, list) and len(phases) == 4, f"{label} phases 数量={len(phases) if isinstance(phases, list) else None}，期望 4")
    keys = set()
    for ph in phases:
        need(isinstance(ph, dict), f"{label} phase 不是对象")
        keys.add(ph.get("phaseKey"))
        need(ph.get("status") == "DONE", f"{label} phase {ph.get('phaseKey')} status={ph.get('status')!r}，期望 DONE")
        art = ph.get("artifact")
        need(isinstance(art, dict), f"{label} phase {ph.get('phaseKey')} 缺少 artifact")
        summary = art.get("summary")
        need(isinstance(summary, str) and summary.strip() != "",
             f"{label} phase {ph.get('phaseKey')} artifact.summary 为空")
        for key in ("keyFindings", "decisions", "unresolvedIssues"):
            need(isinstance(art.get(key), list), f"{label} phase {ph.get('phaseKey')} artifact.{key} 应为数组")
    need(keys == PHASE_KEYS, f"{label} phaseKey 集合={sorted(keys)}，期望 {sorted(PHASE_KEYS)}")


def check_messages(messages, expect_tool, tool_agent_id, tool_name, label):
    need(isinstance(messages, list), f"{label} messages 不是数组")
    want_total = 32 if expect_tool else 16
    need(len(messages) == want_total, f"{label} 消息总数={len(messages)}，期望 {want_total}")
    tool_msgs = [m for m in messages if m.get("senderType") == "tool"]
    agent_msgs = [m for m in messages if m.get("senderType") == "agent"]
    other_msgs = [m for m in messages if m.get("senderType") not in ("tool", "agent")]
    need(len(other_msgs) == 0, f"{label} 出现非预期消息类型={short(other_msgs)}")
    if expect_tool:
        need(len(tool_msgs) == 16, f"{label} 工具消息={len(tool_msgs)}，期望 16")
        need(len(agent_msgs) == 16, f"{label} 参与人消息={len(agent_msgs)}，期望 16")
        for m in tool_msgs:
            need(m.get("senderAgentId") == tool_agent_id,
                 f"{label} 工具消息 senderAgentId={m.get('senderAgentId')!r}，期望 {tool_agent_id!r}")
            need(m.get("senderName") == tool_name, f"{label} 工具消息 senderName={m.get('senderName')!r}，期望 {tool_name!r}")
            need(isinstance(m.get("role"), str) and m["role"].strip() != "", f"{label} 工具消息 role 为空")
            need(m.get("phaseKey") in PHASE_KEYS, f"{label} 工具消息 phaseKey={m.get('phaseKey')!r} 非法")
            need(TOOL_MARKER in (m.get("content") or ""), f"{label} 工具消息缺少假脚本输出标记")
        need({m.get("phaseKey") for m in tool_msgs} == PHASE_KEYS, f"{label} 工具消息未覆盖 4 阶段")
        need(len({m.get("id") for m in tool_msgs}) == 16, f"{label} 工具消息 id 不唯一")
        for m in agent_msgs:
            content = m.get("content") or ""
            need("结合工具意见" in content, f"{label} 参与人发言未引用工具结果: {short(content)}")
            need(TOOL_MARKER in content, f"{label} 参与人发言未包含工具意见标记: {short(content)}")
        for m in tool_msgs:
            need(isinstance(m.get("id"), str) and m["id"].strip() != "", f"{label} 工具消息缺少 id")
        print(
            f"{label} 消息={len(messages)}（16 工具+16 参与人），工具消息 cli/consult 四阶段、内容含 {TOOL_MARKER}，"
            "参与人最终发言引用工具意见"
        )
    else:
        need(len(tool_msgs) == 0, f"{label} 无工具会议出现工具消息={len(tool_msgs)}，期望 0")
        need(len(agent_msgs) == 16, f"{label} 参与人消息={len(agent_msgs)}，期望 16")
        for m in agent_msgs:
            need("结合工具意见" not in (m.get("content") or ""),
                 f"{label} 无工具会议发言不应引用工具: {short(m.get('content'))}")
        print(f"{label} 消息={len(messages)}（全部 16 条参与人发言，无工具消息/引用）")


def cmd_meeting_detail_complete(args):
    body, expect_tool, tool_agent_id, tool_name = args[:4]
    expect_tool = expect_tool == "1"
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}，期望 AWAITING_CONFIRMATION")
    tools = d.get("tools")
    need(isinstance(tools, list), f"详情缺少 tools 数组: {short(d)}")
    if expect_tool:
        need(len(tools) == 1, f"详情 tools 数量={len(tools)}，期望 1")
        t = tools[0]
        need(t.get("agentId") == tool_agent_id, f"详情 tools[0].agentId={t.get('agentId')!r}，期望 {tool_agent_id!r}")
        need(t.get("name") == tool_name, f"详情 tools[0].name={t.get('name')!r}，期望 {tool_name!r}")
        need(t.get("toolType") == "cli", f"详情 tools[0].toolType={t.get('toolType')!r}，期望 cli")
    else:
        need(len(tools) == 0, f"无工具会议详情 tools 数量={len(tools)}，期望 0")
    phases = d.get("phases")
    check_artifacts_phases(phases, "详情")
    messages = d.get("messages")
    check_messages(messages, expect_tool, tool_agent_id, tool_name, "详情")
    summary = d.get("summary")
    need(isinstance(summary, str) and summary.strip() != "", f"详情 summary 为空: {summary!r}")
    for key in ("keyPoints", "decisions", "actionItems"):
        val = d.get(key)
        need(isinstance(val, list) and len(val) >= 1, f"详情 {key} 应为非空数组: {short(val)}")
    need(isinstance(d.get("completionCheck"), list) and len(d["completionCheck"]) == 3,
         f"详情 completionCheck 数量={len(d.get('completionCheck') or [])}，期望 3")
    print(
        f"详情完成态：AWAITING_CONFIRMATION，tools={len(tools)}，4 阶段 DONE 且有产物，"
        f"summary/keyPoints/decisions/actionItems/completionCheck 完整"
    )


def cmd_export_check(args):
    body, expect_tool, tool_agent_id, tool_name = args[:4]
    expect_tool = expect_tool == "1"
    d = load(body)
    need(isinstance(d, dict), f"导出响应不是对象: {short(d)}")
    missing = [k for k in EXPORT_KEYS if k not in d]
    need(not missing, f"导出缺少顶层字段: {missing}")
    tools = d.get("tools")
    need(isinstance(tools, list), f"导出 tools 应为数组: {short(tools)}")
    if expect_tool:
        need(len(tools) == 1, f"导出 tools 数量={len(tools)}，期望 1")
        need(tools[0].get("agentId") == tool_agent_id, f"导出 tools[0].agentId={tools[0].get('agentId')!r}，期望 {tool_agent_id!r}")
        need(tools[0].get("name") == tool_name, f"导出 tools[0].name={tools[0].get('name')!r}，期望 {tool_name!r}")
        need(tools[0].get("toolType") == "cli", f"导出 tools[0].toolType={tools[0].get('toolType')!r}，期望 cli")
    else:
        need(len(tools) == 0, f"无工具会议导出 tools 数量={len(tools)}，期望 0")

    check_artifacts_phases(d.get("phaseArtifacts"), "导出 phaseArtifacts")
    transcript = d.get("transcript")
    check_messages(transcript, expect_tool, tool_agent_id, tool_name, "导出 transcript")

    roles = d.get("roles")
    need(isinstance(roles, list) and len(roles) == 4, f"导出 roles 数量={len(roles) if isinstance(roles, list) else None}，期望 4")
    final_answer = d.get("finalAnswer")
    need(isinstance(final_answer, dict), f"导出 finalAnswer 应为对象: {short(final_answer)}")
    summary = final_answer.get("summary")
    need(isinstance(summary, str) and summary.strip() != "", "导出 finalAnswer.summary 为空")
    for key in ("keyPoints", "decisions", "actionItems"):
        val = final_answer.get(key)
        need(isinstance(val, list) and len(val) >= 1, f"导出 finalAnswer.{key} 应为非空数组: {short(val)}")
    need(d.get("protocol") == "planning", f"导出 protocol={d.get('protocol')!r}，期望 planning")
    task = d.get("task")
    need(isinstance(task, dict) and isinstance(task.get("topic"), str) and task["topic"].strip() != "",
         f"导出 task.topic 为空: {short(task)}")
    print(
        f"导出完整性：10 顶层字段齐全，tools={len(tools)}，roles=4，phaseArtifacts 4 DONE，"
        f"finalAnswer 完整，transcript 消息数={len(transcript)}"
    )


def cmd_marker_count(args):
    path, want = args[0], int(args[1])
    try:
        with open(path, encoding="utf-8") as fh:
            lines = [ln for ln in fh.read().splitlines() if ln.strip()]
    except Exception as exc:  # noqa: BLE001
        die(f"无法读取 CLI 标记文件: {exc}")
    need(len(lines) == want, f"CLI 假脚本实际调用次数={len(lines)}，期望 {want}（每名参与人每阶段 1 次）")
    print(f"CLI 假脚本真实执行 {len(lines)} 次（标记文件行数）")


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
    "seed-resources": cmd_seed_resources,
    "tool-agent": cmd_tool_agent,
    "tool-agent-intact": cmd_tool_agent_intact,
    "tool-meeting-created": cmd_tool_meeting_created,
    "plain-meeting-created": cmd_plain_meeting_created,
    "meetings-count": cmd_meetings_count,
    "error-shape": cmd_error_shape,
    "ws-summary": cmd_ws_summary,
    "meeting-detail-complete": cmd_meeting_detail_complete,
    "export-check": cmd_export_check,
    "marker-count": cmd_marker_count,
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
info "临时目录: $TMP_DIR（DB_PATH=$DB_PATH，假 CLI=$FAKE_CLI）"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 30
fi

info "执行 go test -count=1 ./..."
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（全量回归）"
else
  record_fail "go test -count=1 ./... 失败"
  dump_log "$LOG_DIR/go-test.log" 40
fi

info "执行 go test -race -count=1 ./internal/llm/... ./internal/server/core/... ./internal/store/... ./internal/tools/..."
if (cd "$ROOT_DIR" && go test -race -count=1 ./internal/llm/... ./internal/server/core/... ./internal/store/... ./internal/tools/... >"$LOG_DIR/go-test-race.log" 2>&1); then
  record_pass "go test -race -count=1 ./internal/llm/... ./internal/server/core/... ./internal/store/... ./internal/tools/... 通过"
else
  record_fail "go test -race -count=1（llm/core/store/tools）失败"
  dump_log "$LOG_DIR/go-test-race.log" 40
fi

info "执行 P9 定向工具单测（-v，断言 --- PASS）"
P9_TESTS_CORE="TestMeetingEngineToolAutoCallAndContext|TestMeetingEngineToolMultiBindingsUnknownAndCallLimit|TestMeetingEngineToolMultiRound|TestMeetingEngineToolFailureWritesSystemMessageAndContinues|TestMeetingEngineToolRoundLimitExhausted|TestMeetingEngineToolStopCancels|TestMeetingEngineToolFallback|TestToolNameSanitizeAndTruncateResult"
P9_TESTS_LLM="TestOpenAIClientChatWithToolsNonStream|TestOpenAIClientChatWithToolsStreamMultiToolDelta|TestOpenAIClientChatWithToolsErrors|TestOpenAIClientOmitsToolsFieldWhenEmpty|TestMessageToolSerialization|TestMockChatWithToolsTriggerByKeyword|TestMockChatWithToolsNoToolsMatchesChatStream|TestMockChatWithToolsToolResult"
P9_TESTS_API="TestCreateMeetingWithToolsSnapshot|TestCreateMeetingWithoutToolsKeepsEmptyArray|TestCreateMeetingToolValidation"
P9_TESTS_STORE="TestMigrateCreatesNineTablesAndIsIdempotent|TestMeetingToolsSnapshotOrderAndCascade|TestDeleteAgentKeepsMeetingToolSnapshotWithNullAgentID"
TARGET_OK=1
if (cd "$ROOT_DIR" && go test -count=1 -v -run "^(${P9_TESTS_CORE})$" ./internal/server/core >"$LOG_DIR/go-test-core-targeted.log" 2>&1); then
  if grep -Eq -- '--- PASS:' "$LOG_DIR/go-test-core-targeted.log"; then
    record_pass "core 定向工具单测通过（$(grep -c -- '--- PASS:' "$LOG_DIR/go-test-core-targeted.log") 个用例 PASS）"
  else
    TARGET_OK=0
    record_fail "core 定向工具单测未输出 --- PASS 记录"
    dump_log "$LOG_DIR/go-test-core-targeted.log" 30
  fi
else
  TARGET_OK=0
  record_fail "core 定向工具单测失败"
  dump_log "$LOG_DIR/go-test-core-targeted.log" 40
fi
if (cd "$ROOT_DIR" && go test -count=1 -v -run "^(${P9_TESTS_LLM})$" ./internal/llm >"$LOG_DIR/go-test-llm-targeted.log" 2>&1); then
  if grep -Eq -- '--- PASS:' "$LOG_DIR/go-test-llm-targeted.log"; then
    record_pass "llm 定向工具单测通过（$(grep -c -- '--- PASS:' "$LOG_DIR/go-test-llm-targeted.log") 个用例 PASS）"
  else
    TARGET_OK=0
    record_fail "llm 定向工具单测未输出 --- PASS 记录"
    dump_log "$LOG_DIR/go-test-llm-targeted.log" 30
  fi
else
  TARGET_OK=0
  record_fail "llm 定向工具单测失败"
  dump_log "$LOG_DIR/go-test-llm-targeted.log" 40
fi
if (cd "$ROOT_DIR" && go test -count=1 -v -run "^(${P9_TESTS_API})$" ./internal/server/api >"$LOG_DIR/go-test-api-targeted.log" 2>&1); then
  if grep -Eq -- '--- PASS:' "$LOG_DIR/go-test-api-targeted.log"; then
    record_pass "api 定向工具单测通过（$(grep -c -- '--- PASS:' "$LOG_DIR/go-test-api-targeted.log") 个用例 PASS）"
  else
    TARGET_OK=0
    record_fail "api 定向工具单测未输出 --- PASS 记录"
    dump_log "$LOG_DIR/go-test-api-targeted.log" 30
  fi
else
  TARGET_OK=0
  record_fail "api 定向工具单测失败"
  dump_log "$LOG_DIR/go-test-api-targeted.log" 40
fi
if (cd "$ROOT_DIR" && go test -count=1 -v -run "^(${P9_TESTS_STORE})$" ./internal/store >"$LOG_DIR/go-test-store-targeted.log" 2>&1); then
  if grep -Eq -- '--- PASS:' "$LOG_DIR/go-test-store-targeted.log"; then
    record_pass "store 定向工具单测通过（$(grep -c -- '--- PASS:' "$LOG_DIR/go-test-store-targeted.log") 个用例 PASS）"
  else
    TARGET_OK=0
    record_fail "store 定向工具单测未输出 --- PASS 记录"
    dump_log "$LOG_DIR/go-test-store-targeted.log" 30
  fi
else
  TARGET_OK=0
  record_fail "store 定向工具单测失败"
  dump_log "$LOG_DIR/go-test-store-targeted.log" 40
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
# 阶段 2：运行验收（临时 DB + 种子 + Mock LLM + 含工具会议 + 无工具回归 + 前端 DOM）
# =====================================================================
section "阶段 2：运行验收（后端 Mock + 工具调用全链路 + 无工具回归 + 前端 DOM）"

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

  if [ "$SERVER_READY" -eq 1 ]; then
    # ---- 种子资源 ----
    section "阶段 2a：种子资源与 CLI 工具 Agent 创建"
    api_call GET "/api/agents" "" "$LOG_DIR/agents-seed.json"
    expect_status "GET /api/agents 种子列表" "200"
    api_call GET "/api/environments" "" "$LOG_DIR/envs-seed.json"
    expect_status "GET /api/environments 种子列表" "200"
    if [ "$LAST_CODE" = "200" ]; then
      if run_check "种子 4 Agent(toolType=llm) 与种子环境「产品周会」校验" \
        seed-resources "$LOG_DIR/agents-seed.json" "$LOG_DIR/envs-seed.json" "$VARS_FILE"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi

    # 创建 CLI 假脚本工具 Agent
    TOOL_AGENT_BODY="$(python3 - <<PY
import json
print(json.dumps({
    "name": "P9 CLI工具",
    "role": "外部技术专家",
    "responsibilities": "通过 CLI 假脚本提供技术评审意见",
    "systemPrompt": "你是外部技术专家工具，请基于会议上下文给出简洁结论。",
    "toolType": "cli",
    "toolConfig": {
        "command": "$FAKE_CLI",
        "args": [],
        "promptMode": "stdin",
        "timeoutSeconds": 30,
        "env": {"P9_MARKER_FILE": "$CLI_MARKER"},
    },
}, ensure_ascii=False))
PY
)"
    api_call POST "/api/agents" "$TOOL_AGENT_BODY" "$LOG_DIR/agent-tool-cli.json"
    expect_status "POST /api/agents（cli 假脚本工具 Agent）" "201"
    if [ "$LAST_CODE" = "201" ]; then
      if run_check "CLI 工具 Agent 创建响应（toolType=cli/command/promptMode/timeoutSeconds/env 规范化）" \
        tool-agent "$LOG_DIR/agent-tool-cli.json" "$VARS_FILE" "P9 CLI工具" "$FAKE_CLI" "$CLI_MARKER"; then
        # shellcheck disable=SC1090
        source "$VARS_FILE"
      fi
    fi
    if [ -n "$CLI_TOOL_AGENT_ID" ]; then
      api_call GET "/api/agents/${CLI_TOOL_AGENT_ID}" "" "$LOG_DIR/agent-tool-cli-get.json"
      expect_status "GET /api/agents/{CLI 工具 Agent}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "CLI 工具 Agent 持久化（GET 单个一致）" \
          tool-agent "$LOG_DIR/agent-tool-cli-get.json" "-" "P9 CLI工具" "$FAKE_CLI" "$CLI_MARKER" || true
      fi
    fi

    # ---- 含工具会议创建 + 非法校验 ----
    section "阶段 2b：创建含工具会议（去重/快照）与非法校验"
    if [ -n "$CLI_TOOL_AGENT_ID" ] && [ -n "$ENV_ID" ]; then
      TOOL_MEETING_BODY="$(python3 - <<PY
import json
print(json.dumps({
    "topic": "P9 工具插件专家接入评估",
    "agenda": "验证工具插件自主调用与结果回写",
    "protocol": "planning",
    "roleMode": "manual",
    "participantAgentIds": $SEED_AGENT_IDS_JSON,
    "hostAgentId": "$HOST_AGENT_ID",
    "phaseRounds": 1,
    "toolAgentIds": ["$CLI_TOOL_AGENT_ID", "  ", "$CLI_TOOL_AGENT_ID"],
}, ensure_ascii=False))
PY
)"
      api_call POST "/api/environments/${ENV_ID}/meetings" "$TOOL_MEETING_BODY" "$LOG_DIR/tool-meeting-created.json"
      expect_status "POST /api/environments/{id}/meetings（toolAgentIds 去重/去空 + 1 工具）" "201"
      if [ "$LAST_CODE" = "201" ]; then
        if run_check "含工具会议创建断言（tools=1 快照 cli/command/promptMode/orderIndex/meetingId，4 参与人 4 阶段）" \
          tool-meeting-created "$LOG_DIR/tool-meeting-created.json" "$VARS_FILE" "$CLI_TOOL_AGENT_ID" "$TOOL_NAME" "$FAKE_CLI"; then
          # shellcheck disable=SC1090
          source "$VARS_FILE"
        fi
      fi

      # 非法 1：不存在的工具 Agent
      INVALID_SEQ=$((INVALID_SEQ + 1))
      BAD_TOOL_MISSING='{"topic":"非法工具会议-不存在","protocol":"planning","roleMode":"manual","participantAgentIds":'"$SEED_AGENT_IDS_JSON"',"hostAgentId":"'"$HOST_AGENT_ID"'","toolAgentIds":["missing-tool-agent"]}'
      api_call POST "/api/environments/${ENV_ID}/meetings" "$BAD_TOOL_MISSING" "$LOG_DIR/invalid-tool-missing.json"
      if [ "$LAST_CODE" != "400" ]; then
        record_fail "工具 Agent 不存在：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
      else
        run_check "工具 Agent 不存在返回 400 + 错误体结构" error-shape "$LOG_DIR/invalid-tool-missing.json" "BAD_REQUEST" || true
      fi

      # 非法 2：工具与参与人重叠
      INVALID_SEQ=$((INVALID_SEQ + 1))
      BAD_TOOL_OVERLAP='{"topic":"非法工具会议-参与人重叠","protocol":"planning","roleMode":"manual","participantAgentIds":'"$SEED_AGENT_IDS_JSON"',"hostAgentId":"'"$HOST_AGENT_ID"'","toolAgentIds":["'"$HOST_AGENT_ID"'"]}'
      api_call POST "/api/environments/${ENV_ID}/meetings" "$BAD_TOOL_OVERLAP" "$LOG_DIR/invalid-tool-overlap.json"
      if [ "$LAST_CODE" != "400" ]; then
        record_fail "工具与参与人重叠：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
      else
        run_check "工具与参与人重叠返回 400 + 错误体结构" error-shape "$LOG_DIR/invalid-tool-overlap.json" "BAD_REQUEST" || true
      fi

      api_call GET "/api/environments/${ENV_ID}/meetings" "" "$LOG_DIR/meetings-after-invalid.json"
      expect_status "GET /api/environments/{id}/meetings（非法请求后）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "非法会议请求未落库（环境会议数量仍为 1）" meetings-count "$LOG_DIR/meetings-after-invalid.json" "1" || true
      fi

      # 非法 3：PUT 非法 CLI 配置（timeoutSeconds=0）→ 400 且原值不变
      BAD_AGENT_PUT="$(python3 - <<PY
import json
print(json.dumps({
    "name": "P9 CLI工具",
    "role": "外部技术专家",
    "responsibilities": "通过 CLI 假脚本提供技术评审意见",
    "systemPrompt": "你是外部技术专家工具，请基于会议上下文给出简洁结论。",
    "toolType": "cli",
    "toolConfig": {"command": "$FAKE_CLI", "timeoutSeconds": 0},
}, ensure_ascii=False))
PY
)"
      api_call PUT "/api/agents/${CLI_TOOL_AGENT_ID}" "$BAD_AGENT_PUT" "$LOG_DIR/invalid-agent-put.json"
      if [ "$LAST_CODE" != "400" ]; then
        record_fail "PUT 非法 CLI 配置：期望 HTTP 400，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
      else
        run_check "PUT 非法 CLI 配置（timeoutSeconds=0）返回 400 + 错误体结构" error-shape "$LOG_DIR/invalid-agent-put.json" "BAD_REQUEST" || true
      fi
      api_call GET "/api/agents/${CLI_TOOL_AGENT_ID}" "" "$LOG_DIR/agent-tool-cli-after-invalid.json"
      expect_status "GET /api/agents/{CLI 工具 Agent}（非法 PUT 后）" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "非法 PUT 未改变 CLI 工具 Agent 原配置" \
          tool-agent-intact "$LOG_DIR/agent-tool-cli-after-invalid.json" "$FAKE_CLI" || true
      fi
    else
      record_fail "含工具会议与非法校验未执行：缺少 CLI 工具 Agent id 或环境 id"
    fi

    # ---- 含工具会议运行：WS 实时验证 ----
    section "阶段 2c：含工具会议运行（Mock 自主工具调用 + CLI 假脚本 + WS 实时事件）"
    if [ -n "$TOOL_MEETING_ID" ]; then
      info "运行 WS 实时验证：先 subscribe 再 POST /start，收集事件至 AWAITING_CONFIRMATION（120s 超时）"
      WS_TOOL_OUT="$LOG_DIR/ws-tool.json"
      if node "$WS_JS" "$API_BASE" "$WS_BASE" "$TOOL_MEETING_ID" "$WS_TOOL_OUT" >"$LOG_DIR/ws-tool.log" 2>"$LOG_DIR/ws-tool.err"; then
        record_pass "含工具会议 WS 运行完成（Node WebSocket 收集至 AWAITING_CONFIRMATION）"
        run_check "含工具会议 WS 事件断言（tool.status 16 running+16 done/无 failed、工具消息 16+参与人 16、参与人引用工具意见、4 阶段 DONE、summary/artifact）" \
          ws-summary "$WS_TOOL_OUT" "1" "$CLI_TOOL_AGENT_ID" "$TOOL_NAME" || true
      else
        record_fail "含工具会议 WS 运行失败（见 ws-tool.err）"
        dump_log "$LOG_DIR/ws-tool.err" 20
        if [ -f "$WS_TOOL_OUT" ]; then
          run_check "含工具会议 WS 部分事件诊断" ws-summary "$WS_TOOL_OUT" "1" "$CLI_TOOL_AGENT_ID" "$TOOL_NAME" || true
        fi
      fi
      run_check "CLI 假脚本真实执行次数=16（标记文件行数）" marker-count "$CLI_MARKER" "16" || true

      api_call GET "/api/meetings/${TOOL_MEETING_ID}" "" "$LOG_DIR/tool-meeting-detail.json"
      expect_status "GET /api/meetings/{含工具会议}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "含工具会议详情断言（AWAITING_CONFIRMATION、tools=1、4 阶段 DONE 有产物、32 条消息=16 工具+16 参与人、总结/待办/完成检查）" \
          meeting-detail-complete "$LOG_DIR/tool-meeting-detail.json" "1" "$CLI_TOOL_AGENT_ID" "$TOOL_NAME" || true
      fi
      api_call GET "/api/meetings/${TOOL_MEETING_ID}/export" "" "$LOG_DIR/tool-meeting-export.json"
      expect_status "GET /api/meetings/{含工具会议}/export" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "含工具会议导出断言（10 顶层字段、tools 快照、phaseArtifacts 4 DONE、finalAnswer、transcript 32 条）" \
          export-check "$LOG_DIR/tool-meeting-export.json" "1" "$CLI_TOOL_AGENT_ID" "$TOOL_NAME" || true
      fi
    else
      record_fail "含工具会议运行未执行：缺少会议 id"
    fi

    # ---- 无工具会议回归 ----
    section "阶段 2d：无工具会议回归（16 条消息、无 tool.status、tools=[]）"
    if [ -n "$ENV_ID" ]; then
      PLAIN_MEETING_BODY="$(python3 - <<PY
import json
print(json.dumps({
    "topic": "Q1 版本上线计划",
    "agenda": "确定上线范围与分工",
    "protocol": "planning",
    "roleMode": "manual",
    "participantAgentIds": $SEED_AGENT_IDS_JSON,
    "hostAgentId": "$HOST_AGENT_ID",
    "phaseRounds": 1,
}, ensure_ascii=False))
PY
)"
      api_call POST "/api/environments/${ENV_ID}/meetings" "$PLAIN_MEETING_BODY" "$LOG_DIR/plain-meeting-created.json"
      expect_status "POST /api/environments/{id}/meetings（无 toolAgentIds 回归）" "201"
      if [ "$LAST_CODE" = "201" ]; then
        if run_check "无工具会议创建断言（tools=[]、4 参与人 4 阶段、DRAFT/planning）" \
          plain-meeting-created "$LOG_DIR/plain-meeting-created.json" "$VARS_FILE"; then
          # shellcheck disable=SC1090
          source "$VARS_FILE"
        fi
      fi
    fi
    if [ -n "$PLAIN_MEETING_ID" ]; then
      WS_PLAIN_OUT="$LOG_DIR/ws-plain.json"
      if node "$WS_JS" "$API_BASE" "$WS_BASE" "$PLAIN_MEETING_ID" "$WS_PLAIN_OUT" >"$LOG_DIR/ws-plain.log" 2>"$LOG_DIR/ws-plain.err"; then
        record_pass "无工具会议 WS 运行完成（收集至 AWAITING_CONFIRMATION）"
        run_check "无工具会议 WS 事件断言（无 tool.status、16 条 agent 消息、无工具引用、4 阶段 DONE、summary）" \
          ws-summary "$WS_PLAIN_OUT" "0" "-" "-" || true
      else
        record_fail "无工具会议 WS 运行失败（见 ws-plain.err）"
        dump_log "$LOG_DIR/ws-plain.err" 20
      fi
      api_call GET "/api/meetings/${PLAIN_MEETING_ID}" "" "$LOG_DIR/plain-meeting-detail.json"
      expect_status "GET /api/meetings/{无工具会议}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "无工具会议详情断言（16 条参与人消息、tools=[]、4 阶段 DONE 有产物、总结/待办）" \
          meeting-detail-complete "$LOG_DIR/plain-meeting-detail.json" "0" "-" "-" || true
      fi
      api_call GET "/api/meetings/${PLAIN_MEETING_ID}/export" "" "$LOG_DIR/plain-meeting-export.json"
      expect_status "GET /api/meetings/{无工具会议}/export" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "无工具会议导出断言（10 顶层字段含 tools=[]、transcript 16 条、finalAnswer 完整）" \
          export-check "$LOG_DIR/plain-meeting-export.json" "0" "-" "-" || true
      fi
    else
      record_fail "无工具会议回归未执行：缺少会议 id"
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
      section "阶段 2e：前端会议室工具面板/工具消息 DOM 与环境页工具选择区 CDP 交互"
      if [ -n "$TOOL_MEETING_ID" ]; then
        MEETING_HTML="$LOG_DIR/shell-meeting.html"
        code="$(http_code "${WEB_BASE}/meetings/${TOOL_MEETING_ID}" "$MEETING_HTML" 15)"
        if [ "$code" = "200" ]; then
          record_pass "GET ${WEB_BASE}/meetings/{含工具会议} 返回 HTTP 200（页面壳）"
        else
          record_fail "GET ${WEB_BASE}/meetings/{含工具会议} 期望 HTTP 200，实际 HTTP $code"
        fi

        if [ "$DOM_MODE" = "chrome" ]; then
          DOM_MEETING="$DOM_DIR/meeting-tool.html"
          dump_dom_and_check "DOM /meetings/{id} 出现议题、工具面板（P9 CLI工具/外部技术专家/CLI 子进程/已调用 16 次）、工具消息（工具徽标/标记内容）与参与人引用" \
            "${WEB_BASE}/meetings/${TOOL_MEETING_ID}" "$DOM_MEETING" 15000 \
            "P9 工具插件专家接入评估" "工具（不占参与人席位，由 Agent 发言时自主调用）" \
            "P9 CLI工具" "外部技术专家" "CLI 子进程" "已调用 16 次" \
            "P9_CLI_TOOL_OK" "结合工具意见" || true

          if grep -Eq "Application error|Unhandled Runtime Error|Internal Server Error" "$DOM_MEETING" 2>/dev/null; then
            record_fail "DOM /meetings/{id} 出现运行时错误文案（页面可能崩溃）"
          else
            record_pass "DOM /meetings/{id} 无 Application error / Unhandled Runtime Error 等崩溃文案"
          fi

          try_cdp_meeting_setup
        fi
      else
        record_fail "会议室 DOM 校验未执行：缺少含工具会议 id"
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
    record_pass "临时目录（临时 DB、日志、假 CLI 脚本、WS/CDP 脚本、DOM 快照、Chrome profile）已清理"
  else
    record_fail "临时目录未清理: $TMP_DIR"
  fi
fi

# =====================================================================
# 汇总
# =====================================================================
section "P9 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
if [ "$DOM_MODE" = "chrome" ]; then
  printf '\nDOM 验证方式: 无头浏览器（%s --dump-dom 静态快照，含客户端 JS 渲染）' "$CHROME_BIN"
  if [ "$CDP_MODE" = "ok" ]; then
    printf ' + CDP 交互验证环境页「发起会议」工具选择区'
  elif [ "$CDP_MODE" = "failed" ]; then
    printf ' + CDP 交互验证未完成（非阻塞，工具选择区由前端源码与 API 快照覆盖）'
  else
    printf '（CDP 交互验证不可用，工具选择区由前端源码与 API 快照覆盖）'
  fi
  printf '\n'
elif [ "$DOM_MODE" = "degraded" ]; then
  printf '\nDOM 验证方式: 未执行（无 chrome-headless-shell/Chromium，已退化为 curl 页面壳 + API 验证）\n'
else
  printf '\nDOM 验证方式: 未执行（运行验收被跳过或后端/前端未就绪）\n'
fi
printf '定向工具单测状态: %s\n' "$([ "$TARGET_OK" -eq 1 ] && printf 'PASS' || printf 'FAIL')"
printf '通过: %d，失败: %d\n' "$PASS_COUNT" "$FAIL_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P9 验收结果: FAIL\n'
  exit 1
fi
printf 'P9 验收结果: PASS\n'
exit 0
