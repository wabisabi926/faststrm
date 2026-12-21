import { describe, expect, it } from "vitest";
import {
  getPublicBaseUrlWarning,
  getStrmPrefixWarning,
  isIPv6LiteralHost,
} from "./prefixCheck";

describe("prefixCheck", () => {
  it("识别 IPv6 字面量 host", () => {
    expect(isIPv6LiteralHost("[240e:1234::1]")).toBe(true);
    expect(isIPv6LiteralHost("240e:1234::1")).toBe(true);
    expect(isIPv6LiteralHost("192.168.1.10")).toBe(false);
    expect(isIPv6LiteralHost("media.example.com")).toBe(false);
  });

  it("STRM 前缀：正常地址不提示", () => {
    expect(getStrmPrefixWarning("")).toBeNull();
    expect(getStrmPrefixWarning("http://192.168.1.10:8090")).toBeNull();
    expect(getStrmPrefixWarning("https://media.example.com")).toBeNull();
  });

  it("STRM 前缀：格式错误 / 回环 / IPv6 字面量分别提示", () => {
    expect(getStrmPrefixWarning("192.168.1.10:8090")).toContain("http(s)://");
    expect(getStrmPrefixWarning("ftp://nas:8090")).toContain("http(s)://");
    expect(getStrmPrefixWarning("http://0.0.0.0:8090")).toContain("无法播放");
    expect(getStrmPrefixWarning("http://localhost:8090")).toContain("无法播放");
    expect(getStrmPrefixWarning("http://[240e:1234::1]:8090")).toContain("DDNS");
  });

  it("外部访问地址：仅 IPv6 字面量提示", () => {
    expect(getPublicBaseUrlWarning("")).toBeNull();
    expect(getPublicBaseUrlWarning("https://media.example.com")).toBeNull();
    expect(getPublicBaseUrlWarning("http://[240e:1234::1]:8090")).toContain("DDNS");
  });
});
