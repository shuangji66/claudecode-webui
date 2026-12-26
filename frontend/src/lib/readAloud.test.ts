import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  currentReadAloudTargetKey,
  pickVoice,
  resetReadAloudForTest,
  setReadAloudBackendForTest,
  speechSynthesisSupported,
  startReadAloud,
  stopReadAloud,
} from "./readAloud";

interface FakeUtterance {
  text: string;
  lang: string;
  rate: number;
  voice?: SpeechSynthesisVoice;
  onend: (() => void) | null;
  onerror: ((e: { error: string }) => void) | null;
}

function fakeVoice(lang: string, localService = true, name = lang): SpeechSynthesisVoice {
  return { lang, localService, name, default: false, voiceURI: name } as SpeechSynthesisVoice;
}

describe("readAloud（speechSynthesis 播放器）", () => {
  let spoken: FakeUtterance[];
  let cancelCount = 0;
  let voices: SpeechSynthesisVoice[];
  let listeners: Map<string, Set<() => void>>;

  beforeEach(() => {
    vi.useFakeTimers();
    spoken = [];
    cancelCount = 0;
    voices = [fakeVoice("zh-CN"), fakeVoice("en-US")];
    listeners = new Map();
    setReadAloudBackendForTest({
      synth: {
        speak: (u) => spoken.push(u as unknown as FakeUtterance),
        cancel: () => { cancelCount += 1; },
        getVoices: () => voices,
        addEventListener: (type: string, fn: EventListenerOrEventListenerObject) => {
          const set = listeners.get(String(type)) ?? new Set();
          const cb = typeof fn === "function" ? fn : () => fn.handleEvent(new Event("voiceschanged"));
          set.add(cb as () => void);
          listeners.set(String(type), set);
        },
        removeEventListener: (type: string, fn: EventListenerOrEventListenerObject) => {
          void fn;
          listeners.delete(String(type));
        },
      },
      createUtterance: (text) => ({ text, lang: "", rate: 1, onend: null, onerror: null }),
    });
    resetReadAloudForTest();
  });

  afterEach(() => {
    resetReadAloudForTest();
    setReadAloudBackendForTest(undefined);
    vi.useRealTimers();
  });

  const advance80 = () => vi.advanceTimersByTime(90);

  it("pickVoice 优先本地精确语言，再同语种其它地区", () => {
    expect(pickVoice([fakeVoice("en-US", false), fakeVoice("zh-HK", false), fakeVoice("zh-CN", true)], "zh-CN")?.lang).toBe("zh-CN");
    expect(pickVoice([fakeVoice("zh-TW")], "zh-CN")?.lang).toBe("zh-TW");
    expect(pickVoice([fakeVoice("fr-FR")], "zh-CN")).toBeUndefined();
  });

  it("按段依次播放，全部播完回到空闲；中文选中文音色", () => {
    const text = "第一句话很短。" + "这是一段足够长需要拆成两段的文字内容。".repeat(30);
    expect(startReadAloud(text, "s1:m1")).toBe(true);
    expect(currentReadAloudTargetKey()).toBe("s1:m1");
    advance80();
    expect(spoken.length).toBe(1);
    expect(spoken[0].voice?.lang).toBe("zh-CN");
    const firstCount = spoken.length;
    spoken[0].onend?.();
    expect(spoken.length).toBe(firstCount + 1); // 立刻排下一段
    // 连续触发剩余 onend 直到清空
    for (let guard = 0; guard < 100; guard++) {
      const last = spoken[spoken.length - 1];
      if (currentReadAloudTargetKey() === null) break;
      last.onend?.();
    }
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(spoken.length).toBeGreaterThanOrEqual(2);
  });

  it("读新的一条会取消旧的，旧回调不再驱动播放", () => {
    expect(startReadAloud("第一条回复正文内容。", "s1:m1")).toBe(true);
    advance80();
    const first = spoken[0];
    expect(startReadAloud("第二条回复正文内容。", "s1:m2")).toBe(true);
    expect(currentReadAloudTargetKey()).toBe("s1:m2");
    first.onend?.(); // 迟到的旧 onend
    advance80();
    expect(currentReadAloudTargetKey()).toBe("s1:m2");
  });

  it("stopReadAloud 清空状态；interrupted 报错不算失败", () => {
    const onError = vi.fn();
    startReadAloud("需要读的一段话。", "s1:m1", { onError });
    advance80();
    const u = spoken[0];
    stopReadAloud();
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(cancelCount).toBeGreaterThan(0);
    u.onerror?.({ error: "interrupted" });
    expect(onError).not.toHaveBeenCalled();
  });

  it("首段未出声即报错会重试一次；重试仍失败回调 onError('synthesis')", () => {
    const onError = vi.fn();
    startReadAloud("需要读的一段话。", "s1:m1", { onError });
    expect(spoken).toHaveLength(1); // 同步立刻 speak，不等定时器
    spoken[0].onerror?.({ error: "synthesis-failed" });
    expect(onError).not.toHaveBeenCalled();
    vi.advanceTimersByTime(200); // 重试延迟
    expect(spoken).toHaveLength(2);
    (spoken[1] as unknown as { onstart?: () => void }).onstart?.();
    spoken[1].onerror?.({ error: "synthesis-failed" });
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(onError).toHaveBeenCalledWith("synthesis");
  });

  it("飞牛 WebView 场景：getVoices() 返回空也立即同步 speak，不等 voiceschanged、不先 cancel", () => {
    voices = [];
    expect(startReadAloud("需要读的一段话。", "s1:m1")).toBe(true);
    expect(spoken).toHaveLength(1); // 同步手势栈里已入队
    expect(spoken[0].lang).toBe("zh-CN"); // 只设 lang 不设 voice
    expect(spoken[0].voice).toBeUndefined();
    expect(cancelCount).toBe(0); // 首次朗读前绝不先 cancel
  });

  it("首段 speak 被引擎静默吞掉（无 onstart）：看门狗超时自动 cancel 并重念", () => {
    const onError = vi.fn();
    startReadAloud("需要读的一段话。", "s1:m1", { onError });
    expect(spoken).toHaveLength(1);
    // 不触发 onstart，快进过超时阈值（7000ms）
    vi.advanceTimersByTime(7100);
    expect(cancelCount).toBe(1); // 自动 cancel 掉卡死的 utterance
    vi.advanceTimersByTime(200); // 重试间隔
    expect(spoken).toHaveLength(2); // 自动重念了第 2 次
    (spoken[1] as unknown as { onstart?: () => void }).onstart?.();
    spoken[1].onend?.();
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(onError).not.toHaveBeenCalled();
  });

  it("正在朗读时切换另一条才延迟（避免 cancel 后立刻 speak 卡 pending）", () => {
    startReadAloud("第一条。", "s1:m1");
    expect(spoken).toHaveLength(1);
    startReadAloud("紧接着第二条。", "s1:m2");
    expect(spoken).toHaveLength(1); // 刚 cancel 过，先不立刻 speak
    vi.advanceTimersByTime(200);
    expect(spoken).toHaveLength(2);
  });

  it("纯代码块/表格返回 false 不进入朗读", () => {
    expect(startReadAloud("```js\nlet a = 1;\n```", "s1:m1")).toBe(false);
    expect(currentReadAloudTargetKey()).toBeNull();
  });

  it("环境不支持时返回 false", () => {
    setReadAloudBackendForTest(undefined);
    // jsdom 没有 window.speechSynthesis（或没挂 SpeechSynthesisUtterance）
    if (!speechSynthesisSupported()) {
      expect(startReadAloud("你好", "s1:m1")).toBe(false);
    }
  });
});
