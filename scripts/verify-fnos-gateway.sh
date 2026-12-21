#!/usr/bin/env bash
# 飞牛 fnOS 网关 + 双端口 IPv4/IPv6 验证脚本
# 用法：sudo ./verify-fnos-gateway.sh [NAS_IP] [SOCKET_PATH] [SETTINGS_JSON]
#   NAS_IP         本机局域网 IP 或 127.0.0.1，默认 127.0.0.1
#   SOCKET_PATH    默认自动探测 /var/apps/faststrm/target/app.sock
#   SETTINGS_JSON  默认 /app_data/faststrm/config/settings.json（用于读取 proxyPort 与 IPv6 开关）
#
# 说明：脚本只读检查，不会修改任何配置；IPv6 开关以 settings.json 中的配置为准：
#   network.allowWebIPv6（8090） / emby.proxyAllowIPv6 + emby.proxyPort（反代，如 8087）

set -uo pipefail

NAS_IP="${1:-127.0.0.1}"
SOCK="${2:-${FNNAS_GATEWAY_SOCKET:-${FASTSTRM_GATEWAY_SOCKET:-}}}"
SETTINGS_JSON="${3:-/app_data/faststrm/config/settings.json}"
FAIL=0

pass() { echo "✅ $*"; }
fail() { echo "❌ $*"; FAIL=1; }
info() { echo "ℹ️  $*"; }

if [ -z "${SOCK}" ]; then
  SOCK="$(find /var/apps/faststrm /app_data/faststrm -name app.sock -type s 2>/dev/null | head -n 1 || true)"
fi

# ---- 读取 settings.json 中的端口与 IPv6 开关（python3 优先，否则 grep 兜底） ----
ALLOW_WEB_V6="false"
ALLOW_PROXY_V6="false"
PROXY_PORT="0"
if [ -r "${SETTINGS_JSON}" ]; then
  if command -v python3 >/dev/null 2>&1; then
    eval "$(python3 - "${SETTINGS_JSON}" <<'PY'
import json, sys
try:
    s = json.load(open(sys.argv[1], encoding="utf-8"))
except Exception:
    s = {}
net = s.get("network") or {}
emby = s.get("emby") or {}
print("ALLOW_WEB_V6=%s" % ("true" if net.get("allowWebIPv6") else "false"))
print("ALLOW_PROXY_V6=%s" % ("true" if emby.get("proxyAllowIPv6") else "false"))
print("PROXY_PORT=%d" % int(emby.get("proxyPort") or 0))
PY
)"
  else
    grep -q '"allowWebIPv6"[[:space:]]*:[[:space:]]*true' "${SETTINGS_JSON}" && ALLOW_WEB_V6="true"
    grep -q '"proxyAllowIPv6"[[:space:]]*:[[:space:]]*true' "${SETTINGS_JSON}" && ALLOW_PROXY_V6="true"
    PROXY_PORT="$(grep -oE '"proxyPort"[[:space:]]*:[[:space:]]*[0-9]+' "${SETTINGS_JSON}" | grep -oE '[0-9]+$' | head -n 1 || echo 0)"
  fi
else
  info "未找到 ${SETTINGS_JSON}，按默认（IPv6 全关、无反代端口）检查"
fi

info "NAS_IP=${NAS_IP}"
info "SOCK=${SOCK:-<not found>}"
info "allowWebIPv6=${ALLOW_WEB_V6}  proxyAllowIPv6=${ALLOW_PROXY_V6}  proxyPort=${PROXY_PORT}"

# ---- 1) Socket 权限（官方示例 0666，允许飞牛网关进程连接） ----
if [ -n "${SOCK}" ] && [ -S "${SOCK}" ]; then
  MODE="$(stat -c '%a' "${SOCK}" 2>/dev/null || echo '?')"
  if [ "${MODE}" = "666" ]; then
    pass "gateway socket exists, mode 666: ${SOCK}"
  else
    fail "gateway socket mode=${MODE}, expected 666: ${SOCK}（非 666 时飞牛网关可能无法连接）"
  fi
else
  fail "gateway socket not found or not a socket"
fi

# ---- 2) 监听矩阵：8090 与反代端口（按开关检查 IPv4/IPv6） ----
SS_OUT="$(ss -lntp 2>/dev/null || true)"
SS_V6="$(ss -6lntp 2>/dev/null || true)"

check_port() {
  local port="$1" allow_v6="$2" label="$3"
  if echo "${SS_OUT}" | grep -Eq "(:|\\])${port}[[:space:]]"; then
    pass "${label} ${port} listening:"
    echo "${SS_OUT}" | grep -E "(:|\\])${port}[[:space:]]" | sed 's/^/    /'
  else
    fail "${label} ${port} not listening"
    return
  fi
  if echo "${SS_V6}" | grep -Eq "(:|\\])${port}[[:space:]]"; then
    if [ "${allow_v6}" = "true" ]; then
      pass "${label} ${port} IPv6 enabled (switch on):"
      echo "${SS_V6}" | grep -E "(:|\\])${port}[[:space:]]" | sed 's/^/    /'
    else
      fail "${label} ${port} has IPv6 listener but switch is off"
    fi
  else
    if [ "${allow_v6}" = "true" ]; then
      fail "${label} ${port} switch is on but no IPv6 listener (是否未重启？)"
    else
      pass "${label} ${port} has no IPv6 listener (switch off)"
    fi
  fi
}

check_port 8090 "${ALLOW_WEB_V6}" "web(8090)"
if [ "${PROXY_PORT}" -gt 0 ] 2>/dev/null; then
  check_port "${PROXY_PORT}" "${ALLOW_PROXY_V6}" "emby-proxy"
else
  info "emby.proxyPort=0（反代未启用）"
fi

# ---- 3) 8090 直接入口 ----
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

# ---- 4) Unix Socket 网关入口（需要 root 或 socket 所属用户） ----
if [ -n "${SOCK}" ] && [ -S "${SOCK}" ]; then
  GW_HEALTH="$(curl -sS --unix-socket "${SOCK}" -o /dev/null -w '%{http_code}' --max-time 5 "http://localhost/app/faststrm/api/health" || echo 000)"
  if [ "${GW_HEALTH}" = "200" ]; then
    pass "gateway /app/faststrm/api/health HTTP 200"
  else
    fail "gateway /app/faststrm/api/health HTTP ${GW_HEALTH} (检查主服务 8090 是否存活)"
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
  GW_LOGO="$(curl -sS --unix-socket "${SOCK}" -o /dev/null -w '%{http_code}' --max-time 5 "http://localhost/app/faststrm/logo.png" || echo 000)"
  if [ "${GW_LOGO}" = "200" ]; then
    pass "gateway /app/faststrm/logo.png HTTP 200"
  else
    fail "gateway /app/faststrm/logo.png HTTP ${GW_LOGO}"
  fi
fi

# ---- 5) 直连 TCP 伪造网关 Header 不应提升权限 ----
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
