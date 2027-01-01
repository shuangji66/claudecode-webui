/**
 * 前端为每条 user 提示词生成的稳定 uuid。
 *
 * 后端把它原样写进 stdin 的 user 帧（`PromptOptions.ClientUUID`），CLI 再写进转录的
 * user 行与回显帧；本地乐观气泡也记同一个值（`rowKey`）。于是 `prompt.echo`、转录
 * 重读、断线重连 / 快照重发都能按 uuid 认回同一条消息，不再依赖浏览器与 NAS 两侧的
 * 时钟（ts 对不上时，同一条消息会在界面上出现两遍或凭空消失）。
 *
 * 形状必须是标准 UUID：后端会拒绝非 UUID 形状并退回自己生成（那样本地气泡就失去
 * 了与转录行/广播的公共身份），所以 fallback 也要拼成 8-4-4-4-12 的十六进制。
 */
export function newPromptUUID(): string {
  const c = typeof globalThis.crypto !== "undefined" ? globalThis.crypto : undefined;
  if (c && typeof c.randomUUID === "function") {
    try {
      return c.randomUUID();
    } catch {
      /* 退化到下面的手工拼装 */
    }
  }
  const hex = (n: number) =>
    Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join("");
  return `${hex(8)}-${hex(4)}-4${hex(3)}-${(8 + Math.floor(Math.random() * 4)).toString(16)}${hex(3)}-${hex(12)}`;
}
