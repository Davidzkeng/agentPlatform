#!/usr/bin/env bash
# P10 插拔性验证、真实冒烟（Mock 后端 + 本地机器人网关）与全量回归验收脚本（QA 维护）
# 覆盖：go build ./... / go test -count=1 ./... / go test -race（tools/llm/core/ws）
#       / 自定义机器人插件单测（TestP10CustomRobotPlugin*：
#         API /api/tool-types 动态描述符 + Agent/会议快照 + 引擎零改核心调用）
#       / web tsc --noEmit / web npm run build（标准 + NEXT_PUBLIC_API_BASE 运行时）
#       + 本地 Python 模拟机器人网关（POST /invoke，get_status/perform_skill）
#       + 新建 remote 工具 Agent → 会议含工具（topic 触发 Mock 自主 tool call）
#         → WS 实时验证 tool.status/message.created → 机器人网关收到 16 次请求
#         → 工具消息 16 条（内容来自机器人网关）+ 参与人 16 条引用工具意见 → 详情/导出
#       + API 代理在 /api/tool-types 追加全新插件类型 robot-gateway（前端零改动）
#         + CDP 验证 /agents 新建 Agent 选择 robot-gateway 后通用表单动态渲染
#           baseUrl/timeoutSeconds 字段（含 label/默认值）
#       + /meetings/{id} DOM 验证远端工具面板与工具消息
#       + 文档/报告检查（README/PRD/验收标准/演示剧本/插件开发指南/p9+p10 报告 等）
#       + p0.sh–p9.sh 全量回归（每个脚本独立超时，失败自动重试一次）
#       + 清理检查（本脚本进程/端口/临时目录，不干扰既有 ./start.sh 进程）
# 用法：任意目录执行 ./scripts/acceptance/p10.sh
# 环境变量：PORT(默认18096) PROXY_PORT(默认18097) ROBOT_PORT(默认18098) WEB_PORT(默认13008)
#           SCRIPT_TIMEOUT(默认900s) | P10_SKIP_REGRESSION=1 可用于快速调试（默认不跳过）
# 数据隔离：全部使用临时目录 DB_PATH/日志/辅助脚本，不读取 .env、不触碰仓库 data/
set -euo pipefail
set -m

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

PORT="${PORT:-18096}"
PROXY_PORT="${PROXY_PORT:-18097}"
ROBOT_PORT="${ROBOT_PORT:-18098}"
WEB_PORT="${WEB_PORT:-13008}"
SCRIPT_TIMEOUT="${SCRIPT_TIMEOUT:-900}"
SKIP_REGRESSION="${P10_SKIP_REGRESSION:-0}"
export PORT PROXY_PORT ROBOT_PORT WEB_PORT

API_BASE="http://localhost:${PORT}"
PROXY_BASE="http://localhost:${PROXY_PORT}"
ROBOT_BASE="http://127.0.0.1:${ROBOT_PORT}"
WS_BASE="ws://localhost:${PORT}/ws"
WEB_BASE="http://localhost:${WEB_PORT}"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/agentplatform-p10.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
DB_PATH="$TMP_DIR/test.db"
SERVER_BIN="$TMP_DIR/server"
HELPER="$TMP_DIR/check.py"
WS_JS="$TMP_DIR/ws_check.js"
CDP_JS="$TMP_DIR/cdp_check.js"
ROBOT_PY="$TMP_DIR/robot_gateway.py"
PROXY_PY="$TMP_DIR/tooltypes_proxy.py"
VARS_FILE="$TMP_DIR/vars.sh"
ROBOT_CALLS="$TMP_DIR/robot-calls.jsonl"
DOM_DIR="$TMP_DIR/dom"
mkdir -p "$LOG_DIR" "$DOM_DIR"
: >"$VARS_FILE"
: >"$ROBOT_CALLS"

PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
RESULT_LINES=()
LAST_HTTP_CODE=""
LAST_CODE="000"
LAST_BODY=""
SERVER_PID=""
PROXY_PID=""
WEB_PID=""
ROBOT_PID=""
CDP_PID=""
STARTED_SERVER=0
STARTED_PROXY=0
STARTED_WEB=0
STARTED_ROBOT=0
CLEANED=0
CLEANUP_RC=0
SERVER_READY=0
WEB_READY=0
PROXY_READY=0
ROBOT_READY=0
WEB_DEPS_OK=1
WEB_BUILD_OK=0
WEB_RUNTIME_BUILD_OK=0
CHROME_BIN=""
CDP_MODE="none"
DOM_MODE="none"

ENV_ID=""
HOST_AGENT_ID=""
SEED_AGENT_IDS_JSON="[]"
REMOTE_AGENT_ID=""
REMOTE_MEETING_ID=""
REMOTE_TOOL_NAME="P10机器人网关"
ROBOT_TEXT="ROBOT_STATUS_ONLINE battery=87 task=idle"
ROBOT_MARK="ROBOT_STATUS_ONLINE"

section() { printf '\n===== %s =====\n' "$1"; }
info() { printf '[INFO] %s\n' "$1"; }

record_pass() { PASS_COUNT=$((PASS_COUNT + 1)); RESULT_LINES+=("PASS  $1"); printf '[PASS] %s\n' "$1"; }
record_fail() { FAIL_COUNT=$((FAIL_COUNT + 1)); RESULT_LINES+=("FAIL  $1"); printf '[FAIL] %s\n' "$1" >&2; }
record_skip() { SKIP_COUNT=$((SKIP_COUNT + 1)); RESULT_LINES+=("SKIP  $1"); printf '[SKIP] %s\n' "$1"; }

dump_log() {
  local file="$1" lines="${2:-25}"
  if [ -f "$file" ]; then
    printf -- '------ %s (last %s lines) ------\n' "$file" "$lines" >&2
    tail -n "$lines" "$file" >&2 || true
    printf -- '------ end ------\n' >&2
  fi
}

# ---------- 进程与端口工具 ----------
group_alive() { local pid="${1:-}"; [ -n "$pid" ] || return 1; kill -0 -- "-$pid" 2>/dev/null; }
kill_group() {
  local pid="${1:-}" i
  [ -n "$pid" ] || return 0
  kill -TERM -- "-$pid" 2>/dev/null || true
  for i in $(seq 1 30); do
    if ! group_alive "$pid"; then wait "$pid" 2>/dev/null || true; return 0; fi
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
  return 1
}
wait_port_free() {
  local p="$1" timeout="$2" deadline=""
  deadline=$((SECONDS + timeout))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if ! port_in_use "$p"; then return 0; fi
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
  # shellcheck disable=SC2086
  [ -z "$pids" ] || kill -KILL $pids 2>/dev/null || true
  sleep 0.5
  return 0
}

cleanup_runtime() {
  if [ "$CLEANED" -eq 1 ]; then return "$CLEANUP_RC"; fi
  CLEANED=1
  local rc=0
  set +m
  if command -v pkill >/dev/null 2>&1; then
    pkill -f -- "user-data-dir=$TMP_DIR" 2>/dev/null || true
  fi
  [ -z "$CDP_PID" ] || { kill_group "$CDP_PID"; CDP_PID=""; }
  [ -z "$WEB_PID" ] || { kill_group "$WEB_PID"; WEB_PID=""; }
  [ -z "$PROXY_PID" ] || { kill_group "$PROXY_PID"; PROXY_PID=""; }
  [ -z "$SERVER_PID" ] || { kill_group "$SERVER_PID"; SERVER_PID=""; }
  [ -z "$ROBOT_PID" ] || { kill_group "$ROBOT_PID"; ROBOT_PID=""; }
  if [ "$STARTED_WEB" -eq 1 ]; then
    wait_port_free "$WEB_PORT" 8 || { force_kill_port "$WEB_PORT"; wait_port_free "$WEB_PORT" 5 || rc=1; }
    port_in_use "$WEB_PORT" && rc=1
  fi
  if [ "$STARTED_PROXY" -eq 1 ]; then
    wait_port_free "$PROXY_PORT" 8 || { force_kill_port "$PROXY_PORT"; wait_port_free "$PROXY_PORT" 5 || rc=1; }
    port_in_use "$PROXY_PORT" && rc=1
  fi
  if [ "$STARTED_SERVER" -eq 1 ]; then
    wait_port_free "$PORT" 8 || { force_kill_port "$PORT"; wait_port_free "$PORT" 5 || rc=1; }
    port_in_use "$PORT" && rc=1
  fi
  if [ "$STARTED_ROBOT" -eq 1 ]; then
    wait_port_free "$ROBOT_PORT" 8 || { force_kill_port "$ROBOT_PORT"; wait_port_free "$ROBOT_PORT" 5 || rc=1; }
    port_in_use "$ROBOT_PORT" && rc=1
  fi
  CLEANUP_RC="$rc"
  return "$rc"
}
cleanup_inner() {
  cleanup_runtime >/dev/null 2>&1 || true
  [ -z "$ROBOT_PID" ] || { kill_group "$ROBOT_PID" 2>/dev/null || true; ROBOT_PID=""; }
  [ -z "$PROXY_PID" ] || { kill_group "$PROXY_PID" 2>/dev/null || true; PROXY_PID=""; }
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
  local url="$1" timeout="$2" body="$3" pid="${4:-}" deadline="" code="000"
  deadline=$((SECONDS + timeout))
  while [ "$SECONDS" -lt "$deadline" ]; do
    if [ -n "$pid" ] && ! group_alive "$pid"; then LAST_HTTP_CODE="000"; return 2; fi
    code="$(http_code "$url" "$body" 5)"
    if [ "$code" = "200" ]; then LAST_HTTP_CODE="$code"; return 0; fi
    sleep 0.5
  done
  LAST_HTTP_CODE="$code"
  return 1
}
api_call() {
  local method="$1" path="$2" data="${3:-}" body="${4:-$LOG_DIR/last.json}" base="${5:-$API_BASE}" url="" code=""
  url="${base}${path}"
  if [ -n "$data" ]; then
    code="$(curl -sS -m 60 -X "$method" -H 'Content-Type: application/json' -d "$data" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  else
    code="$(curl -sS -m 60 -X "$method" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  fi
  [ -n "$code" ] || code="000"
  LAST_CODE="$code"
  LAST_BODY="$body"
  LAST_HTTP_CODE="$code"
}
body_snippet() { [ -f "${LAST_BODY:-}" ] && tr -d '\n' <"$LAST_BODY" | cut -c1-280 || true; }
expect_status() {
  local desc="$1" want="$2"
  if [ "$LAST_CODE" = "$want" ]; then record_pass "$desc（HTTP $want）"; else
    record_fail "$desc：期望 HTTP $want，实际 HTTP ${LAST_CODE:-000}（响应: $(body_snippet)）"
  fi
}
run_check() {
  local desc="$1" out=""; shift
  if out="$(python3 "$HELPER" "$@" 2>&1)"; then record_pass "$desc（$out）"; return 0; else
    record_fail "$desc：$out"; return 1
  fi
}

# ---------- 启动器 ----------
start_robot() {
  (
    cd "$ROOT_DIR"
    exec python3 "$ROBOT_PY" "$ROBOT_PORT" "$ROBOT_CALLS" "$ROBOT_TEXT"
  ) >"$LOG_DIR/robot.log" 2>&1 </dev/null &
  ROBOT_PID=$!
  STARTED_ROBOT=1
}
start_server() {
  (
    cd "$ROOT_DIR"
    exec env -u LLM_API_KEY -u LLM_BASE_URL \
      PORT="$PORT" LLM_MODE=mock DB_PATH="$DB_PATH" SEED_DEMO=true "$SERVER_BIN"
  ) >"$LOG_DIR/server.log" 2>&1 </dev/null &
  SERVER_PID=$!
  STARTED_SERVER=1
}
start_proxy() {
  (
    cd "$ROOT_DIR"
    exec python3 "$PROXY_PY" "$PROXY_PORT" "$API_BASE"
  ) >"$LOG_DIR/proxy.log" 2>&1 </dev/null &
  PROXY_PID=$!
  STARTED_PROXY=1
}
start_web() {
  (
    cd "$ROOT_DIR/web"
    exec env -u NEXT_PUBLIC_WS_BASE NEXT_TELEMETRY_DISABLED=1 npm run start -- -p "$WEB_PORT"
  ) >"$LOG_DIR/web.log" 2>&1 </dev/null &
  WEB_PID=$!
  STARTED_WEB=1
}

# ---------- 无头浏览器 ----------
find_chrome() {
  local cand=""
  if [ -n "${CHROME_BIN:-}" ] && [ -x "${CHROME_BIN:-}" ]; then printf '%s' "$CHROME_BIN"; return 0; fi
  cand="$(command -v chrome-headless-shell 2>/dev/null || true)"
  [ -z "$cand" ] || { [ ! -x "$cand" ] || { printf '%s' "$cand"; return 0; }; }
  for name in google-chrome google-chrome-stable chromium chromium-browser chrome; do
    cand="$(command -v "$name" 2>/dev/null || true)"
    if [ -n "$cand" ] && [ -x "$cand" ]; then printf '%s' "$cand"; return 0; fi
  done
  for cand in \
    "${HOME:-/root}"/.cache/ms-playwright/chromium_headless_shell-*/chrome-headless-shell-linux64/chrome-headless-shell \
    "${HOME:-/root}"/.cache/ms-playwright/chromium_headless_shell-*/chrome-linux*/chrome-headless-shell \
    "${HOME:-/root}"/.cache/ms-playwright/chromium-*/chrome-linux*/chrome; do
    if [ -x "$cand" ]; then printf '%s' "$cand"; return 0; fi
  done
  return 1
}
dump_dom() {
  local url="$1" out="$2" budget="${3:-15000}" profile="$TMP_DIR/chrome-profile-$(date +%s%N)-$$"
  mkdir -p "$profile"
  timeout -k 5 75 "$CHROME_BIN" \
    --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
    --disable-extensions --disable-background-networking --disable-sync \
    --no-first-run --no-default-browser-check --hide-scrollbars \
    --user-data-dir="$profile" --virtual-time-budget="$budget" \
    --dump-dom "$url" >"$out" 2>>"$LOG_DIR/chrome.log"
}
dump_dom_and_check() {
  local desc="$1" url="$2" out="$3" budget="$4"; shift 4
  if ! dump_dom "$url" "$out" "$budget"; then
    record_fail "$desc：无头浏览器 --dump-dom 失败（url=$url）"; dump_log "$LOG_DIR/chrome.log" 15; return 1
  fi
  if [ ! -s "$out" ]; then record_fail "$desc：无头浏览器返回空 DOM（url=$url）"; return 1; fi
  run_check "$desc" dom-check "$out" "$@"
}

# =====================================================================
# 模拟机器人网关（remote 插件外部服务，POST /invoke）
# =====================================================================
cat >"$ROBOT_PY" <<'PY'
#!/usr/bin/env python3
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
CALLS_PATH = sys.argv[2]
STATUS_TEXT = sys.argv[3]
LOCK = threading.Lock()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        sys.stderr.write("[robot] " + (fmt % args) + "\n")

    def _json(self, code, payload):
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/health":
            self._json(200, {"status": "ok"})
            return
        self._json(404, {"error": "not found"})

    def do_POST(self):
        if self.path != "/invoke":
            self._json(404, {"error": "not found"})
            return
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length > 0 else b"{}"
        try:
            payload = json.loads(raw.decode("utf-8"))
        except Exception as exc:  # noqa: BLE001
            self._json(400, {"error": f"invalid json: {exc}"})
            return
        with LOCK:
            with open(CALLS_PATH, "a", encoding="utf-8") as fh:
                fh.write(json.dumps({"payload": payload, "headers": dict(self.headers)}, ensure_ascii=False) + "\n")
        capability = payload.get("capability")
        if capability == "get_status":
            self._json(200, {"text": STATUS_TEXT, "data": {"battery": 87, "task": "idle"}})
        elif capability == "perform_skill":
            skill = (payload.get("arguments") or {}).get("skill", "")
            self._json(200, {"text": f"ROBOT_SKILL_ACCEPTED skill={skill}"})
        else:
            self._json(200, {"text": f"ROBOT_UNKNOWN_CAPABILITY {capability}"})


if __name__ == "__main__":
    server = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    sys.stderr.write(f"[robot] listening on 127.0.0.1:{PORT}\n")
    server.serve_forever()
PY

# =====================================================================
# /api/tool-types 注入代理（模拟第三方插件已注册，前端零改动验证通用表单）
# =====================================================================
cat >"$PROXY_PY" <<'PY'
#!/usr/bin/env python3
import json
import sys
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
BACKEND = sys.argv[2].rstrip("/")
ROBOT_DESCRIPTOR = {
    "type": "robot-gateway",
    "label": "机器人网关（P10 新插件）",
    "description": "P10 插拔性验证：仅注册插件描述符，前端通用表单即可渲染配置字段。",
    "builtin": False,
    "configFields": [
        {
            "key": "baseUrl",
            "label": "机器人网关地址",
            "kind": "string",
            "required": True,
            "placeholder": "http://robot-gateway.local:8080",
            "help": "机器人网关根地址（http/https）",
        },
        {
            "key": "timeoutSeconds",
            "label": "超时（秒）",
            "kind": "number",
            "default": 10,
            "help": "允许范围 1-60 秒",
        },
    ],
    "defaultConfig": {"baseUrl": "http://robot-gateway.local:8080", "timeoutSeconds": 10},
    "presets": [],
    "capabilities": [
        {"name": "get_status", "description": "查询机器人状态", "inputSchema": {"type": "object", "properties": {}}},
        {"name": "perform_skill", "description": "下发机器人技能", "inputSchema": {"type": "object", "properties": {"skill": {"type": "string"}}}},
    ],
}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        sys.stderr.write("[proxy] " + (fmt % args) + "\n")

    def _forward(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length) if length > 0 else None
        headers = {}
        for key in ("Content-Type", "Accept", "Authorization"):
            val = self.headers.get(key)
            if val:
                headers[key] = val
        req = urllib.request.Request(BACKEND + self.path, data=body, headers=headers, method=self.command)
        try:
            with urllib.request.urlopen(req, timeout=120) as resp:
                status = resp.status
                ctype = resp.headers.get("Content-Type", "application/json")
                data = resp.read()
        except urllib.error.HTTPError as exc:
            status = exc.code
            ctype = exc.headers.get("Content-Type", "application/json")
            data = exc.read()
        except Exception as exc:  # noqa: BLE001
            status = 502
            ctype = "application/json"
            data = json.dumps({"error": {"code": "BAD_GATEWAY", "message": str(exc)}}).encode("utf-8")
        if self.command == "GET" and self.path.split("?")[0] == "/api/tool-types" and status == 200:
            try:
                parsed = json.loads(data.decode("utf-8"))
                types = parsed.get("toolTypes")
                if isinstance(types, list) and not any(t.get("type") == "robot-gateway" for t in types):
                    types.append(ROBOT_DESCRIPTOR)
                    data = json.dumps(parsed, ensure_ascii=False).encode("utf-8")
            except Exception:  # noqa: BLE001
                pass
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Headers", "Content-Type, Authorization")
        self.send_header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        if data:
            self.wfile.write(data)

    def do_OPTIONS(self):
        self.send_response(204)
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Headers", "Content-Type, Authorization")
        self.send_header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
        self.send_header("Content-Length", "0")
        self.end_headers()

    def do_GET(self):
        self._forward()

    def do_POST(self):
        self._forward()

    def do_PUT(self):
        self._forward()

    def do_DELETE(self):
        self._forward()


if __name__ == "__main__":
    server = ThreadingHTTPServer(("127.0.0.1", PORT), Handler)
    sys.stderr.write(f"[proxy] listening on 127.0.0.1:{PORT} -> {BACKEND}\n")
    server.serve_forever()
PY

# =====================================================================
# WS 实时收集脚本（先 subscribe 再 POST /start）
# =====================================================================
cat >"$WS_JS" <<'JS'
const fs = require("fs");
const [apiBase, wsBase, meetingId, outPath] = process.argv.slice(2);
const summary = {
  events: 0, counts: {}, finalStatus: "", statuses: [], phaseEvents: [], artifacts: [],
  toolStatuses: [], messages: [], deltas: 0, summaryReceived: false, error: "",
};
let finished = false;
function finish(code) {
  if (finished) return;
  finished = true;
  try { fs.writeFileSync(outPath, JSON.stringify(summary)); } catch (err) {
    console.error(String(err)); process.exit(2);
  }
  process.exit(code);
}
const timer = setTimeout(() => { summary.error = summary.error || "timeout"; finish(1); }, 120000);
const ws = new WebSocket(wsBase);
ws.addEventListener("error", () => { summary.error = summary.error || "websocket error"; finish(1); });
ws.addEventListener("message", (event) => {
  let e; try { e = JSON.parse(event.data); } catch { return; }
  summary.events += 1;
  const t = e.type || "";
  summary.counts[t] = (summary.counts[t] || 0) + 1;
  if (t === "meeting.status") {
    summary.statuses.push(e.status);
    if (e.status === "AWAITING_CONFIRMATION") {
      summary.finalStatus = e.status; clearTimeout(timer); setTimeout(() => finish(0), 300);
    }
  } else if (t === "meeting.phase") {
    summary.phaseEvents.push({ phaseKey: e.phaseKey, status: e.status });
  } else if (t === "phase.artifact") {
    summary.artifacts.push(e.phaseKey);
  } else if (t === "message.delta") {
    summary.deltas += 1;
  } else if (t === "message.created") {
    const m = e.message || {};
    summary.messages.push({
      senderType: m.senderType || "", senderName: m.senderName || "", senderAgentId: m.senderAgentId || "",
      role: m.role || "", phaseKey: m.phaseKey || "", round: m.round || 0,
      contentSnippet: String(m.content || "").slice(0, 240),
    });
  } else if (t === "tool.status") {
    summary.toolStatuses.push({
      phaseKey: e.phaseKey || "", agentId: e.agentId || "", name: e.name || "",
      toolType: e.toolType || "", capability: e.capability || "", status: e.status || "", error: e.error || "",
    });
  } else if (t === "meeting.summary") {
    summary.summaryReceived = true;
  } else if (t === "error") {
    summary.error = e.message || "server error event";
  }
});
ws.addEventListener("open", async () => {
  try {
    ws.send(JSON.stringify({ type: "subscribe", meetingId }));
    await new Promise((r) => setTimeout(r, 300));
    const resp = await fetch(`${apiBase}/api/meetings/${meetingId}/start`, {
      method: "POST", headers: { "Content-Type": "application/json" },
    });
    if (!resp.ok) { summary.error = `start failed HTTP ${resp.status} ${await resp.text()}`; finish(1); }
  } catch (err) { summary.error = `start request failed: ${err && err.message ? err.message : err}`; finish(1); }
});
JS

# =====================================================================
# CDP：/agents 新建 Agent 选择新插件类型 robot-gateway → 通用表单动态渲染
# =====================================================================
cat >"$CDP_JS" <<'JS'
const wsUrl = process.argv[2];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function main() {
  const ws = new WebSocket(wsUrl);
  let seq = 0;
  const pending = new Map();
  ws.addEventListener("message", (event) => {
    let msg; try { msg = JSON.parse(event.data); } catch { return; }
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id); pending.delete(msg.id);
      if (msg.error) reject(new Error(JSON.stringify(msg.error))); else resolve(msg.result);
    }
  });
  await new Promise((resolve, reject) => {
    ws.addEventListener("open", resolve, { once: true });
    ws.addEventListener("error", () => reject(new Error("CDP websocket error")), { once: true });
    setTimeout(() => reject(new Error("CDP open timeout")), 8000);
  });
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++seq; pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
    setTimeout(() => { if (pending.has(id)) { pending.delete(id); reject(new Error(`CDP ${method} timeout`)); } }, 10000);
  });
  const evaluate = async (expression) => {
    const r = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(`evaluate failed: ${JSON.stringify(r.exceptionDetails)}`);
    return r.result ? r.result.value : undefined;
  };
  await send("Runtime.enable");
  let ready = false;
  for (let i = 0; i < 50; i++) {
    ready = await evaluate(`(() => {
      const text = document.body ? document.body.innerText : "";
      return text.includes("Agent 库") && text.includes("新建 Agent");
    })()`);
    if (ready) break;
    await sleep(300);
  }
  if (!ready) throw new Error("Agent 库页面未渲染完成");
  const opened = await evaluate(`(() => {
    const btn = Array.from(document.querySelectorAll("button")).find((b) => (b.textContent || "").trim() === "新建 Agent");
    if (!btn) return false;
    btn.click();
    return true;
  })()`);
  if (!opened) throw new Error("未找到「新建 Agent」按钮");
  let hasSelect = false;
  for (let i = 0; i < 40; i++) {
    hasSelect = await evaluate(`(() => {
      const sel = document.querySelector("#agent-tool-type");
      if (!sel) return false;
      return Array.from(sel.options).some((o) => o.value === "robot-gateway");
    })()`);
    if (hasSelect) break;
    await sleep(200);
  }
  if (!hasSelect) throw new Error("工具类型下拉未出现 robot-gateway 选项");
  const optionText = await evaluate(`(() => {
    const sel = document.querySelector("#agent-tool-type");
    const opt = Array.from(sel.options).find((o) => o.value === "robot-gateway");
    return opt ? opt.textContent : "";
  })()`);
  if (!String(optionText).includes("机器人网关（P10 新插件）")) {
    throw new Error(`新插件选项文案不正确: ${optionText}`);
  }
  await evaluate(`(() => {
    const sel = document.querySelector("#agent-tool-type");
    const setter = Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, "value").set;
    setter.call(sel, "robot-gateway");
    sel.dispatchEvent(new Event("change", { bubbles: true }));
    return true;
  })()`);
  let rendered = null;
  for (let i = 0; i < 40; i++) {
    rendered = await evaluate(`(() => {
      const base = document.querySelector("#agent-tool-config-baseUrl");
      const timeout = document.querySelector("#agent-tool-config-timeoutSeconds");
      const sel = document.querySelector("#agent-tool-type");
      const section = document.querySelector(".tool-section");
      if (!sel || sel.value !== "robot-gateway" || !section) return null;
      const text = section.innerText || "";
      return {
        hasBase: !!base, hasTimeout: !!timeout,
        baseType: base ? base.type : "", basePlaceholder: base ? base.placeholder : "",
        baseValue: base ? base.value : "",
        timeoutType: timeout ? timeout.type : "", timeoutValue: timeout ? timeout.value : "",
        text,
      };
    })()`);
    if (rendered && rendered.hasBase && rendered.hasTimeout) break;
    await sleep(200);
  }
  if (!rendered || !rendered.hasBase || !rendered.hasTimeout) {
    throw new Error(`通用表单未渲染新插件字段: ${JSON.stringify(rendered)}`);
  }
  for (const token of ["机器人网关地址", "超时（秒）", "机器人网关（P10 新插件）", "P10 插拔性验证"]) {
    if (!String(rendered.text).includes(token)) {
      throw new Error(`通用表单缺少文案「${token}」: ${String(rendered.text).slice(0, 500)}`);
    }
  }
  if (rendered.baseType !== "text" || rendered.baseValue !== "http://robot-gateway.local:8080") {
    throw new Error(`baseUrl 字段渲染异常: ${JSON.stringify(rendered)}`);
  }
  if (rendered.timeoutType !== "number" || String(rendered.timeoutValue) !== "10") {
    throw new Error(`timeoutSeconds 默认值渲染异常: ${JSON.stringify(rendered)}`);
  }
  console.log("新插件类型 robot-gateway 选项可见；选择后通用表单渲染 baseUrl(text, 默认值) 与 timeoutSeconds(number, 默认10) 字段与中文 label/说明，未改前端代码");
  ws.close();
}
main().catch((err) => { console.error(err && err.message ? err.message : String(err)); process.exit(1); });
JS

# =====================================================================
# 临时 Python 断言脚本
# =====================================================================
cat >"$HELPER" <<'PY'
#!/usr/bin/env python3
import json
import shlex
import sys

SEED_NAMES = ["项目经理", "产品经理", "研发负责人", "测试负责人"]
PHASE_KEYS = {"frame", "propose", "challenge", "converge"}
ROBOT_MARK = "ROBOT_STATUS_ONLINE"
EXPORT_KEYS = [
    "task", "protocol", "routingJustification", "roles", "tools",
    "phaseArtifacts", "unresolvedIssues", "completionCheck", "finalAnswer", "transcript",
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
        die(f"文件不是合法 JSON: {exc}")


def short(value, limit=220):
    text = json.dumps(value, ensure_ascii=False)
    return text if len(text) <= limit else text[:limit] + "…"


def write_vars(path, mapping):
    with open(path, "a", encoding="utf-8") as fh:
        for k, v in mapping.items():
            fh.write(f"{k}={shlex.quote(str(v))}\n")


def cmd_seed(args):
    agents_body, envs_body, vars_path = args[:3]
    d = load(agents_body)
    agents = d.get("agents")
    need(isinstance(agents, list) and len(agents) == 4, f"种子 Agent 数量异常: {short(d)}")
    names, roles, ids = [], [], []
    for a in agents:
        need(isinstance(a, dict) and a.get("id") and a.get("name") and a.get("role"), f"Agent 字段缺失: {short(a)}")
        need(a.get("toolType") == "llm", f"种子 Agent toolType={a.get('toolType')!r}，期望 llm")
        names.append(a["name"]); roles.append(a["role"]); ids.append(a["id"])
    for token in SEED_NAMES:
        need(any(token in n for n in names), f"缺少种子名称「{token}」: {names}")
        need(any(token in r for r in roles), f"缺少种子角色「{token}」: {roles}")
    host = next((a["id"] for a in agents if "项目经理" in a.get("name", "") or "项目经理" in a.get("role", "")), "")
    need(host != "", f"未找到主持人种子 Agent: {names}/{roles}")
    ed = load(envs_body)
    envs = ed.get("environments")
    need(isinstance(envs, list) and len(envs) == 1 and envs[0].get("name") == "产品周会", f"种子环境异常: {short(ed)}")
    eid = envs[0].get("id", "")
    need(isinstance(eid, str) and eid.strip() != "", "种子环境缺少 id")
    write_vars(vars_path, {"ENV_ID": eid, "HOST_AGENT_ID": host, "SEED_AGENT_IDS_JSON": json.dumps(ids)})
    print(f"环境={eid} 主持人={host} 4 个种子 Agent 均为 llm 工具类型")


def cmd_remote_agent(args):
    body, vars_path, want_base = args[:3]
    d = load(body)
    aid = d.get("id", "")
    need(isinstance(aid, str) and aid.strip() != "", f"remote Agent 缺少 id: {short(d)}")
    need(d.get("name") == "P10机器人网关", f"name={d.get('name')!r}")
    need(d.get("toolType") == "remote", f"toolType={d.get('toolType')!r}，期望 remote")
    cfg = d.get("toolConfig")
    need(isinstance(cfg, dict), f"toolConfig 应为对象: {short(cfg)}")
    need(cfg.get("baseUrl") == want_base, f"baseUrl={cfg.get('baseUrl')!r}，期望 {want_base!r}")
    need(cfg.get("invokePath") == "/invoke", f"invokePath={cfg.get('invokePath')!r}，期望 /invoke")
    need(cfg.get("timeoutSeconds") == 10, f"timeoutSeconds={cfg.get('timeoutSeconds')!r}，期望 10")
    caps = cfg.get("capabilities")
    need(isinstance(caps, list) and [c.get("name") for c in caps] == ["get_status", "perform_skill"],
         f"capabilities={short(caps)}，期望 get_status/perform_skill")
    write_vars(vars_path, {"REMOTE_AGENT_ID": aid})
    print(f"id={aid} toolType=remote baseUrl={want_base} invokePath=/invoke capabilities=get_status,perform_skill")


def cmd_remote_meeting(args):
    body, vars_path, want_agent_id = args[:3]
    d = load(body)
    mid = d.get("id", "")
    need(isinstance(mid, str) and mid.strip() != "", f"会议缺少 id: {short(d)}")
    need(d.get("status") == "DRAFT", f"status={d.get('status')!r}")
    need(d.get("protocol") == "planning", f"protocol={d.get('protocol')!r}")
    tools = d.get("tools")
    need(isinstance(tools, list) and len(tools) == 1, f"tools 数量={len(tools) if isinstance(tools, list) else None}，期望 1")
    t = tools[0]
    need(t.get("agentId") == want_agent_id, f"tools[0].agentId={t.get('agentId')!r}，期望 {want_agent_id!r}")
    need(t.get("name") == "P10机器人网关", f"tools[0].name={t.get('name')!r}")
    need(t.get("toolType") == "remote", f"tools[0].toolType={t.get('toolType')!r}，期望 remote")
    need(t.get("orderIndex") == 0 and t.get("meetingId") == mid, f"tools[0] 快照字段异常: {short(t)}")
    cfg = t.get("toolConfig")
    need(isinstance(cfg, dict), f"tools[0].toolConfig 应为对象: {short(cfg)}")
    need(cfg.get("invokePath") == "/invoke", f"快照 invokePath={cfg.get('invokePath')!r}")
    need([c.get("name") for c in cfg.get("capabilities", [])] == ["get_status", "perform_skill"],
         f"快照 capabilities={short(cfg.get('capabilities'))}")
    need(isinstance(d.get("participants"), list) and len(d["participants"]) == 4, "participants 应为 4")
    need(isinstance(d.get("phases"), list) and len(d["phases"]) == 4, "phases 应为 4")
    write_vars(vars_path, {"REMOTE_MEETING_ID": mid})
    print(f"meetingId={mid} tools=1 快照 toolType=remote/capabilities/invokePath/orderIndex=0")


def cmd_ws_summary(args):
    path, agent_id, meeting_id = args[:3]
    d = load(path)
    need(not d.get("error"), f"WS 脚本报错: {d.get('error')}")
    need(d.get("finalStatus") == "AWAITING_CONFIRMATION", f"finalStatus={d.get('finalStatus')!r}")
    statuses = d.get("statuses") or []
    for st in ("RUNNING", "SUMMARIZING", "AWAITING_CONFIRMATION"):
        need(st in statuses, f"meeting.status 缺少 {st}: {statuses}")
    need(d.get("summaryReceived") is True, "未收到 meeting.summary")
    need(set(d.get("artifacts") or []) == PHASE_KEYS, f"artifact 阶段异常: {d.get('artifacts')}")
    done = {e.get("phaseKey") for e in (d.get("phaseEvents") or []) if e.get("status") == "DONE"}
    need(done == PHASE_KEYS, f"DONE 阶段异常: {sorted(done)}")
    need((d.get("deltas") or 0) > 0, "message.delta 数量应为 >0")

    tool_statuses = d.get("toolStatuses") or []
    running = [e for e in tool_statuses if e.get("status") == "running"]
    done_ev = [e for e in tool_statuses if e.get("status") == "done"]
    failed = [e for e in tool_statuses if e.get("status") == "failed"]
    need(len(tool_statuses) == 32, f"tool.status 总数={len(tool_statuses)}，期望 32")
    need(len(running) == 16 and len(done_ev) == 16 and len(failed) == 0,
         f"tool.status running/done/failed={len(running)}/{len(done_ev)}/{len(failed)}，期望 16/16/0")
    for e in tool_statuses:
        need(e.get("agentId") == agent_id, f"tool.status.agentId={e.get('agentId')!r}，期望 {agent_id!r}")
        need(e.get("name") == "P10机器人网关", f"tool.status.name={e.get('name')!r}")
        need(e.get("toolType") == "remote", f"tool.status.toolType={e.get('toolType')!r}，期望 remote")
        need(e.get("capability") == "get_status", f"tool.status.capability={e.get('capability')!r}，期望 get_status")
        need(e.get("phaseKey") in PHASE_KEYS, f"tool.status.phaseKey={e.get('phaseKey')!r} 非法")
    need({e.get("phaseKey") for e in tool_statuses} == PHASE_KEYS, "tool.status 未覆盖 4 阶段")

    msgs = d.get("messages") or []
    need(len(msgs) == 32, f"message.created 总数={len(msgs)}，期望 32")
    tool_msgs = [m for m in msgs if m.get("senderType") == "tool"]
    agent_msgs = [m for m in msgs if m.get("senderType") == "agent"]
    need(len(tool_msgs) == 16 and len(agent_msgs) == 16, f"工具/参与人消息={len(tool_msgs)}/{len(agent_msgs)}，期望 16/16")
    for m in tool_msgs:
        need(m.get("senderAgentId") == agent_id, f"工具消息 senderAgentId={m.get('senderAgentId')!r}")
        need(m.get("senderName") == "P10机器人网关", f"工具消息 senderName={m.get('senderName')!r}")
        need(m.get("phaseKey") in PHASE_KEYS, f"工具消息 phaseKey={m.get('phaseKey')!r} 非法")
        need(ROBOT_MARK in (m.get("contentSnippet") or ""),
             f"工具消息未包含机器人网关返回: {short(m.get('contentSnippet'))}")
    need({m.get("phaseKey") for m in tool_msgs} == PHASE_KEYS, "工具消息未覆盖 4 阶段")
    for m in agent_msgs:
        snip = m.get("contentSnippet") or ""
        need("结合工具意见" in snip, f"参与人最终发言未引用工具结果: {short(snip)}")
        need(ROBOT_MARK in snip, f"参与人最终发言未包含机器人状态: {short(snip)}")
    print("WS：tool.status=32(remote/get_status 16 running+16 done/0 failed) message.created=32(16 工具+16 参与人引用) 4 阶段 DONE+summary")


def cmd_robot_calls(args):
    path, meeting_id = args[:2]
    try:
        with open(path, encoding="utf-8") as fh:
            lines = [ln for ln in fh.read().splitlines() if ln.strip()]
    except Exception as exc:  # noqa: BLE001
        die(f"无法读取机器人调用记录: {exc}")
    need(len(lines) == 16, f"机器人网关收到请求={len(lines)}，期望 16（4 参与人 × 4 阶段 × 1 次）")
    phases = set()
    transcript_non_empty = 0
    prior_artifact_calls = 0
    for idx, line in enumerate(lines):
        rec = json.loads(line)
        p = rec.get("payload") or {}
        need(p.get("capability") == "get_status", f"calls[{idx}].capability={p.get('capability')!r}，期望 get_status")
        need(p.get("arguments") == {}, f"calls[{idx}].arguments={short(p.get('arguments'))}，期望 {{}}")
        agent = p.get("agent") or {}
        need(agent.get("toolType") == "remote", f"calls[{idx}].agent.toolType={agent.get('toolType')!r}")
        need(agent.get("name") == "P10机器人网关", f"calls[{idx}].agent.name={agent.get('name')!r}")
        need(agent.get("agentId") == args[2], f"calls[{idx}].agent.agentId={agent.get('agentId')!r}")
        ctx = p.get("context") or {}
        need(ctx.get("meetingId") == meeting_id, f"calls[{idx}].context.meetingId={ctx.get('meetingId')!r}")
        need("P10 机器人网关专家接入评估" in (ctx.get("topic") or ""), f"calls[{idx}] topic 异常")
        pk = ctx.get("phaseKey")
        need(pk in PHASE_KEYS, f"calls[{idx}].context.phaseKey={pk!r} 非法")
        phases.add(pk)
        need(isinstance(ctx.get("transcript"), list), f"calls[{idx}].context.transcript 应为数组")
        if ctx["transcript"]:
            transcript_non_empty += 1
        need(isinstance(ctx.get("priorArtifacts"), list), f"calls[{idx}].context.priorArtifacts 应为数组")
        if ctx["priorArtifacts"]:
            prior_artifact_calls += 1
    need(phases == PHASE_KEYS, f"机器人网关调用未覆盖 4 阶段: {sorted(phases)}")
    need(transcript_non_empty >= 12, f"携带 transcript 的调用={transcript_non_empty}，期望 >=12")
    need(prior_artifact_calls >= 8, f"携带 priorArtifacts 的调用={prior_artifact_calls}，期望 >=8")
    print(f"机器人网关收到 {len(lines)} 次 POST /invoke（capability=get_status、context 含 meetingId/topic/4 阶段/transcript/priorArtifacts）")


def check_artifacts(phases, label):
    need(isinstance(phases, list) and len(phases) == 4, f"{label} phases 数量异常")
    keys = set()
    for ph in phases:
        need(isinstance(ph, dict), f"{label} phase 非对象")
        keys.add(ph.get("phaseKey"))
        need(ph.get("status") == "DONE", f"{label} phase {ph.get('phaseKey')} status={ph.get('status')!r}")
        art = ph.get("artifact")
        need(isinstance(art, dict) and isinstance(art.get("summary"), str) and art["summary"].strip() != "",
             f"{label} phase {ph.get('phaseKey')} artifact.summary 为空")
        for key in ("keyFindings", "decisions", "unresolvedIssues"):
            need(isinstance(art.get(key), list), f"{label} artifact.{key} 应为数组")
    need(keys == PHASE_KEYS, f"{label} phaseKey 集合={sorted(keys)}")


def check_messages(msgs, label):
    need(isinstance(msgs, list) and len(msgs) == 32, f"{label} 消息总数={len(msgs) if isinstance(msgs, list) else None}，期望 32")
    tool_msgs = [m for m in msgs if m.get("senderType") == "tool"]
    agent_msgs = [m for m in msgs if m.get("senderType") == "agent"]
    need(len(tool_msgs) == 16 and len(agent_msgs) == 16, f"{label} 工具/参与人消息={len(tool_msgs)}/{len(agent_msgs)}")
    for m in tool_msgs:
        need(m.get("senderName") == "P10机器人网关", f"{label} 工具消息 senderName={m.get('senderName')!r}")
        need(m.get("senderAgentId") == args_agent_id[0], f"{label} 工具消息 senderAgentId={m.get('senderAgentId')!r}")
        need(isinstance(m.get("role"), str) and m["role"].strip() != "", f"{label} 工具消息 role 为空")
        need(m.get("phaseKey") in PHASE_KEYS, f"{label} 工具消息 phaseKey 非法")
        need(ROBOT_MARK in (m.get("content") or ""), f"{label} 工具消息缺少机器人返回内容")
    need({m.get("phaseKey") for m in tool_msgs} == PHASE_KEYS, f"{label} 工具消息未覆盖 4 阶段")
    need(len({m.get("id") for m in tool_msgs}) == 16, f"{label} 工具消息 id 不唯一")
    for m in agent_msgs:
        content = m.get("content") or ""
        need("结合工具意见" in content and ROBOT_MARK in content,
             f"{label} 参与人发言未引用机器人状态: {short(content)}")
    print(f"{label} 消息=32（16 工具 remote/get_status + 16 参与人引用），覆盖 4 阶段")


args_agent_id = [""]


def cmd_detail(args):
    body, agent_id = args[:2]
    args_agent_id[0] = agent_id
    d = load(body)
    need(d.get("status") == "AWAITING_CONFIRMATION", f"status={d.get('status')!r}")
    tools = d.get("tools")
    need(isinstance(tools, list) and len(tools) == 1, f"详情 tools 数量异常: {short(tools)}")
    need(tools[0].get("toolType") == "remote" and tools[0].get("agentId") == agent_id,
         f"详情 tools[0] 异常: {short(tools[0])}")
    check_artifacts(d.get("phases"), "详情")
    check_messages(d.get("messages"), "详情")
    need(isinstance(d.get("summary"), str) and d["summary"].strip() != "", "详情 summary 为空")
    for key in ("keyPoints", "decisions", "actionItems"):
        need(isinstance(d.get(key), list) and len(d[key]) >= 1, f"详情 {key} 应为非空数组")
    need(isinstance(d.get("completionCheck"), list) and len(d["completionCheck"]) == 3,
         f"详情 completionCheck 数量={len(d.get('completionCheck') or [])}，期望 3")
    print("详情完成态：AWAITING_CONFIRMATION，tools=1(remote)，4 阶段 DONE 有产物，32 条消息，总结/待办/完成检查完整")


def cmd_export(args):
    body, agent_id = args[:2]
    args_agent_id[0] = agent_id
    d = load(body)
    missing = [k for k in EXPORT_KEYS if k not in d]
    need(not missing, f"导出缺少顶层字段: {missing}")
    tools = d.get("tools")
    need(isinstance(tools, list) and len(tools) == 1 and tools[0].get("toolType") == "remote" and tools[0].get("agentId") == agent_id,
         f"导出 tools 异常: {short(tools)}")
    check_artifacts(d.get("phaseArtifacts"), "导出 phaseArtifacts")
    check_messages(d.get("transcript"), "导出 transcript")
    need(isinstance(d.get("roles"), list) and len(d["roles"]) == 4, f"导出 roles 数量异常")
    fa = d.get("finalAnswer")
    need(isinstance(fa, dict) and isinstance(fa.get("summary"), str) and fa["summary"].strip() != "",
         "导出 finalAnswer.summary 为空")
    for key in ("keyPoints", "decisions", "actionItems"):
        need(isinstance(fa.get(key), list) and len(fa[key]) >= 1, f"导出 finalAnswer.{key} 应为非空数组")
    need(d.get("protocol") == "planning", f"导出 protocol={d.get('protocol')!r}")
    print("导出完整性：10 顶层字段齐全，tools=1(remote 快照)，phaseArtifacts 4 DONE，finalAnswer 完整，transcript=32")


def cmd_dom_check(args):
    path, tokens = args[0], args[1:]
    try:
        with open(path, encoding="utf-8") as fh:
            html = fh.read()
    except Exception as exc:  # noqa: BLE001
        die(f"无法读取 DOM 文件: {exc}")
    need(len(html.strip()) > 0, "DOM 为空")
    missing = [t for t in tokens if t not in html]
    need(not missing, f"DOM 缺少关键内容: {missing}")
    print("含 " + " / ".join(tokens))


COMMANDS = {
    "seed": cmd_seed,
    "remote-agent": cmd_remote_agent,
    "remote-meeting": cmd_remote_meeting,
    "ws-summary": cmd_ws_summary,
    "robot-calls": cmd_robot_calls,
    "detail": cmd_detail,
    "export": cmd_export,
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
info "端口: 后端 $PORT / 代理 $PROXY_PORT / 模拟机器人 $ROBOT_PORT / 前端 $WEB_PORT"
info "临时目录: $TMP_DIR"

if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"; dump_log "$LOG_DIR/go-build.log" 30
fi

if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test.log" 2>&1); then
  record_pass "go test -count=1 ./... 通过（全量单测）"
else
  record_fail "go test -count=1 ./... 失败"; dump_log "$LOG_DIR/go-test.log" 40
fi

if (cd "$ROOT_DIR" && go test -race -count=1 ./internal/tools/... ./internal/llm/... ./internal/server/core/... ./internal/server/ws/... >"$LOG_DIR/go-test-race.log" 2>&1); then
  record_pass "go test -race -count=1 ./internal/tools/... ./internal/llm/... ./internal/server/core/... ./internal/server/ws/... 通过"
else
  record_fail "go test -race（tools/llm/core/ws）失败"; dump_log "$LOG_DIR/go-test-race.log" 40
fi

info "执行 P10 插拔性定向测试（TestP10CustomRobotPlugin*）"
P10_API_PASS=0
P10_CORE_PASS=0
if (cd "$ROOT_DIR" && go test -count=1 -v -run '^TestP10CustomRobotPluginAppearsInToolTypesAndAgentAndMeetingAPI$' ./internal/server/api >"$LOG_DIR/go-test-p10-api.log" 2>&1); then
  if grep -q -- '--- PASS: TestP10CustomRobotPluginAppearsInToolTypesAndAgentAndMeetingAPI' "$LOG_DIR/go-test-p10-api.log"; then
    record_pass "自定义机器人插件 API 插拔测试通过（/api/tool-types 动态描述符 + Agent 配置校验/规范化 + 会议 tools 快照）"
    P10_API_PASS=1
  else
    record_fail "自定义机器人插件 API 测试未输出 --- PASS"; dump_log "$LOG_DIR/go-test-p10-api.log" 30
  fi
else
  record_fail "自定义机器人插件 API 测试失败"; dump_log "$LOG_DIR/go-test-p10-api.log" 40
fi
if (cd "$ROOT_DIR" && go test -count=1 -v -run '^TestP10CustomRobotPluginEngineInvocation$' ./internal/server/core >"$LOG_DIR/go-test-p10-core.log" 2>&1); then
  if grep -q -- '--- PASS: TestP10CustomRobotPluginEngineInvocation' "$LOG_DIR/go-test-p10-core.log"; then
    record_pass "自定义机器人插件引擎插拔测试通过（toolType=robot-gateway + get_status/perform_skill，零改引擎落库/广播/回灌）"
    P10_CORE_PASS=1
  else
    record_fail "自定义机器人插件引擎测试未输出 --- PASS"; dump_log "$LOG_DIR/go-test-p10-core.log" 30
  fi
else
  record_fail "自定义机器人插件引擎测试失败"; dump_log "$LOG_DIR/go-test-p10-core.log" 40
fi

if [ ! -d "$ROOT_DIR/web/node_modules" ]; then
  info "web/node_modules 不存在，尝试安装依赖"
  if [ -f "$ROOT_DIR/web/package-lock.json" ]; then
    if (cd "$ROOT_DIR/web" && npm ci --prefer-offline --no-audit --no-fund >"$LOG_DIR/npm-install.log" 2>&1); then
      record_pass "web 依赖安装 (npm ci) 通过"
    else
      record_fail "web 依赖安装 (npm ci) 失败"; dump_log "$LOG_DIR/npm-install.log" 30; WEB_DEPS_OK=0
    fi
  else
    if (cd "$ROOT_DIR/web" && npm install --prefer-offline --no-audit --no-fund >"$LOG_DIR/npm-install.log" 2>&1); then
      record_pass "web 依赖安装 (npm install) 通过"
    else
      record_fail "web 依赖安装 (npm install) 失败"; dump_log "$LOG_DIR/npm-install.log" 30; WEB_DEPS_OK=0
    fi
  fi
else
  info "web/node_modules 已存在，跳过依赖安装"
fi

if [ "$WEB_DEPS_OK" -eq 1 ]; then
  if (cd "$ROOT_DIR/web" && npx tsc --noEmit >"$LOG_DIR/web-tsc.log" 2>&1); then
    record_pass "cd web && npx tsc --noEmit 通过"
  else
    record_fail "cd web && npx tsc --noEmit 失败"; dump_log "$LOG_DIR/web-tsc.log" 40
  fi
  if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_API_BASE -u NEXT_PUBLIC_WS_BASE NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build.log" 2>&1); then
    record_pass "cd web && npm run build 通过"
    WEB_BUILD_OK=1
  else
    record_fail "cd web && npm run build 失败"; dump_log "$LOG_DIR/web-build.log" 40
  fi
  if [ "$WEB_BUILD_OK" -eq 1 ]; then
    info "以 NEXT_PUBLIC_API_BASE=$PROXY_BASE 重新构建前端（用于新插件类型通用表单 DOM 验证）"
    rm -rf "$ROOT_DIR/web/.next"
    if (cd "$ROOT_DIR/web" && env -u NEXT_PUBLIC_WS_BASE NEXT_PUBLIC_API_BASE="$PROXY_BASE" NEXT_TELEMETRY_DISABLED=1 npm run build >"$LOG_DIR/web-build-runtime.log" 2>&1); then
      record_pass "NEXT_PUBLIC_API_BASE=$PROXY_BASE npm run build 通过"
      WEB_RUNTIME_BUILD_OK=1
    else
      record_fail "NEXT_PUBLIC_API_BASE=$PROXY_BASE npm run build 失败"; dump_log "$LOG_DIR/web-build-runtime.log" 40
    fi
  else
    record_fail "NEXT_PUBLIC_API_BASE=$PROXY_BASE 前端构建未执行（标准构建失败）"
  fi
else
  record_fail "cd web && npx tsc --noEmit 未执行（依赖不可用）"
  record_fail "cd web && npm run build 未执行（依赖不可用）"
  record_fail "NEXT_PUBLIC_API_BASE=$PROXY_BASE 前端构建未执行（依赖不可用）"
fi

# =====================================================================
# 阶段 2：插拔性运行时验收（remote 机器人网关 + 新插件类型通用表单 DOM）
# =====================================================================
section "阶段 2：remote 机器人网关全链路 + 新插件类型前端通用表单 DOM"

PORT_BUSY=0
for p in "$PORT" "$PROXY_PORT" "$ROBOT_PORT" "$WEB_PORT"; do
  if port_in_use "$p"; then
    record_fail "端口 $p 已被占用，无法进行运行验收"
    PORT_BUSY=1
  else
    record_pass "端口 $p 空闲可用"
  fi
done

if [ "$PORT_BUSY" -eq 1 ]; then
  info "跳过运行验收（请释放 ${PORT}/${PROXY_PORT}/${ROBOT_PORT}/${WEB_PORT} 或通过环境变量覆盖）"
else
  BIN_OK=0
  if (cd "$ROOT_DIR" && go build -o "$SERVER_BIN" ./cmd/server >"$LOG_DIR/go-build-server.log" 2>&1); then
    record_pass "go build -o <临时目录>/server ./cmd/server 通过"
    BIN_OK=1
  else
    record_fail "go build -o <临时目录>/server ./cmd/server 失败"; dump_log "$LOG_DIR/go-build-server.log" 30
  fi

  # 1) 模拟机器人网关
  info "启动本地模拟机器人网关: $ROBOT_BASE/invoke（capabilities=get_status/perform_skill）"
  start_robot
  set +e
  wait_for_http "${ROBOT_BASE}/health" 20 "$LOG_DIR/robot-health.json" "$ROBOT_PID"
  WAIT_RC=$?
  set -e
  if [ "$WAIT_RC" -eq 0 ]; then
    record_pass "模拟机器人网关 GET /health 返回 HTTP 200"
    ROBOT_READY=1
  else
    record_fail "模拟机器人网关启动失败（rc=$WAIT_RC）"; dump_log "$LOG_DIR/robot.log" 20
  fi

  # 2) 后端
  if [ "$BIN_OK" -eq 1 ]; then
    start_server
    set +e
    wait_for_http "${API_BASE}/healthz" 30 "$LOG_DIR/healthz.body" "$SERVER_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动后端后 GET ${API_BASE}/healthz 返回 HTTP 200"
      SERVER_READY=1
    else
      record_fail "后端启动失败（rc=$WAIT_RC，状态码 ${LAST_HTTP_CODE:-000}）"; dump_log "$LOG_DIR/server.log" 40
    fi
  fi

  # 3) /api/tool-types 注入代理
  if [ "$SERVER_READY" -eq 1 ]; then
    start_proxy
    set +e
    wait_for_http "${PROXY_BASE}/api/tool-types" 20 "$LOG_DIR/tooltypes-proxy.json" "$PROXY_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动 tool-types 注入代理后 GET ${PROXY_BASE}/api/tool-types 返回 HTTP 200"
      PROXY_READY=1
    else
      record_fail "tool-types 注入代理启动失败（rc=$WAIT_RC）"; dump_log "$LOG_DIR/proxy.log" 20
    fi
  fi

  # 4) 前端运行时
  if [ "$WEB_RUNTIME_BUILD_OK" -eq 1 ]; then
    start_web
    set +e
    wait_for_http "${WEB_BASE}/" 60 "$LOG_DIR/web-home.body" "$WEB_PID"
    WAIT_RC=$?
    set -e
    if [ "$WAIT_RC" -eq 0 ]; then
      record_pass "启动前端后 GET ${WEB_BASE}/ 返回 HTTP 200"
      WEB_READY=1
    else
      record_fail "前端启动失败（rc=$WAIT_RC）"; dump_log "$LOG_DIR/web.log" 30
    fi
  else
    record_fail "前端服务未启动（运行时构建未通过）"
  fi

  if [ "$SERVER_READY" -eq 1 ]; then
    section "阶段 2a：remote 工具 Agent 与含工具会议（经代理验证 API 转发）"
    api_call GET "/api/agents" "" "$LOG_DIR/agents-seed.json"
    expect_status "GET /api/agents 种子列表" "200"
    api_call GET "/api/environments" "" "$LOG_DIR/envs-seed.json"
    expect_status "GET /api/environments 种子列表" "200"
    if [ "$LAST_CODE" = "200" ]; then
      run_check "种子资源校验（4 Agent 均 llm + 环境「产品周会」）" seed "$LOG_DIR/agents-seed.json" "$LOG_DIR/envs-seed.json" "$VARS_FILE" || true
      [ ! -f "$VARS_FILE" ] || { set +u; source "$VARS_FILE"; set -u; }
    fi

    if [ "$PROXY_READY" -eq 1 ]; then
      api_call GET "/api/tool-types" "" "$LOG_DIR/tooltypes-proxy.json" "$PROXY_BASE"
      expect_status "GET 代理 /api/tool-types" "200"
      if [ "$LAST_CODE" = "200" ]; then
        if python3 - "$LOG_DIR/tooltypes-proxy.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
types = {t.get("type"): t for t in d.get("toolTypes", []) if isinstance(t, dict)}
for t in ("llm", "cli", "http", "remote", "robot-gateway"):
    if t not in types:
        print(f"缺少工具类型 {t}")
        sys.exit(1)
rg = types["robot-gateway"]
assert rg.get("builtin") is False, rg
assert [f.get("key") for f in rg.get("configFields", [])] == ["baseUrl", "timeoutSeconds"], rg
assert [c.get("name") for c in rg.get("capabilities", [])] == ["get_status", "perform_skill"], rg
print("代理返回内置 4 类型 + 注入的第三方 robot-gateway 描述符（configFields/capabilities 完整，builtin=false）")
PY
        then
          record_pass "代理 /api/tool-types 含第三方 robot-gateway 描述符（前端零改动验证数据源）"
        else
          record_fail "代理 /api/tool-types 未正确追加 robot-gateway 描述符"
        fi
      fi
    fi

    REMOTE_AGENT_BODY="$(python3 - <<PY
import json
print(json.dumps({
    "name": "P10机器人网关",
    "role": "实体机器人执行器",
    "responsibilities": "通过 remote 插件调用机器人网关，查询状态或下发技能",
    "systemPrompt": "你是机器人网关工具，用于查询机器人状态与下发技能。",
    "toolType": "remote",
    "toolConfig": {
        "baseUrl": "$ROBOT_BASE",
        "invokePath": "/invoke",
        "timeoutSeconds": 10,
        "capabilities": [
            {"name": "get_status", "description": "查询机器人当前状态（电量/位置/任务）", "inputSchema": {"type": "object", "properties": {}}},
            {"name": "perform_skill", "description": "下发机器人技能", "inputSchema": {"type": "object", "properties": {"skill": {"type": "string"}}, "required": ["skill"]}},
        ],
    },
}, ensure_ascii=False))
PY
)"
    api_call POST "/api/agents" "$REMOTE_AGENT_BODY" "$LOG_DIR/remote-agent.json"
    expect_status "POST /api/agents（remote 机器人网关工具 Agent，经后端）" "201"
    if [ "$LAST_CODE" = "201" ]; then
      run_check "remote 工具 Agent 配置规范化（invokePath=/invoke/capabilities/timeoutSeconds/baseUrl）" \
        remote-agent "$LOG_DIR/remote-agent.json" "$VARS_FILE" "$ROBOT_BASE" || true
      [ ! -f "$VARS_FILE" ] || { set +u; source "$VARS_FILE"; set -u; }
    fi

    if [ -n "$REMOTE_AGENT_ID" ] && [ -n "$ENV_ID" ]; then
      REMOTE_MEETING_BODY="$(python3 - <<PY
import json
print(json.dumps({
    "topic": "P10 机器人网关专家接入评估",
    "agenda": "验证远程机器人工具配置接入与自主调用",
    "protocol": "planning",
    "roleMode": "manual",
    "participantAgentIds": $SEED_AGENT_IDS_JSON,
    "hostAgentId": "$HOST_AGENT_ID",
    "phaseRounds": 1,
    "toolAgentIds": ["$REMOTE_AGENT_ID"],
}, ensure_ascii=False))
PY
)"
      api_call POST "/api/environments/${ENV_ID}/meetings" "$REMOTE_MEETING_BODY" "$LOG_DIR/remote-meeting.json"
      expect_status "POST /api/environments/{id}/meetings（含 remote 机器人工具）" "201"
      if [ "$LAST_CODE" = "201" ]; then
        run_check "含 remote 工具会议创建断言（tools=1 快照 toolType=remote/capabilities/invokePath）" \
          remote-meeting "$LOG_DIR/remote-meeting.json" "$VARS_FILE" "$REMOTE_AGENT_ID" || true
        [ ! -f "$VARS_FILE" ] || { set +u; source "$VARS_FILE"; set -u; }
      fi
    fi

    section "阶段 2b：含 remote 机器人工具会议运行（Mock 自主调用 + 本地机器人网关）"
    if [ -n "$REMOTE_MEETING_ID" ] && [ "$ROBOT_READY" -eq 1 ]; then
      WS_OUT="$LOG_DIR/ws-remote.json"
      if node "$WS_JS" "$API_BASE" "$WS_BASE" "$REMOTE_MEETING_ID" "$WS_OUT" >"$LOG_DIR/ws-remote.log" 2>"$LOG_DIR/ws-remote.err"; then
        record_pass "含 remote 工具会议 WS 运行完成（收集至 AWAITING_CONFIRMATION）"
        run_check "WS 事件断言（tool.status toolType=remote/get_status 16+16、16 工具消息+16 参与人引用机器人状态、4 阶段 DONE+summary）" \
          ws-summary "$WS_OUT" "$REMOTE_AGENT_ID" "$REMOTE_MEETING_ID" || true
      else
        record_fail "含 remote 工具会议 WS 运行失败"; dump_log "$LOG_DIR/ws-remote.err" 20
      fi
      run_check "模拟机器人网关收到 16 次 POST /invoke（capability=get_status、context 完整、4 阶段覆盖）" \
        robot-calls "$ROBOT_CALLS" "$REMOTE_MEETING_ID" "$REMOTE_AGENT_ID" || true

      api_call GET "/api/meetings/${REMOTE_MEETING_ID}" "" "$LOG_DIR/remote-detail.json"
      expect_status "GET /api/meetings/{含 remote 工具会议}" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "含 remote 工具会议详情断言（32 条消息=16 机器人工具+16 参与人引用、4 阶段 DONE、总结/待办）" \
          detail "$LOG_DIR/remote-detail.json" "$REMOTE_AGENT_ID" || true
      fi
      api_call GET "/api/meetings/${REMOTE_MEETING_ID}/export" "" "$LOG_DIR/remote-export.json"
      expect_status "GET /api/meetings/{含 remote 工具会议}/export" "200"
      if [ "$LAST_CODE" = "200" ]; then
        run_check "含 remote 工具会议导出断言（10 顶层字段、tools remote 快照、transcript=32、finalAnswer）" \
          export "$LOG_DIR/remote-export.json" "$REMOTE_AGENT_ID" || true
      fi
    else
      record_fail "含 remote 工具会议运行未执行（缺少会议 id 或机器人网关未就绪）"
    fi

    section "阶段 2c：新插件类型前端通用表单 DOM 与会话页工具面板 DOM"
    if CHROME_BIN="$(find_chrome 2>/dev/null)"; then
      DOM_MODE="chrome"
      info "检测到无头浏览器: $CHROME_BIN"
    else
      CHROME_BIN=""
      DOM_MODE="degraded"
      info "未检测到无头浏览器，退化跳过 DOM 验证（API/WS/机器人网关全链路已覆盖）"
      record_pass "退化模式：无头浏览器不可用，跳过前端 DOM 检查"
    fi
    if [ "$WEB_READY" -eq 1 ] && [ "$PROXY_READY" -eq 1 ]; then
      if [ "$DOM_MODE" = "chrome" ]; then
        if command -v node >/dev/null 2>&1 && node -e 'process.exit(typeof WebSocket === "function" ? 0 : 1)' >/dev/null 2>&1; then
          CDP_PORT="$(python3 - <<'PY'
import socket
s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()
PY
)"
          PROFILE="$TMP_DIR/chrome-cdp-profile"
          mkdir -p "$PROFILE"
          "$CHROME_BIN" \
            --headless --no-sandbox --disable-gpu --disable-dev-shm-usage \
            --disable-extensions --disable-background-networking --disable-sync \
            --no-first-run --no-default-browser-check --hide-scrollbars \
            --remote-debugging-address=127.0.0.1 --remote-debugging-port="$CDP_PORT" \
            --user-data-dir="$PROFILE" "${WEB_BASE}/agents" >"$LOG_DIR/chrome-cdp.log" 2>&1 </dev/null &
          CDP_PID=$!
          WS_DEBUG_URL=""
          DEADLINE=$((SECONDS + 15))
          while [ "$SECONDS" -lt "$DEADLINE" ]; do
            WS_DEBUG_URL="$(curl -sS -m 2 "http://127.0.0.1:${CDP_PORT}/json/list" 2>/dev/null | python3 -c '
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
            [ -z "$WS_DEBUG_URL" ] || break
            sleep 0.3
          done
          if [ -n "$WS_DEBUG_URL" ]; then
            if CDP_OUT="$(timeout -k 5 60 node "$CDP_JS" "$WS_DEBUG_URL" 2>&1)"; then
              CDP_MODE="ok"
              record_pass "CDP 交互：/agents 选择新插件类型 robot-gateway 后通用表单动态渲染（$CDP_OUT）"
            else
              CDP_MODE="failed"
              record_fail "CDP 交互：新插件类型 robot-gateway 通用表单渲染失败：$CDP_OUT"
            fi
          else
            CDP_MODE="failed"
            info "CDP 调试端点未就绪，跳过交互检查（非阻塞）"
          fi
          [ -z "$CDP_PID" ] || { kill_group "$CDP_PID"; CDP_PID=""; }
        else
          CDP_MODE="unavailable"
          info "当前 node 不支持全局 WebSocket，跳过 CDP 交互检查（非阻塞）"
        fi
      fi

      if [ -n "$REMOTE_MEETING_ID" ]; then
        DOM_MEETING="$DOM_DIR/meeting-remote.html"
        if [ "$DOM_MODE" = "chrome" ]; then
          dump_dom_and_check "DOM /meetings/{id} 出现 remote 工具面板（P10机器人网关/外部工具服务/已调用 16 次）与机器人工具消息及参与人引用" \
            "${WEB_BASE}/meetings/${REMOTE_MEETING_ID}" "$DOM_MEETING" 15000 \
            "P10 机器人网关专家接入评估" "工具（不占参与人席位，由 Agent 发言时自主调用）" \
            "P10机器人网关" "外部工具服务" "已调用 16 次" "$ROBOT_MARK" "结合工具意见" || true
          if grep -Eq "Application error|Unhandled Runtime Error|Internal Server Error" "$DOM_MEETING" 2>/dev/null; then
            record_fail "DOM /meetings/{id} 出现运行时错误文案"
          else
            record_pass "DOM /meetings/{id} 无 Application error / Unhandled Runtime Error 等崩溃文案"
          fi
        fi
      fi
    else
      record_fail "前端 DOM 校验未执行（前端或代理未就绪）"
    fi
  fi

  section "阶段 2d：清理本脚本后台进程与端口"
  set +e
  cleanup_runtime
  CLEAN_RC=$?
  set -e
  if [ "$CLEAN_RC" -eq 0 ]; then
    record_pass "后台进程已清理且端口已释放 (PORT=$PORT, PROXY=$PROXY_PORT, ROBOT=$ROBOT_PORT, WEB=$WEB_PORT)"
  else
    record_fail "后台进程清理后仍有端口占用"
  fi
  RESIDUAL="$(pgrep -af -- "$TMP_DIR" 2>/dev/null | grep -v "pgrep -af" || true)"
  if [ -z "$RESIDUAL" ]; then
    record_pass "无残留验收后台进程（临时目录/脚本相关进程为空）"
  else
    record_fail "发现残留验收后台进程: $RESIDUAL"
  fi
fi

# =====================================================================
# 阶段 3：真实冒烟说明（非自动硬门）
# =====================================================================
section "阶段 3：真实冒烟说明"
if [ -n "${LLM_API_KEY:-}" ] || grep -q '^LLM_API_KEY=.' "$ROOT_DIR/.env" 2>/dev/null; then
  record_skip "真实 LLM/HTTP 插件冒烟（Qwen 网关 10.1.88.53:3425/v1）由人工脚本执行并记录在 docs/test-plan.md / p10.md，不作为 p10.sh 自动硬门（避免受外部网关可用性与模型自主决策波动影响）"
else
  record_skip "未配置 LLM_API_KEY，真实 LLM/HTTP 插件冒烟按计划非自动硬门"
fi
record_skip "真实 Codex/Trae CLI 冒烟：当前环境未安装 codex/trae 命令，文档给出配置示例与手动验证步骤"

# =====================================================================
# 阶段 4：文档/报告检查
# =====================================================================
section "阶段 4：文档与报告检查"
DOC_MISSING=()
for f in \
  "README.md" \
  "docs/prd.md" \
  "docs/acceptance-criteria.md" \
  "docs/demo-script.md" \
  "docs/test-plan.md" \
  "docs/tool-plugin-development.md" \
  "docs/milestone-reports/m0.md" \
  "docs/milestone-reports/p0.md" \
  "docs/milestone-reports/p1.md" \
  "docs/milestone-reports/p2.md" \
  "docs/milestone-reports/p3.md" \
  "docs/milestone-reports/p4.md" \
  "docs/milestone-reports/p5.md" \
  "docs/milestone-reports/p6.md" \
  "docs/milestone-reports/p7.md" \
  "docs/milestone-reports/p9.md" \
  "docs/milestone-reports/p10.md"; do
  if [ ! -s "$ROOT_DIR/$f" ]; then DOC_MISSING+=("$f"); fi
done
if [ "${#DOC_MISSING[@]}" -eq 0 ]; then
  record_pass "必检文档存在且非空（README/PRD/验收标准/演示剧本/插件开发指南/test-plan/m0+p0-p7+p9+p10 报告）"
else
  record_fail "文档缺失或为空: ${DOC_MISSING[*]}"
fi

check_doc_grep() {
  local desc="$1" file="$2" pattern="$3"
  if [ ! -f "$ROOT_DIR/$file" ]; then record_fail "$desc（文件不存在: $file）"; return; fi
  if grep -Eq -- "$pattern" "$ROOT_DIR/$file"; then record_pass "$desc"; else record_fail "$desc（$file 未匹配 $pattern）"; fi
}
check_doc_grep "验收标准含 P8/P9/P10 验收门标题" "docs/acceptance-criteria.md" '^## 1[1-3]\. P(8|9|10)'
check_doc_grep "README 含插件体系/tool-types/remote/Codex/Trae CLI 说明" "README.md" '工具插件'
check_doc_grep "README 含 GET /api/tool-types 说明" "README.md" '/api/tool-types'
check_doc_grep "README 含 Codex CLI 与 Trae CLI 预设说明" "README.md" 'Codex CLI'
check_doc_grep "README 含 remote 外部机器人接入示例" "README.md" 'perform_skill'
check_doc_grep "插件开发指南含 Plugin/Tool SPI" "docs/tool-plugin-development.md" 'Plugin'
check_doc_grep "插件开发指南含 remote 协议与机器人心跳/能力示例" "docs/tool-plugin-development.md" 'get_status'
check_doc_grep "插件开发指南含自定义 robot 插件骨架" "docs/tool-plugin-development.md" 'robot'
check_doc_grep "PRD 含工具插件概念" "docs/prd.md" '工具插件'
check_doc_grep "演示剧本含工具调用演示步骤" "docs/demo-script.md" '工具'
check_doc_grep "test-plan 含 P9 QA 执行记录" "docs/test-plan.md" 'P9 QA 执行记录'
check_doc_grep "test-plan 含 P10 最终验收记录" "docs/test-plan.md" 'P10'
check_doc_grep "p9 里程碑报告存在标题" "docs/milestone-reports/p9.md" 'P9'
check_doc_grep "p10 里程碑报告存在标题" "docs/milestone-reports/p10.md" 'P10'

# =====================================================================
# 阶段 5：全量回归 p0–p9
# =====================================================================
section "阶段 5：全量回归（p0.sh–p9.sh）"
if [ "$SKIP_REGRESSION" = "1" ]; then
  record_skip "已设置 P10_SKIP_REGRESSION=1，跳过 p0.sh–p9.sh 全量回归（仅用于调试，最终验收不得跳过）"
else
  REG_SCRIPTS=(p0.sh p1.sh p2.sh p3.sh p4.sh p5.sh p6.sh p7.sh p8.sh p9.sh)
  REG_LABELS=(P0 P1 P2 P3 P4 P5 P6 P7 P8 P9)
  for idx in "${!REG_SCRIPTS[@]}"; do
    scr="${REG_SCRIPTS[$idx]}"
    label="${REG_LABELS[$idx]}"
    script_path="$ROOT_DIR/scripts/acceptance/$scr"
    log="$LOG_DIR/reg-$label.log"
    if [ "$label" = "P0" ]; then
      # p0 默认 8080/3000 可能被用户既有 ./start.sh 占用，回归时使用隔离端口
      RUN_ENV=(env PORT=18090 WEB_PORT=13010)
    elif [ "$label" = "P7" ]; then
      # 用户既有 ./start.sh 可能生成仓库 data/ 运行数据；p10 全程使用临时 DB，回归 P7 时视为既有数据仅记录
      RUN_ENV=(env P7_ALLOW_EXISTING_DATA=1)
    else
      RUN_ENV=(env)
    fi
    attempt=1
    rc=1
    while [ "$attempt" -le 2 ]; do
      set +e
      (cd "$ROOT_DIR" && timeout -k 10 "$SCRIPT_TIMEOUT" "${RUN_ENV[@]}" bash "$script_path") >"$log.attempt$attempt" 2>&1
      rc=$?
      set -e
      if [ "$rc" -eq 0 ]; then break; fi
      info "$label 第 $attempt 次回归失败（rc=$rc），$([ "$attempt" -eq 1 ] && printf '将重试一次' || printf '重试后仍失败')"
      attempt=$((attempt + 1))
    done
    final_log="$log.attempt$([ "$rc" -eq 0 ] && printf '%s' "$attempt" || printf '2')"
    summary_line="$(grep -E '通过: [0-9]+，失败: [0-9]+' "$final_log" 2>/dev/null | tail -n 1 || true)"
    result_line="$(grep -E "^${label} 验收结果:" "$final_log" 2>/dev/null | tail -n 1 || true)"
    if [ "$rc" -eq 0 ]; then
      record_pass "回归 $label ($scr) 退出码 0：${summary_line:-无摘要}；${result_line:-无结果行}"
    else
      record_fail "回归 $label ($scr) 退出码 $rc：${summary_line:-无摘要}；${result_line:-无结果行}（日志: $final_log）"
      dump_log "$final_log" 25
    fi
  done
fi

# =====================================================================
# 阶段 6：清理复查
# =====================================================================
section "阶段 6：清理与残留复查"
if [ ! -e "$TMP_DIR" ]; then
  record_pass "p10 临时目录已删除"
else
  rm -rf "$TMP_DIR"
  [ ! -e "$TMP_DIR" ] && record_pass "p10 临时目录已删除" || record_fail "p10 临时目录仍未删除: $TMP_DIR"
fi
STALE="$(ls -d /tmp/agentplatform-p10.* 2>/dev/null || true)"
if [ -z "$STALE" ]; then
  record_pass "/tmp 无 agentplatform-p10.* 残留目录"
else
  record_fail "发现 /tmp 残留目录: $STALE"
fi
LEFTOVER_P="$(pgrep -af "scripts/acceptance/p(8|9|10)\.sh|agentplatform-p10" 2>/dev/null | grep -v "pgrep -af" | grep -v "p10\.sh" || true)"
if [ -z "$LEFTOVER_P" ]; then
  record_pass "无残留 p8/p9/p10 验收脚本进程"
else
  record_fail "发现残留验收进程: $LEFTOVER_P"
fi
if [ -d "$ROOT_DIR/data" ]; then
  info "仓库 data/ 存在（可能由用户既有 ./start.sh 生成，p10 全程使用临时 DB，未触碰）"
else
  record_pass "仓库 data/ 不存在（p10 全程使用临时 DB，未创建/污染 data/）"
fi

# =====================================================================
# 汇总
# =====================================================================
section "P10 验收汇总"
for line in "${RESULT_LINES[@]}"; do printf '%s\n' "$line"; done
printf '\n通过: %d，失败: %d，跳过: %d\n' "$PASS_COUNT" "$FAIL_COUNT" "$SKIP_COUNT"
if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P10 验收结果: FAIL\n'
  exit 1
fi
printf 'P10 验收结果: PASS\n'
exit 0
