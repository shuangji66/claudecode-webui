import { beforeEach, describe, expect, it, vi } from "vitest";

// 切模型 / 切权限档 / 手动重启会走 restartSession（不置全局 starting，输入框仍可点发送）。
// 重启进行中发消息必须等它完成，不能撞进 DELETE→POST 的空窗把消息发给已断开的旧进程。
const apiFetchMock = vi.fn(async (url: string, init?: RequestInit) => {
  if (url.startsWith("/api/session?id=") && init?.method === "DELETE") return { ok: true };
  if (url === "/api/session" && init?.method === "POST") {
    return { id: "s1", cwd: "/w", provider: "gw", model: "m2", state: "ready" };
  }
  return { sessions: [{ id: "s1", cwd: "/w", state: "ready" }], conversations: [] };
});

vi.mock("../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/runtime")>();
  return { ...actual, apiFetch: (...args: unknown[]) => apiFetchMock(...(args as [string, RequestInit?])) };
});

const { useAppStore, __putClientForTest, __clearClientsForTest } = await import("./useAppStore");

describe("重开进程期间发送消息", () => {
  beforeEach(() => {
    __clearClientsForTest();
    apiFetchMock.mockClear();
    useAppStore.setState({
      activeId: "s1",
      conversations: [{ id: "s1", cwd: "/w", title: "对话", messages: 2 }] as never,
      sessions: [{ id: "s1", cwd: "/w", provider: "gw", model: "m1", state: "ready" }] as never,
      items: {},
      states: { s1: "ready" },
      error: null,
      connect: vi.fn(),
      disconnect: vi.fn(),
      startSession: vi.fn(async () => true),
    } as never);
  });

  it("restartSession 未完成时不发消息，等新进程起来后再发", async () => {
    let releasePost!: () => void;
    const gate = new Promise<void>((resolve) => {
      releasePost = resolve;
    });
    apiFetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url.startsWith("/api/session?id=") && init?.method === "DELETE") return { ok: true };
      if (url === "/api/session" && init?.method === "POST") {
        await gate;
        return { id: "s1", cwd: "/w", provider: "gw", model: "m2", state: "ready" };
      }
      return { sessions: [{ id: "s1", cwd: "/w", state: "ready" }], conversations: [] };
    });

    const restarting = useAppStore.getState().restartSession("s1");
    const sending = useAppStore.getState().sendPrompt("重开后第一句");
    // 给微任务链跑一拍：若没等 restartPromises，这里会立刻走到 clients/waitForOpen。
    await new Promise((r) => setTimeout(r, 20));
    expect(useAppStore.getState().items.s1 ?? []).toHaveLength(0);

    releasePost();
    const okRestart = await restarting;
    const frames: unknown[] = [];
    __putClientForTest("s1", {
      id: "s1",
      ready: true,
      alive: true,
      status: "open",
      send: (f: unknown) => {
        frames.push(f);
        return true;
      },
      close: () => undefined,
    });
    const okSend = await sending;
    expect(okRestart).toBe(true);
    expect(okSend).toBe(true);
    expect(frames).toHaveLength(1);
  });
});
