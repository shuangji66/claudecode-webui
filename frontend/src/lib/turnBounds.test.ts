// 「这一轮从哪到哪、收尾了没有」这三条判据的回归。
//
// 这一份之所以必须单独测：它原来是三个地方各写一遍，写出来的答案互相矛盾
// （`turnSpans` 说「还在跑」而 `currentTurnSettled` 说「已收尾」），而界面上的表现
// 是「插话之后凭空冒出灰条、用量贴在中途那条回答上」（两张截图报过）。

import { describe, expect, it } from "vitest";
import type { AssistantItem, Item, ResultItem, ToolItem, UserItem } from "./model";
import { handoffResult, lastTurnStart, turnSettledByResult } from "./turnBounds";

let seq = 0;
const user = (text: string, interjected = false): UserItem => ({
  id: `u${++seq}`,
  seq: 0,
  ts: 0,
  kind: "user",
  text,
  ...(interjected ? { interjected: true } : {}),
});
const reply = (text: string): AssistantItem => ({ id: `a${++seq}`, seq: 0, ts: 0, kind: "assistant", text, streaming: false });
const tool = (id: string, extra: Partial<ToolItem> = {}): ToolItem => ({
  id: `t${++seq}`,
  seq: 0,
  ts: 0,
  kind: "tool",
  toolUseId: id,
  name: "Bash",
  input: { command: "make test" },
  ...extra,
});
const result = (extra: Partial<ResultItem> = {}): ResultItem => ({
  id: `r${++seq}`,
  seq: 0,
  ts: 0,
  kind: "result",
  isError: false,
  ...extra,
});

describe("lastTurnStart", () => {
  it("轮头只认用户消息与唤醒通知，插话不算", () => {
    const items = [user("第一问"), reply("答"), user("插话", true), reply("接着答")];
    expect(lastTurnStart(items)).toBe(0);
  });

  it("第二条用户消息才是本轮起点", () => {
    const items = [user("第一问"), reply("答"), user("第二问"), reply("答二")];
    expect(lastTurnStart(items)).toBe(2);
  });

  it("唤醒通知也是轮头", () => {
    const items: Item[] = [
      user("问"),
      { id: "w1", seq: 0, ts: 0, kind: "wake", origin: "task", text: "" },
      reply("唤醒轮的答"),
    ];
    expect(lastTurnStart(items)).toBe(1);
  });

  it("一条轮头都没有时从 0 算", () => {
    expect(lastTurnStart([reply("孤立的回答")])).toBe(0);
    expect(lastTurnStart([])).toBe(0);
  });
});

describe("handoffResult", () => {
  it("紧挨着插话的出错 result 是交棒", () => {
    const items = [
      user("问"),
      reply("说到一半"),
      user("插话", true),
      // 插话打断本轮：被打断的那段正文排在气泡之后补发下来
      reply("被截断的正文"),
      result({ isError: true, subtype: "error_during_execution", queuedTurns: 1 }),
    ];
    expect(handoffResult(items, items.length - 1)).toBe(true);
  });

  it("用户按 Esc（queuedTurns 为 0）不是交棒", () => {
    const items = [user("问"), reply("说到一半"), result({ isError: true, subtype: "error_during_execution" })];
    expect(handoffResult(items, items.length - 1)).toBe(false);
  });

  it("插话之后真的干活了，那条 result 不是交棒", () => {
    const items = [
      user("问"),
      user("插话", true),
      tool("tu1"),
      result({ isError: true, subtype: "error_during_execution", queuedTurns: 1 }),
    ];
    // 工具/思考不越过：这一轮在插话之后确实跑过，那条 result 是真收尾。
    expect(handoffResult(items, items.length - 1)).toBe(false);
  });

  it("queuedTurns > 0 但前面没有插话（连发两条普通消息）不是交棒", () => {
    const items = [user("问"), reply("答"), result({ subtype: "success", queuedTurns: 1 })];
    expect(handoffResult(items, items.length - 1)).toBe(false);
  });

  it("正常成功的 result 不是交棒", () => {
    const items = [user("问"), reply("答"), result({ subtype: "success" })];
    expect(handoffResult(items, items.length - 1)).toBe(false);
  });
});

describe("turnSettledByResult", () => {
  it("末尾有 result 才算收尾", () => {
    expect(turnSettledByResult([user("问"), reply("答"), result()])).toBe(true);
    // 没有 result（还在跑 / 转录回放）就不算。
    expect(turnSettledByResult([user("问"), reply("答")])).toBe(false);
  });

  it("result 之后又有正文 → 不算收尾（旧实现这里判反了）", () => {
    const items = [user("问"), reply("先说一句"), result(), reply("result 之后模型又说了话")];
    expect(turnSettledByResult(items)).toBe(false);
  });

  it("result 之后又有工具 → 不算收尾", () => {
    const items = [user("问"), reply("先说一句"), result(), tool("tu1", { doneAt: 1 })];
    expect(turnSettledByResult(items)).toBe(false);
  });

  it("交棒 result 不算收尾（往前找轮头穿过了插话气泡）", () => {
    const items = [
      user("问"),
      reply("被截断的正文"),
      user("插话", true),
      result({ isError: true, subtype: "error_during_execution", queuedTurns: 1 }),
      reply("插话之后接着跑"),
    ];
    // 末尾那条 result 在插话之前、且是交棒：这一轮还在跑。
    expect(turnSettledByResult(items)).toBe(false);
  });

  it("前台工具还挂着 → 不算收尾", () => {
    const items = [user("问"), tool("tu1"), result()];
    expect(turnSettledByResult(items)).toBe(false);
  });

  it("后台任务卡（task: true）不算「前台工具还挂着」", () => {
    // 它的 tool_result 只是启动回执，永远等不到真正的收尾。
    const items = [user("问"), tool("tu1", { task: true, doneAt: 1 }), result()];
    expect(turnSettledByResult(items)).toBe(true);
  });

  it("历史轮里被中断、永远拿不到结果的前台工具不压住本轮", () => {
    const items = [
      user("旧的一轮"),
      tool("tu_old"), // 用户按停止，tool_result 永远不来
      result({ isError: true, subtype: "error_during_execution" }),
      user("新的一轮"),
      tool("tu_new", { task: true, doneAt: 2 }),
      result(),
    ];
    expect(turnSettledByResult(items)).toBe(true);
  });

  it("空正文的助手气泡不算「这一轮说了话」", () => {
    const items = [user("问"), reply("   "), result()];
    expect(turnSettledByResult(items)).toBe(true);
  });
});
