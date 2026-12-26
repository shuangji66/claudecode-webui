// 「语音朗读」开关偏好：用浏览器自带的免费 `speechSynthesis` 朗读回复。
//
// 这是**每台设备**的偏好（手机浏览器/平板/桌面可用音色各不相同），只存 localStorage，
// 不进后端 settings.json（与主题、过程展示、繁忙时发送行为同理）。默认关闭。
import { useSyncExternalStore } from "react";

export const READ_ALOUD_MODES = ["off", "on"] as const;
export type ReadAloudMode = (typeof READ_ALOUD_MODES)[number];

const KEY = "ccweb-read-aloud";
export const DEFAULT_READ_ALOUD_MODE: ReadAloudMode = "off";

export function parseReadAloudMode(raw: string | null | undefined): ReadAloudMode {
  return READ_ALOUD_MODES.includes(raw as ReadAloudMode) ? (raw as ReadAloudMode) : DEFAULT_READ_ALOUD_MODE;
}

let cached: ReadAloudMode | null = null;
const listeners = new Set<() => void>();
let storageBound = false;

function onStorage(event: StorageEvent) {
  if (event.key !== KEY) return;
  cached = null;
  for (const fn of [...listeners]) fn();
}

function bindStorage() {
  if (storageBound || typeof window === "undefined") return;
  storageBound = true;
  window.addEventListener("storage", onStorage);
}

function unbindStorage() {
  if (!storageBound || typeof window === "undefined" || listeners.size > 0) return;
  storageBound = false;
  window.removeEventListener("storage", onStorage);
}

export function readAloudMode(): ReadAloudMode {
  if (cached !== null) return cached;
  let raw: string | null = null;
  try {
    raw = localStorage.getItem(KEY);
  } catch {
    raw = null; // 隐私模式 / 配额异常：当没设置过
  }
  cached = parseReadAloudMode(raw);
  return cached;
}

export function setReadAloudMode(next: ReadAloudMode): void {
  const value = parseReadAloudMode(next);
  cached = value;
  try {
    localStorage.setItem(KEY, value);
  } catch {
    // 写不进去只影响「下次打开」，当前会话照常生效
  }
  for (const fn of listeners) fn();
}

export function subscribeReadAloudMode(fn: () => void): () => void {
  listeners.add(fn);
  bindStorage();
  return () => {
    listeners.delete(fn);
    if (listeners.size === 0) unbindStorage();
  };
}

export function useReadAloudMode(): ReadAloudMode {
  return useSyncExternalStore(subscribeReadAloudMode, readAloudMode, readAloudMode);
}

/** 仅测试用：清掉模块缓存。 */
export function resetReadAloudModeCache(): void {
  cached = null;
}
