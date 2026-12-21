# 飞牛 fnOS 统一网关适配方案（dev 分支）

> 状态：已在 `dev` 分支实现并在 2026-12-21 重构（含双端口 IPv4/IPv6 用户开关、统一网关 UDS→回环反代桥、manifest `os_min_version=1.1.3100`），默认桌面入口为 `faststrm.Gateway`（旧 8090 入口已设 noDisplay 隐藏，仍可通过 http://<NAS>:8090 直连回退）；待真实飞牛实机验证后合并，目标版本 v1.6.0，`main` 保持 v1.5.15。

## 1. 背景与结论

飞牛统一网关文档说明：

- 网关路径为 `/app/{appname}`，应用服务需监听 `gatewaySocket` 声明的 Unix Socket；
- 请求会先由 fnOS 校验 NAS 登录态，再转发到应用；转发路径保留 `/app/...` 前缀；
- 网关通过 `X-Trim-Userid` / `X-Trim-Isadmin` / `X-Trim-Username` 透传用户上下文；
- 独立端口服务仍可保留，端口服务不接入 NAS 登录态。

FastStrm 不能只走网关：

- `.strm` 播放 URL 由 Emby/Kodi/Infuse 服务端或播放器直接请求，通常没有 NAS 浏览器登录态；
- `/api/strm`、`/api/fs/get`、代理流、302 跳转和外部播放器唤起必须继续通过 8090 端口可达；
- 因此采用 **双入口**：8090 TCP 保留给播放/局域网客户端，Unix Socket + 网关给 UI 和系统域名访问。

## 2. 目标架构

```text
浏览器（飞牛域名）
  └─ /app/faststrm/*  → fnOS Gateway → ${TRIM_APPDEST}/app.sock → Go 服务（前缀剥离后复用同一套 handler）

Emby / Kodi / Infuse / 局域网
  └─ http://<nas>:8090/* → Go 服务（原有根路径路由）
```

两个入口共用同一套 Go handler，但信任边界不同：

| 入口 | 用户身份 | 是否信任 X-Trim-* |
|---|---|---|
| Unix Socket（网关） | fnOS 已校验，透传 Header | 是 |
| TCP 8090 | 应用 JWT | 否（必须忽略 Header） |
| TCP 8097（可选 Emby 反代） | Emby 客户端自己的认证 | 否（完全不相关） |

## 2.1 8097（Emby 反向代理）怎么处理

8097 是 FastStrm 的 **Emby 反向代理**，不是 UI/管理入口：

- 由设置 `Emby.ProxyPort` 开启，默认 `0`（不启用）；用户配置 `8097` 时，`internal/server/server.go` 会调用 `embyProxyManager.Start(cfg.Server.Host, proxyPort, embyURL, ...)`。
- 客户端（Emby 网页、Kodi、Infuse 等）必须直接连 `http://<NAS-IP>:8097`，不能连 Emby 8096，也不能改走网关。
- **不把 8097 接入统一网关**：
  1. 飞牛网关转发会保留 `/app/{appname}` 前缀，而 Emby 反代处理的是根路径 `/emby/...`、`/embywebsocket`、`/System/...` 等；大多数 Emby 客户端不支持自定义 base path。
  2. 统一网关要求 NAS 登录会话，而 Emby 客户端/播放器请求不带 NAS 浏览器 Cookie；即使强行包一层也会阻断播放与 WebSocket。
  3. 飞牛文档只给出单个 `gatewayPrefix` + `gatewaySocket` 的入口模型，没有承诺多入口/多 Socket 路由；不要假设可以给 8097 单独挂第二个网关入口。
- **安全要求**：
  - 8097 与 8090 共用 `cfg.Server.Host`，fNOS 下该值已统一归一为 `0.0.0.0`（仅 IPv4），不得出现 `[::]:8097`。
  - 该端口默认不启用；只在用户确实需要 Emby 原盘 DirectPlay 反代时开启，并在 UI/文档中明确它是独立局域网端口。
  - 若 `ProxyPort` 端口被占用，反代启动失败只记录 warning，不影响 8090 主服务。
- `manifest` 仍声明 `service_port=8090`；不把可选的 8097 写进 `service_port`，否则未启用反代时也会被 `checkport=true` 强制检查，且用户改端口后与声明不一致。

## 3. 实施阶段

### Phase 0：服务端双监听 + 前缀剥离（不切默认入口）

改动文件：

- `internal/server/server.go` / 新增 `internal/server/gateway.go`
- `FNOS/faststrm-{amd64,arm64}/cmd/main`

内容：

1. `cmd/main` 导出（同时导出历史兼容名 `FASTSTRM_GATEWAY_SOCKET`）：
   ```bash
   export FNNAS_GATEWAY_SOCKET="${TRIM_APPDEST}/app.sock"
   export FNNAS_GATEWAY_PREFIX="/app/faststrm"
   ```
   启动前由 Go 清理残留 socket（先探测是否被占用），退出/停止时清理；Socket 权限 `0666`（对齐官方 HelloFnos 示例，飞牛网关进程身份不受应用控制）。
2. Go 服务在原有 TCP 主服务之外，增加 UDS 监听：
   ```go
   net.Listen("unix", socketPath)
   // handler = 前缀校验 + 剥前缀 + httputil.ReverseProxy → http://127.0.0.1:<主服务端口>
   ```
   **不使用** go-zero `rest.Server.ServeHTTP`（其仅供测试，每次请求都会重绑路由并泄漏 shutdown 监听器）。
   反代 `FlushInterval=-1` 保证 SSE 实时刷新，并注入 `X-FastStrm-Gateway-Prefix: /app/faststrm/` 供后端 SPA 注入 `<base href>`。
3. 网关入口只接受 `/app/faststrm` 前缀并剥离后转发；非该前缀请求 404；`X-Trim-*` 随请求透传（后端仅将其用于登录限速分桶，不参与鉴权）。
4. 主服务监听决策（`internal/server/listener.go`）：
   - 通配/空（`""`/`0.0.0.0`/`::`/`[::]`）+ `network.allowWebIPv6=false`（默认）→ `tcp4 0.0.0.0:8090`（IPv4 only；Go 对 `tcp`+`0.0.0.0` 会双栈，必须显式 `tcp4`）；
   - 通配/空 + `network.allowWebIPv6=true` → `[::]:8090` 双栈（IPv4+IPv6 均可连），**重启进程后生效**；
   - `SERVER_HOST` 指定具体地址时以环境变量为准（IPv6 字面量自动补方括号，避免 go-zero `host:port` 拼接 panic）；
   - 状态接口 `GET /api/network/status` 返回 `listenAddr`/`allowWebIPv6`/`effectiveIPv6`/`restartRequired`/`source`。
5. 8097/8087 反代链路不改：继续走独立 TCP；端口由 `emby.proxyPort` 配置（**不固定**，如 8087），`emby.proxyAllowIPv6` 开关默认关、保存热重启/失败回滚；开关校验 `proxyPort` 不得与主服务端口冲突。
6. manifest 声明 `os_min_version=1.1.3100`（统一网关最低系统版本）与 `ctl_stop=true`；旧系统安装会被拦截，老用户可继续使用历史版本。

验收：

- `curl --unix-socket app.sock http://localhost/app/faststrm/api/health` 返回 200；
- 8090 端口原有接口全部不变；
- 停止/启动后 socket 文件被正确清理。

### Phase 1：前端 base / API 基址适配

改动文件：

- `frontend/src/lib/axios.ts`
- `frontend/src/lib/sse.ts`
- `frontend/vite.config.ts`（如需要）

内容：

1. `API_BASE_URL` 支持运行时推导：
   - 当前路径以 `/app/faststrm` 开头 → 使用 `/app/faststrm`；
   - 否则保持 `''`（现有 8090 根路径行为）。
2. SSE / EventSource 地址同样使用运行时基址。
3. 静态资源路径使用相对 base 或运行时注入 `<base>`，确保同一份嵌入资源在根路径和 `/app/faststrm` 下都能加载。
4. 登录跳转、404/刷新、`HX-Trigger` 等不能硬编码 `/`。

验收：

- 用网关入口打开 UI：静态资源、登录、任务页、设置页、SSE 正常；
- 用 `http://<nas>:8090/` 打开 UI：行为与 v1.5.15 一致。

### Phase 2：网关身份与鉴权边界

改动文件：

- `internal/server/middleware/*` 或新增 `internal/server/middleware/gateway.go`
- `internal/handler/auth*.go`

内容：

1. 只在 Unix Socket 入口读取 `X-Trim-Userid` / `X-Trim-Isadmin` / `X-Trim-Username`。
2. TCP 8090 入口强制忽略这些 Header，防止伪造管理员。
3. 第一阶段保留应用自己的 JWT 登录（网关入口仍是双重登录），仅把 Header 用于审计和用户展示。
4. 第二阶段可选做 SSO：Unix Socket 入口根据可信 Header 自动建立应用会话；必须绑定连接/会话到 `X-Trim-Userid`，WebSocket/SSE 建连后不信任客户端自报用户 ID。

验收：

- 通过 TCP 伪造 `X-Trim-Isadmin: true` 无法获得管理员权限；
- 网关入口 Header 正确映射到应用用户；
- 管理接口仍能按用户/管理员权限拒绝越权。

### Phase 3：流式与播放链路验证

必须实测，不能假设网关行为等同于直连：

1. SSE 长连接：任务进度持续推送，不缓冲、不超时断开；
2. `/api/strm` 302：仍返回可直接播放的 115 直链；
3. 代理流：大文件 Range 请求、拖动进度条、并发打满时不中断；
4. 外挂字幕加载；
5. Emby/Kodi 实际播放 `.strm`。

若网关对大流/302 不友好，则明确文档化：**UI/管理走网关，播放流量继续走 8090**，并让后端生成的 STRM URL 始终使用 `strmPrefix`（8090），不因为 UI 从网关访问而改写。

## 4. 飞牛包配置

`FNOS/faststrm-*/app/ui/config` 新增第二个入口（不删除原入口）：

```json
"faststrm.Gateway": {
  "title": "FastStrm",
  "icon": "images/icon_{0}.png",
  "type": "iframe",
  "protocol": "",
  "gatewayPrefix": "/app/faststrm",
  "gatewaySocket": "app.sock",
  "url": "/app/faststrm",
  "allUsers": false,
  "control": {
    "accessPerm": "readonly"
  }
}
```

文档规则核对：

- 网关入口的 `protocol` / `port` 会被 fnOS 忽略；路由只由 `gatewayPrefix` + `gatewaySocket` 决定。
- `gatewayPrefix` 使用 `/app/faststrm`，不带点号，版本之间保持稳定。
- `gatewaySocket` 只填 `app.sock`，Socket 位于 `${TRIM_APPDEST}`（target 目录）下。
- 网关只校验 NAS 登录态并转发 `X-Trim-Userid` / `X-Trim-Isadmin` / `X-Trim-Username`，**不负责业务权限**；应用仍需 JWT/用户/管理员校验。
- 原有 `faststrm.Application`（`type: url`，`port: 8090`，`url: /`）继续保留但设置 `noDisplay: true` 隐藏并改名「FastStrm（直连 8090）」，仅作直连回退；8097 不配置任何网关入口。
- 网关入口 `allUsers: false` + `control.accessPerm: readonly`：普通 NAS 用户看不到图标，仅管理员可用。

- `manifest` 的 `service_port=8090`、`checkport=true` 保持不变；
- `desktop_applaunchname=faststrm.Gateway`：桌面默认入口已切到统一网关；
- `platform` / `share_dirs` / `privilege` 不变。

## 5. 测试矩阵

| 场景 | 期望 |
|---|---|
| Unix Socket `/app/faststrm/api/health` | 200 |
| Unix Socket `/api/health`（无前缀） | 404 |
| TCP 8090 `/api/health` | 200，行为不变 |
| TCP 伪造 `X-Trim-Isadmin: true` | 无效 |
| 网关 UI 静态资源、SPA 刷新 | 正常 |
| 网关登录、任务、设置、SSE | 正常 |
| 8090 直接访问 UI | 与 v1.5.15 一致 |
| `/api/strm` 302 与代理流 | 正常 |
| Emby/Kodi 播放 STRM | 正常 |
| 启用 8097 后 `ss -tlnp` | 只出现 `0.0.0.0:8097`，无 `[::]:8097` |
| 启用 8097 后 Emby 客户端连接 8097 | 播放/原盘 DirectPlay/WebSocket 正常 |
| 8097 与 8090 同时监听 | 互不冲突 |
| 启动/停止后 socket 文件 | 不残留 |

## 6. 风险与回滚

- 风险：前缀处理影响所有路由；前端 base 处理不当会造成资源 404；网关对长连接/大流行为不确定；Header 信任边界错误会造成越权。
- 回滚：不切换 `desktop_applaunchname`，不删除 8090 入口；dev 分支任一步失败即停止，不合并 main。
- 灰度：先在 dev 分支内部验证，再考虑在飞牛开发者中心用一个测试包验证，最后才进入正式发版。

## 7. 完成判定

满足以下条件才认为可以进入 v1.6.0：

1. Phase 0~3 全部通过；
2. `main` 上的 v1.5.15 审核结果不受影响；
3. 8090 直连和网关入口都能使用；
4. 播放链路无回归；
5. 明确文档说明两种入口的用途和安全边界。
