import { beforeEach, describe, expect, it, vi } from "vitest";
import type { QueuedPrompt } from "../lib/queue";

const api = vi.hoisted(() => ({
  fetch: vi.fn(),
}));

vi.mock("../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/runtime")>();
  return { ...actual, apiFetch: api.fetch };
});

const { useAppStore, __resetSyncState } = await import("./useAppStore");

const queueOf = (sid = "s1") => useAppStore.getState().queued[sid] ?? [];

function seedQueue(sid: string, items: QueuedPrompt[]) {
  useAppStore.setState({ queued: { [sid]: items } } as never);
}

function item(id: string, text: string): QueuedPrompt {
  return { id, text, attachments: [], label: "附件：", ts: 1 };
}

describe("待发送队列（服务端持久化镜像）", () => {
  beforeEach(() => {
    __resetSyncState();
    useAppStore.setState({ activeId: null } as never);
    useAppStore.getState().setEditingQueued(null);
    api.fetch.mockReset();
    api.fetch.mockResolvedValue({ items: [] });
    useAppStore.setState({
      activeId: "s1",
      queued: {},
      conversations: [{ id: "s1", cwd: "/w", title: "对话", messages: 1 }] as never,
      sessions: [{ id: "s1", cwd: "/w", state: "busy" }] as never,
      items: {},
      perms: {},
      states: { s1: "busy" },
      settings: { providers: [], selected: { provider: "", model: "" } } as never,
      error: null,
    } as never);
  });

  it("回合进行中入队：乐观进列表并 POST 到服务端队列，不直接写给 claude", async () => {
    api.fetch.mockImplementationOnce(async (path: string, init?: { body?: string }) => {
      expect(path).toContain("/api/queue?id=s1");
      const body = JSON.parse(init?.body ?? "{}");
      return { items: [{ ...item(body.id, body.text), id: body.id }] };
    });

    expect(useAppStore.getState().enqueuePrompt("改成不用 lodash")).toBe(true);
    expect(queueOf().map((q) => q.text)).toEqual(["改成不用 lodash"]);
    await Promise.resolve();
    await Promise.resolve();

    expect(api.fetch).toHaveBeenCalledTimes(1);
    expect(queueOf()).toHaveLength(1);
  });

  it("队列满时拒绝入队并报错", () => {
    seedQueue("s1", Array.from({ length: 8 }, (_, i) => item(`q${i}`, `第${i}条`)));
    expect(useAppStore.getState().enqueuePrompt("第 9 条")).toBe(false);
    expect(queueOf()).toHaveLength(8);
    expect(useAppStore.getState().error).toContain("最多");
  });

  it("入队失败（网络/服务端错误）回滚乐观项并把消息留在错误条上", async () => {
    api.fetch.mockRejectedValueOnce(new Error("网络断开"));
    useAppStore.getState().enqueuePrompt("不能丢但暂存失败");
    await Promise.resolve();
    await Promise.resolve();
    expect(queueOf()).toHaveLength(0);
    expect(useAppStore.getState().error).toContain("网络断开");
  });

  it("queue.changed 推送直接覆盖对应会话的队列镜像（跨设备同步与后端自动投递）", async () => {
    seedQueue("s1", [item("q1", "旧镜像")]);
    useAppStore.getState().applyEvent("", {
      kind: "queue.changed",
      data: { id: "s1", items: [item("q2", "服务端新队列")] },
    });
    expect(queueOf().map((q) => q.text)).toEqual(["服务端新队列"]);

    // 别的会话的推送只写别的桶
    useAppStore.getState().applyEvent("", {
      kind: "queue.changed",
      data: { id: "s2", items: [item("q3", "别的会话")] },
    });
    expect(queueOf()).toHaveLength(1);
    expect(queueOf("s2").map((q) => q.text)).toEqual(["别的会话"]);
  });

  it("本地收到 result 不再由前端投递队列（投递只在后端发生）", async () => {
    seedQueue("s1", [item("q1", "交给后端的队列")]);
    useAppStore.setState({ states: { s1: "ready" } } as never);
    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();

    // 没有任何 POST / prompt 上行：队列仍由服务端 queue.changed 来更新。
    const posts = api.fetch.mock.calls.filter(([, init]) => (init as { method?: string } | undefined)?.method === "POST");
    expect(posts).toHaveLength(0);
    expect(queueOf()).toHaveLength(1);
  });

  it("删除：乐观移除并调 DELETE；失败时还原", async () => {
    seedQueue("s1", [item("q1", "留着"), item("q2", "删掉我")]);
    api.fetch.mockRejectedValueOnce(new Error("DELETE 失败"));

    useAppStore.getState().dropQueued("q2");
    expect(queueOf().map((q) => q.id)).toEqual(["q1"]);
    await Promise.resolve();
    await Promise.resolve();
    expect(queueOf().map((q) => q.id)).toEqual(["q1", "q2"]);
  });

  it("立即发（steer）：调 /api/queue/steer，失败时把项放回队列", async () => {
    seedQueue("s1", [item("q1", "立刻发我")]);
    api.fetch.mockResolvedValueOnce({ ok: false });

    const ok = await useAppStore.getState().steerQueued("q1");
    expect(ok).toBe(false);
    expect(queueOf().map((q) => q.id)).toEqual(["q1"]);
    expect(api.fetch.mock.calls[0][0]).toContain("/api/queue/steer?id=s1&qid=q1");
  });

  it("编辑态通知后端按住自动发送，结束编辑时放开", () => {
    useAppStore.getState().setEditingQueued("q1");
    expect(api.fetch).toHaveBeenCalledWith("/api/queue/editing", expect.objectContaining({ method: "POST", body: JSON.stringify({ id: "s1", qid: "q1" }) }));
    useAppStore.getState().setEditingQueued(null);
    expect(api.fetch).toHaveBeenLastCalledWith("/api/queue/editing", expect.objectContaining({ method: "POST", body: JSON.stringify({ id: "s1", qid: "" }) }));
  });

  it("loadQueued 从服务端拉取队列（打开对话 / 重连同步）", async () => {
    api.fetch.mockResolvedValueOnce({ items: [item("srv1", "服务端存的")] });
    await useAppStore.getState().loadQueued("s1");
    expect(queueOf().map((q) => q.id)).toEqual(["srv1"]);
  });
});
