import { afterEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";
import { Toast } from "./Toast";
import { TOAST_BOX } from "./toastStyle";
import { TOAST_MS, useAppStore } from "../../store/useAppStore";

describe("Toast", () => {
  afterEach(() => {
    act(() => useAppStore.getState().clearToast());
    vi.useRealTimers();
  });

  // 活区常驻、内容为空：读屏软件不朗读「和容器一起插入」的内容，
  // 只朗读「已在监听的容器内容变了」。所以这里断言的是「没有可见文案」。
  it("没有提示时活区存在但没有任何文案", () => {
    useAppStore.setState({ toast: null });
    render(<Toast />);
    expect(screen.getByRole("status")).toBeEmptyDOMElement();
  });

  // 只报一句就消失：它浮在输入框上方，一直挂着会挡住点按。
  it("弹出后到点自动消失", () => {
    vi.useFakeTimers();
    useAppStore.setState({ toast: null });
    render(<Toast />);

    act(() => useAppStore.getState().showToast("已归档的对话需要先取消归档才能打开"));
    expect(screen.getByRole("status")).toHaveTextContent("先取消归档");

    act(() => {
      vi.advanceTimersByTime(TOAST_MS - 100);
    });
    expect(screen.getByRole("status")).toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(200);
    });
    expect(screen.getByRole("status")).toBeEmptyDOMElement();
  });

  // 全站只有一套 toast 外观：主题色底 + 白字。以前这里用 `bg-ink text-canvas`，
  // 深色主题下是一块灰底浅字，浮在设置抽屉那层 `bg-canvas` 上几乎看不出来。
  // 设置弹窗里那条（`layout/settings/SettingsToast`）共用同一个 `TOAST_BOX`。
  it("外观是主题色底 + 白字，与设置弹窗里那条共用一份", () => {
    useAppStore.setState({ toast: null });
    render(<Toast />);
    act(() => useAppStore.getState().showToast("一句话"));
    const box = screen.getByText("一句话");
    expect(box.className).toContain("bg-brand");
    expect(box.className).toContain("text-white");
    expect(box.className).toContain(TOAST_BOX);
  });

  // 连点两处：后一条覆盖前一条，并且从新的一条重新计时（旧计时器不能把它提前收掉）。
  it("新的提示覆盖旧的并重新计时", () => {
    vi.useFakeTimers();
    useAppStore.setState({ toast: null });
    render(<Toast />);

    act(() => useAppStore.getState().showToast("第一条"));
    act(() => {
      vi.advanceTimersByTime(TOAST_MS - 200);
    });
    act(() => useAppStore.getState().showToast("第二条"));
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(screen.getByRole("status")).toHaveTextContent("第二条");
  });
});

describe("aboveModal", () => {
  afterEach(() => {
    useAppStore.setState({ toast: null });
  });

  it("默认压在模态之下（z-46）", () => {
    useAppStore.setState({ toast: { seq: 1, text: "普通提示" } });
    render(<Toast />);
    const box = screen.getByText("普通提示").closest("div.pointer-events-none")!;
    expect(box.className).toContain("z-[46]");
    expect(box.className).not.toContain("z-[60]");
  });

  // 附件占用提醒要盖过首屏可能出现的弹窗，否则用户根本看不见（实测被吃掉）。
  it("aboveModal 抬到模态之上（z-60），但仍然不挡操作", () => {
    useAppStore.setState({ toast: { seq: 1, text: "附件占用提醒", aboveModal: true } });
    render(<Toast />);
    const box = screen.getByText("附件占用提醒").closest("div.pointer-events-none")!;
    expect(box.className).toContain("z-[60]");
    // 无论哪一档都是 pointer-events-none：浮在上面也不能挡住点按。
    expect(box.className).toContain("pointer-events-none");
  });
});
