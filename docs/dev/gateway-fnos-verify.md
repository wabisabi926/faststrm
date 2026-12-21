# 飞牛统一网关 dev 包：构建与实机验证步骤

> 适用分支：`dev`；测试包版本号固定为 `1.5.99`（高于 1.5.15，纯数字便于 fnpack 签名）；**不要提交应用中心**。当前 `main` / v1.5.15 不受影响。

## 1. 构建测试包

给 `dev` 推送后，GitHub Actions 会自动运行 **Dev FNOS Package**：

- 工作流：`.github/workflows/dev-fnos-build.yml`
- 触发：push 到 `dev` 且改动命中 `FNOS/**`、`cmd/**`、`internal/**`、`pkg/**`、`frontend/**`、`scripts/build-fnos.sh` 或工作流自身；也可在 Actions 页面手动 `Run workflow`
- 产物：
  - `faststrm-amd64-1.5.99.fpk`
  - `faststrm-arm64-1.5.99.fpk`
  - `SHA256SUMS-dev.txt`
- Actions artifact 名：`faststrm-fnos-dev-<40位sha>`，保留 14 天
- 该工作流不创建 GitHub Release、不推 Docker、不动 tag

下载后在 NAS 上核对：

```bash
sha256sum -c SHA256SUMS-dev.txt
```

## 2. 安装到飞牛测试机

1. 在应用中心安装对应架构的 `.fpk`（amd64 或 arm64）。
2. 确认版本显示为 `1.5.99`（以对应 Actions commit 标识 dev 构建）。
3. 确认应用状态为运行中；桌面默认入口应打开统一网关 `/app/faststrm`，旧 8090 入口已隐藏（noDisplay），直连回退仍可用 http://<NAS_IP>:8090。

## 3. 自动检查（root）

在 NAS 上执行：

```bash
sudo ./scripts/verify-fnos-gateway.sh <NAS_IP>
```

脚本会检查：

- `app.sock` 是否存在且权限为 `666`（官方 HelloFnos 示例；非 666 飞牛网关可能连不上）
- 8090 / <proxyPort>（用户配置，如 8087） 是否只监听 IPv4，没有 `[::]` / `:::`
- 8090 `/` 与 `/api/health` 正常
- Unix Socket 下 `/app/faststrm/api/health` 为 200
- Unix Socket 下不带前缀的 `/api/health` 为 404
- 8090 直连伪造 `X-Trim-*` 仍被 JWT 拒绝

脚本默认探测 `/var/apps/faststrm/target/app.sock`；实际路径不同可第二个参数指定：

```bash
sudo ./scripts/verify-fnos-gateway.sh 192.168.1.10 /实际/TRIM_APPDEST/app.sock
```

## 4. 手动检查

### 4.1 监听与 Socket

```bash
sudo ss -tlnp | grep -E ':(8090|<proxyPort>（用户配置，如 8087）)\b'
sudo ls -l /var/apps/faststrm/target/app.sock
```

期望：

- 8090 为 `0.0.0.0:8090`（若启用 Emby 反代，<proxyPort>（用户配置，如 8087） 为 `0.0.0.0:<proxyPort>（用户配置，如 8087）`）
- 不能出现 `[::]:8090`、`[::]:<proxyPort>（用户配置，如 8087）`
- socket 权限 `srw-rw-rw-`（666）

### 4.2 网关 UI 入口

打开飞牛应用中心的网关入口（地址 `/app/faststrm`），浏览器 DevTools：

1. 页面 `document.head` 有 `<base href="/app/faststrm/">`；
2. 静态资源请求为 `/app/faststrm/assets/...`，全部 200；
3. 登录接口为 `/app/faststrm/api/auth/login`；
4. 登录后首页、任务、设置、历史页正常；
5. 打开任务并运行，Network 中 `/app/faststrm/api/events/stream...` 为 `200 text/event-stream`，日志/进度持续更新，不中断；
6. 网关入口登录态与 8090 独立（源不同，需要单独登录一次），这是 Phase 2 保留 JWT 的预期行为。

### 4.2.1 网络访问双开关（新增）

设置 → 基础设置 →「网络访问（IPv4 / IPv6）」：

1. 默认两个开关均关闭：`sudo ss -lntp | grep -E ':(8090|<proxyPort>)'` 只有 `0.0.0.0`，`ss -6lntp` 无对应端口；
2. 开启「允许 Web 服务监听 IPv6（8090）」→ 保存提示需重启 → 应用中心重启 FastStrm → `ss -6lntp` 出现 `*:8090`，`curl -4` 与 `curl -6` 访问 `/api/health` 均 200；关闭并重启后恢复仅 IPv4；
3. 开启 Emby 反代 IPv6 开关 → 保存即热重启，`ss -6lntp` 出现 `*:<proxyPort>`，IPv4 仍可连；
4. 纯 IPv6 客户端访问 `http://[NAS IPv6]:8090` 与 `http://[NAS IPv6]:<proxyPort>` 正常；STRM 前缀如需 IPv6 请填 `http://[NAS IPv6]:8090`。

### 4.3 8090 直接入口

```bash
curl -sS http://<NAS_IP>:8090/ | grep -o '<base href="[^"]*"'
curl -sS -o /dev/null -w '%{http_code}\n' http://<NAS_IP>:8090/api/health
```

期望：

- `<base href="/">`
- `/api/health` 为 200
- 浏览器打开 `http://<NAS_IP>:8090/`，登录与操作和 v1.5.15 一致

### 4.4 安全边界

```bash
# Unix Socket 非前缀请求应 404
sudo curl --unix-socket /var/apps/faststrm/target/app.sock -i http://localhost/api/health

# TCP 伪造 Header 不应绕过 JWT
curl -i -H 'X-Trim-Userid: 1000' -H 'X-Trim-Username: admin' -H 'X-Trim-Isadmin: true' \
  http://<NAS_IP>:8090/api/settings
```

期望：第一项 404；第二项无 token 时为 401/403，返回内容中不出现设置数据。

### 4.5 播放链路（8090 必须保留）

1. 设置中 `STRM 前缀` 保持 `http://<NAS_IP>:8090`（或现有局域网地址），不要填 `/app/faststrm`。
2. 生成/刷新一个 `.strm`，确认内容仍指向 8090。
3. 请求 STRM：
   ```bash
   curl -sS -I 'http://<NAS_IP>:8090/api/strm?...'
   ```
   验证 302 或代理流能正常开始。
4. 用 Emby / Kodi / Infuse 播放，拖动进度条、切字幕。
5. 若配置了大文件代理流，验证 Range：
   ```bash
   curl -sS -r 0-1048575 -o /dev/null -w '%{http_code} %{size_download}\n' '<播放URL>'
   ```

### 4.6 <proxyPort>（用户配置，如 8087）（可选 Emby 反代）

1. 设置中启用 Emby 反代端口 `<proxyPort>（用户配置，如 8087）` 后：
   ```bash
   sudo ss -tlnp | grep <proxyPort>（用户配置，如 8087）
   ```
   期望只有 `0.0.0.0:<proxyPort>（用户配置，如 8087）`，没有 `[::]:<proxyPort>（用户配置，如 8087）`。
2. Emby 客户端连接 `http://<NAS_IP>:<proxyPort>（用户配置，如 8087）`（不要连 8096），播放 ISO/STRM，确认 WebSocket/进度/原盘 DirectPlay 正常。
3. 在设置页勾选「允许 Emby 反代监听 IPv6（高风险）」→ 二次确认 → 保存：
   ```bash
   ss -6lntp | grep -E ':(8090|<proxyPort>（用户配置，如 8087）)'
   ```
   预期只出现 `*:<proxyPort>（用户配置，如 8087）`，不出现 8090；`ss -4lntp` 仍同时有 `0.0.0.0:8090` 与 `0.0.0.0:<proxyPort>（用户配置，如 8087）`。
4. 用只有公网 IPv6 的客户端连接 `http://[<NAS 公网 IPv6>]:<proxyPort>（用户配置，如 8087）`，确认播放恢复。
5. 关闭「允许 Emby 反代监听 IPv6」并保存：
   - <proxyPort>（用户配置，如 8087） 恢复 `0.0.0.0:<proxyPort>（用户配置，如 8087）`，`ss -6lntp` 再次无输出；
   - 8090 始终无 IPv6 监听。
6. 关闭反代端口后，<proxyPort>（用户配置，如 8087） 不再监听，8090 不受影响。

### 4.7 生命周期

- 应用中心重启 FastStrm：`app.sock` 重建，无残留报错
- 停止应用：`app.sock` 被删除，8090/<proxyPort>（用户配置，如 8087） 释放
- 卸载 dev 包后重装 v1.5.15：恢复正式版行为，8090 桌面入口正常

## 5. 验收记录表

| 项目 | 结果 | 备注 |
|---|---|---|
| 8090 仅 IPv4，无 `[::]` | ⬜ | |
| <proxyPort>（用户配置，如 8087） 启用后仅 IPv4，无 `[::]` | ⬜ | |
| `app.sock` 存在且 666 | ⬜ | |
| 默认 8090 无 IPv6；开启 8090 开关并重启后双栈 | ⬜ | |
| 纯 IPv6 客户端访问 8090 / 反代端口 | ⬜ | |
| 应用中心默认桌面入口打开 `/app/faststrm` | ⬜ | |
| 网关 `/app/faststrm` UI 加载 | ⬜ | |
| 网关 API 与 SPA 路由正常 | ⬜ | |
| 网关 SSE 任务进度不中断 | ⬜ | |
| 8090 UI 无回归 | ⬜ | |
| 8090 `/api/strm` 302/代理流正常 | ⬜ | |
| Emby/Kodi/Infuse 播放正常 | ⬜ | |
| <proxyPort>（用户配置，如 8087） Emby 反代播放正常 | ⬜ | |
| <proxyPort>（用户配置，如 8087） IPv6 开关默认关闭、开启/关闭可热切换 | ⬜ | |
| 开启 IPv6 后远程 IPv6 客户端可播放 | ⬜ | |
| TCP 伪造 `X-Trim-*` 无效 | ⬜ | |
| 重启/停止 socket 清理正常 | ⬜ | |

## 6. 失败处理与回滚

- 任一 Phase 3 项目失败：保留日志与截图，停止继续合并 `dev -> main`。
- 回滚：卸载 dev fpk，重新安装 v1.5.15 正式包；不要把 dev 包提交到飞牛应用中心。
- 若默认桌面入口异常，可先用旧 8090 入口/`http://<NAS_IP>:8090/` 回退，并在 dev 把 `desktop_applaunchname` 改回 `faststrm.Application`。
- 若是网关前缀/前端资源问题，优先在 `dev` 修正并重新触发 Dev FNOS Package；不要直接改 `main`。
