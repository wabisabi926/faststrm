import type { Dispatch, SetStateAction } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Checkbox } from "@/components/ui/checkbox";
import { ChevronDown, Settings } from "lucide-react";
import type { Settings as SettingsType } from "./types";

export const DEFAULT_FORCE_PROXY_UA_TOKENS = ["Infuse", "VidHub", "SenPlayer", "SenPlayerHD"];
export const DEFAULT_FORCE_PROXY_FORMATS = ["iso", "bdmv", "bdav", "dvd", "bluray"];

export interface StrmRouteStrategyFieldsProps {
  data: SettingsType;
  setData: Dispatch<SetStateAction<SettingsType>>;
  forceProxyUaInput: string;
  setForceProxyUaInput: Dispatch<SetStateAction<string>>;
  forceProxyFormatsInput: string;
  setForceProxyFormatsInput: Dispatch<SetStateAction<string>>;
}

/**
 * STRM 路由策略字段（只读输入，无独立保存按钮）。
 * 由「播放与 Emby」页面的统一保存流程提交，字段归属播放域。
 */
export default function StrmRouteStrategyFields({
  data,
  setData,
  forceProxyUaInput,
  setForceProxyUaInput,
  forceProxyFormatsInput,
  setForceProxyFormatsInput,
}: StrmRouteStrategyFieldsProps) {
  return (
      <details className="group space-y-3">
        <summary className="flex cursor-pointer list-none items-center gap-2">
          <Settings className="w-4 h-4 text-muted-foreground" />
          <span className="text-base font-medium">STRM 路由策略</span>
          <span className="hidden text-xs text-muted-foreground sm:inline">
            高级：强制代理 UA / 并发上限 / 重定向检测
          </span>
          <ChevronDown className="ml-auto h-4 w-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
        </summary>
        <div className="space-y-5 pt-2">
          <p className="text-xs text-muted-foreground">
            默认 302 直连 115 CDN；命中下方「UA 标识」或「格式列表」时才走服务端代理。对 STRM 端点与 Emby 反代同时生效。
          </p>

          {/* ---- 代理触发条件 ---- */}
          <div className="space-y-3">
            <h3 className="text-sm font-medium border-t pt-4">代理触发条件</h3>
            <div className="space-y-3">
              <div className="flex items-center justify-between gap-2">
                <Label>强制代理 UA / 客户端标识</Label>
                <button
                  type="button"
                  className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                  onClick={() => setForceProxyUaInput(DEFAULT_FORCE_PROXY_UA_TOKENS.join(", "))}
                >
                  填入默认值
                </button>
              </div>
              <Input
                value={forceProxyUaInput}
                onChange={(e) => setForceProxyUaInput(e.target.value)}
                placeholder={DEFAULT_FORCE_PROXY_UA_TOKENS.join(", ")}
              />
              <p className="text-xs text-muted-foreground">
                逗号分隔，匹配 User-Agent 或 Emby 客户端名。命中即强制走服务端代理（适合 302 播不了的客户端）。
                <span className="font-medium">留空表示「全部 302 直连」</span>
                （关闭该功能）；需要推荐列表时点「填入默认值」。
                下方格式列表内的原盘不受此项影响，始终按格式代理。
              </p>
            </div>
            <div className="space-y-3 rounded-md border p-3">
              <div className="flex items-center justify-between">
                <Label>强制代理的容器/扩展名</Label>
                <button
                  type="button"
                  className="text-xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
                  onClick={() => setForceProxyFormatsInput(DEFAULT_FORCE_PROXY_FORMATS.join(", "))}
                >
                  填入默认值
                </button>
              </div>
              <Input
                value={forceProxyFormatsInput}
                onChange={(e) => setForceProxyFormatsInput(e.target.value)}
                placeholder={DEFAULT_FORCE_PROXY_FORMATS.join(", ")}
              />
              <p className="text-xs text-muted-foreground">
                逗号分隔，大小写不敏感、点号可省略。两层共用这一份列表；
                <span className="font-medium">留空 = 全部 302（关闭按格式代理）</span>；
                点「填入默认值」恢复 iso, bdmv, bdav, dvd, bluray。m2ts、ts、vob 默认不代理。
              </p>
            </div>
          </div>

          {/* ---- 代理行为（高级参数，二级折叠） ---- */}
          <details className="group space-y-3 border-t pt-4">
            <summary className="flex cursor-pointer list-none items-center gap-2">
              <span className="text-sm font-medium">高级：并发与分片参数</span>
              <span className="hidden text-xs text-muted-foreground sm:inline">
                单账号并发 / 重定向超时 / 分片大小与并发 / 无 UA 代理
              </span>
              <ChevronDown className="ml-auto h-4 w-4 shrink-0 text-muted-foreground transition-transform group-open:rotate-180" />
            </summary>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-5 pt-2">
              <div className="space-y-3">
                <Label>单账号代理并发上限</Label>
                <Input
                  type="number"
                  min="1"
                  max="20"
                  value={data.strm?.accountProxyConcurrencyLimit ?? 8}
                  onChange={(e) =>
                    setData({ ...data, strm: { ...data.strm, accountProxyConcurrencyLimit: parseInt(e.target.value) || 8 } })
                  }
                />
                <p className="text-xs text-muted-foreground">
                  默认 8。同时走代理的播放数超过该值后，非原盘自动切换为 302 重定向
                </p>
              </div>
              <div className="space-y-3">
                <Label>重定向检测超时（毫秒）</Label>
                <Input
                  type="number"
                  min="500"
                  max="10000"
                  step="500"
                  value={data.strm?.redirectCheckTimeoutMs ?? 5000}
                  onChange={(e) =>
                    setData({ ...data, strm: { ...data.strm, redirectCheckTimeoutMs: parseInt(e.target.value) || 5000 } })
                  }
                />
                <p className="text-xs text-muted-foreground">
                  默认 5000。302 前会探测 CDN 是否可达，超时或失败时回退到代理
                </p>
              </div>
            </div>
            <div className="space-y-3 rounded-md border p-3">
              <div className="flex items-center gap-2">
                <Checkbox
                  id="disableRangeProxy"
                  checked={!(data.strm?.disableRangeProxy ?? false)}
                  onCheckedChange={(checked) =>
                    setData({ ...data, strm: { ...data.strm, disableRangeProxy: checked !== true } })
                  }
                />
                <Label htmlFor="disableRangeProxy" className="cursor-pointer">
                  代理流分片并发（推荐开启）
                </Label>
              </div>
              <p className="text-xs text-muted-foreground">
                按 Range 分片并行拉取再按序输出，解决大原盘（50GB+）单连接带宽不足导致的卡顿、超时、播不出来。
              </p>
              <div className="grid grid-cols-2 gap-3">
                <div className="space-y-1.5">
                  <Label>分片大小（MB）</Label>
                  <Input
                    type="number"
                    min="1"
                    max="64"
                    value={data.strm?.proxyChunkSizeMB ?? 10}
                    onChange={(e) =>
                      setData({ ...data, strm: { ...data.strm, proxyChunkSizeMB: parseInt(e.target.value) || 10 } })
                    }
                  />
                  <p className="text-xs text-muted-foreground">默认 10</p>
                </div>
                <div className="space-y-1.5">
                  <Label>分片并发数</Label>
                  <Input
                    type="number"
                    min="1"
                    max="4"
                    value={data.strm?.proxyConcurrency ?? 2}
                    onChange={(e) =>
                      setData({ ...data, strm: { ...data.strm, proxyConcurrency: parseInt(e.target.value) || 2 } })
                    }
                  />
                  <p className="text-xs text-muted-foreground">默认 2</p>
                </div>
              </div>
              <p className="text-xs text-muted-foreground">
                单账号代理上限按播放请求计数；分片并发会额外占用 CDN 连接。115 有风控，建议 2；带宽充足且稳定可试 3。
              </p>
            </div>
            <div className="space-y-3 rounded-md border p-3">
              <div className="flex items-center gap-2">
                <Checkbox
                  id="disableNoUaProxy"
                  checked={!(data.strm?.disableNoUaProxy ?? false)}
                  onCheckedChange={(checked) =>
                    setData({ ...data, strm: { ...data.strm, disableNoUaProxy: checked !== true } })
                  }
                />
                <Label htmlFor="disableNoUaProxy" className="cursor-pointer">
                  未携带 User-Agent 的请求强制走代理
                </Label>
              </div>
              <p className="text-xs text-muted-foreground">
                115 直链与申请时的 UA 绑定，无 UA 请求 302 后会被 CDN 拒绝（403），因此默认改由服务端代理拉流。
                上行带宽紧张时可关闭，退回 302。
              </p>
            </div>
          </details>
        </div>
      </details>
  );
}
