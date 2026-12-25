import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { CodeHostingSettings } from "./CodeHostingSettings";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchForgeAuth: vi.fn(),
  forgeLoginToken: vi.fn(),
  forgeLogout: vi.fn(),
  forgeOpenWebLoginTerminal: vi.fn(),
}));

describe("CodeHostingSettings", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useAppStore.setState({
      settings: { ...(useAppStore.getState().settings as object), github_enabled: false, gitlab_enabled: false } as never,
      settingsSaving: false,
      saveSettings: vi.fn().mockResolvedValue(true),
      showToast: vi.fn(),
    });
  });

  it("未安装 gh 时禁止开启开关，点「去运行时页安装」发出跳转运行时页事件", async () => {
    vi.mocked(forge.fetchForgeAuth).mockResolvedValue({
      github_enabled: false,
      gitlab_enabled: false,
      gh: { installed: false, hosts: [] },
      glab: { installed: false, hosts: [] },
    });
    const events: CustomEvent[] = [];
    window.addEventListener("ccweb:open-settings", ((e: Event) => events.push(e as CustomEvent)) as EventListener);

    render(<CodeHostingSettings />);
    await screen.findAllByText("去运行时页安装");

    // 点击「GitHub（PR）」开关触发器，菜单里应提示需先安装，且不会调用 saveSettings
    const trigger = screen.getByRole("button", { name: "GitHub（PR）" });
    expect(trigger).toBeDisabled();

    fireEvent.click(screen.getAllByText("去运行时页安装")[0]);
    expect(events).toHaveLength(1);
    expect(events[0].detail).toEqual({ tab: "runtimes" });
    expect(useAppStore.getState().saveSettings).not.toHaveBeenCalled();
  });

  it("已安装 gh 后可正常切换启用", async () => {
    vi.mocked(forge.fetchForgeAuth).mockResolvedValue({
      github_enabled: false,
      gitlab_enabled: false,
      gh: { installed: true, version: "2.108.0", hosts: [{ host: "github.com", logged_in: false, state: "unauthenticated" }] },
      glab: { installed: false, hosts: [] },
    });
    render(<CodeHostingSettings />);
    await screen.findByText("github.com");
    const trigger = screen.getByRole("button", { name: "GitHub（PR）" });
    expect(trigger).not.toBeDisabled();
    fireEvent.click(trigger);
    const opt = await screen.findByRole("option", { name: "启用" });
    fireEvent.click(opt);
    await waitFor(() => expect(useAppStore.getState().saveSettings).toHaveBeenCalledWith({ github_enabled: true }));
  });
});
