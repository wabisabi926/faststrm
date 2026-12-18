#!/usr/bin/env bash
# 飞牛 fnOS dev 包网关验证脚本
# 用法：sudo ./verify-fnos-gateway.sh [NAS_IP] [SOCKET_PATH]
#   NAS_IP       本机局域网 IP 或 127.0.0.1，默认 127.0.0.1
#   SOCKET_PATH  默认自动探测 /var/apps/faststrm/target/app.sock

set -uo pipefail

NAS_IP="${1:-127.0.0.1}"
SOCK="${2:-${FASTSTRM_GATEWAY_SOCKET:-}}"
FAIL=0

pass() { echo "✅ $*"; }
fail() { echo "❌ $*"; FAIL=1; }
info() { echo "ℹ️  $*"; }

if [ -z "${SOCK}" ]; then
  SOCK="$(find /var/apps/faststrm /app_data/faststrm -name app.sock -type s 2>/dev/null | head -n 1 || true)"
fi

info "NAS_IP=${NAS_IP}"
info "SOCK=${SOCK:-<not found>}"

if [ -n "${SOCK}" ] && [ -S "${SOCK}" ]; then
  MODE="$(stat -c '%a' "${SOCK}" 2>/dev/null || echo '?')"
  if [ "${MODE}" = "600" ]; then
    pass "gateway socket exists, mode 600: ${SOCK}"
  else
    fail "gateway socket mode=${MODE}, expected 600: ${SOCK}"
  fi
else
  fail "gateway socket not found or not a socket"
fi

# 1) 监听地址：只允许 IPv4，不能出现 [::] / :::
SS_OUT="$(ss -tlnp 2>/dev/null || true)"
for port in 8090 8097; do
  if echo "${SS_OUT}" | grep -Eq "(:|\\])${port}[[:space:]]"; then
    if echo "${SS_OUT}" | grep -Eq "\\[::\\]:${port}[[:space:]]|:::${port}[[:space:]]|\\[::\\]:${port}$"; then
      fail "port ${port} is listening on public IPv6"
    else
      pass "port ${port} listening (IPv4 only or expected)"
      echo "${SS_OUT}" | grep -E "(:|\\])${port}[[:space:]]" | sed 's/^/    /'
    fi
  else
    info "port ${port} not listening (8097 is optional)"
  fi
done

# 2) 8090 直接入口
ROOT_CODE="$(curl -sS -o /tmp/faststrm-root.html -w '%{http_code}' --max-time 5 "http://${NAS_IP}:8090/" || echo 000)"
if [ "${ROOT_CODE}" = "200" ]; then
  pass "8090 root HTTP 200"
else
  fail "8090 root HTTP ${ROOT_CODE}"
fi
if grep -q '<base href="/">' /tmp/faststrm-root.html 2>/dev/null; then
  pass "8090 index has <base href=\"/\">"
else
  fail "8090 index missing <base href=\"/\">"
fi

HEALTH_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 "http://${NAS_IP}:8090/api/health" || echo 000)"
if [ "${HEALTH_CODE}" = "200" ]; then
  pass "8090 /api/health HTTP 200"
else
  fail "8090 /api/health HTTP ${HEALTH_CODE}"
fi

# 3) Unix Socket 网关入口（需要 root 或 socket 所属用户）
if [ -n "${SOCK}" ] && [ -S "${SOCK}" ]; then
  GW_HEALTH="$(curl -sS --unix-socket "${SOCK}" -o /dev/null -w '%{http_code}' --max-time 5 "http://localhost/app/faststrm/api/health" || echo 000)"
  if [ "${GW_HEALTH}" = "200" ]; then
    pass "gateway /app/faststrm/api/health HTTP 200"
  else
    fail "gateway /app/faststrm/api/health HTTP ${GW_HEALTH} (需要 root 读 0600 socket?)"
  fi

  GW_BAD="$(curl -sS --unix-socket "${SOCK}" -o /dev/null -w '%{http_code}' --max-time 5 "http://localhost/api/health" || echo 000)"
  if [ "${GW_BAD}" = "404" ]; then
    pass "gateway non-prefix /api/health correctly 404"
  else
    fail "gateway non-prefix /api/health HTTP ${GW_BAD}, expected 404"
  fi

  curl -sS --unix-socket "${SOCK}" --max-time 5 "http://localhost/app/faststrm/" -o /tmp/faststrm-gateway.html || true
  if grep -q '<base href="/app/faststrm/">' /tmp/faststrm-gateway.html 2>/dev/null; then
    pass "gateway index has <base href=\"/app/faststrm/\">"
  else
    fail "gateway index missing <base href=\"/app/faststrm/\">"
  fi
fi

# 4) 直连 TCP 伪造网关 Header 不应提升权限（无 token 应仍被鉴权拒绝）
SPOOF_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 \
  -H 'X-Trim-Userid: 1000' -H 'X-Trim-Username: admin' -H 'X-Trim-Isadmin: true' \
  "http://${NAS_IP}:8090/api/settings" || echo 000)"
if [ "${SPOOF_CODE}" = "401" ] || [ "${SPOOF_CODE}" = "403" ]; then
  pass "TCP spurious X-Trim headers still rejected (HTTP ${SPOOF_CODE})"
else
  fail "TCP spurious X-Trim headers produced HTTP ${SPOOF_CODE}, expected 401/403"
fi

rm -f /tmp/faststrm-root.html /tmp/faststrm-gateway.html

if [ "${FAIL}" = "0" ]; then
  echo ""
  echo "🎉 自动检查全部通过；请继续在页面上验证登录、任务、SSE 与播放链路。"
else
  echo ""
  echo "⚠️  有检查项失败，请根据上面 ❌ 排查。"
  exit 1
fi
