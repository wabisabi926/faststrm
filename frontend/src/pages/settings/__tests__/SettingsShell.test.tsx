import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { SettingsShell, SETTINGS_TABS } from "../SettingsShell";

describe("SettingsShell", () => {
  it("展示当前分组标题、说明与窄屏页签，并定义 5 个分组路径", () => {
    render(
      <MemoryRouter initialEntries={["/settings"]}>
        <Routes>
          <Route
            path="/settings"
            element={
              <SettingsShell active="general">
                <div>general content</div>
              </SettingsShell>
            }
          />
        </Routes>
      </MemoryRouter>
    );

    expect(SETTINGS_TABS.map((t) => [t.id, t.path])).toEqual([
      ["general", "/settings"],
      ["playback", "/settings/playback"],
      ["monitor", "/settings/monitor"],
      ["notify", "/settings/notify"],
      ["security", "/settings/account"],
    ]);
    expect(screen.getByRole("heading", { name: "基础" })).toBeInTheDocument();
    expect(screen.getByText("STRM 生成、网络访问与请求控制")).toBeInTheDocument();
    const tablist = screen.getByRole("tablist", { name: "设置分组" });
    expect(tablist).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /基础/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("general content")).toBeInTheDocument();
  });
});
