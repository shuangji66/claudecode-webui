import { afterEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import {
  DEFAULT_READ_ALOUD_MODE,
  parseReadAloudMode,
  readAloudMode,
  resetReadAloudModeCache,
  setReadAloudMode,
  useReadAloudMode,
} from "./readAloudPref";

describe("readAloudPref", () => {
  afterEach(() => {
    localStorage.clear();
    resetReadAloudModeCache();
  });

  it("默认关闭，非法值回落 off，切换写 localStorage 并通知 hook", () => {
    expect(DEFAULT_READ_ALOUD_MODE).toBe("off");
    expect(parseReadAloudMode("weird")).toBe("off");
    expect(parseReadAloudMode(null)).toBe("off");
    expect(readAloudMode()).toBe("off");

    const { result } = renderHook(() => useReadAloudMode());
    expect(result.current).toBe("off");
    act(() => setReadAloudMode("on"));
    expect(result.current).toBe("on");
    expect(localStorage.getItem("ccweb-read-aloud")).toBe("on");

    act(() => setReadAloudMode("off"));
    expect(result.current).toBe("off");
  });

  it("跨标签页 storage 事件刷新缓存", () => {
    localStorage.setItem("ccweb-read-aloud", "on");
    const { result } = renderHook(() => useReadAloudMode());
    expect(result.current).toBe("on");
    act(() => {
      localStorage.setItem("ccweb-read-aloud", "off");
      window.dispatchEvent(new StorageEvent("storage", { key: "ccweb-read-aloud" }));
    });
    expect(result.current).toBe("off");
    void vi;
  });
});
