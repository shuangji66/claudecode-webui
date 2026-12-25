import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { RightSidebarSettings } from "./RightSidebarSettings";
import { resetLinkOpenCache } from "../../lib/linkOpen";
import { useAppStore } from "../../store/useAppStore";

describe("右侧栏设置", () => {
  const saveSettings = vi.fn(async () => true);

  beforeEach(() => {
    localStorage.clear();
    resetLinkOpenCache();
    saveSettings.mockClear();
    useAppStore.setState({
      settings: {
        timeline_enabled: false,
        terminal_enabled: false,
      } as never,
      settingsSaving: false,
      saveSettings: saveSettings as never,
      toast: null,
    });
  });

  it("三项都在，顶部返回按钮调用 onBack", () => {
    const onBack = vi.fn();
    render(<RightSidebarSettings onBack={onBack} />);
    for (const title of ["链接打开方式", "时间线", "持久终端"]) {
      expect(screen.getByText(title)).toBeInTheDocument();
    }
    fireEvent.click(screen.getByRole("button", { name: "返回开始页" }));
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it("链接打开方式默认侧栏标签，选浏览器标签页写本机偏好且不调后端", async () => {
    render(<RightSidebarSettings onBack={() => {}} />);
    expect(screen.getByRole("button", { name: "链接打开方式" })).toHaveTextContent("侧栏标签");
    await act(async () => {
      screen.getByRole("button", { name: "链接打开方式" }).click();
    });
    await act(async () => {
      screen.getByRole("option", { name: "浏览器标签页" }).click();
    });
    expect(localStorage.getItem("ccweb-link-open")).toBe("browser");
    expect(saveSettings).not.toHaveBeenCalled();
  });

  it("时间线默认关闭，选开启写入 timeline_enabled: true", async () => {
    render(<RightSidebarSettings onBack={() => {}} />);
    const trigger = screen.getByRole("button", { name: "时间线" });
    expect(trigger).toHaveTextContent("关闭");
    await act(async () => {
      trigger.click();
    });
    await act(async () => {
      screen.getByRole("option", { name: "开启" }).click();
    });
    expect(saveSettings).toHaveBeenCalledWith({ timeline_enabled: true });
  });

  it("时间线已开启时选关闭写入 timeline_enabled: false", async () => {
    useAppStore.setState({ settings: { timeline_enabled: true } as never });
    render(<RightSidebarSettings onBack={() => {}} />);
    const trigger = screen.getByRole("button", { name: "时间线" });
    expect(trigger).toHaveTextContent("开启");
    await act(async () => {
      trigger.click();
    });
    await act(async () => {
      screen.getByRole("option", { name: "关闭" }).click();
    });
    expect(saveSettings).toHaveBeenCalledWith({ timeline_enabled: false });
  });

  it("持久终端默认关闭，选开启写入 terminal_enabled: true", async () => {
    render(<RightSidebarSettings onBack={() => {}} />);
    const trigger = screen.getByRole("button", { name: "持久终端" });
    expect(trigger).toHaveTextContent("关闭");
    await act(async () => {
      trigger.click();
    });
    await act(async () => {
      screen.getByRole("option", { name: "开启" }).click();
    });
    expect(saveSettings).toHaveBeenCalledWith({ terminal_enabled: true });
  });
});
