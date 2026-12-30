#!/usr/bin/env bash
# P7 最终验收与全量回归独立验收脚本（QA 维护）
# 覆盖：静态/单元（go build ./...、go test -count=1 ./...、go test -race core+ws、web tsc --noEmit + npm run build）
#       + 边界/异常用例证据（定向运行并断言关键测试名 PASS：发言失败重试/阶段产物失败/总结失败重试/Stop SKIPPED/
#         Confirm 校验/RecoverInterrupted/auto 角色/phaseRounds=2/参数 400/404/409）
#       + 文档/验收门完整性（README、prd、acceptance-criteria、demo-script、test-plan、m0 与 p0–p6 报告存在且非空；
#         acceptance-criteria.md 含 M0、P0–P7 验收门标题）
#       + 全量里程碑回归：依次执行 scripts/acceptance/p0.sh … p6.sh（每个 300s 超时，记录退出码与摘要；
#         环境偶发失败自动重试一次并记录；任一最终失败则整体失败）
#       + 真实 LLM 冒烟（可选：无 LLM_API_KEY 时 SKIP；仅在 LLM_API_KEY 存在且 P7_LIVE_SMOKE=1 时做一次最小 Live 调用）
#       + Docker 配置校验（可选：docker compose config --quiet；docker/compose 不可用时 SKIP，不要求 build/up）
#       + 清理检查：残留 server/next/chrome 进程、验收端口、/tmp/agentplatform-p* 临时目录（发现则记录并清理）、
#         仓库 data/ 数据库残留（存在则记录）
# 用法：在任意目录执行 /path/to/scripts/acceptance/p7.sh
# 环境变量：SCRIPT_TIMEOUT（默认 300，每个 p0–p6 脚本超时秒数）、P7_LIVE_SMOKE（默认 0）、
#           P7_ALLOW_EXISTING_DATA（默认 0；设为 1 时仓库 data/ 仅记录不判失败，供 p10 回归复用）
# 约束：非交互、不修改生产代码/测试/文档；不读取 .env；不触碰仓库 data/
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
cd "$ROOT_DIR"

SCRIPT_TIMEOUT="${SCRIPT_TIMEOUT:-300}"
TMP_BASE="${TMPDIR:-/tmp}"
TMP_DIR="$(mktemp -d "$TMP_BASE/agentplatform-p7.XXXXXX")"
LOG_DIR="$TMP_DIR/logs"
mkdir -p "$LOG_DIR"

PASS_COUNT=0
FAIL_COUNT=0
SKIP_COUNT=0
RESULT_LINES=()

# 验收脚本涉及端口：p0(8080/3000)、p1(18081)、p3(18083)、p4(18084)、p5(18086/13001)、p6(18087/13003)
ACCEPTANCE_PORTS=(8080 3000 18081 18083 18084 18086 13001 18087 13003)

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
  local file="$1" lines="${2:-30}"
  if [ -f "$file" ]; then
    printf -- '------ %s (last %s lines) ------\n' "$file" "$lines" >&2
    tail -n "$lines" "$file" >&2 || true
    printf -- '------ end ------\n' >&2
  fi
}

on_exit() {
  local rc=$?
  rm -rf "$TMP_DIR" 2>/dev/null || true
  exit "$rc"
}
trap on_exit EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# =====================================================================
# 阶段 1：静态与单元测试
# =====================================================================
section "阶段 1：静态与单元测试"
info "项目根目录: $ROOT_DIR"

info "执行 go build ./..."
if (cd "$ROOT_DIR" && go build ./... >"$LOG_DIR/go-build.log" 2>&1); then
  record_pass "go build ./... 通过"
else
  record_fail "go build ./... 失败"
  dump_log "$LOG_DIR/go-build.log" 40
fi

info "执行 go test -count=1 ./..."
if (cd "$ROOT_DIR" && go test -count=1 ./... >"$LOG_DIR/go-test.log" 2>&1); then
  PKG_COUNT="$(grep -cE '^(ok|\?)' "$LOG_DIR/go-test.log" || true)"
  record_pass "go test -count=1 ./... 全量通过（${PKG_COUNT} 个包）"
else
  record_fail "go test -count=1 ./... 失败"
  dump_log "$LOG_DIR/go-test.log" 80
fi

info "执行 go test -race -count=1 ./internal/server/core/... ./internal/server/ws/..."
if (cd "$ROOT_DIR" && go test -race -count=1 ./internal/server/core/... ./internal/server/ws/... >"$LOG_DIR/go-test-race.log" 2>&1); then
  RACE_PKGS="$(grep -E '^ok' "$LOG_DIR/go-test-race.log" | awk '{print $2}' | tr '\n' ' ' || true)"
  record_pass "go test -race -count=1 ./internal/server/core/... ./internal/server/ws/... 通过（无数据竞争：${RACE_PKGS:-core/ws}）"
else
  record_fail "go test -race -count=1 ./internal/server/core/... ./internal/server/ws/... 失败"
  dump_log "$LOG_DIR/go-test-race.log" 80
fi

info "执行 cd web && npx tsc --noEmit && npm run build"
if (cd "$ROOT_DIR/web" && npx tsc --noEmit >"$LOG_DIR/web-tsc.log" 2>&1); then
  record_pass "web：npx tsc --noEmit 类型检查通过"
else
  record_fail "web：npx tsc --noEmit 类型检查失败"
  dump_log "$LOG_DIR/web-tsc.log" 60
fi
if (cd "$ROOT_DIR/web" && npm run build >"$LOG_DIR/web-build.log" 2>&1); then
  record_pass "web：npm run build 构建通过"
else
  record_fail "web：npm run build 构建失败"
  dump_log "$LOG_DIR/web-build.log" 60
fi

# =====================================================================
# 阶段 2：边界/异常用例证据核对（定向运行关键测试）
# =====================================================================
section "阶段 2：边界/异常用例证据核对"

TARGET_TESTS=(
  "TestMeetingEngineSpeechFailureRetryAndSystemMessage|发言失败重试并记系统消息继续"
  "TestMeetingEnginePhaseArtifactFailure|阶段产物失败写空产物继续"
  "TestMeetingEngineSummaryFailureAndRetry|总结失败置 FAILED 且可重试总结"
  "TestMeetingEngineStopMidRun|Stop 提前结束与 SKIPPED 阶段"
  "TestMeetingEngineConfirm|Confirm 校验与确认开工"
  "TestMeetingEngineRecoverInterrupted|RecoverInterrupted 重启恢复"
  "TestMeetingEngineAutoRoleParticipants|auto 角色参与人"
  "TestMeetingEnginePhaseRoundsTwo|phaseRounds=2 两轮发言"
  "TestCreateMeetingValidation|参数校验 400（非法协议/角色模式/越界/无参与人/自动带主持人等）"
  "TestAgentValidationAndNotFound|参数 400 与资源 404"
  "TestMeetingEngineEndpointsWithFakeEngine|会议端点状态校验（含 409 冲突）"
  "TestMeetingEngineErrorMapping|错误映射 400/404/409"
  "TestNotFoundAndMethodNotAllowedReturnJSON|未知路由/方法返回 JSON 404"
)

RUN_PATTERN=""
TEST_NAMES=()
for entry in "${TARGET_TESTS[@]}"; do
  name="${entry%%|*}"
  TEST_NAMES+=("$name")
  if [ -z "$RUN_PATTERN" ]; then
    RUN_PATTERN="$name"
  else
    RUN_PATTERN="${RUN_PATTERN}|${name}"
  fi
done
RUN_REGEX="^(${RUN_PATTERN})\$"

info "定向运行 ${#TEST_NAMES[@]} 个关键边界/异常测试（-v，断言 --- PASS 行）"
if (cd "$ROOT_DIR" && go test -count=1 -v -run "$RUN_REGEX" ./internal/server/core/... ./internal/server/api/... >"$LOG_DIR/targeted-tests.log" 2>&1); then
  for entry in "${TARGET_TESTS[@]}"; do
    name="${entry%%|*}"
    desc="${entry#*|}"
    if grep -qE -- "--- PASS: ${name}( |\(|$)" "$LOG_DIR/targeted-tests.log"; then
      result="$(grep -E -- "--- PASS: ${name}( |\(|$)" "$LOG_DIR/targeted-tests.log" | head -n 1 | sed 's/^[[:space:]]*//')"
      record_pass "边界用例 ${name}（${desc}）→ ${result}"
    else
      record_fail "边界用例未出现 PASS：${name}（${desc}）"
    fi
  done
else
  record_fail "定向边界测试执行失败（go test -run 关键测试返回非 0）"
  dump_log "$LOG_DIR/targeted-tests.log" 80
fi

# =====================================================================
# 阶段 3：文档与验收门完整性
# =====================================================================
section "阶段 3：文档与验收门完整性"

REQUIRED_DOCS=(
  "README.md"
  "docs/prd.md"
  "docs/acceptance-criteria.md"
  "docs/demo-script.md"
  "docs/test-plan.md"
  "docs/milestone-reports/m0.md"
  "docs/milestone-reports/p0.md"
  "docs/milestone-reports/p1.md"
  "docs/milestone-reports/p2.md"
  "docs/milestone-reports/p3.md"
  "docs/milestone-reports/p4.md"
  "docs/milestone-reports/p5.md"
  "docs/milestone-reports/p6.md"
)
for doc in "${REQUIRED_DOCS[@]}"; do
  path="$ROOT_DIR/$doc"
  if [ -s "$path" ]; then
    size="$(wc -c <"$path" | tr -d ' ')"
    record_pass "文档存在且非空：${doc}（${size} bytes）"
  elif [ -e "$path" ]; then
    record_fail "文档为空：${doc}"
  else
    record_fail "文档缺失：${doc}"
  fi
done

AC_FILE="$ROOT_DIR/docs/acceptance-criteria.md"
if [ -s "$AC_FILE" ]; then
  for gate in M0 P0 P1 P2 P3 P4 P5 P6 P7; do
    if grep -Eq "^## .*${gate}( |\$)" "$AC_FILE"; then
      heading="$(grep -E "^## .*${gate}( |\$)" "$AC_FILE" | head -n 1)"
      record_pass "docs/acceptance-criteria.md 含验收门标题 ${gate}：${heading}"
    else
      record_fail "docs/acceptance-criteria.md 缺少验收门标题：${gate}"
    fi
  done
else
  record_fail "docs/acceptance-criteria.md 缺失或为空，无法核对验收门标题"
fi

# =====================================================================
# 阶段 4：全量里程碑回归（p0.sh – p6.sh）
# =====================================================================
section "阶段 4：全量里程碑回归（p0.sh – p6.sh）"

summary_of() {
  local log="$1"
  grep -E '^通过: |^P[0-9] 验收结果: ' "$log" 2>/dev/null | tail -n 2 | tr '\n' ' ' || true
}

run_gate() {
  local gate="$1" script="$2" timeout_s="$3" log="$4"
  local rc=0
  set +e
  (cd "$ROOT_DIR" && timeout -k 10 "$timeout_s" "$script") >"$log" 2>&1
  rc=$?
  set -e
  return "$rc"
}

for idx in 0 1 2 3 4 5 6; do
  gate="p${idx}"
  gate_upper="P${idx}"
  script="$ROOT_DIR/scripts/acceptance/${gate}.sh"
  log="$LOG_DIR/${gate}.log"
  info "------------------------------------------------------------"
  info "执行 ${gate}.sh（超时 ${SCRIPT_TIMEOUT}s，日志: ${log}）"
  if [ ! -f "$script" ]; then
    record_fail "${gate}.sh 缺失：${script}"
    continue
  fi
  if [ ! -x "$script" ]; then
    record_fail "${gate}.sh 不可执行：${script}"
    continue
  fi
  rc=0
  run_gate "$gate" "$script" "$SCRIPT_TIMEOUT" "$log" || rc=$?
  if [ "$rc" -eq 0 ]; then
    summary="$(summary_of "$log")"
    printf '[%s] 退出码=0；%s\n' "$gate_upper" "${summary:-（未提取到摘要）}"
    record_pass "${gate}.sh 通过（退出码 0；${summary:-无摘要}）"
  else
    if [ "$rc" -eq 124 ]; then
      info "${gate}.sh 超时（>${SCRIPT_TIMEOUT}s，退出码 124），按约定重试一次"
    else
      info "${gate}.sh 首轮失败（退出码 ${rc}），按约定重试一次以排除环境偶发因素"
    fi
    cp "$log" "$LOG_DIR/${gate}.attempt1.log" 2>/dev/null || true
    info "首轮摘要：$(summary_of "$LOG_DIR/${gate}.attempt1.log")"
    sleep 1
    rc2=0
    run_gate "$gate" "$script" "$SCRIPT_TIMEOUT" "$log" || rc2=$?
    if [ "$rc2" -eq 0 ]; then
      summary="$(summary_of "$log")"
      printf '[%s] 首次退出码=%s，重试退出码=0；%s\n' "$gate_upper" "$rc" "${summary:-（未提取到摘要）}"
      record_pass "${gate}.sh 首轮失败（退出码 ${rc}）重试通过（退出码 0；${summary:-无摘要}）"
    else
      summary1="$(summary_of "$LOG_DIR/${gate}.attempt1.log")"
      summary2="$(summary_of "$log")"
      printf '[%s] 退出码=%s（重试 %s）；首轮摘要：%s；重试摘要：%s\n' \
        "$gate_upper" "$rc2" "$rc" "${summary1:-无}" "${summary2:-无}" >&2
      record_fail "${gate}.sh 失败：首轮退出码 ${rc}，重试退出码 ${rc2}；重试摘要：${summary2:-无}"
      dump_log "$log" 40
    fi
  fi
done

# =====================================================================
# 阶段 5：真实 LLM 冒烟（可选）与 Docker 配置校验（可选）
# =====================================================================
section "阶段 5：真实 LLM 冒烟（可选）与 Docker 配置校验（可选）"

if [ -z "${LLM_API_KEY:-}" ]; then
  record_skip "未配置 LLM_API_KEY，真实 LLM 冒烟按计划可选跳过"
elif [ "${P7_LIVE_SMOKE:-0}" != "1" ]; then
  record_skip "检测到 LLM_API_KEY，但真实 LLM 冒烟为可选且未设置 P7_LIVE_SMOKE=1 明确授权，跳过（不发起外部调用）"
else
  LIVE_BASE="${LLM_BASE_URL:-https://api.openai.com/v1}"
  LIVE_MODEL="${LLM_MODEL:-gpt-4o-mini}"
  LIVE_BASE="${LIVE_BASE%/}"
  LIVE_BODY="$LOG_DIR/live-smoke.json"
  info "执行最小真实 LLM 冒烟调用（model=${LIVE_MODEL}，base=${LIVE_BASE}）"
  LIVE_CODE="$(curl -sS -m 60 -o "$LIVE_BODY" -w '%{http_code}' \
    -X POST "${LIVE_BASE}/chat/completions" \
    -H 'Content-Type: application/json' \
    -H "Authorization: Bearer ${LLM_API_KEY}" \
    -d "{\"model\":\"${LIVE_MODEL}\",\"messages\":[{\"role\":\"user\",\"content\":\"ping\"}],\"max_tokens\":5}" \
    2>"$LOG_DIR/live-smoke.err" || true)"
  [ -n "$LIVE_CODE" ] || LIVE_CODE="000"
  if [ "$LIVE_CODE" = "200" ] && python3 - "$LIVE_BODY" <<'PY'
import json, sys
try:
    with open(sys.argv[1], encoding="utf-8") as fh:
        d = json.load(fh)
    content = d["choices"][0]["message"]["content"]
    assert isinstance(content, str) and content.strip() != ""
except Exception as exc:  # noqa: BLE001
    print(f"响应校验失败: {exc}", file=sys.stderr)
    sys.exit(1)
PY
  then
    record_pass "真实 LLM 最小冒烟调用返回 HTTP 200 且 choices[0].message.content 非空"
  else
    record_fail "真实 LLM 最小冒烟调用失败（HTTP ${LIVE_CODE}，详见 ${LIVE_BODY} 与 ${LOG_DIR}/live-smoke.err）"
    dump_log "$LIVE_BODY" 10
  fi
fi

if ! command -v docker >/dev/null 2>&1; then
  record_skip "本机未安装 docker，跳过 docker compose config --quiet（可选，不计为失败）"
elif ! docker compose version >"$LOG_DIR/docker-compose-version.log" 2>&1; then
  record_skip "docker compose 插件不可用，跳过 docker compose config --quiet（可选，不计为失败）"
else
  if (cd "$ROOT_DIR" && docker compose config --quiet >"$LOG_DIR/docker-compose-config.log" 2>&1); then
    record_pass "docker compose config --quiet 通过（compose 配置语法与变量解析有效，未执行 build/up）"
  else
    record_fail "docker compose config --quiet 失败"
    dump_log "$LOG_DIR/docker-compose-config.log" 30
  fi
fi

# =====================================================================
# 阶段 6：清理检查（残留进程/端口/临时目录/仓库 data）
# =====================================================================
section "阶段 6：清理检查"

# 先移除本脚本自身临时目录，使后续残留检查覆盖全部 /tmp/agentplatform-p* 目录
rm -rf "$TMP_DIR" 2>/dev/null || true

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

port_pids() {
  local p="$1"
  if command -v lsof >/dev/null 2>&1; then
    lsof -nP -iTCP:"$p" -sTCP:LISTEN -t 2>/dev/null || true
  fi
}

project_residual_procs() {
  local pid cmdline cwd
  while read -r pid cmdline; do
    [ -n "${pid:-}" ] || continue
    if [ "$pid" = "$$" ] || [ "$pid" = "$PPID" ]; then
      continue
    fi
    if printf '%s' "$cmdline" | grep -qE -- "$ROOT_DIR|agentplatform-p[0-7]"; then
      printf '%s %s\n' "$pid" "$cmdline"
      continue
    fi
    cwd="$(readlink "/proc/$pid/cwd" 2>/dev/null || true)"
    if [ -n "$cwd" ] && printf '%s' "$cwd" | grep -qE -- "^${ROOT_DIR}(/|$)"; then
      printf '%s %s\n' "$pid" "$cmdline"
    fi
  done < <(ps -eo pid=,args= 2>/dev/null | grep -E 'bin/server|next dev|next-server|next-router-worker|chrome-headless-shell|chromium|node .*next' | grep -v grep || true)
}

kill_pid_graceful() {
  local pid="$1" i
  kill -0 "$pid" 2>/dev/null || return 0
  kill -TERM "$pid" 2>/dev/null || true
  for i in $(seq 1 25); do
    kill -0 "$pid" 2>/dev/null || return 0
    sleep 0.2
  done
  kill -KILL "$pid" 2>/dev/null || true
  sleep 0.2
  return 0
}

# 6.1 残留进程
RESIDUAL_PROCS="$(project_residual_procs || true)"
if [ -z "$RESIDUAL_PROCS" ]; then
  record_pass "无残留 server/next/chrome 等本项目后台进程"
else
  info "发现残留进程（记录并清理）："
  printf '%s\n' "$RESIDUAL_PROCS"
  while read -r pid _; do
    [ -n "${pid:-}" ] && kill_pid_graceful "$pid"
  done <<<"$RESIDUAL_PROCS"
  sleep 0.5
  REMAIN_PROCS="$(project_residual_procs || true)"
  if [ -z "$REMAIN_PROCS" ]; then
    record_pass "存在残留进程，已清理（记录：$(printf '%s' "$RESIDUAL_PROCS" | wc -l | tr -d ' ') 个进程）"
  else
    record_fail "清理后仍有残留进程：$(printf '%s' "$REMAIN_PROCS" | tr '\n' ';')"
  fi
fi

# 6.2 验收端口
OCCUPIED_PORTS=()
for p in "${ACCEPTANCE_PORTS[@]}"; do
  if port_in_use "$p"; then
    OCCUPIED_PORTS+=("$p")
  fi
done
if [ "${#OCCUPIED_PORTS[@]}" -eq 0 ]; then
  record_pass "验收端口均未监听（${ACCEPTANCE_PORTS[*]}）"
else
  info "发现被占用的验收端口（记录并尝试清理）：${OCCUPIED_PORTS[*]}"
  for p in "${OCCUPIED_PORTS[@]}"; do
    pids="$(port_pids "$p")"
    info "端口 $p 监听进程: ${pids:-unknown}"
    for pid in $pids; do
      cmdline="$(tr '\0' ' ' </proc/"$pid"/cmdline 2>/dev/null || true)"
      if printf '%s' "$cmdline" | grep -qE -- "$ROOT_DIR|agentplatform-p[0-7]|bin/server|next-server|next dev" ; then
        kill_pid_graceful "$pid"
      fi
    done
  done
  sleep 0.5
  STILL_OCCUPIED=()
  for p in "${ACCEPTANCE_PORTS[@]}"; do
    port_in_use "$p" && STILL_OCCUPIED+=("$p")
  done
  if [ "${#STILL_OCCUPIED[@]}" -eq 0 ]; then
    record_pass "存在验收端口残留，已清理（记录：${OCCUPIED_PORTS[*]}）"
  else
    record_fail "清理后端口仍被占用：${STILL_OCCUPIED[*]}"
  fi
fi

# 6.3 临时目录
RESIDUAL_TMP="$(find "$TMP_BASE" -maxdepth 1 -type d -name 'agentplatform-p[0-7].*' 2>/dev/null | sort || true)"
if [ -z "$RESIDUAL_TMP" ]; then
  record_pass "无 ${TMP_BASE}/agentplatform-p* 临时目录残留（含本脚本自身临时目录已清理）"
else
  info "发现临时目录残留（记录并清理）："
  printf '%s\n' "$RESIDUAL_TMP"
  while read -r d; do
    [ -n "${d:-}" ] && rm -rf "$d" 2>/dev/null || true
  done <<<"$RESIDUAL_TMP"
  REMAIN_TMP="$(find "$TMP_BASE" -maxdepth 1 -type d -name 'agentplatform-p[0-7].*' 2>/dev/null || true)"
  if [ -z "$REMAIN_TMP" ]; then
    record_pass "存在临时目录残留，已清理（记录：$(printf '%s' "$RESIDUAL_TMP" | wc -l | tr -d ' ') 个目录）"
  else
    record_fail "清理后仍有临时目录残留：$(printf '%s' "$REMAIN_TMP" | tr '\n' ' ')"
  fi
fi

# 6.4 仓库 data/ 残留
if [ -e "$ROOT_DIR/data" ]; then
  DATA_ITEMS="$(find "$ROOT_DIR/data" -maxdepth 2 2>/dev/null | head -n 20 | tr '\n' ' ' || true)"
  if [ "${P7_ALLOW_EXISTING_DATA:-0}" = "1" ]; then
    record_pass "仓库存在 data/ 运行数据（P7_ALLOW_EXISTING_DATA=1，视为既有运行数据，仅记录不判失败）：${DATA_ITEMS}"
  else
    record_fail "仓库存在 data/ 数据库残留（按约定仅记录不自动删除）：${DATA_ITEMS}"
  fi
else
  record_pass "仓库无 data/ 数据库残留（未创建/污染仓库 data/）"
fi

# =====================================================================
# 汇总
# =====================================================================
section "P7 验收汇总"
for line in "${RESULT_LINES[@]}"; do
  printf '%s\n' "$line"
done
printf '\n通过: %d，失败: %d，跳过: %d\n' "$PASS_COUNT" "$FAIL_COUNT" "$SKIP_COUNT"

if [ "$FAIL_COUNT" -gt 0 ]; then
  printf 'P7 验收结果: FAIL\n'
  exit 1
fi
printf 'P7 验收结果: PASS\n'
exit 0
