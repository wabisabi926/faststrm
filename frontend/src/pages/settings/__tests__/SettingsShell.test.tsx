import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { SettingsShell, SETTINGS_TABS } from "../SettingsShell";

describe("SettingsShell", () => {
  it("渲染 6 个设置分组入口并高亮当前分组", () => {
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

    expect(SETTINGS_TABS.map((t) => t.id)).toEqual([
      "general",
      "network",
      "playback",
      "monitor",
      "notify",
      "security",
    ]);
    // 桌面导航
    const nav = screen.getByRole("navigation", { name: "设置分组" });
    for (const tab of SETTINGS_TABS) {
      const link = screen.getAllByRole("link", { name: new RegExp(tab.label) })[0];
      expect(link).toHaveAttribute("href", tab.path);
      expect(nav).toContainElement(link);
    }
    const active = screen.getByRole("link", { name: /网络中心/ });
    expect(active).toHaveAttribute("aria-current", "page");
    expect(screen.getByText("network content")).toBeInTheDocument();
  });
});
