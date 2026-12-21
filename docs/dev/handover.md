# FastStrm dev 分支交接文档

> 交接日期：2026-12-21  
> 当前分支：`dev`（`origin/dev`，最新提交 `4a15ada1`，所有改动已提交推送）  
> 当前 `main`：`b2d0682`（v1.5.15）  
> 状态：**v1.6.0 已完成，dev 测试包经飞牛实机 + Edge 网关复测全绿（见第 17 节）；待用户确认后合并 main、打 tag、发版与提交应用中心**。工作区仅有 `.workbuddy/` 记忆目录，无待提交代码。

---

## 1. 背景与结论

- 飞牛应用中心审核反馈：v1.5.15 监听公网 IPv6 的 8090/TCP。
- **根因已定位**：Go 对 `net.Listen("tcp", "0.0.0.0:port")` 会按通配地址选 IPv6 双栈（Windows 实测 `Addr=[::]:port`，Linux 同样逻辑）。所以仅写 `0.0.0.0` 不等于 IPv4-only，必须显式 `tcp4`。
- dev 分支已完成整改并通过飞牛实机复测；正式版本为 **v1.6.0**，合并 main 后审核问题即被修复。
- dev 测试包版本号固定为 `1.5.99`（纯数字，便于 fnpack 签名），仅用于实机验证，**不要提交应用中心**；发版包由 tag 触发 Release 产出。

## 2. 分支与提交

```text
main  b2d0682  fix(handler): 修复 fNOS 应用自有目录未纳入允许根   (v1.5.15)
dev   4a15ada1  revert(settings): Emby 通知开关回到播放页 Webhook 区块   (v1.6.0，实机复测通过)
```

dev 关键提交（从旧到新）：

| 提交 | 内容 |
|---|---|
| `adde7c1` / `ad74b42` | 8090 / 8097 显式 `tcp4` |
| `6a682af` | `emby.proxyAllowIPv6` 开关（默认 false）、二次确认、热重启/回滚、状态字段 |
| `14bc1f9` | 飞牛统一网关 Unix Socket + `/app/faststrm` 前缀 + 前端 base/API/SSE 适配 |
| `1c28ce2` | dev 默认桌面入口切到 `faststrm.Gateway` |
| `a122ba7` | 反代启停/IPv6 热切换集成测试、Handler 生命周期测试、Linux Verify 工作流 |
| `2fc1043` | 重构：8090 自控 Listener + 双端口 IPv6 开关 + 网关 UDS→回环反代桥 + manifest 字段 + 版本 1.6.0 |
| `60a6343` | 修正双栈 E2E 断言（Linux `ss -4` 不列 IPv4 映射地址） |
| `d973743` | 修复 `TestEmbyProxySettingsLifecycle` 端口被并行测试抢占的偶发失败 |
| `8fcde60` | 修复 `pumpMetadataBacklog` 丢失唤醒 + 新增 `publicBaseUrl` + FNOS 入口收敛 |
| `b0431c81` / `0d6e62e0` | IPv6 策略收紧、设置精简、常规页 STRM 生成顺序与回调说明 |
| `2c70c32f` → `b362e59d` | 设置中心重构（单入口六分组）→ 按业务域定稿，统一保存与集中 IPv6 开关 |
| `ad1caf88` / `b02f0489` | 按效果图扁平化 → 网络中心并入基础页，侧边栏收敛为 5 项 |
| `ccc83691` / `980be94a` | Cookie 巡检并入监控与巡检、账号页改名 → 基础页删访问区块、回调地址收进高级选项 |
| `b08e2eac` / `4a15ada1` | Emby 通知开关移入通知中心 → 撤回，回到播放页 Webhook 区块（最终状态） |

源码版本号已统一为 `v1.6.0`（`cmd/server/main.go`、`frontend/package.json`、`FNOS/*/manifest`）；dev 测试包仍由 workflow 注入 `1.5.99`。

## 3. 当前功能与行为

### 3.1 端口与默认安全

- 8090：主 HTTP 服务；默认 `tcp4 0.0.0.0`，仅 IPv4。
- 8097（或用户配置的 `emby.proxyPort`）：Emby 反代；默认 `tcp4 0.0.0.0`，仅 IPv4。
- `listenMain`（`internal/server/listener.go`）决策：
  - 通配/空（`""`/`0.0.0.0`/`::`/`[::]`）+ `network.allowWebIPv6=false` → `tcp4 0.0.0.0`；
  - 通配/空 + `allowWebIPv6=true` → `[::]` 双栈；
  - `SERVER_HOST` 指定具体地址时以环境变量为准（IPv6 字面量自动补方括号）。
- 主服务使用自建 `http.Server` + Listener；go-zero 只通过 `rest.WithRouter` 提供路由表和中间件链，启动时绑定一次后直接服务，**不调用**仅供测试的 `rest.Server.ServeHTTP`（每请求重绑路由 + Linux shutdown 监听器泄漏）。

### 3.2 IPv6 开关

- `network.allowWebIPv6`（8090）：默认 false；设置 → 基础设置 →「网络访问（IPv4 / IPv6）」；二次确认后保存；**必须重启进程生效**；`GET /api/network/status` 返回 `listenAddr`/`effectiveIPv6`/`restartRequired`/`source`。
- `emby.proxyAllowIPv6`（反代）：默认 false；通知中心 → Emby 连接配置；二次确认后保存，**热重启立即生效**，失败回滚旧监听并通过 `proxyError` 返回；`GET /api/emby/proxy/status` 返回 `listenAddr`/`allowIPv6`。
- `proxyPort` 校验：不得等于主服务端口（默认 8090）。
- 登录限速：网关回环请求按 `X-Trim-Userid` 分桶（`gw:<uid>`）；直连仍按 TCP 对端 IP，伪造 `X-Trim-*` 无效。

### 3.3 飞牛统一网关

- Socket：`${TRIM_APPDEST}/app.sock`（实机为 `/vol1/@appcenter/faststrm/app.sock`），权限 **0666**（对齐官方 HelloFnos 示例，飞牛网关进程身份不受应用控制）。
- 环境变量：`FNNAS_GATEWAY_SOCKET` / `FNNAS_GATEWAY_PREFIX`（兼容旧 `FASTSTRM_*`）；前缀默认 `/app/faststrm`；`cmd/main` 停止时兜底删除 socket。
- 网关 handler：前缀校验 + 剥离 + `httputil.ReverseProxy` → `http://127.0.0.1:<主端口>`；`FlushInterval=-1` 保证 SSE；注入 `X-FastStrm-Gateway-Prefix` 供 SPA 注入 `<base href="/app/faststrm/">`；非前缀请求 404。
- 入口配置（`FNOS/*/app/ui/config`）：
  - `faststrm.Gateway`：桌面默认入口，`allUsers: false` + `control.accessPerm: readonly`；
  - `faststrm.Application`：旧 8090 入口，`noDisplay: true` 隐藏，改名“FastStrm（直连 8090）”，仍可直连 `http://<NAS_IP>:8090`。
- manifest：`os_min_version=1.1.3100`、`ctl_stop=true`。

### 3.4 其他设置

- `publicBaseUrl`：顶层设置（默认空，http/https 校验并去尾斜杠）；用于页面生成 Emby / Telegram 回调地址；`getWebhookOrigin(publicBaseUrl)` 优先使用，留空时在网关下回退 `http://hostname:8090`、根路径下回退当前 origin。不影响 STRM 前缀。
- STRM 前缀兜底：`allowWebIPv6` 开启且无可用 IPv4 时，可回退到本机公网 IPv6（`ResolveStrmPrefixWithIPv6`）。
- 前端：`/logo.png`（侧边栏/登录/初始化）与历史日志 `window.open('/log/...')` 统一走 `withAppBase`。

## 4. 关键文件清单

| 文件 | 作用 |
|---|---|
| `internal/server/listener.go` | `resolveMainListenHost` / `listenMain`（tcp4 强制 IPv4） |
| `internal/server/server.go` | 主服务启动、路由绑定、netinfo 快照、优雅退出 |
| `internal/server/gateway.go` | UDS 网关反代桥、socket 权限、前缀归一 |
| `internal/service/netinfo/netinfo.go` | 实际监听快照，供状态接口判断 `restartRequired` |
| `internal/handler/network.go` | `GET /api/network/status` |
| `internal/handler/emby.go` | 设置读写（network/publicBaseUrl）、反代端口冲突校验 |
| `internal/service/monitor/event_metadata.go` | `pumpMetadataBacklog`（丢失唤醒修复） |
| `internal/web/spa.go` | 按网关注入的 header 注入 `<base>` |
| `frontend/src/pages/settings/BasicSettingsTab.tsx` | 网络访问卡片（8090 IPv6 开关、publicBaseUrl） |
| `frontend/src/pages/emby-notify/ConnectionSection.tsx` | Emby 反代 IPv6 开关（动态端口文案） |
| `frontend/src/lib/appBase.ts` | base 路径与 `getWebhookOrigin` |
| `FNOS/faststrm-*/app/ui/config` | 飞牛入口配置 |
| `FNOS/faststrm-*/cmd/main` | 环境变量、socket 路径、停止清理 |
| `.github/workflows/dev-verify.yml` | Linux 校验（含 `-race`、双开关 E2E） |
| `.github/workflows/dev-fnos-build.yml` | dev 测试包构建（1.5.99） |
| `scripts/verify-fnos-gateway.sh` | 飞牛实机验证脚本（动态读取 settings.json 的 proxyPort 与开关） |

## 5. 验证记录

### 5.1 本地 / CI（commit `8fcde60`）

- `go vet ./...`、`go test ./...` 通过；前端 `tsc --noEmit` 通过，`npm test -- --run` 90 tests 通过，`npm run build` 通过。
- `Dev Linux Verify`：**success**（无 skip 全量测试 + `-race` + 前端测试/构建 + 默认 IPv4-only 与双开关 E2E）。
- `Dev FNOS Package`：**success**；artifact `faststrm-fnos-dev-8fcde60150e90a5b586960094a6dfc57fe3e2c31`（17.8 MB，amd64+arm64 签名 fpk + SHA256SUMS-dev.txt）。

### 5.2 飞牛实机（NAS 192.168.50.250，2026-12-21）

- 安装包：dev 测试包 1.5.99（arm64）；桌面只显示一个 FastStrm 图标（网关入口）。
- 实机路径：
  - Socket：`/vol1/@appcenter/faststrm/app.sock`
  - 配置：`/vol1/@appdata/faststrm/config/settings.json`
  - 日志：`/vol1/@appdata/faststrm/logs/app.out.log`
  - 验证脚本（用户自行放置）：`/vol1/1000/Web/Scripts/verify-fnos-gateway.sh`
- 验证命令（实机可用）：
  ```bash
  sudo bash /vol1/1000/Web/Scripts/verify-fnos-gateway.sh 192.168.50.250 \
    /vol1/@appcenter/faststrm/app.sock \
    /vol1/@appdata/faststrm/config/settings.json
  ```
- 结果：默认状态全部 ✅（socket 666、8090/8097 仅 IPv4、网关 health/base/logo/非前缀 404、伪造头 401）。
  - 8090 开关开启并重启：`*:8090`，`curl -4` 与 `curl -6 ::1` 均 200；关闭并重启后恢复 `0.0.0.0:8090` 且无 IPv6。
  - 8097 开关开启：`*:8097`，`curl -4/-6` 均 302；关闭后恢复 `0.0.0.0:8097` 且无 IPv6。
  - 浏览器：网关下资源/logo/深链刷新/登录/SSE 正常（用户确认）。
- 关键环境发现：8097 长期被另一个飞牛应用 `fncleankernel`（`/vol1/@appcenter/fncleankernel/web/server.py`，python3）占用，FastStrm 日志报 `bind 8097: address already in use`；用户关闭该应用后反代正常启动。**这是环境问题，不是代码 bug**。
- 注意：验证脚本只检查端口是否监听，不检查进程归属；曾出现 python3 占用 8097 被脚本误判为通过。接手人可考虑增强脚本（用 `ss -lntp` 校验 `users:(("faststrm"...))`）。

## 6. 未完成 / 待办（按优先级）

1. **发版流程（正式合并前必须完成）**：把 v1.6.0 改动合并到 `main`；更新 `.changes/`、CHANGELOG、Wiki、swagger；确认 `main` 上审核的 IPv6 问题被修复后再发版/提交应用中心。
2. **公网 IPv6 实测**：公司网络无 IPv6 且走 Tailscale，只验证了本机回环；家里网络有 IPv6（动态 IP）时，用手机 5G 访问 `http://[NAS IPv6]:8090/api/health` 和 `http://[NAS IPv6]:8097` 验证公网可达性与防火墙策略。
3. **播放回归**：Emby / Kodi / Infuse 通过 8097 反代播放（含 ISO 原盘、拖进度、字幕）与 8090 直链播放。
4. **Webhook**：如需在 Emby 中配置，设置 →「网络访问」填 `publicBaseUrl=http://192.168.50.250:8090`，复制 Emby 页面显示的 webhook 地址验证可达；Telegram webhook 同理。
5. **普通 NAS 用户可见性**：确认普通用户看不到 FastStrm 图标（allUsers=false）。
6. **脚本增强**：`verify-fnos-gateway.sh` 增加监听进程归属校验；默认路径可加入 fnOS 常见 `/vol1/@appcenter/...` 与 `/vol1/@appdata/...` 自动探测。
7. **已被 skip 的测试**：`TestEnqueueMetadataSync_NonBlockingBurst` 的丢失唤醒已修复并移除 skip；若未来再出现 101/102，优先检查 `pumpMetadataBacklog` 的锁范围。

## 7. 给接手人的常用命令

```bash
# 本地全量检查
go vet ./... && go test ./... -count=1
cd frontend && npm test -- --run && npm run build && cd ..

# dev 分支状态
git status --short && git log --oneline -5

# 重新打包 dev 测试包（GitHub Actions）
# 推送 dev 后自动触发 Dev FNOS Package；或手动 workflow_dispatch
```

## 8. 相关文档

- `docs/dev/gateway-fnos-verify.md`：飞牛实机验证清单（含双开关步骤）
- `docs/dev/unified-gateway.md`：统一网关设计与 Phase 0–2 变更
- `scripts/verify-fnos-gateway.sh`：实机验证脚本（只读检查）
- `.github/workflows/dev-verify.yml` / `dev-fnos-build.yml`：CI 定义

## 9. 首次递交前的追加改动（v1.6.0，已提交 b0431c81）

- IPv6 策略：不再自动探测公网 IPv6 写入 STRM 前缀（`ResolveStrmPrefix` 仅支持显式配置或 LAN IPv4 兜底）；`strmPrefix`/`publicBaseUrl` 保存时对 IPv6 字面量、格式错误、回环地址返回非阻断 `warnings`；`DetectLANIP` 优先默认路由出口并跳过虚拟网卡。
- 反代监听收紧：`listenProxy` 对具体 IPv6 地址在 `proxyAllowIPv6=false` 时直接拒绝；具体 IPv4/主机名强制 `tcp4`。
- 设置精简：常规页「网络访问（IPv4 / IPv6）」移到页底并折叠（标题、默认关闭说明、风险提示与二次确认保留）；「高级：文件类型与 User-Agent」折叠；路由策略内「高级：并发与分片参数」二级折叠；STRM 前缀新增「填入当前访问地址」与本地提示；`publicBaseUrl` 改名「外部访问地址（可选，默认使用 STRM 前缀）」，留空回退到可用的 `strmPrefix`；生活事件高级选项、Emby 反代 IPv6 与诊断详情、Telegram 轮询/Webhook 状态、清理保护阈值默认折叠。
- 文档：修正 unified-gateway/gateway-fnos-verify，新增 `.changes/v1.6.0.md` 与 Wiki 版本更新日志条目。

## 10. 设置中心重构（v1.6.0，已提交 2c70c32f）

- 侧边栏「设置」分组直接列出 6 个分类（无二级导航列）：基础 `/settings`、网络中心 `/settings/network`、播放与 Emby `/settings/playback`、生活事件监控 `/settings/monitor`、通知 `/settings/notify`、安全与维护 `/settings/security`。
- 旧路由兼容：`/notify`（emby→playback，alerts→notify?tab=alerts，其余→notify）、`/account-security`、`/tg-notify`、`/emby-notify`、`/notify/users`、`/account-alerts` 均重定向到新路径。
- 组件拆分：`pages/settings/SettingsShell.tsx`、`GeneralSettingsTab.tsx`、`NetworkCenterTab.tsx`、`PlaybackSettingsTab.tsx`、`StrmRouteStrategyCard.tsx`、`MonitorSettingsPage.tsx`、`NotifySettingsTab.tsx`、`SecurityMaintenanceTab.tsx`；原 `BasicSettingsTab.tsx`、`notification-center.tsx` 旧实现已移除/改跳转。
- 清理策略与 Cookie 巡检改为在「安全与维护」编辑，清理页与网盘账号页只读摘要+链接；日志侧「生活事件」改名「生活事件日志」，设置侧改名「生活事件监控」。

## 11. 设置中心最终调整（已提交 b362e59d）

- 基础：合并「高级：文件类型与 URL 编码」；新增「媒体库维护：STRM 清理策略」（清理策略从安全与维护迁入，全量对账归属基础）；含 115 请求控制，统一一个保存按钮。
- 网络中心：新增「高级：回调地址」（publicBaseUrl 折叠）；IPv6 监听集中展示 8090 与 8097 两个开关（8097 走 /api/emby/settings 热重启，失败回滚）；公网访问指引压缩为一句提示 + 文档链接。
- 播放与 Emby：压缩客户端地址提示；IPv6 开关移出，仅显示只读状态与网络中心链接；STRM 路由策略并入高级区并去掉独立保存按钮，Emby 保存返回布尔值后统一提交，页面按钮为「保存播放设置」。
- 生活事件监控：高级选项移到页面最后；清理策略不在此页。
- 侧边栏「通知」改回「通知中心」，「安全与维护」改为「账号与安全」，路由 `/settings/account`（`/settings/security` 重定向），清理页链接改回 `/settings`。

## 12. 设置页扁平化（效果图定稿，已提交 ad1caf88）
- 侧边栏 6 项不变；每页内部取消跨页跳转、取消折叠套折叠，每页最多一个「展开高级选项」，内部平铺。
- 基础：STRM 前缀只在网络中心维护，基础页放文件过滤 + 一个高级折叠（URL 编码/扩展名/UA/限流/清理策略）。
- 网络中心：回调地址平铺进访问地址卡片；8090/8097 双 IPv6 开关集中。
- 播放与 Emby：高级选项改单层 details，STRM 路由策略字段平铺并入。
- 通知中心：Telegram 与账号告警同页，子组件注册保存函数，页面统一一个保存按钮。
- 生活事件：旧 STRM 扩展搜索目录平铺进高级选项，无嵌套 details。

## 13. 网络中心并入基础（定稿，已提交 b02f0489）
- 侧边栏由 6 项收敛为 5 项：基础 / 播放与 Emby / 生活事件监控 / 通知中心 / 账号与安全；`/settings/network` 重定向到 `/settings`。
- STRM 前缀、回调地址、8090/8097 双 IPv6 开关、公网访问提示全部并入 `GeneralSettingsTab`；`NetworkCenterTab.tsx` 删除。
- 基础页单页保存：先 POST `/api/settings`（含 strmPrefix/publicBaseUrl/network），再按差异 POST `/api/emby/settings`（proxyAllowIPv6，失败回滚），最后刷新监听状态。

## 14. 巡检并入监控与巡检（定稿，已提交 ccc83691）
- Cookie 主动巡检从「账号与安全」移到「监控与巡检」页顶部（`CookieInspectCard.tsx` 独立组件），与生活事件监控同类集中；该页两个独立保存按钮分别对应巡检与监控。
- 侧边栏「生活事件监控」改名「监控与巡检」，「账号与安全」改名「管理员账号」（仅改密）；路由不变。
- 网盘账号页健康面板的「修改巡检设置」链接改到 `/settings/monitor`。

## 15. 关联链接与 Emby 通知归属（已提交 b08e2eac，后由 4a15ada1 撤回通知拆分）
- 基础页反代 IPv6 开关的禁用提示加「去播放与 Emby 启用 →」链接（仅此一处上下文链接，其他页仍无跨页跳转）。
- Emby 的 5 个事件通知开关从播放页移到通知中心（`EmbyNotifyTogglesTab.tsx`），只 patch 这 5 个字段，不覆盖连接/反代/Webhook；通知中心三个渠道共用底部一个保存按钮。

## 16. 撤回通知开关拆分（最终，提交 4a15ada1）
- 综合判断：Emby 的 Webhook 地址、鉴权密钥与 5 个事件通知开关属于同一条配置链路，拆到通知中心会把刚消掉的跨页跳转装回一半。
- 因此 5 个通知开关回到「播放与 Emby」Webhook 区块；通知中心只保留 Telegram 与账号告警；删除 EmbyNotifyTogglesTab.tsx。
- 基础页反代 IPv6 禁用提示的「去播放与 Emby 启用 →」链接保留（属于完成当前操作的动作链接，不是重复设置）。

## 17. 最终实机复测（2026-12-21，4a15ada1 / v1.6.0，全绿）
- 环境：NAS 192.168.50.250，飞牛网关 `http://192.168.50.250:5666/app/faststrm`（5666 为网关端口）；直连 8090 health 200；界面左下角版本 v1.6.0。
- 通过项：① 设置侧边栏 5 项（基础 / 播放与 Emby / 监控与巡检 / 通知中心 / 管理员账号），5 个深链直接访问与刷新均正常、无 404/白屏；② 基础页首屏仅 STRM 生成 + IPv6 监听，回调地址在「展开高级选项」末项；③ 8090/8097 默认 IPv4 only，两个 IPv6 开关默认关闭，8090 需重启、8097 热生效，开启均弹风险二次确认，取消不改配置；④ 播放页 Webhook 区块含 5 个通知开关（入库/删除/播放/播放进度/剧情简介），通知中心仅 Telegram + 账号告警；⑤ 保存—刷新持久化通过（临时值写入→刷新仍在→清空→刷新恢复），测试值已还原，未改动真实配置。
- 结论：可进入发版流程（合并 main → tag v1.6.0 → Release → 应用中心），tag 需用户明确同意。
