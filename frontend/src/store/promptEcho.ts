// 线上 prompt.echo 载荷解析与快照回填补位。

import { appendPromptEcho } from "../lib/normalize";
import type { Item } from "../lib/model";

/** 后端 `prompt.echo` 的线上载荷（图片字段是 snake_case 的 `media_type`）。 */
export interface WirePromptEcho {
  id?: string;
  text?: string;
  files?: string[];
  images?: { name?: string; media_type?: string; data?: string }[];
  interjected?: boolean;
  at?: number;
}

/** 把线上 `prompt.echo` 载荷折成 `appendPromptEcho` 的入参。 */
export function promptEchoFromWire(data: WirePromptEcho | undefined) {
  const raw = data ?? {};
  return {
    id: typeof raw.id === "string" ? raw.id : undefined,
    text: raw.text,
    files: raw.files,
    interjected: raw.interjected,
    at: typeof raw.at === "number" && Number.isFinite(raw.at) ? raw.at : undefined,
    images: (raw.images ?? []).map((img) => ({
      name: typeof img?.name === "string" ? img.name : "",
      mediaType: typeof img?.media_type === "string" ? img.media_type : "",
      data: typeof img?.data === "string" ? img.data : "",
    })),
  };
}

/**
 * 把 `session.snapshot` 带来的 `prompt_echoes` 补进消息流。
 *
 * 为什么不在实时广播那条路上等：进程刚被拉起时（IM 投递 / 自动化任务 / 空闲回收
 * 后再投递），前端要等 `conversation.state` 推送才去连会话 WS，广播往往早于订阅
 * 建立——用户在正开着的对话里看不到自己刚发的那句话，模型却在回答，刷新页面
 * （转录回放）才看见。快照里带上最近几条 echo，按 uuid（`id`）与本机气泡 / 转录行
 * 去重，既不丢也不重。
 *
 * 快照与实时帧有窄竞态（个别 assistant 帧先落地）：补进来的气泡按 `ts` 插回原位
 * 并重排 `seq`（`lib/turns` 把 seq 当轮次刻度标识，不能倒挂）。
 */
export function appendSnapshotEchoes(items: Item[], echoes: WirePromptEcho[], label: string): Item[] {
  let cur = items;
  for (const raw of echoes) {
    const next = appendPromptEcho(cur, promptEchoFromWire(raw), label);
    if (next === cur) continue;
    // 命中了本机气泡（只补记 rowKey、条数不变）时没有新条目要排位。
    if (next.length === cur.length) {
      cur = next;
      continue;
    }
    const added = next[next.length - 1];
    let at = next.length - 1;
    while (at > 0 && (next[at - 1].ts ?? 0) > (added.ts ?? 0)) at -= 1;
    if (at === next.length - 1) {
      cur = next;
      continue;
    }
    const out = [...next.slice(0, at), added, ...next.slice(at, -1)];
    cur = out.map((it, index) => (it.seq === index ? it : { ...it, seq: index }));
  }
  return cur;
}
