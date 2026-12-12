// 「这一轮的边界在哪、这一轮收尾了没有」——三处消费方共用同一份判据。
//
// 为什么单列一个文件：这三条判据原来各写了一遍，而且**写出来的答案互相矛盾**：
//   - `normalize/task.ts` 的 `currentTurnSettled`（决定 task_notification 造不造 wake）；
//   - `normalize/assistant.ts` 的 `stampTurnUsage`（决定「本轮 tok」贴在哪条回答上）；
//   - `lib/process.ts` 的 `turnSpans`（决定收起行挂不挂、「已完成」说什么）。
// 同一个时刻，`turnSpans` 说「这一轮还在跑」而 `currentTurnSettled` 说「已经收尾」，
// 界面上的表现就是「插话之后凭空冒出一条唤醒条 + 这一轮被劈成两段」（截图复现过）。
//
// 这里只放**纯谓词**，不碰渲染、不碰 store：`./model` 之外不 import 任何东西
// （反过来也不成立——`model.ts` 不能 import 本文件，否则成环）。

import { isTurnHead, type Item } from "./model";

/**
 * 思考与工具调用都是「过程」，正文回答与用户消息不是。
 *
 * 已作答的模型提问**两层都要**：步骤留在过程里（「提问 · 已回答」，点开是完整的选项
 * 卡片——那是「模型问过什么」的记录），同时在正文流里再挂一枚问答气泡
 * （`AskReplyBubble`，那是「我答了什么」）。所以这条判断对提问照常返回 true，
 * 气泡由 `MessageList` 另外从同一个 Item 派生，**别为了气泡把它从过程里摘出去**。
 *
 * 注入也算过程：它和思考 / 工具一样是「模型为这一轮做了哪些准备」的一部分，
 * 收起时该跟着一起收（对齐 DSH：`context` 就是 `ProcessActivity` 的一个分类）。
 * 不认的话，一轮收起之后界面上仍会留着那几行注入提示，看起来像没收干净。
 */
export function isProcessItem(item: Item): boolean {
  return item.kind === "tool" || item.kind === "thinking" || item.kind === "inject";
}

/**
 * 最后这一轮的起点下标（`items` 里的下标），以及它的终点（永远是 `items.length`）。
 *
 * **轮头只认 `isTurnHead`**：用户亲手发的一条，或后台任务的唤醒通知。插话
 * （`interjected`）**不是轮头**——它并进当前回合，按它切会把一轮的思考与工具劈成两半。
 *
 * 但这也意味着「往前找轮头」会**穿过插话气泡**：插话之前那半截的 `result`
 * 因此落在本轮的扫描范围之内。所以凡是拿这个范围判「收尾了没有」的地方，都必须
 * 再让 `handoffResult` 一票（见 `turnSettledByResult`），否则交棒 result 会被当成
 * 「本轮结束」——那正是「插话之后冒出灰条 / 用量贴在中途那条回答上」的根因。
 */
export function lastTurnStart(items: Item[]): number {
  for (let i = items.length - 1; i > 0; i -= 1) {
    if (isTurnHead(items[i])) return i;
  }
  // 整份列表还没有轮头（刚打开、第一句话还没落盘）：从 0 算。
  return 0;
}

/**
 * 这条 `result` 是不是「插话交棒」留下的那条（不是这一轮真的结束）。
 *
 * **插话没赶上当前回合时，CLI 会把它留到下一轮**：先把被打断的这一段收尾（发 `result`），
 * 紧接着开新一轮跑插话。前端看到的顺序是「插话气泡（本地先落地）→ result → 新一轮的
 * init 与思考」，中间那条 result 就成了「最后一条内容之后有 result」——按它判结束的话，
 * 收起行会先闪一下「已完成」再被推翻（实测约 1 秒）。
 *
 * **两种交棒，判据不同：**
 *
 * ① **插话落在工具调用之间**（本轮被 absorb）：CLI 把命令挪到后台、消息并进当前回合，
 *    这一轮照常跑下去，直到真跑完才发 result。那种 result 是 `success` + 段里紧挨着
 *    一条插话——按下面的「往前找第一条有内容的条目」判。
 *
 * ② **插话落在模型正在写正文/思考时**：CLI 直接中断本轮，发一条**长得跟用户按 Esc
 *    一模一样**的 result，然后几十毫秒后开新一轮。实测 2.1.337 两条 result 逐字相同：
 *
 *        插话打断：{"is_error":true,"subtype":"error_during_execution",
 *                   "terminal_reason":"aborted_streaming","queued_turn_count":1}
 *        用户 Esc：{"is_error":true,"subtype":"error_during_execution",
 *                   "terminal_reason":"aborted_streaming","queued_turn_count":0}
 *
 *    唯一的区分是 `queued_turn_count`（收尾时还压着几条用户消息）。按 `isError` /
 *    subtype 一律当成「真的停了」的话，插话那一刻收起行会挂出来、1 秒后被 init 推翻
 *    ——正是用户截图报的「短暂显示已完成」。所以 `queuedTurns > 0` 要**越过**下面
 *    那条「出错/中断不算交棒」的排除。
 *
 * **但 `queuedTurns > 0` 不等于「紧挨着插话」**：用户在一轮结束时连发两条普通消息，
 * 第一条的 result 也会带 `queued_turn_count:1`。那种情况后面**没有插话**，这一轮确实
 * 跑完了，收起行该出来——所以仍然要求往前找到的那一条是插话。
 *
 * **越过 `assistant` 只在「这条 result 自己就是中断形状」时做**：插话落在模型正在写
 * 正文时，CLI 会把**被打断前已经生成的那段正文**以完整 `assistant` 帧补发下来，而它的
 * 到达顺序在本地插话气泡之后（本地气泡是乐观插入，插话那一刻就落地了；CLI 那条
 * assistant 要等中断生效后才发）。实测 2.1.337 的消息流是：
 *
 *    user(问题) → user(插话, 本地) → assistant(被截断的正文) → result(queued_turn_count:1)
 *
 * 按「撞到 assistant 就 return false」判，交棒认不出来——收起行照样闪一下「已完成」，
 * 用户截图报的就是这个。那条 assistant 属于**被打断的那一段**，不是「这一轮跑完了」，
 * 所以这里要越过它继续往前找轮头的插话。
 *
 * **但只在 result 自己就是中断形状时才越过**：`queuedTurns > 0` 也出现在「插话之后
 * 这一轮跑完了、队列里还压着下一条」的正常收尾上（那种 result 是 `success`），那条
 * assistant 是**真回答**，越过它去认交棒会让收起行永远不出现。判据是
 * `result.isError || looksInterrupted`——插话打断本轮的两种形态（`aborted_streaming` /
 * `aborted_tools`）都是这个形状，而正常跑完的 `success` 不是。
 *
 * 越过 assistant 之后仍然**工具/思考不越过**：那种形态走的是第①分支（本轮被 absorb、
 * 接着跑），越过它们只会把「插话之后真的干了活」也误判成交棒。
 *
 * 纯函数，`resultIndex` 是这条 result 在同一个 `items` 里的下标。
 */
export function handoffResult(items: Item[], resultIndex: number): boolean {
  const result = items[resultIndex];
  if (result?.kind !== "result") return false;
  const sub = (result.subtype ?? "").toLowerCase();
  const looksInterrupted = sub.includes("interrupt") || sub.includes("abort") || sub.includes("cancel");
  // 队列里还压着用户的消息：这一轮只是被打断给下一条让路，不是终点。
  const queued = (result.queuedTurns ?? 0) > 0;
  // 中断/出错形状：没有队列数时这就是真的停手（用户按 Esc）。
  const cutShort = result.isError === true || looksInterrupted;
  if (!queued && cutShort) return false;
  // 被打断后又补发下来的那段正文排在本机气泡之后，要越过它才能找到插话。
  const skipAssistants = queued && cutShort;
  // 从 result 往前找第一条「有内容」的条目：必须是插话。
  // 跨过 result 就是上一轮的事；工具/思考说明这一轮在插话之后真的干过活。
  for (let i = resultIndex - 1; i >= 0; i -= 1) {
    const item = items[i];
    if (item.kind === "result") return false;
    if (isProcessItem(item)) return false;
    if (item.kind === "assistant") {
      if (!skipAssistants) return false;
      continue;
    }
    if (item.kind === "user") return item.interjected === true;
  }
  return false;
}

/**
 * 最后这一轮**此刻收尾了没有**——实时 `task_notification` 靠它决定造不造 wake。
 *
 * 口径与 `lib/process.turnSpans` 的 `settledByResult` 一致：**最后一条内容之后**有
 * result 才算收尾，另外还要没有前台工具挂着。
 *
 * 两处曾经各写一遍，而且 `normalize/task.ts` 那份写反了（倒序扫描时 `lastActivity`
 * 留下的是**最早**那条，于是 `lastResult > lastActivity` 几乎恒真），结果是：
 *   - 「同一轮里 result 落在中间、后面又跑了正文/工具」时判成收尾；
 *   - 插话打断之后的交棒 result 也算收尾（往前找轮头时穿过了插话气泡）。
 * 界面上的表现就是「插话之后凭空多一条唤醒条、整轮被劈成两段」。
 *
 * 两处判据：
 *   ① 本轮范围内最后一条内容之后有 result，**且那条 result 不是交棒**（`handoffResult`）；
 *      交棒只是给被打断的那一段让路，几十毫秒后 CLI 会开新一轮接着跑。
 *   ② 没有**前台**工具还挂着。任务类卡片（`task: true`：Agent / 后台 `Bash` /
 *      被挪到后台的 MCP 调用）不算——它们永远靠 `task_notification` 收尾，靠
 *      `tool_result` 永远等不到（那个回执只是「已启动」）。
 */
export function turnSettledByResult(items: Item[]): boolean {
  const start = lastTurnStart(items);
  let lastResult = -1;
  let lastActivity = -1;
  for (let i = start; i < items.length; i += 1) {
    const it = items[i];
    if (it.kind === "result") {
      lastResult = i;
      continue;
    }
    // 空正文的助手气泡（上游只发过空白 / 只是占位）不算「这一轮说了话」。
    if (it.kind === "assistant" && it.text.trim() === "") continue;
    lastActivity = i;
  }
  if (lastResult < 0 || lastResult <= lastActivity) return false;
  if (handoffResult(items, lastResult)) return false;
  return !items
    .slice(start)
    .some((it) => it.kind === "tool" && it.doneAt === undefined && it.task !== true);
}
