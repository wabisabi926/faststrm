import { afterEach, describe, expect, it } from "vitest";
import { getAppBasePath, stripAppBase, withAppBase } from "./appBase";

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
    expect(stripAppBase("/app/faststrm/tasks")).toBe("/tasks");
  });
});
