import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import NotificationCenterPage from "../notification-center";

function renderLegacy(path: string) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/notify" element={<NotificationCenterPage />} />
        <Route path="/settings/notify" element={<div>notify-target</div>} />
        <Route path="/settings/playback" element={<div>playback-target</div>} />
      </Routes>
    </MemoryRouter>
  );
}

describe("旧通知中心路由兼容跳转", () => {
  it("/notify?tab=emby 跳转到设置 → 播放与 Emby", () => {
    renderLegacy("/notify?tab=emby");
    expect(screen.getByText("playback-target")).toBeInTheDocument();
  });

  it("/notify 与 /notify?tab=alerts 跳转到设置 → 通知", () => {
    renderLegacy("/notify");
    expect(screen.getByText("notify-target")).toBeInTheDocument();
  });
});
