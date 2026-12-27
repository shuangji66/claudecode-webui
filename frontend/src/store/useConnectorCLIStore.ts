import { create } from "zustand";
import { apiFetch } from "../lib/runtime";
import type { ConnectorCLIStatus } from "../transport/types";

/**
 * 「官方连接器」里的厂商 CLI 账号与登录流程共享状态。
 *
 * 为什么单独建 store 而不是每张卡片各自轮询：大卡片「官方连接器」收起时也要拿
 * CLI 登录态算摘要（已登录 1 个还显示「未接入」就是因为摘要只数了远程 MCP 配置）。
 * 一处拉取、所有行与外层摘要共用；后端在授权流程变化时广播 `runtimes.changed`，
 * `eventActions.ts` 收到后调本 store 的 `load()` 实现跨设备实时更新。
 */
interface ConnectorCLIState {
  status: ConnectorCLIStatus | null;
  loadedAt: number;
  load: () => Promise<void>;
}

let inflight: Promise<void> | null = null;

export const useConnectorCLIStore = create<ConnectorCLIState>((set) => ({
  status: null,
  loadedAt: 0,
  load: async () => {
    // 并发合并：多个卡片/摘要同时触发只发一次请求
    if (inflight) return inflight;
    inflight = (async () => {
      try {
        const st = await apiFetch<ConnectorCLIStatus>("/api/connector-cli");
        if (st && Array.isArray(st.accounts)) {
          set({ status: { ...st, flows: st.flows ?? {} }, loadedAt: Date.now() });
        }
      } catch {
        // 网络失败保留旧快照，下次刷新再试
      } finally {
        inflight = null;
      }
    })();
    return inflight;
  },
}));
