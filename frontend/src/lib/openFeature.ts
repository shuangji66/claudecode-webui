import type { FeatureKey } from "./sidebarFeatures";

const PENDING_KEY = "ccweb:pending-feature";

/** 从设置页等深层面板直接打开左侧栏的某个功能区页面（如 MCP），并关闭可能挡在上面的设置抽屉。 */
export function openFeaturePage(key: FeatureKey): void {
  if (typeof window === "undefined") return;
  try {
    // 目标页若是懒挂载，监听器可能还没注册：留一个一次性标记让它挂载时补上展开。
    sessionStorage.setItem(PENDING_KEY, key);
  } catch {
    // 隐私模式下 storage 不可用时只走实时事件
  }
  window.dispatchEvent(new CustomEvent("ccweb:open-feature", { detail: { key } }));
}

/** 消费一次「待打开页面」标记（目标子区块挂载时调用）。 */
export function consumePendingFeature(key: FeatureKey): boolean {
  if (typeof window === "undefined") return false;
  try {
    if (sessionStorage.getItem(PENDING_KEY) !== key) return false;
    sessionStorage.removeItem(PENDING_KEY);
    return true;
  } catch {
    return false;
  }
}
