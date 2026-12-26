import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { ReadAloudButton } from "./ReadAloudButton";
import { resetReadAloudModeCache, setReadAloudMode } from "../../lib/readAloudPref";
import {
  currentReadAloudTargetKey,
  resetReadAloudForTest,
  setReadAloudBackendForTest,
  stopReadAloud,
} from "../../lib/readAloud";

describe("ReadAloudButton", () => {
  let cancelCount = 0;
  let spoken: { text: string; lang: string; onend: (() => void) | null; onerror: unknown }[];

  beforeEach(() => {
    vi.useFakeTimers();
    localStorage.clear();
    resetReadAloudModeCache();
    resetReadAloudForTest();
    cancelCount = 0;
    spoken = [];
    setReadAloudBackendForTest({
      synth: {
        speak: (u) => spoken.push(u as never),
        cancel: () => { cancelCount += 1; },
        getVoices: () => [{ lang: "zh-CN", localService: true, name: "zh", default: true, voiceURI: "zh" } as SpeechSynthesisVoice],
        addEventListener: (_t: string, _f: EventListenerOrEventListenerObject) => {},
        removeEventListener: (_t: string, _f: EventListenerOrEventListenerObject) => {},
      },
      createUtterance: (text) => ({ text, lang: "", rate: 1, onend: null, onerror: null }),
    });
  });

  afterEach(() => {
    resetReadAloudForTest();
    setReadAloudBackendForTest(undefined);
    localStorage.clear();
    resetReadAloudModeCache();
    vi.useRealTimers();
  });

  it("默认关闭时不显示按钮", () => {
    render(<ReadAloudButton text="你好，世界。" id="m1" />);
    expect(screen.queryByRole("button", { name: "朗读回复" })).toBeNull();
  });

  it("开启后点击开始朗读，再点停止；关闭开关立即停止", () => {
    setReadAloudMode("on");
    const { rerender } = render(<ReadAloudButton text="你好，世界。" id="m1" />);
    const btn = screen.getByRole("button", { name: "朗读回复" });
    fireEvent.click(btn);
    expect(currentReadAloudTargetKey()).toContain(":m1");
    expect(screen.getByRole("button", { name: "停止朗读" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "停止朗读" }));
    expect(currentReadAloudTargetKey()).toBeNull();

    // 再开一次，随后关掉开关
    fireEvent.click(screen.getByRole("button", { name: "朗读回复" }));
    setReadAloudMode("off");
    rerender(<ReadAloudButton text="你好，世界。" id="m1" />);
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(screen.queryByRole("button", { name: "朗读回复" })).toBeNull();
  });

  it("卸载（切换对话导致组件移除）时停止本组朗读", () => {
    setReadAloudMode("on");
    const { unmount } = render(<ReadAloudButton text="你好，世界。" id="m1" />);
    fireEvent.click(screen.getByRole("button", { name: "朗读回复" }));
    expect(currentReadAloudTargetKey()).not.toBeNull();
    unmount();
    expect(currentReadAloudTargetKey()).toBeNull();
    expect(cancelCount).toBeGreaterThan(0);
    stopReadAloud();
  });
});
