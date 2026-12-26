// 会话 WebSocket 客户端注册表（模块级 Map，不进 zustand state）。

import { ClaudeClient } from "../transport/client";

export const clients = new Map<string, ClaudeClient>();

/** 系统通道客户端句柄（与会话连接分开，见 openSystemChannel）。 */
export const sysChanBox: { client: ClaudeClient | null } = { client: null };

/**
 * 等 WS 真正 open；新建会话后立刻发送消息时不能只看 HTTP 返回。
 *
 * 上限只包住「这一次发送」：握手正常只有几十毫秒，6 秒还连不上就说明不是慢、而是
 * 断开了，让调用方把「连接尚未就绪，请再发送一次」这条结论交出去（消息与附件都还在
 * 输入框里）。**不要指望客户端自己停下来**：会话通道现在是不限次数重连（见
 * `SESSION_RETRY`），这里必须自己给一个上限，否则一次发送会一直挂着。
 */
export function waitForOpen(id: string, timeoutMs = 6_000): Promise<boolean> {
  return new Promise((resolve) => {
    const started = Date.now();
    const tick = () => {
      const client = clients.get(id);
      if (client?.ready) return resolve(true);
      if (!client || client.status === "failed" || client.status === "closed") return resolve(false);
      if (Date.now() - started > timeoutMs) return resolve(false);
      window.setTimeout(tick, 60);
    };
    tick();
  });
}

/** 仅测试用：往会话连接表里塞/查/删一条假客户端（reconcileLive 收口用例）。 */
export function __putClientForTest(id: string, client: unknown): void {
  clients.set(id, client as ClaudeClient);
}
export function __hasClientForTest(id: string): boolean {
  return clients.has(id);
}
export function __clearClientsForTest(): void {
  clients.clear();
}
