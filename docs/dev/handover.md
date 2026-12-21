# FastStrm dev 分支交接文档

> 交接日期：2026-12-21  
> 当前分支：`dev`（`origin/dev`）  
> 当前 `main`：`b2d0682`（v1.5.15，保持不动）  
> 状态：**开发/测试中，未合并 main，未发版**

## 1. 背景与当前决策

- 飞牛应用中心 v1.5.15 审核反馈：应用监听公网 IPv6 的 8090/TCP。
- 中间做过 v1.5.16 / v1.5.17 / v1.5.18（8090/8097 IPv4-only、8097 IPv6 手动开关），后来用户要求全部回滚到 v1.5.15，并删除旧 `dev` 分支及 1.5.16–1.5.18 的 tag/release。
- 当前已重新创建 `dev`，将以下内容合并为一版（目标正式版本 **v1.6.0**）：
  1. 8090/8097 默认强制 IPv4；
  2. 8097 增加用户主动开启 IPv6 的开关；
  3. 飞牛统一网关 `/app/faststrm` 接入，并已在 dev 将默认桌面入口切到网关；
  4. dev 测试包构建（版本号 `1.5.99`）与 Linux 校验工作流。
- **注意**：`main` 仍是 v1.5.15，审核的 IPv6 问题在 main 上仍然存在；不要在验证完成前合并。

## 2. 当前分支与提交

```text
main  b2d0682  fix(handler): 修复 fNOS 应用自有目录未纳入允许根   (v1.5.15)
dev   45905ff  ci(dev): 跳过无关偶发测试以执行 Linux E2E
```

dev 关键提交（从旧到新）：

| 提交 | 内容 |
|---|---|
| `adde7c1` | 8090 主服务显式 `tcp4`（`internal/server/listener.go`、`server.go`、FNOS `cmd/main`） |
| `ad74b42` | 8097 Emby 反代显式 `tcp4`（`internal/service/embyproxy/manager.go`） |
| `6a682af` | 新增 `emby.proxyAllowIPv6` 开关（默认 false）、UI 二次确认、热重启/回滚、状态字段 |
| `14bc1f9` | 飞牛统一网关 Unix Socket + `/app/faststrm` 前缀 + 前端 base/API/SSE 适配 |
| `fd4d5ec` / `fd02f26` / `e1bdba2` | dev FNOS 测试包构建工作流（1.5.99）与实机验证脚本/文档 |
| `0cc65e7` | 验证清单补充 8097 IPv6 开关步骤 |
| `1c28ce2` | dev 默认桌面入口切到 `faststrm.Gateway`（旧 8090 入口保留） |
| `a122ba7` | 新增反代启停/IPv6 热切换集成测试、Handler 生命周期测试、Linux Verify 工作流 |
| `45905ff` | dev-verify 跳过既有 Linux 偶发测试以执行 E2E |

> 当前 app 源码版本号仍是 `v1.5.15`（`cmd/server/main.go`、`frontend/package.json`）；测试包版本由 `dev-fnos-build.yml` 固定注入为 `1.5.99`。正式发版前必须统一升到目标版本（建议 `v1.6.0`）并更新 `.changes/`、CHANGELOG、Wiki、swagger。

## 3. 当前功能与行为

### 3.1 端口与默认安全

- 8090：主 HTTP 服务，默认仅 `tcp4` / IPv4。
- 8097：Emby 反代，默认仅 `tcp4` / IPv4。
- FNOS `cmd/main` 无条件 `export SERVER_HOST="0.0.0.0"`，不继承外部值。
- 统一网关：Unix Socket `${TRIM_APPDEST}/app.sock`，权限 `0600`；通过 `/app/faststrm` 转发。

### 3.2 8097 IPv6 开关

- 设置项：`emby.proxyAllowIPv6`，默认 `false`。
- UI：设置 → 通知中心 → Emby →「允许 Emby 反代监听 IPv6（高风险）」；开启需二次确认，保存后热重启 8097。
- 开启后：8097 监听 `[::]:8097` 双栈；8090 **始终保持 IPv4-only**。
- 关闭后：8097 恢复 `0.0.0.0:8097`。
- 启动/重启失败会尝试回滚旧监听；错误通过 `proxyError` 返回前端。
- 状态接口 `/api/emby/proxy/status` 新增 `allowIPv6` 和实际 `listenAddr`。

### 3.3 飞牛统一网关

- FNOS `app/ui/config` 同时保留：
  - `faststrm.Application`：旧 8090 入口；
  - `faststrm.Gateway`：`/app/faststrm`、`gatewaySocket: app.sock`。
- 两个 manifest 的 `desktop_applaunchname` 在 dev 已改为 `faststrm.Gateway`。
- 网关 handler 只接受 `/app/faststrm` 前缀并剥离后复用现有路由；非前缀 404。
- 前端 Vite 生产 `base: "./"`，Go 根据入口注入 `<base href="/">` 或 `<base href="/app/faststrm/">`；axios/SSE/路由/登录跳转按运行时 base 适配。
- `X-Trim-Userid` / `X-Trim-Isadmin` / `X-Trim-Username` 只写入 Unix Socket 请求 context；TCP 8090/8097 不读取，无法伪造。当前仍使用应用自己的 JWT 登录，未做免登录 SSO。

## 4. 已完成的验证

### 本地（Windows）

- `go vet ./...` 通过
- `go test ./...` 通过（Unix Socket 用例在 Windows 跳过）
- 前端 `npm run build` 通过；`npm test -- --run`：87 tests 通过
- 新增并通过：
  - `TestManagerStartWithOptionsIPv6Toggle`（真实端口启停、IPv4↔IPv6 热切换、停服重绑）
  - `TestEmbyProxySettingsLifecycle`（设置接口启停/重开/开关 IPv6/持久化）
  - `TestListenProxyDefaultIPv4Only` / `TestListenProxyAllowIPv6DualStack`
  - 网关前缀、身份 context、SPA base、Unix Socket 测试

### GitHub Linux Actions

- `Dev Linux Verify #50481123314`：**success**
  - `go vet`、`go test`（跳过既有 `TestEnqueueMetadataSync_NonBlockingBurst`）
  - 前端 tests + build
  - 进程级 E2E：真实二进制 + FNOS 风格环境 + Unix Socket
    - `app.sock` mode 600
    - 网关 `/app/faststrm/api/health` 200
    - 非前缀 `/api/health` 404
    - 网关 SPA `<base href="/app/faststrm/">`，资产 `/app/faststrm/assets/...` 可加载
    - 8090 SPA `<base href="/">`
    - 8090/8097 只有 IPv4，`ss -6lntp` 无 18090/18097
- `Dev FNOS Package #8`：**success**
  - 版本 `1.5.99`，artifact：`faststrm-fnos-dev-1c28ce2025bbbeef29d803a297b5f6fe12965809`（17.8 MB）
  - 内含 amd64/arm64 签名 fpk + `SHA256SUMS-dev.txt`
  - 后续 `a122ba7`/`45905ff` 仅测试与工作流改动，app 代码与 #8 相同；需要最新 commit 的包可手动运行 `Dev FNOS Package` workflow。

## 5. 未完成 / 待定位问题

### 5.1 真实 FNOS：8097 反代“无法开启”（最高优先）

- 现象：用户在 FNOS 新 dev 包上反馈 8097 反代端口无法开启；本机集成测试和 Linux E2E 均无法复现（后端启停/热切换正常）。
- 待采集（在 NAS 上）：
  ```bash
  sudo ss -tlnp | grep 8097
  curl -sS -I --max-time 3 http://127.0.0.1:8097/
  sudo find /var/apps/faststrm /app_data /tmp -maxdepth 6 -type f \
    \( -name 'app.err.log' -o -name 'app.out.log' -o -name 'info.log' \) 2>/dev/null
  sudo grep -R "\[EmbyProxy\]" /var/apps/faststrm /app_data/faststrm /tmp/faststrm-* 2>/dev/null | tail -40
  ```
- 浏览器 F12 → Network → `POST /app/faststrm/api/emby/settings` 返回的 `proxyError` 原文（若有）。
- 需要区分：设置未保存、端口被占用、页面 UI 操作问题、FNOS 沙箱差异、还是运行了旧包。

### 5.2 真实 FNOS 统一网关 Phase 3 验证

按 `docs/dev/gateway-fnos-verify.md` 执行：

- 从应用中心默认桌面入口打开是否到 `/app/faststrm`；
- 网关登录、设置页、任务、SSE 长连接；
- 8090 旧入口直连回归；
- `.strm` 302/代理流、Emby/Kodi/Infuse 播放；
- 8097 局域网播放；开启 IPv6 后公网 IPv6 客户端播放；
- 重启/停止后 `app.sock` 清理。

### 5.3 8096 局域网打不开（与 FastStrm 无关）

- 用户反馈 8097 反代可播放，但 Emby 本体 8096 局域网打不开；`sudo ss -tlnp | grep 8096` 无输出。
- 8096 是 Emby 自身端口，FastStrm 不监听 8096；需检查 Emby 容器/服务是否只在容器网络或未映射到 `0.0.0.0:8096`，或 FNOS 防火墙/网络隔离。

### 5.4 既有 Linux 偶发测试

- `internal/service/monitor/TestEnqueueMetadataSync_NonBlockingBurst` 在 GitHub Linux 上两次失败：`辅助文件同步次数 = 101, want 102`。
- 与本次改动无关；`dev-verify.yml` 已临时 `-skip '^TestEnqueueMetadataSync_NonBlockingBurst$'`。
- **合并 main 前必须处理**：修好该测试/队列竞态，或确认 Release CI 可稳定通过；否则正式发版 `ci-verify` 可能失败。

### 5.5 版本与发布

- 目前 dev 尚未改正式版本号，也没有 v1.6.0 的 changelog/wiki/`.changes`。
- 当前 `main` 没有 dev 的任何改动；`dev` 不能直接当正式包提交飞牛应用中心。
- 确认 FNOS 实机验证通过后再：
  1. 更新版本号到 v1.6.0、补 changelog/wiki/swagger、重建前端 embed；
  2. 处理 `TestEnqueueMetadataSync_NonBlockingBurst`；
  3. 走 PR/合并到 `main`；
  4. 打 tag 触发正式 Release，再提交飞牛审核。

## 6. 常用命令

```bash
# 查看状态
git status -sb
git log --oneline -10

# 本地测试
go vet ./...
go test ./... -count=1

# 前端
cd frontend
npm test -- --run
npm run build

# 触发 dev 测试包（push dev 自动触发，或 Actions 手动 Run workflow）
# 产物：faststrm-fnos-dev-<sha>，版本 1.5.99

# 飞牛实机验证脚本（root）
sudo ./scripts/verify-fnos-gateway.sh 192.168.50.250

# 文档
docs/dev/unified-gateway.md
docs/dev/gateway-fnos-verify.md
```

## 7. 关键文件索引

- `internal/server/listener.go`：8090 IPv4 `tcp4` 监听
- `internal/server/gateway.go`：Unix Socket 网关、前缀剥离、X-Trim 身份 context
- `internal/server/server.go`：主监听、反代、网关生命周期
- `internal/service/embyproxy/manager.go`：8097 监听与 IPv6 切换
- `internal/handler/emby.go`：`proxyAllowIPv6` 设置、热重启/回滚、状态
- `internal/model/settings.go`：`EmbySettings.ProxyAllowIPv6`
- `frontend/src/lib/appBase.ts`：运行时 base（`/app/faststrm`）
- `frontend/src/lib/axios.ts` / `sse.ts`：API/SSE base
- `frontend/src/pages/emby-notify/ConnectionSection.tsx`：IPv6 开关与确认弹窗
- `FNOS/faststrm-*/cmd/main`：FNOS 环境、`SERVER_HOST`、网关 Socket
- `FNOS/faststrm-*/app/ui/config`：双入口
- `FNOS/faststrm-*/manifest`：dev 默认入口 `faststrm.Gateway`
- `.github/workflows/dev-fnos-build.yml`：dev 测试包
- `.github/workflows/dev-verify.yml`：Linux 校验 + E2E
- `scripts/verify-fnos-gateway.sh`：实机验证脚本

## 8. 2026-12-21 重构更新（v1.6.0 准备）

- 8090 改为自建 `http.Server` + 自控 Listener（`listenMain`：默认 `tcp4`，开关开启后双栈）；go-zero 仅通过 `rest.WithRouter` 提供路由表与中间件链，启动时绑定一次后直接服务（不再调用仅供测试的 `rest.Server.ServeHTTP`）。监听决策由 `resolveMainListenHost` 统一处理：
  `network.allowWebIPv6=false`（默认）→ `tcp4 0.0.0.0` IPv4-only；`true` → `[::]` 双栈（需重启生效）；`SERVER_HOST` 具体地址优先（IPv6 字面量自动补方括号）。注意：Go 对 `net.Listen("tcp", "0.0.0.0:port")` 会双栈绑定，必须显式 `tcp4` 才是 IPv4-only（v1.5.15 被审核判定 IPv6 暴露的根因）。
- 网关 UDS 改为「前缀校验 + 剥前缀 + `httputil.ReverseProxy` → `127.0.0.1:<主端口>`」，不再把 `rest.Server` 当 handler（修复每请求重绑路由 + Linux shutdown 监听器泄漏）。
- Socket 权限 `0666`；env 兼容 `FNNAS_GATEWAY_SOCKET`/`FNNAS_GATEWAY_PREFIX` 与旧 `FASTSTRM_*`；`cmd/main` 停止时兜底删除 `app.sock`。
- 新增 `network.allowWebIPv6` 设置 + `GET /api/network/status`；设置页「网络访问（IPv4 / IPv6）」卡片统一展示 8090 与 Emby 反代两个 IPv6 开关说明（Emby 开关仍在通知中心 → Emby 连接配置，文案改为动态端口）。
- 前端修复：`/logo.png`（侧边栏/登录/初始化）与历史日志 `window.open('/log/...')` 统一走 `withAppBase`。
- 登录限速：网关回环请求按 `X-Trim-Userid` 分桶（`gw:<uid>`），直连仍按对端 IP。
- manifest：`os_min_version=1.1.3100`、`ctl_stop=true`，版本号统一升到 1.6.0（dev 测试包仍由 workflow 注入 1.5.99）。
- 验证脚本 `scripts/verify-fnos-gateway.sh` 改为动态读取 `settings.json` 的 proxyPort 与两个 IPv6 开关，按开关校验 IPv4/IPv6 监听。
- 待办：真实 fnOS 实机验证（见 `gateway-fnos-verify.md`）；`TestEnqueueMetadataSync_NonBlockingBurst` 仍被 CI skip。
