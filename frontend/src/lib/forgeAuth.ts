// gh / glab CLI 安装与登录态的共享缓存（模块级，跨设置页卸载保留）。
//
// 背景：之前 CodeHostingSettings 把 /api/forge/auth 结果存在本地 useState，切出右侧栏设置页
// 再进来时组件重挂、state 归零，必须现场等 gh/glab auth status 子进程返回才显示版本号与
// 「已登录」。这里把最近一次结果保存在模块级：重进立即渲染缓存（TTL 内连请求都不发），
// 过期则「先画缓存、后台静默刷新」。

import { useEffect, useState } from "react";
import { fetchForgeAuth, type ForgeAuthOverview } from "./forge";

interface Entry {
  data: ForgeAuthOverview | null;
  expiresAt: number;
}

const TTL_MS = 15_000;

let entry: Entry = { data: null, expiresAt: 0 };
let inflight: Promise<ForgeAuthOverview> | null = null;
const listeners = new Set<(e: Entry) => void>();

function emit() {
  for (const fn of listeners) fn(entry);
}

export function getForgeAuthCache(): Entry {
  return entry;
}

export function refreshForgeAuth(force = false): Promise<ForgeAuthOverview> {
  if (!force && entry.data && Date.now() < entry.expiresAt) {
    return Promise.resolve(entry.data);
  }
  if (inflight && !force) return inflight;
  inflight = fetchForgeAuth(force)
    .then((res) => {
      entry = { data: res, expiresAt: Date.now() + TTL_MS };
      emit();
      return res;
    })
    .finally(() => {
      inflight = null;
    });
  return inflight;
}

export function invalidateForgeAuth() {
  entry = { data: entry.data, expiresAt: 0 };
  emit();
}

export function useForgeAuthStatus() {
  const [snap, setSnap] = useState<Entry>(getForgeAuthCache);
  useEffect(() => {
    listeners.add(setSnap);
    return () => {
      listeners.delete(setSnap);
    };
  }, []);
  return snap.data;
}

/** 仅测试用：清空模块缓存。 */
export function resetForgeAuthCacheForTest() {
  entry = { data: null, expiresAt: 0 };
  inflight = null;
  emit();
}
