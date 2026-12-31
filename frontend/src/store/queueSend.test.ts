import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("../lib/runtime", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../lib/runtime")>();
  return { ...actual, apiFetch: vi.fn(async () => ({})) };
});

const { useAppStore } = await import("./useAppStore");

/** 把真正发消息的那一步换掉：这里只验证队列的进出与投递时机，不碰 WS。 */
const sendPrompt = vi.fn(async () => true);

function reset(activeId: string | null = "s1", state = "busy") {
  useAppStore.getState().setEditingQueued(null);
  sendPrompt.mockClear();
  sendPrompt.mockResolvedValue(true);
  useAppStore.setState({
    activeId,
    conversations: [{ id: "s1", cwd: "/w", title: "对话", messages: 1 }] as never,
    sessions: [{ id: "s1", cwd: "/w", state }] as never,
    items: {},
    subagentItems: {},
    perms: {},
    states: activeId ? { [activeId]: state } : {},
    inits: {},
    conns: {},
    usage: {},
    doneIds: {},
    modes: {},
    queued: {},
    settings: { providers: [], selected: { provider: "", model: "" } } as never,
    error: null,
    sendPrompt: sendPrompt as never,
  } as never);
}

const queueOf = (sid = "s1") => useAppStore.getState().queued[sid] ?? [];

/** 直接摆一条待发送（绕开「入队即发」的路径，模拟断线期间攒下来的消息）。 */
function seedQueue(sid: string, text: string) {
  reset(sid, "ready");
  useAppStore.setState({
    queued: { [sid]: [{ id: "q1", text, attachments: [], label: "附件：", ts: 1 }] },
  } as never);
  sendPrompt.mockClear();
}

describe("待发送队列", () => {
  beforeEach(() => reset());

  it("回合进行中按 Enter 只入队，不发给 claude", async () => {
    expect(useAppStore.getState().enqueuePrompt("改成不用 lodash")).toBe(true);
    await Promise.resolve();

    expect(queueOf().map((q) => q.text)).toEqual(["改成不用 lodash"]);
    expect(sendPrompt).not.toHaveBeenCalled();
    // 还没写进 claude，就不该在消息流里插用户气泡（否则会显示成已发送）。
    expect(useAppStore.getState().items.s1 ?? []).toHaveLength(0);
  });

  it("这一轮正常结束（result）就自动发队首，一条一条来", async () => {
    useAppStore.getState().enqueuePrompt("第一条");
    useAppStore.getState().enqueuePrompt("第二条");
    // 后端的顺序是「先 ready 再 result」：状态事件不触发发送，真正的触发点是 result。
    useAppStore.getState().applyEvent("s1", { kind: "session.state", data: { state: "ready" } } as never);
    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(sendPrompt).toHaveBeenCalledWith("第一条", [], "附件：", { sessionId: "s1" });
    expect(queueOf().map((q) => q.text)).toEqual(["第二条"]);
  });

  it("切对话、重连（只到 ready）都不自动发：那是被中断后暂停的队列", async () => {
    seedQueue("s1", "暂停的队列");

    useAppStore.getState().applyEvent("s1", { kind: "session.state", data: { state: "ready" } } as never);
    useAppStore.getState().setActive("s1");
    await Promise.resolve();

    expect(sendPrompt).not.toHaveBeenCalled();
    expect(queueOf()).toHaveLength(1);
  });

  it("只收到 result 也会补发", async () => {
    seedQueue("s1", "补发我");

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(queueOf()).toHaveLength(0);
  });

  it("被中断 / 出错时留在队列里，等用户自己决定", async () => {
    seedQueue("s1", "别做了，先说明思路");

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "interrupted", is_error: true },
    } as never);
    await Promise.resolve();

    expect(sendPrompt).not.toHaveBeenCalled();
    expect(queueOf()).toHaveLength(1);
  });

  it("空闲时 Enter 语义不变：入队后立刻发出去", async () => {
    reset("s1", "ready");
    useAppStore.getState().enqueuePrompt("你好");
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledWith("你好", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("回合进行中「立即插话」现在就写信道，并标出 priority=now（否则 CLI 只会等本轮收尾）", async () => {
    // reset() 的默认 state 就是 busy：这才是「插话」的语义前提。
    useAppStore.getState().enqueuePrompt("先跑测试");
    const id = queueOf()[0].id;

    await useAppStore.getState().steerQueued(id);

    expect(sendPrompt).toHaveBeenCalledWith("先跑测试", [], "附件：", { priority: "now", sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  // 空闲时同一个箭头按钮的文案是「发送这条」——那是「中断之后逐条发」的正常路径，
  // 它开的是**新的一轮**。无条件标 priority=now 的话，sendPrompt 会给这条消息打上
  // interjected，于是两轮被压成一整轮：turnsOf / turnSpans / 「N 轮」各少一格，
  // 计时行取到上一轮的提问时间，而「仅最终回答」会按合并后的轮切、藏掉上一轮的回答。
  it("空闲时「发送这条」不带 priority（它开的是新的一轮，不是插话）", async () => {
    seedQueue("s1", "空闲时发的一条");
    const id = queueOf()[0].id;

    await useAppStore.getState().steerQueued(id);

    // 不带 priority 就是普通的「发一条新消息」；带 sessionId 确保发给目标会话。
    expect(sendPrompt).toHaveBeenCalledWith("空闲时发的一条", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("排队投递不带 priority：等本轮结束后按普通消息发出去", async () => {
    seedQueue("s1", "排队的那条");
    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledWith("排队的那条", [], "附件：", { sessionId: "s1" });
  });

  it("发失败就把消息放回队首，不凭空消失", async () => {
    sendPrompt.mockResolvedValue(false);
    useAppStore.getState().enqueuePrompt("这条不能丢");
    const id = queueOf()[0].id;

    await useAppStore.getState().steerQueued(id);

    expect(queueOf().map((q) => q.text)).toEqual(["这条不能丢"]);
  });

  it("对齐 DSH：切到别的对话后，s1 正常结束的队首照样自动发给 s1（绝不发进当前对话）", async () => {
    seedQueue("s1", "留给 s1");
    useAppStore.setState({
      activeId: "s2",
      states: { s1: "busy", s2: "ready" },
      conversations: [
        { id: "s1", cwd: "/w", title: "A", messages: 1 },
        { id: "s2", cwd: "/w", title: "B", messages: 1 },
      ],
    } as never);

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    useAppStore.getState().applyEvent("s1", { kind: "session.state", data: { state: "ready" } } as never);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(sendPrompt).toHaveBeenCalledWith("留给 s1", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("改一条：正文更新、位置不变", () => {
    seedQueue("s1", "原来的说法");
    useAppStore.getState().editQueued("q1", "  换个说法  ");

    const q = queueOf();
    expect(q).toHaveLength(1);
    expect(q[0].text).toBe("换个说法");
  });

  it("正在编辑的队首会被按住，编辑结束后补发", async () => {
    seedQueue("s1", "改到一半的那条");
    useAppStore.getState().setEditingQueued("q1");

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();
    // 这一轮结束了，但那条正在被编辑：绝不能把旧文本发出去。
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(queueOf()).toHaveLength(1);

    useAppStore.getState().editQueued("q1", "改完了的版本");
    useAppStore.getState().setEditingQueued(null);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledWith("改完了的版本", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  // 切对话时 Composer 的清理 effect 会在**新**会话上调用 onEditingQueued(null)。
  // 用结束时的 activeId 取 sid 的话删的是新会话（本来就没记过），老会话那条
  // flushPending 永远留着——那一轮结束之后队首再也不会自动发出去。
  it("编辑期间切了对话，补发仍然落在开始编辑的那条会话上", async () => {
    seedQueue("s1", "改到一半的那条");
    useAppStore.getState().setEditingQueued("q1");

    // 这一轮结束：正在编辑 → 按住并记进 flushPending(s1)。
    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();
    expect(sendPrompt).not.toHaveBeenCalled();

    // 用户切到 s2（Composer 卸载会在这里调一次 onEditingQueued(null)）。
    // 对齐 DSH：即便人已切到 s2，结束编辑后队首也直接发给 s1，不发进 s2、也不用切回。
    useAppStore.setState({ activeId: "s2", states: { s1: "ready", s2: "ready" } } as never);
    useAppStore.getState().setEditingQueued(null);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledTimes(1);
    expect(sendPrompt).toHaveBeenCalledWith("改到一半的那条", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("删掉一条：只影响它，其余顺序不变", () => {
    useAppStore.getState().enqueuePrompt("第一条");
    useAppStore.getState().enqueuePrompt("第二条");
    useAppStore.getState().enqueuePrompt("第三条");
    const mid = queueOf()[1].id;

    useAppStore.getState().dropQueued(mid);

    expect(queueOf().map((q) => q.text)).toEqual(["第一条", "第三条"]);
  });

  it("队列满了拒绝入队并提示，不静默丢弃", () => {
    for (let i = 0; i < 8; i += 1) expect(useAppStore.getState().enqueuePrompt(`第 ${i} 条`)).toBe(true);

    expect(useAppStore.getState().enqueuePrompt("第 9 条")).toBe(false);
    expect(queueOf()).toHaveLength(8);
    expect(useAppStore.getState().error).toContain("最多");
  });

  it("正常结束的 result 先到时状态仍是 busy：投递许可保留到状态翻 ready 后补发", async () => {
    seedQueue("s1", "等状态落地再发");
    useAppStore.setState({ states: { s1: "busy" } } as never);

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(queueOf()).toHaveLength(1);

    useAppStore.getState().applyEvent("s1", { kind: "session.state", data: { state: "ready" } } as never);
    await Promise.resolve();
    expect(sendPrompt).toHaveBeenCalledWith("等状态落地再发", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("result 到达时切在别的对话：当场就发给 s1，不必等切回（发件目标不随 activeId 走）", async () => {
    seedQueue("s1", "后台照样发");
    useAppStore.setState({ activeId: "s2", states: { s1: "ready", s2: "ready" } } as never);

    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "success", is_error: false },
    } as never);
    await Promise.resolve();

    expect(sendPrompt).toHaveBeenCalledWith("后台照样发", [], "附件：", { sessionId: "s1" });
    expect(queueOf()).toHaveLength(0);
  });

  it("按 Esc 中断（非正常 result）切走再切回也不自动发", async () => {
    seedQueue("s1", "中断后留在队列里");
    useAppStore.getState().applyEvent("s1", {
      kind: "cli",
      data: { type: "result", subtype: "interrupted", is_error: true },
    } as never);
    useAppStore.setState({ activeId: "s2" } as never);
    useAppStore.getState().setActive("s1");
    await Promise.resolve();
    expect(sendPrompt).not.toHaveBeenCalled();
    expect(queueOf()).toHaveLength(1);
  });

  it("投递途中发送失败：稍后自动重试，不丢消息也不用人点", async () => {
    vi.useFakeTimers();
    try {
      seedQueue("s1", "网络抖一下");
      sendPrompt.mockResolvedValueOnce(false).mockResolvedValueOnce(true);

      useAppStore.getState().applyEvent("s1", {
        kind: "cli",
        data: { type: "result", subtype: "success", is_error: false },
      } as never);
      await vi.advanceTimersByTimeAsync(0);
      expect(sendPrompt).toHaveBeenCalledTimes(1);
      expect(queueOf().map((q) => q.text)).toEqual(["网络抖一下"]);

      await vi.advanceTimersByTimeAsync(2000);
      expect(sendPrompt).toHaveBeenCalledTimes(2);
      expect(queueOf()).toHaveLength(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("手动中断撤销尚未落地的投递许可，不会在重试时偷偷发出去", async () => {
    vi.useFakeTimers();
    try {
      seedQueue("s1", "别发了");
      useAppStore.setState({ states: { s1: "busy" } } as never);
      useAppStore.getState().applyEvent("s1", {
        kind: "cli",
        data: { type: "result", subtype: "success", is_error: false },
      } as never);
      useAppStore.getState().interrupt();
      useAppStore.setState({ states: { s1: "ready" } } as never);
      await vi.advanceTimersByTimeAsync(5000);
      expect(sendPrompt).not.toHaveBeenCalled();
      expect(queueOf()).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("resync 丢掉缓冲里的 result 后，按转录末尾的正常收尾恢复投递（中断转录则不发）", async () => {
    vi.useFakeTimers();
    try {
      seedQueue("s1", "断线重连后补发");
      useAppStore.setState({
        states: { s1: "ready" },
        items: { s1: [{ kind: "result", id: "r1", seq: 1, ts: 1, isError: false, subtype: "success" }] },
      } as never);

      useAppStore.getState().applyEvent("s1", {
        kind: "session.resync",
        data: { seq: 30, epoch: "e1" },
      } as never);
      await vi.advanceTimersByTimeAsync(2000);
      expect(sendPrompt).toHaveBeenCalledWith("断线重连后补发", [], "附件：", { sessionId: "s1" });

      sendPrompt.mockClear();
      seedQueue("s1", "中断的不发");
      useAppStore.setState({
        states: { s1: "ready" },
        items: { s1: [{ kind: "result", id: "r2", seq: 2, ts: 2, isError: true, subtype: "interrupt" }] },
      } as never);
      useAppStore.getState().applyEvent("s1", {
        kind: "session.resync",
        data: { seq: 50, epoch: "e1" },
      } as never);
      await vi.advanceTimersByTimeAsync(5000);
      expect(sendPrompt).not.toHaveBeenCalled();
      expect(queueOf()).toHaveLength(1);
    } finally {
      vi.useRealTimers();
    }
  });
});
