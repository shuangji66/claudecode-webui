// 触屏上点按钮「不夺焦点、不收软键盘、动作照常执行」。
//
// 起因：移动端输入框拉起虚拟键盘后，点输入卡上的其他按钮（发送 / 中断 / + / 权限 /
// 模型 / 附件移除等）只把输入框弄失焦、收回键盘，按钮本身没触发或要点第二下。
// 两个叠加的原因：
// - 键盘收起时输入卡位置变化，touchstart 与 click 之间按钮挪了位，浏览器取消 click；
//   或者在 touch 默认行为里焦点从 contenteditable 被挪走（iOS 点 `<button>` 也不给
//   button 焦点，而是直接 blur 当前输入框），兼容 click 被那次手势清理吞掉。
// - 只挡 `pointerdown` / `mousedown` 不够：iOS WKWebView 的焦点转移发生在 touch
//   默认行为里（见坑库 sidebar-terminal 的 TerminalKeybar 实测），且 React 根容器上的
//   `onTouchStart` 是 passive，`preventDefault` 不生效。
//
// 为什么拦 `touchend` 而不是 `touchstart`：
// - `touchend` 的 `preventDefault`（必须原生 `{ passive: false }` 监听）会取消浏览器
//   接下来要派发的兼容 mousemove / mousedown / focus / mouseup / click 整串事件——
//   也就是焦点转移与按钮位移都还没发生就被拦下；随后我们在 `touchend` 里直接对目标
//   `<button>` 调一次原生 `.click()`（脚本 `.click()` 只触发 click 事件、不移动焦点），
//   动作在用户手势内同步执行（`fileRef.click()` 这类需要用户激活的操作也能开选择器）。
// - 不拦 `touchstart` / `touchmove`，所以**长菜单列表照样可以手指滑动滚动**；只有
//   「位移小于 slop 的抬手」才按点按处理，划动超过 slop 一律放行给原生滚动。
// - 桌面鼠标、键盘（Enter / 空格）完全不经过 touch 通路，仍走原生 `click`；`keepFocusPressProps`
//   只在鼠标按下时补 `preventDefault`，让桌面点选菜单也不丢输入框焦点。

import { useEffect, type RefObject, type SyntheticEvent } from "react";
import { COMPAT_CLICK_WINDOW_MS, TAP_SLOP_PX } from "./touchTap";

const EDITABLE_SELECTOR =
  'input, textarea, select, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]';

/** 事件目标是否落在需要正常聚焦输入的控件里（输入框、textarea、contenteditable 正文）。 */
export function isEditableEventTarget(target: EventTarget | null): boolean {
  if (!target || typeof (target as Element).closest !== "function") return false;
  const el = target as Element;
  // contenteditable 里的引用 chip 删除键是按钮，不是可编辑正文：点它同样不该收键盘。
  if (el.closest("button, a[href]")) return false;
  return el.closest(EDITABLE_SELECTOR) !== null;
}

function keepFocusOnMouseOrPointer(e: SyntheticEvent) {
  if (isEditableEventTarget(e.target)) return;
  if (e.cancelable) e.preventDefault();
}

/** 展开到菜单 / 候选面板根节点上的 props（鼠标按下不抢焦点；触屏由 useKeepFocusTap 处理）。 */
export const keepFocusPressProps = {
  onPointerDown: keepFocusOnMouseOrPointer,
  onMouseDown: keepFocusOnMouseOrPointer,
};

interface TrackedTouch {
  id: number;
  x: number;
  y: number;
  moved: boolean;
  btn: HTMLButtonElement;
}

/**
 * 让容器内（不含可输入控件内部）的触屏点按钮既不转移焦点，又保证触发一次按钮 `click`。
 * @param active 菜单类按需挂载的容器在打开时传 true（打开后才把监听挂到 ref 上）。
 */
export function useKeepFocusTap(rootRef: RefObject<HTMLElement | null>, active = true): void {
  useEffect(() => {
    if (!active) return;

    let tracked: TrackedTouch | null = null;
    let suppressCompatFor: HTMLButtonElement | null = null;
    let suppressTimer: number | null = null;
    let inSyntheticClick = false;

    const clearSuppress = () => {
      suppressCompatFor = null;
      if (suppressTimer !== null) {
        window.clearTimeout(suppressTimer);
        suppressTimer = null;
      }
    };

    // 监听挂 document 而不是 rootRef.current：Menu 首次渲染时 pos 为 null 会 return null，
    // 下一帧定位算出来才把 portal 内容挂进 DOM——那时 ref 才从 null 变成元素，而 active
    // 一直是 true，effect 不会重跑，挂在 ref 上的监听就永久漏挂了。事件触发时再读
    // rootRef.current 判断归属，不管 DOM 子树什么时候挂上都能接住。
    const targetButton = (target: EventTarget | null): HTMLButtonElement | null => {
      const root = rootRef.current;
      if (!root) return null;
      if (!target || isEditableEventTarget(target)) return null;
      const btn = (target as Element).closest("button");
      if (!btn || !root.contains(btn)) return null;
      return btn;
    };

    const onTouchStart = (event: TouchEvent) => {
      clearSuppress();
      if (event.touches.length !== 1) {
        tracked = null;
        return;
      }
      const btn = targetButton(event.target);
      if (!btn) {
        tracked = null;
        return;
      }
      const touch = event.touches[0];
      tracked = { id: touch.identifier, x: touch.clientX, y: touch.clientY, moved: false, btn };
    };

    const onTouchMove = (event: TouchEvent) => {
      const t = tracked;
      if (!t) return;
      for (let i = 0; i < event.touches.length; i++) {
        const touch = event.touches[i];
        if (touch.identifier === t.id) {
          if (Math.abs(touch.clientX - t.x) > TAP_SLOP_PX || Math.abs(touch.clientY - t.y) > TAP_SLOP_PX) {
            t.moved = true;
          }
          return;
        }
      }
      t.moved = true;
    };

    const onTouchEnd = (event: TouchEvent) => {
      const t = tracked;
      if (!t) return;
      let endTouch: Touch | undefined;
      for (let i = 0; i < event.changedTouches.length; i++) {
        const touch = event.changedTouches[i];
        if (touch.identifier === t.id) endTouch = touch;
      }
      if (!endTouch) return;
      tracked = null;
      if (t.moved) return;
      if (Math.abs(endTouch.clientX - t.x) > TAP_SLOP_PX || Math.abs(endTouch.clientY - t.y) > TAP_SLOP_PX) {
        return;
      }
      // 手指没划过：取消兼容鼠标事件与焦点转移，手动执行按钮动作。
      if (event.cancelable) event.preventDefault();
      if (!t.btn.isConnected || t.btn.disabled) return;
      // 已挂 `useTouchTap` 的按钮（如引用 chip 删除键）自己在 pointerup/touchend 结算：
      // 不替它再点一次（它的 React 合成 touchend 监听与这里的原生监听在同一次事件里都会跑），
      // 只替它拦掉兼容 click / 焦点转移即可。
      if (t.btn.hasAttribute("data-tap-handled")) return;
      suppressCompatFor = t.btn;
      suppressTimer = window.setTimeout(clearSuppress, COMPAT_CLICK_WINDOW_MS);
      inSyntheticClick = true;
      try {
        t.btn.click();
      } finally {
        inSyntheticClick = false;
      }
    };

    const onTouchCancel = () => {
      tracked = null;
    };

    // 兜底：个别 WebView 在 `touchend` 被取消后仍派发兼容 click，别把同一次手势执行两遍。
    const onClickCapture = (event: MouseEvent) => {
      if (inSyntheticClick || !suppressCompatFor) return;
      const btn = suppressCompatFor;
      const target = event.target as Node | null;
      if (target && (target === btn || btn.contains(target))) {
        clearSuppress();
        event.preventDefault();
        event.stopPropagation();
      }
    };

    document.addEventListener("touchstart", onTouchStart, { passive: true });
    document.addEventListener("touchmove", onTouchMove, { passive: true });
    document.addEventListener("touchend", onTouchEnd, { passive: false });
    document.addEventListener("touchcancel", onTouchCancel, { passive: true });
    document.addEventListener("click", onClickCapture, true);
    return () => {
      clearSuppress();
      document.removeEventListener("touchstart", onTouchStart);
      document.removeEventListener("touchmove", onTouchMove);
      document.removeEventListener("touchend", onTouchEnd);
      document.removeEventListener("touchcancel", onTouchCancel);
      document.removeEventListener("click", onClickCapture, true);
    };
  }, [rootRef, active]);
}
