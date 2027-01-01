import { beforeEach, describe, expect, it, vi } from "vitest";

// 发出 prompt 后立刻乐观标 busy：后端要等拍完轮初基线、写进 stdin 才推
// `session.state=busy`。那之前 `states[id]` 还停在 ready，新插入的用户消息会被
// `turnSpans` 判成「已结束」，轮末改动卡立刻去问 `/api/session/turn-changes`，
// 把轮初的空结果冻结成这一轮的最终结果——整轮结束后的卡片因此闪现一下又消失。
vi.mock("../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/runtime")>();
  return { ...actual, apiFetch: vi.fn(async () => ({})) };
});

const { useAppStore, __putClientForTest } = await import("./useAppStore");

const conv = { id: "c1", cwd: "/w", title: "旧对话", messages: 2 };

function seed() {
  const sent: unknown[] = [];
  __putClientForTest("c1", {
    id: "c1",
    ready: true,
    alive: true,
    status: "open",
    send: (frame: unknown) => {
      sent.push(frame);
      return true;
    },
    close: () => undefined,
  });
  useAppStore.setState({
    activeId: "c1",
    conversations: [conv] as never,
    sessions: [{ id: "c1", cwd: "/w", state: "ready" }] as never,
    items: {},
    states: { c1: "ready" },
    error: null,
  } as never);
  return sent;
}

describe("sendPrompt 的乐观 busy", () => {
  let sent: unknown[] = [];
  beforeEach(() => {
    sent = seed();
  });

  it("帧发出去、气泡插入的同时就把 states 标成 busy（新轮不会先被当成已结束）", async () => {
    const ok = await useAppStore.getState().sendPrompt("改完再提交");
    expect(ok).toBe(true);
    expect(sent).toHaveLength(1);
    const st = useAppStore.getState();
    expect(st.items.c1?.map((it) => it.kind)).toEqual(["user"]);
    expect(st.states.c1).toBe("busy");
  });

  // 前端随 prompt 帧带一个自己生成的 uuid，本地乐观气泡记同一个 rowKey：
  // 后端把它写进转录 user 行，prompt.echo.id 也是它——本机广播、转录回放、
  // 重连快照都靠这个稳定身份去重，不再拿浏览器与 NAS 的时钟硬比。
  it("prompt 帧带前端 uuid，本机气泡记同一个 rowKey，回广播不重复", async () => {
    const ok = await useAppStore.getState().sendPrompt("继续");
    expect(ok).toBe(true);
    const frame = sent[0] as { kind?: string; uuid?: string };
    expect(frame.kind).toBe("prompt");
    expect(frame.uuid).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);
    const bubble = useAppStore.getState().items.c1?.[0];
    expect(bubble).toMatchObject({ kind: "user", text: "继续", local: true, rowKey: frame.uuid });

    useAppStore.getState().applyEvent("c1", {
      kind: "prompt.echo",
      data: { id: frame.uuid, text: "继续" },
    } as never);
    expect((useAppStore.getState().items.c1 ?? []).filter((it) => it.kind === "user")).toHaveLength(1);
  });

  it("后端推回 ready 之后状态照常恢复（乐观值不会卡住）", async () => {
    await useAppStore.getState().sendPrompt("你好");
    useAppStore.getState().applyEvent("c1", { kind: "session.state", data: { state: "ready" } } as never);
    expect(useAppStore.getState().states.c1).toBe("ready");
  });
});
