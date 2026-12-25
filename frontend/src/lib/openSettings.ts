import type { SettingsTabKey } from "../components/layout/SettingsDrawer";

/** 打开应用「设置」抽屉并跳到指定页签（由 App.tsx 监听）。 */
export function openAppSettings(tab: SettingsTabKey): void {
  if (typeof window === "undefined") return;
  window.dispatchEvent(new CustomEvent("ccweb:open-settings", { detail: { tab } }));
}
