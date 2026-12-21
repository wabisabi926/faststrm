import { afterEach, describe, expect, it } from "vitest";
import { getAppBasePath, getCurrentAccessOrigin, getWebhookOrigin, stripAppBase, withAppBase } from "./appBase";

describe("appBase", () => {
  afterEach(() => {
    document.head.innerHTML = "";
  });

  it("根路径入口返回空前缀", () => {
    document.head.innerHTML = '<base href="/">';
    expect(getAppBasePath()).toBe("");
    expect(withAppBase("/login")).toBe("/login");
    expect(stripAppBase("/tasks")).toBe("/tasks");
  });

  it("统一网关入口返回 /app/faststrm", () => {
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(getAppBasePath()).toBe("/app/faststrm");
    expect(withAppBase("/login")).toBe("/app/faststrm/login");
    expect(withAppBase("/api/events/stream?taskId=1")).toBe(
      "/app/faststrm/api/events/stream?taskId=1"
    );
    expect(withAppBase("/logo.png")).toBe("/app/faststrm/logo.png");
    expect(withAppBase("/log/t1?executionId=2")).toBe("/app/faststrm/log/t1?executionId=2");
    expect(stripAppBase("/app/faststrm/tasks")).toBe("/tasks");
  });

  it("已带 base 的路径不会重复拼接", () => {
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(withAppBase("/app/faststrm/api/health")).toBe("/app/faststrm/api/health");
  });

  it("getWebhookOrigin 优先使用配置的 publicBaseUrl 并去除末尾斜杠", () => {
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(getWebhookOrigin("http://192.168.1.10:8090/")).toBe("http://192.168.1.10:8090");
    expect(getWebhookOrigin(" https://media.example.com ")).toBe("https://media.example.com");
  });

  it("getWebhookOrigin 未配置时网关下回退 8090 端口，根路径下用当前 origin", () => {
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(getWebhookOrigin("")).toBe(`http://${window.location.hostname}:8090`);
    expect(getWebhookOrigin()).toBe(`http://${window.location.hostname}:8090`);
    document.head.innerHTML = '<base href="/">';
    expect(getWebhookOrigin("")).toBe(window.location.origin);
  });

  it("getWebhookOrigin 未配置 publicBaseUrl 时优先复用可用的 strmPrefix", () => {
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(getWebhookOrigin("", "http://192.168.1.10:8090/")).toBe("http://192.168.1.10:8090");
    // 回环 / 0.0.0.0 前缀不可用，继续回退
    expect(getWebhookOrigin("", "http://0.0.0.0:8090")).toBe(
      `http://${window.location.hostname}:8090`
    );
    expect(getWebhookOrigin("", "http://127.0.0.1:8090")).toBe(
      `http://${window.location.hostname}:8090`
    );
    // publicBaseUrl 显式配置时优先级最高
    expect(getWebhookOrigin("https://media.example.com", "http://192.168.1.10:8090")).toBe(
      "https://media.example.com"
    );
  });

  it("getCurrentAccessOrigin 在根路径下返回当前 origin，网关下回退 8090 端口", () => {
    document.head.innerHTML = '<base href="/">';
    expect(getCurrentAccessOrigin()).toBe(window.location.origin);
    document.head.innerHTML = '<base href="/app/faststrm/">';
    expect(getCurrentAccessOrigin()).toBe(`http://${window.location.hostname}:8090`);
  });
});
