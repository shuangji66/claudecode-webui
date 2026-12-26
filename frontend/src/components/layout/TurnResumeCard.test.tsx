import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { TurnResumeCard, labelForItem, splitSelection } from "./TurnResumeCard";
import { useTurnResumeStore } from "../../store/useTurnResumeStore";
import { useAppStore } from "../../store/useAppStore";

vi.mock("../../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../lib/runtime")>();
  return {
    ...actual,
    apiFetch: vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/session/interrupted" && (!init || init.method === undefined)) {
        return {
          items: [
            { id: "s1", cwd: "/w1", title: "重构加载器", started_at: "2026-01-01T00:00:00Z" },
            { id: "s2", cwd: "/w2", title: "修上传测试", started_at: "2026-01-01T00:01:00Z" },
          ],
        };
      }
      if (path === "/api/session/interrupted/dismiss") return { ok: true };
      return {};
    }),
  };
});

describe("TurnResumeCard", () => {
  beforeEach(() => {
    useTurnResumeStore.setState({ items: [], loaded: false, continuing: [] });
    useAppStore.setState({ conversations: [], settings: { locale: "zh" } as never });
  });

  afterEach(() => {
    cleanup();
  });

  it("挂载后拉取候选，默认全选，不触发任何起进程/发消息", async () => {
    const openConv = vi.fn(async () => true);
    const sendPrompt = vi.fn(async () => true);
    useAppStore.setState({ openConversation: openConv, sendPrompt });
    render(<TurnResumeCard />);
    expect(await screen.findByText("2 个会话被上次退出中断")).toBeInTheDocument();
    expect(screen.getByText("继续所选（2）")).toBeInTheDocument();
    expect(openConv).not.toHaveBeenCalled();
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("取消勾选一条后点「继续所选」只继续勾选的，未勾选被忽略", async () => {
    const openConv = vi.fn(async (_id: string) => true);
    const sendPrompt = vi.fn(async (_text: string) => true);
    useAppStore.setState({ openConversation: openConv, sendPrompt });
    render(<TurnResumeCard />);
    await screen.findByText("2 个会话被上次退出中断");

    fireEvent.click(screen.getByRole("checkbox", { name: "修上传测试" }));
    expect(screen.getByText("继续所选（1）")).toBeInTheDocument();

    fireEvent.click(screen.getByText("继续所选（1）"));
    await waitFor(() => expect(sendPrompt).toHaveBeenCalledTimes(1));
    expect(openConv).toHaveBeenCalledTimes(1);
    expect(openConv.mock.calls[0]![0]).toBe("s1");
    expect(sendPrompt.mock.calls[0]![0]).toContain("接着把剩下的工作做完");
  });

  it("点击标题只打开对话，不发送任何消息", async () => {
    const openConv = vi.fn(async (_id: string) => true);
    const sendPrompt = vi.fn(async (_text: string) => true);
    useAppStore.setState({ openConversation: openConv, sendPrompt });
    render(<TurnResumeCard />);
    await screen.findByText("重构加载器");

    fireEvent.click(screen.getByText("重构加载器"));
    expect(openConv).toHaveBeenCalledWith("s1");
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("全部忽略清空列表并不再渲染", async () => {
    const sendPrompt = vi.fn(async () => true);
    useAppStore.setState({ sendPrompt });
    render(<TurnResumeCard />);
    await screen.findByText("2 个会话被上次退出中断");
    fireEvent.click(screen.getByText("全部不继续"));
    await waitFor(() => expect(screen.queryByText(/个会话被上次退出中断/)).toBeNull());
    expect(sendPrompt).not.toHaveBeenCalled();
  });

  it("纯函数：labelForItem 优先用实时列表标题；splitSelection 拆分正确", () => {
    expect(labelForItem({ id: "s1", cwd: "", title: "旧标题", started_at: "" }, [{ id: "s1", title: "新标题" }], "未命名")).toBe("新标题");
    expect(labelForItem({ id: "s2", cwd: "", title: "", started_at: "" }, [], "未命名")).toBe("未命名");
    const items = [
      { id: "a", cwd: "", title: "", started_at: "" },
      { id: "b", cwd: "", title: "", started_at: "" },
    ];
    expect(splitSelection(items, new Set(["b"]))).toEqual({ resume: ["a"], dismiss: ["b"] });
  });

  it("turnresume.changed 系统事件触发重新加载", async () => {
    const { useAppStore: store } = await import("../../store/useAppStore");
    const load = vi.spyOn(useTurnResumeStore.getState(), "load");
    store.getState().applyEvent("", { kind: "turnresume.changed" });
    await waitFor(() => expect(load).toHaveBeenCalled());
    load.mockRestore();
  });
});
