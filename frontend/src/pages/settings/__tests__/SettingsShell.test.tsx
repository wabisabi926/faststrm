import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { SettingsShell, SETTINGS_TABS } from "../SettingsShell";

describe("SettingsShell", () => {
  it("展示当前分组标题、说明与窄屏页签，并定义 6 个分组路径", () => {
    render(
      <MemoryRouter initialEntries={["/settings/network"]}>
        <Routes>
          <Route
            path="/settings/network"
            element={
              <SettingsShell active="network">
                <div>network content</div>
              </SettingsShell>
            }
          />
        </Routes>
      </MemoryRouter>
    );

    expect(SETTINGS_TABS.map((t) => [t.id, t.path])).toEqual([
      ["general", "/settings"],
      ["network", "/settings/network"],
      ["playback", "/settings/playback"],
      ["monitor", "/settings/monitor"],
      ["notify", "/settings/notify"],
      ["security", "/settings/security"],
    ]);
    expect(screen.getByRole("heading", { name: "网络中心" })).toBeInTheDocument();
    expect(screen.getByText("访问地址、IPv6 与公网访问")).toBeInTheDocument();
    const tablist = screen.getByRole("tablist", { name: "设置分组" });
    expect(tablist).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: /网络中心/ })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("network content")).toBeInTheDocument();
  });
});
