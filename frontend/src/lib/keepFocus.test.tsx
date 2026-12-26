import { useRef } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { isEditableEventTarget, keepFocusPressProps, useKeepFocusTap } from "./keepFocus";

function Harness({ onClick }: { onClick: () => void }) {
  const ref = useRef<HTMLDivElement>(null);
  useKeepFocusTap(ref);
  return (
    <div ref={ref}>
      <div contentEditable aria-label="编辑器">
        <span>正文</span>
        <button type="button" data-tap-handled aria-label="行内删除" onClick={onClick}>
          ×
        </button>
      </div>
      <button type="button" aria-label="发送" onClick={onClick}>
        发送
      </button>
      <input aria-label="搜索" />
    </div>
  );
}

function touch(el: Element, type: string, x = 10, y = 10, cancelable = true) {
  const event = new Event(type, { bubbles: true, cancelable });
  Object.defineProperty(event, "touches", {
    value: type === "touchend" || type === "touchcancel" ? [] : [{ identifier: 1, clientX: x, clientY: y }],
  });
  Object.defineProperty(event, "changedTouches", {
    value: [{ identifier: 1, clientX: x, clientY: y }],
  });
  act(() => {
    el.dispatchEvent(event);
  });
  return event;
}

describe("useKeepFocusTap", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("点按钮：touchstart 不拦（允许滚动判定），touchend 拦兼容鼠标事件并触发一次 click", () => {
    const onClick = vi.fn();
    render(<Harness onClick={onClick} />);
    const btn = screen.getByRole("button", { name: "发送" });

    const start = touch(btn, "touchstart");
    expect(start.defaultPrevented).toBe(false);
    const end = touch(btn, "touchend");
    expect(end.defaultPrevented).toBe(true);
    expect(onClick).toHaveBeenCalledTimes(1);

    // 若 WebView 仍补发了兼容 click，也不再执行第二次。
    fireEvent.click(btn);
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  it("滑动超过 slop 不算点按：不拦 touchend，也不触发按钮", () => {
    const onClick = vi.fn();
    render(<Harness onClick={onClick} />);
    const btn = screen.getByRole("button", { name: "发送" });

    touch(btn, "touchstart", 10, 10);
    touch(btn, "touchmove", 10, 60);
    const end = touch(btn, "touchend", 10, 60);
    expect(end.defaultPrevented).toBe(false);
    expect(onClick).not.toHaveBeenCalled();
  });

  it("点输入框与编辑器正文本身：不拦默认行为、不抢光标", () => {
    const onClick = vi.fn();
    render(<Harness onClick={onClick} />);
    const editorText = screen.getByText("正文");
    touch(editorText, "touchstart");
    expect(touch(editorText, "touchend").defaultPrevented).toBe(false);
    touch(screen.getByLabelText("搜索"), "touchstart");
    expect(touch(screen.getByLabelText("搜索"), "touchend").defaultPrevented).toBe(false);
    expect(onClick).not.toHaveBeenCalled();
  });

  it("标记 data-tap-handled 的按钮：只拦兼容 click，不替它重复触发", () => {
    const onClick = vi.fn();
    render(<Harness onClick={onClick} />);
    const chipBtn = screen.getByRole("button", { name: "行内删除" });
    touch(chipBtn, "touchstart");
    expect(touch(chipBtn, "touchend").defaultPrevented).toBe(true);
    expect(onClick).not.toHaveBeenCalled();
  });

  it("disabled 按钮：不触发 click", () => {
    const onClick = vi.fn();
    function DisabledProbe() {
      const ref = useRef<HTMLDivElement>(null);
      useKeepFocusTap(ref);
      return (
        <div ref={ref}>
          <button type="button" disabled aria-label="禁用按钮" onClick={onClick}>
            x
          </button>
        </div>
      );
    }
    render(<DisabledProbe />);
    touch(screen.getByRole("button", { name: "禁用按钮" }), "touchstart");
    touch(screen.getByRole("button", { name: "禁用按钮" }), "touchend");
    expect(onClick).not.toHaveBeenCalled();
  });

  it("keepFocusPressProps 拦 pointerdown / mousedown，但放行输入框", () => {
    render(
      <div {...keepFocusPressProps}>
        <button type="button">按钮</button>
        <input aria-label="输入" />
      </div>,
    );
    expect(fireEvent.pointerDown(screen.getByRole("button", { name: "按钮" }))).toBe(false);
    expect(fireEvent.mouseDown(screen.getByRole("button", { name: "按钮" }))).toBe(false);
    expect(fireEvent.pointerDown(screen.getByLabelText("输入"))).toBe(true);
  });

  it("isEditableEventTarget 判定", () => {
    render(<Harness onClick={() => {}} />);
    expect(isEditableEventTarget(screen.getByText("正文"))).toBe(true);
    expect(isEditableEventTarget(screen.getByRole("button", { name: "行内删除" }))).toBe(false);
    expect(isEditableEventTarget(screen.getByRole("button", { name: "发送" }))).toBe(false);
  });
});
