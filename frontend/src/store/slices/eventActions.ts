// 协议事件总入口 applyEvent：去重水位、合帧、系统事件与 session/cli 各事件分支。
import type { AppState, StoreSet } from "../appTypes";

import { readActiveId, writeActiveId } from "../appStorage";
import { attachInjections, attachTailGoal, locateRows, refreshSubagentUsage } from "../historyAttach";
import { ensureLiveConnection, reconcileLive } from "../liveReconcileStore";
import { defaultPermissionModeFor } from "../newChatModeSync";
import { type WirePromptEcho, appendSnapshotEchoes, promptEchoFromWire } from "../promptEcho";
import { dropAskDrafts, noteConversationPatch } from "../sessionMisc";
import { attentionAt, armFlushRetry, autoFlushArmed, awaitingReplay, clearFlushRetry, eventEpoch, eventSeq, historyPromises, historyRefresh, moveFlushRetry, pendingLive, resumePromises, runtimeCounters, windowTimedOut } from "../sessionRuntime";
import { endSyncWindow, flushLive, markApplied, newerUsage, replayTranscript, resetSyncWatermark, syncMissedEvents } from "../sessionSync";
import { STREAM_BATCH_MAX, dropStreamQueue, flushStreamQueue, isStreamDelta, scheduleStreamFlush, streamBox, streamQueue } from "../streamBatch";
import { clients } from "../wsRegistry";

import { clearAskProgress } from "../../lib/askDrafts";
import { timeValue } from "../../lib/conversations";
import { invalidatePullsListForSession } from "../../lib/forgePulls";
import { localWorkFrom } from "../../lib/localWork";
import { appendError, appendPromptEcho, applyCLI, commandsChanged, isTurnInit, isTurnResult, moreTurnsQueued, settleStreaming, subagentFrame } from "../../lib/normalize";
import { foldReportedMode } from "../../lib/permissionModes";
import { scheduleRefreshPRBadges } from "../../lib/prBadges";
import { shouldFlushAfter, transcriptTailAllowsFlush } from "../../lib/queue";
import { rekeyRightTabsScope } from "../../lib/rightTabs";
import { dropKey, moveKey } from "../../lib/sessionBuckets";
import { type UsageSnapshot, messageTokens } from "../../lib/usage";
import type { InitPayload, LiveTask, PermissionPayload } from "../../transport/types";
import { notifyGitChanged } from "../gitWatch";
import { forgetLocalWork, forgetSilence, localWork, noteFrame, setLocalWork } from "../liveState";
import { useRuntimeRegistryStore } from "../useRuntimeRegistryStore";
import { useConnectorCLIStore } from "../useConnectorCLIStore";
import { useScheduleStore } from "../useScheduleStore";
import { useTurnResumeStore } from "../useTurnResumeStore";
import { useSidebarStore } from "../useSidebarStore";
import { rekeyTimelineEntry, useTimelineStore } from "../useTimelineStore";

const recoveringQueueAfterDrop = new Set<string>();

/**
 * 补发段 / resync 丢弃了缓冲事件（其中可能有本轮唯一的 `result`）后的兜底：
 * 等 `replayTranscript` 把磁盘转录合并落地后，再看会话是否已空闲、消息流末尾是否是正常收尾的 `result`。
 * 按 `items` 判据而非固定延时，避免慢盘上旧消息流尾部误导判断；Esc 中断的转录尾部不放行。
 */
async function recoverQueueAfterReplayDrop(
  sid: string,
  get: () => AppState,
  replayTranscriptNow: () => Promise<void>,
): Promise<void> {
  if (!sid || recoveringQueueAfterDrop.has(sid)) return;
  recoveringQueueAfterDrop.add(sid);
  try {
    await replayTranscriptNow();
    if ((get().queued[sid] ?? []).length === 0) return;
    const st = get().states[sid] ?? "";
    if (st === "busy" || st === "starting" || st === "closed") return;
    if (!transcriptTailAllowsFlush(get().items[sid] ?? [])) return;
    armFlushRetry(sid, get);
    void get().flushQueued(sid);
  } finally {
    recoveringQueueAfterDrop.delete(sid);
  }
}

export function createEventActions(set: StoreSet, get: () => AppState): Pick<AppState, "applyEvent"> {
  return {
    applyEvent: (sid, ev) => {
      // 对齐窗口里到达的实时事件先压着：它可能比正在补发的那一段还晚，先落地就会
      // 让消息流顺序颠倒（result 抢在它对应的正文前面）。补发帧到达后一并按序号应用。
      // 补发帧 / resync 自己不受这条限制（它们是这个窗口的收尾者）。
      // 重读转录（`historyRefresh`）走的是同一套：读盘期间到达的实时帧要先和转录
      // 合并成一份，不能抢在转录前面各自落地。
      const closing = ev.kind === "session.replay" || ev.kind === "session.resync";
      if (sid && !closing && typeof ev.seq === "number" && (awaitingReplay.has(sid) || historyRefresh.has(sid))) {
        const buffered = pendingLive.get(sid) ?? [];
        buffered.push(ev);
        pendingLive.set(sid, buffered);
        return;
      }
      /**
       * **流式增量按帧合并**（见 `streamQueue` 上的注释）。
       *
       * 队列里攒着增量时，先把它应用掉再处理这一帧——顺序必须与产生顺序一致，
       * 否则 `applyAssistant` 重建气泡时会把还没落地的增量补到错的位置。
       *
       * 进队列的帧**不在这里登记水位**：`markApplied` 与 `eventSeq` 都推迟到真正
       * 应用时逐条做（在 `flushStreamQueue` 里），否则这一帧等于被标成「已处理」
       * 却还没落到消息流上，补发帧一到就被当成重复丢掉。
       *
       * 也要跳过去重判定：同一个 seq 可能在补发帧里也出现过，那时它已经在
       * `appliedSeq` 里了，`markApplied` 会返回 false——而这里要的是「先入队」，
       * 去重交给 flush 那一刻。
       */
      if (sid && !streamBox.flushing && isStreamDelta(ev)) {
        const queued = streamQueue.get(sid) ?? [];
        if (queued.length >= STREAM_BATCH_MAX) {
          flushStreamQueue(sid);
          queued.length = 0;
        }
        queued.push(ev);
        streamQueue.set(sid, queued);
        scheduleStreamFlush(sid);
        return;
      }
      // 非增量帧：先把攒着的增量落地，再同步处理这一帧。
      if (sid) flushStreamQueue(sid);
      // 序号是**会话内**单调的：先记水位（下次重连补这之后的部分），再按序号去重
      // （同一条事件可能既在补发帧里、又在实时广播里）。网关自己发的事件
      // （pong / 本地回错）没有 seq，直接放行。
      if (sid && typeof ev.seq === "number") {
        if (!markApplied(sid, ev.seq)) return;
        const prev = eventSeq.get(sid) ?? 0;
        if (ev.seq > prev) eventSeq.set(sid, ev.seq);
      }
      // 任何一条会话帧都算「上游出声了」：正文 / 思考 / 工具 / 结果 / 审批 / 状态流转
      // 都说明这条链路是活的。放在去重之后、switch 之前，是因为下面每个分支都会
      // `return`，而这一条对所有分支都成立。
      // 后端已经把 `keep_alive` 单独丢掉了（AGENTS 4.2.3），到这里就说明确实有内容。
      if (sid) noteFrame(sid);
      switch (ev.kind) {
        case "claude.update": {
          // 系统通道推来的「有新版」信号。推送只带版本号，完整状态照旧走
          // /api/claude/status（已安装列表、生效版本、安装进度都在那里），
          // 免得两处各维护一份解析。
          void get().loadClaudeStatus();
          return;
        }
        case "conversations.changed": {
          // 定时任务在后台新建/改动了对话：拉一次列表，别让侧栏停在旧状态。
          //
          // **顺手核对一次会话列表**：这条推送同样会由「别的设备归档 / 删除 / 跑完一轮」
          // 触发，而那些动作往往伴随进程结束。只刷对话列表的话，本机 `states[sid]` 会
          // 一直停在 `busy`——计时器照走、输入框不可用（用户报的就是这个）。两条请求
          // 都是轻量的 GET，`reconcileLive` 内部也有并发闸门。
          void get().refreshConversations();
          void reconcileLive(get);
          return;
        }
        case "settings.changed": {
          // 别的设备（或本机另一条通道，如内置搜索的保存）改了设置：重拉一份。
          //
          // 以前设置只在 `bootstrap` 里拉一次，本设备保存靠 `PUT` 的回包写回——于是
          // 「A 设备加了提供商」在 B 设备上永远看不见（模型页停在旧列表，对话区的
          // 模型下拉也没有新模型），只能整页刷新。与 `conversations.changed` 同一条
          // 理由：别的设备发生了什么，必须由后端说一声。
          void get().loadSettings();
          return;
        }
        case "schedules.changed": {
          // 自动化任务列表变了（别的设备增删改 / 到点投递记账 / 模型通过 mcp-ccweb
          // 建了任务）：重拉一次。不接的话那一页只在打开时拉一次，之后永远停在旧数据上
          // （用户报的「另一台设备改了任务这边不刷新」）。
          //
          // 走 store 自身的动作而不是在 SchedulePage 里接：这一页可能根本没打开，
          // 而下次打开时 `load()` 会再拉一次；开着的时候收到就刷新。
          void useScheduleStore.getState().load();
          return;
        }
        case "runtimes.changed": {
          // 走 store 自身 load 重拉：本页没打开时调用无副作用，打开时更新到最新清单。
          void useRuntimeRegistryStore.getState().load();
          void useConnectorCLIStore.getState().load();
          return;
        }
        case "turnresume.changed": {
          void useTurnResumeStore.getState().load();
          return;
        }
        case "conversation.title": {
          // 后端自动标题只改一行。与 `conversations.changed` 分开：every-prompt
          // 下标题可能频繁变化，让所有连接重扫全部转录太贵（见坑库 schedule-titles）。
          const data = ev.data as { id?: string; title?: string } | undefined;
          const id = data?.id?.trim();
          const title = data?.title?.trim();
          if (!id || !title) return;
          noteConversationPatch(id, { title });
          set((s) => ({
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, title } : c)),
          }));
          return;
        }
        case "conversation.worktree": {
          // 自动工作树分支被语义化改名（或手动改名同步）：就地改那一行的 worktree.branch。
          const data = ev.data as { id?: string; worktree_branch?: string } | undefined;
          const id = data?.id?.trim();
          const branch = data?.worktree_branch?.trim();
          if (!id || !branch) return;
          set((s) => ({
            conversations: s.conversations.map((c) =>
              c.id === id && c.worktree ? { ...c, worktree: { ...c.worktree, branch } } : c,
            ),
          }));
          return;
        }
        case "conversation.mode": {
          // 后端把 CLI 报上来的权限模式并进了对话记录。与 `conversations.changed`
          // 分开：模式可能在模型自己 EnterPlanMode / ExitPlanMode 时变化，让所有连接
          // 重扫全部转录太贵（同 `conversation.title` 那条的理由）。
          //
          // 只改记录那一份；「当前显示的档位」仍以 `modes`（会话 topic 的
          // `session.state`）为准——两条路都能到，但这条让**没打开该对话**的标签页
          // 也不会停在旧档位。
          const data = ev.data as { id?: string; permission_mode?: string } | undefined;
          const id = data?.id?.trim();
          const mode = data?.permission_mode?.trim();
          if (!id || !mode) return;
          set((s) => ({
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, permission_mode: mode } : c)),
          }));
          return;
        }
        case "conversation.activity": {
          // 别的设备 / IM 机器人 / 定时任务往这条已有对话里发了消息：只改
          // `last_message_at`（侧栏显示与排序那条时间轴），不重扫转录。收到之后分组
          // 重算，原来折叠在「展开其余 N 个会话」里的那条会立刻出现在组首 / 顶部。
          //
          // 只前进不后退：本机刚发过消息时已有乐观时间，迟到的旧事件不能把它盖回去；
          // 与后端 `NoteMessage` 同一口径。同时记进在途补丁——列表快照是请求发出那一刻
          // 算的，回来时不能把刚推进的时间盖回旧值。
          const data = ev.data as { id?: string; last_message_at?: string } | undefined;
          const id = data?.id?.trim();
          const at = data?.last_message_at?.trim();
          if (!id || !at) return;
          const cur = get().conversations.find((c) => c.id === id);
          if (cur && timeValue(at) <= timeValue(cur.last_message_at)) return;
          noteConversationPatch(id, { last_message_at: at });
          set((s) => ({
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, last_message_at: at } : c)),
          }));
          return;
        }
        case "git.changed": {
          // 后端盯着的仓库变了（agent 改了源码、终端里 commit/pull 都在内）。
          // 状态/分支/历史由右侧栏 store 自己刷新，这里只转达 cwd 供它比对。
          const data = ev.data as { cwd?: string } | undefined;
          notifyGitChanged(data?.cwd ?? "");
          return;
        }
        case "session.snapshot": {
          const data = ev.data as
            | {
                init?: InitPayload;
                info?: { state?: string; mode?: string };
                permissions?: PermissionPayload[];
                tasks?: LiveTask[];
                // 「CLI 在自己进程里干活」的状态（压缩中 / hook 在跑）。压缩途中刷新页面
                // 拿不到那条 `status: compacting`（只发一次、不进转录），靠它补上。
                // hook 的每一项是 `{id, name}`：id 只用来配对结束，显示的是 name。
                busy?: { compacting?: boolean; hooks?: { id?: string; name?: string }[] };
                seq?: number;
                epoch?: string;
                prompt_echoes?: WirePromptEcho[];
                // host 结算后的用量投影（上下文占用 / 会话累计 / decode 速度）。
                usage?: UsageSnapshot;
              }
            | undefined;
          // 快照是**这一刻**的权威状态，与上面那张后台任务表同一条规矩：`busy` 缺席
          // 也按「没有本地活」处理——本地那份是过程态（压缩中的心跳、hook 的起止），
          // 跨连接之后本来就该以后端为准，留着旧值只会让「正在压缩」永远挂着。
          setLocalWork(sid, {
            compacting: data?.busy?.compacting === true,
            // 快照里没有这个数（后端不记它，它只是「摘要正在写」的进度提示），
            // 刷新之后从 0 重新开始，下一次 `status: compacting` 会补上真实的数。
            compactChars: 0,
            hooks: Array.isArray(data?.busy?.hooks)
              ? data!.busy!.hooks!
                  .filter((h) => h && typeof h.id === "string" && h.id !== "")
                  .map((h) => ({ id: h.id!, name: typeof h.name === "string" && h.name !== "" ? h.name : h.id! }))
              : [],
          });
          if (data?.init) set((s) => ({ inits: { ...s.inits, [sid]: data.init! } }));
          if (data?.usage) {
            const incoming = data.usage;
            set((s) => ({
              usage: { ...s.usage, [sid]: newerUsage(s.usage[sid], incoming)! },
              conversations: s.conversations.map((c) =>
                c.id === sid ? { ...c, usage: newerUsage(c.usage, incoming) } : c,
              ),
            }));
          }
          // info.mode 是会话**此刻**的模式（后端记录 CLI 最近一次上报的值）；
          // init 里那份只是启动时的快照，重连后不能拿它顶替。
          //
          // **要折回组合档位**：CLI 只会报它认识的原生值（`dontAsk`），而那一档不在
          // 沙箱那套集合里——直接写进 modes，下拉就是个列表里没有的 value。
          // 后端 `session.resolveReportedMode` 已经折过一道，这里兜的是「刷新页面后
          // 只拿到 init」的情况（那时 modes 是空的，init 是唯一来源）。
          const knownSeq = eventSeq.get(sid) ?? 0;
          const snapSeq = typeof data?.seq === "number" ? data.seq : knownSeq;
          const staleStateSnapshot = snapSeq < knownSeq;
          const reported = data?.info?.mode || data?.init?.current_permission_mode;
          if (reported) {
            // 「界面上选的那一档」取**这条对话的**记录，不是全局默认（见 ChatPane 里那段）。
            // 没有记录（草稿态空壳）才回落到设置里**当前开关对应那一份**默认：
            // 沙箱关着时 `permission_mode` 里躺着的可能是组合档，拿它折不出来。
            const wanted =
              get().conversations.find((c) => c.id === sid)?.permission_mode ??
              defaultPermissionModeFor(get().settings);
            const mode = foldReportedMode(reported, wanted);
            // 只在真的变了时写：这个分支在每次重连都会跑，无条件 set 会触发无谓渲染。
            if (get().modes[sid] !== mode && !staleStateSnapshot) set((s) => ({ modes: { ...s.modes, [sid]: mode } }));
          }
          // 后端会把「还没决定」的审批一起发过来：重连/刷新后必须能继续点，
          // 否则 CLI 一直挂着等回包，而界面上找不到入口。
          if (data?.permissions) {
            const pending = data.permissions.filter((p) => p?.request_id);
            set((s) => ({ perms: { ...s.perms, [sid]: pending } }));
          }
          // 还没结束的后台任务：补 task_id（只在实时 task_started 里出现，转录回放没有）。
          // 空数组也要覆盖——那条路径代表「确实一个都没在跑」，留着旧值会让中止入口
          // 指向早就不存在的任务。
          //
          // **顺手把后台活计数对齐到列表那一行**：侧栏判断「还要不要转圈」读的是
          // `conversations[].agents/jobs`（见 `conversationStatus`），而那是列表接口算的
          // 快照。刚打开/刚重连时它可能还是旧的（子代理刚起来、那条推送还没到），
          // 快照这里正好是最新的一份。口径与后端 `session.ActivityCounts` 一致：
          // `local_agent` 是子代理、其余是后台活、`ambient` 不算。
          const tasks = data?.tasks ?? [];
          let agents = 0;
          let jobs = 0;
          for (const t of tasks) {
            if (t.ambient) continue;
            if (t.task_type === "local_agent") agents += 1;
            else jobs += 1;
          }
          set((s) => ({
            liveTasks: { ...s.liveTasks, [sid]: tasks },
            conversations: s.conversations.map((c) => (c.id === sid ? { ...c, agents, jobs } : c)),
          }));
          // 若快照的 seq 早于本连接已处理的实时事件序号，说明快照生成后又到了新事件
          // （典型：先读到 busy、回合随后 ready 再播快照），绝不能用旧 state 覆盖当前状态，
          // 否则客户端会卡在 busy 且因 seq 已对齐而不再补发（P1 竞态）。
          if (data?.info?.state && !staleStateSnapshot) {
            const state = data.info.state;
            set((s) => ({
              states: { ...s.states, [sid]: state },
              conversations: s.conversations.map((c) => (c.id === sid ? { ...c, live: true, state } : c)),
            }));
          }
          // 广播可能早于订阅建立（进程刚被拉起时前端才连 WS）：后端把最近几条
          // prompt.echo 随快照带上，这里补出用户气泡（按 uuid 去重，见 appendSnapshotEchoes）。
          const echoes = Array.isArray(data?.prompt_echoes) ? data!.prompt_echoes! : [];
          if (echoes.length > 0) {
            const label = get().settings?.locale === "en" ? "File: " : "附件：";
            set((s) => {
              const cur = s.items[sid] ?? [];
              const next = appendSnapshotEchoes(cur, echoes, label);
              return next === cur ? {} : { items: { ...s.items, [sid]: next } };
            });
          }
          syncMissedEvents(sid, data?.epoch, data?.seq, data?.info?.state === "busy");
          return;
        }
        case "session.replay": {
          // 断线期间漏掉的事件：按原顺序逐条喂回同一条 apply 路径（补发的那几条里可能
          // 就有本轮结束的 result，它的 duration/usage 只能从这条路径落到 items 上）。
          // 逐条的 seq 去重在 applyEvent 头部，与这段时间里已经抢到的实时广播重叠时跳过。
          //
          // **补发帧迟到时不能直接追加**：1 秒兜底（syncMissedEvents 的 syncTimers）会
          // 先放行窗口里压着的实时事件，它们已经落到 items 尾部；这时补发帧带着更早的
          // 序号到来，逐条 apply 会把开场白插到结论**后面**——`items` 按到达顺序排，
          // 不是按 seq。`turnSpans` / `replyDividerIds` / 「仅最终回答」全按列表顺序算，
          // 顺序一乱后面全乱。
          //
          // 所以补发段之前先看它的起点是否已经落地：起点比分发水位还小，说明这段
          // 内容早已被兜底路径放过（或者本来就重叠），整帧跳过；否则按原顺序应用。
          endSyncWindow(sid);
          const data = ev.data as { events?: { kind?: string; seq?: number; data?: unknown }[] } | undefined;
          const replayed = data?.events ?? [];
          // **补发段整体已经被越过** = 这帧迟到了：1 秒兜底把窗口里压着的更高序号
          // 实时事件先放行了（它们落在 items 尾部），这时再把更早的这几条追加进去
          // 就是乱序——`items` 按到达顺序排，不按 seq。
          //
          // **只在这个窗口是被兜底冲掉的时候才怀疑顺序**。正常补发（窗口还在、补发准时）
          // 一律照常应用——那条路径的顺序本来就是对的。
          //
          // 兜底把压着的实时事件先放行了，它们可能比补发段更晚；这时迟到的补发帧
          // 再逐条追加，会把开场白塞到结论后面。判据：整段补发都在已落地水位之下
          // （`high <= ahead`，正常补发必然含高于水位的序号），且水位非零。
          //
          // 顺序一旦乱了，`turnSpans` / `replyDividerIds` / 「仅最终回答」全都跟着错，
          // 唯一的自愈办法是整份重放转录。
          const ahead = eventSeq.get(sid) ?? 0;
          const high = replayed.reduce<number>((max, e) => {
            const n = typeof e?.seq === "number" ? e.seq : -Infinity;
            return n > max ? n : max;
          }, -Infinity);
          if (windowTimedOut.has(sid) && Number.isFinite(high) && ahead > 0 && high < ahead) {
            windowTimedOut.delete(sid);
            void recoverQueueAfterReplayDrop(sid, get, () => replayTranscript(sid, get));
            return;
          }
          windowTimedOut.delete(sid);
          for (const e of replayed) {
            if (!e?.kind) continue;
            get().applyEvent(sid, { kind: e.kind, data: e.data, seq: e.seq });
          }
          // 补发段之后的实时事件（窗口期间压住的那些）再接上。
          flushLive(sid);
          return;
        }
        case "session.resync": {
          // 补不齐了（缓冲淘汰 / 进程重开过）：本地那份消息流中间有缺口，只能整份重放
          // 转录。水位对齐到后端当前序号——不对齐的话下次重连还拿同一个过时的 since
          // 去问，又被判为补不齐，来回 resync。
          //
          // `epoch` 变了（后端换过会话对象）时去重集合也要清：新进程的序号从 1 重新
          // 开始，旧集合里的 1..N 会把它们全判成重复。缓冲里压着的实时事件同属旧序号
          // 空间，一并丢掉——它们要么会从转录里回来，要么本来就对不上。
          endSyncWindow(sid);
          historyRefresh.delete(sid);
          // 窗口里压着的实时事件直接丢掉：它们的内容已经在刚重放的转录里（转录是磁盘上
          // 的权威版本，断线期间产生的都写了进去），再应用一遍就是同一段正文出现两三遍。
          // 不丢的话它们还会留在 `pendingLive` 里，等下一次补发帧到达时一起被冲出去。
          pendingLive.delete(sid);
          const data = ev.data as { seq?: number; epoch?: string } | undefined;
          if (typeof data?.seq === "number") {
            if (data.epoch && data.epoch !== eventEpoch.get(sid)) {
              resetSyncWatermark(sid, data.seq, data.epoch);
            } else {
              eventSeq.set(sid, data.seq);
            }
          }
          if (data?.epoch) eventEpoch.set(sid, data.epoch);
          // **不 flushLive**：窗口里压着的那些实时事件，内容已经在刚重放的转录里了
          // （转录是磁盘上的权威版本，断线期间产生的都写了进去）。再应用一遍就是同一段
          // 正文出现两三遍。缓冲本身也在上面 `endSyncWindow` 之后被丢弃了——
          // 它们属于「补不齐」的那段序号空间，留着只会叠。
          void recoverQueueAfterReplayDrop(sid, get, () => replayTranscript(sid, get));
          return;
        }
        case "session.replaced": {
          // CLI 换了会话 id（`/clear` 之后它会新开一份转录）。后端已经把
          // conversations.json 的记录迁过去了，这里把本机状态跟着换。
          //
          // **哪些搬、哪些不搬是分开判断的**，因为 /clear 的语义是「上下文从头开始」：
          //   - 搬：状态机、init（命令/模型）、权限模式、待发送队列、后台任务、未读标记。
          //     它们描述的是**同一个正在跑的进程**，与上下文无关。
          //   - 不搬：消息流、子代理消息、用量快照。它们描述的是**被清掉的那段对话**；
          //     搬过去的话，界面上新会话会显示「清空前的历史 + 满格的上下文占用」，
          //     而 claude 那边的上下文是空的——两边对不上，这正是 /clear 要避免的。
          //     旧转录仍在磁盘上（历史记录里还能翻到），不丢任何东西。
          //   - 丢：挂起的审批。旧会话的挂起表在 clear 之后已经作废。
          const data = ev.data as { from?: string; to?: string } | undefined;
          const to = data?.to;
          if (!to || to === sid) return;
          const old = sid;
          moveFlushRetry(old, to);
          // /clear 等于作废旧会话的在途「打开」意图与缓存 promise：不清的话，卡在 await 上的
          // openConversation(old) 回来后 seq 仍等于 openSeq，会把界面拉回已清空的旧墓碑并无限重连。
          runtimeCounters.openSeq += 1;
          resumePromises.delete(old);
          historyPromises.delete(old);
          // 浏览器里存的那份 active id 也要跟着换：不换的话刷新页面会按旧 id 恢复，
          // 后端那边对话已经在新 id 上，界面就落回一条「用户以为已经清空」的旧转录。
          if (readActiveId() === old) writeActiveId(to);
          // 右侧栏那排标签也是「按会话 id 记的」：存档与内存里那份一起搬到新 id 下，
          // 不搬的话 `/clear` 之后右栏会空掉，而那个终端还在后台跑着——用户既看不到
          // 也关不掉它。（见 `lib/rightTabs` 的 `rekeyRightTabsScope`。）
          rekeyRightTabsScope(old, to);
          // 时间线缓存也按会话 id 分桶：跟着 /clear 搬到新 id。
          rekeyTimelineEntry(old, to);
          // 旧 id 的连接必须断开：它订阅的是旧 topic，继续留着只会在恢复时
          // 又去 resume 一份用户已经清空的转录。
          clients.get(old)?.close();
          clients.delete(old);
          // 沉默计时按旧 id 记的那条也要清：不清的话每 /clear 一次就留一条永远不用的
          // 记录（这张表只在 purgeSession 里删），而且新 id 第一次等待会去读它。
          forgetSilence(old);
          set((s) => ({
            states: moveKey(s.states, old, to),
            inits: moveKey(s.inits, old, to),
            modes: moveKey(s.modes, old, to),
            queued: moveKey(s.queued, old, to),
            liveTasks: moveKey(s.liveTasks, old, to),
            doneIds: moveKey(s.doneIds, old, to),
            perms: { ...s.perms, [old]: [] },
            // 新会话从空的消息流与空的上下文占用开始（见上面那段取舍）。
            // 旧桶直接丢掉：它描述的是被清掉的那段对话，留着只会在切回旧 id
            // （比如从历史记录点进来）时把清空前的消息重新铺出来。真正的历史
            // 在旧转录里，重新打开时由 `/api/history/transcript` 回放。
            items: { ...dropKey(s.items, old), [to]: [] },
            usage: dropKey(s.usage, old),
            subagentItems: dropKey(s.subagentItems, old),
            subagentTokens: dropKey(s.subagentTokens, old),
            // 分页状态跟着丢：新转录是**另一份文件**，旧 id 的游标（`before` 是旧文件的
            // 行号）对它毫无意义，而轮清单描述的是被清掉的那段对话。留着的话，底栏
            // 「N 轮」会拿旧对话的整份清单报数（`lib/turns.totalTurnCount` 读它），
            // 新会话一开始就显示「22 轮」。新转录的回放会重新写这一格。
            historyPages: dropKey(s.historyPages, old),
            activeId: s.activeId === old ? to : s.activeId,
            sessions: s.sessions.map((x) => (x.id === old ? { ...x, id: to } : x)),
          }));
          // 清掉旧 id 的模块级水位与攒着未落地的流式队列：否则 32ms 后 flushStreamQueue(old)
          // 会把残留 delta 写进已清空的旧桶，重开旧历史时拼出幽灵气泡。
          dropStreamQueue(old);
          endSyncWindow(old);
          eventSeq.delete(old);
          eventEpoch.delete(old);
          pendingLive.delete(old);
          windowTimedOut.delete(old);
          // 旧 id 的回放中标记一并撤掉，避免切回旧 id 时残留 settling。
          set((s) => {
            if (!s.replayingHistory[old]) return {};
            const nextReplay = { ...s.replayingHistory };
            delete nextReplay[old];
            return { replayingHistory: nextReplay };
          });
          // 新 id 要连上自己的 WS 才能收后续事件。
          void get().connect(to);
          // 侧栏列表里那条对话的 id 已经变了，重拉一次拿到新 id 与标题。
          void get().refreshConversations();
          return;
        }
        case "timeline.changed": {
          if (sid) void useTimelineStore.getState().load(sid);
          return;
        }
        case "forge.bindings.changed": {
          const conv = sid || ev.sid || "";
          if (conv) invalidatePullsListForSession(conv);
          scheduleRefreshPRBadges();
          return;
        }
        case "terminal.open": {
          const data = ev.data as { id?: string; title?: string } | undefined;
          const conv = sid || ev.sid || "";
          if (conv && data?.id) useSidebarStore.getState().requestOpenTerminal(conv, data.id, data.title);
          return;
        }
        case "session.ready": {
          const data = ev.data as { init?: InitPayload; mode?: string } | undefined;
          if (data?.init) {
            // 后端从 batch3 起在 ready 里带折算后的 mode（组合档位在 initialize 阶段
            // 就会被折回 readOnly / workspaceEdit）；老后端没有这个字段时回落 init。
            const mode = data.mode || data.init.current_permission_mode;
            set((s) => ({
              inits: { ...s.inits, [sid]: data.init! },
              ...(mode ? { modes: { ...s.modes, [sid]: mode } } : {}),
            }));
          }
          set((s) => ({
            states: { ...s.states, [sid]: "ready" },
            conversations: s.conversations.map((c) => (c.id === sid ? { ...c, live: true, state: "ready" } : c)),
          }));
          if (autoFlushArmed.has(sid)) void get().flushQueued(sid);
          return;
        }
        case "session.title": {
          // 别处改了会话名（终端 /rename、IDE 插件、--name）：后端已经把名字并进
          // conversations.json，这里只把本机列表与页头对齐，别等下一次全量刷新——
          // 用户很可能正看着这条对话。
          //
          // 不整份重拉列表：改名只改一行，`GET /api/conversations` 要重扫全部转录。
          const data = ev.data as { title?: string; session_id?: string } | undefined;
          const title = data?.title?.trim();
          if (!title) return;
          const target = data?.session_id || sid;
          set((s) => ({
            conversations: s.conversations.map((c) => (c.id === target ? { ...c, title } : c)),
          }));
          return;
        }
        case "conversation.state": {
          // 后端推来的「某条对话的进程状态变了」（`{id, live, state}`）。
          //
          // **为什么必须有这一条**：`conversations.changed` 只在新建 / 回合结束 /
          // 进程起落 / 改名归档时推，于是第二轮及以后的回合开始时，没打开这条对话的
          // 设备一条通知都收不到——它侧栏那一行停在 `ready`，转圈永远不出现，用户
          // 得手动刷新才看得到「在跑」。对齐 DSH 的 `api-session/status`。
          //
          // 与 `conversation.title` / `conversation.mode` 同一条取舍：只改一行，
          // 不走 `conversations.changed`（那会让每个连接重扫一遍全部转录）。
          //
          // **同时写 `states`**：`MessageList` 与 `TracePanel` 的「这一轮在不在跑」
          // 读的是 `states[sid]`（`sessions` 那份只是回落），只改列表那一行的话，
          // 打开着的对话仍然不知道它在跑。两条路（这条与 `session.state` 帧）带的是
          // 同一次迁移的同一个值，谁先到结果都一样。
          const data = ev.data as { id?: string; live?: boolean; state?: string } | undefined;
          const id = data?.id?.trim();
          const state = data?.state?.trim();
          if (!id || !state) return;
          const live = data?.live ?? state !== "closed";
          noteConversationPatch(id, { live, state });
          set((s) => ({
            // `states` 无条件写：它按会话 id 索引，本机没有那一行也不影响
            // （`MessageList` / `TracePanel` 读的就是它）。
            states: { ...s.states, [id]: state },
            // 列表那一行不在本机时**不插空行**：`conversations.changed` 会带着
            // 完整的一行（标题、消息数）来，凭一条状态推送先插一行「新对话」反而
            // 会让 `isNewChat` 把它当成草稿。补丁记在 `conversationPatches` 里，
            // 等那份回包落地时叠上去。
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, live, state } : c)),
          }));
          /**
           * **`live: true` 且用户正看着这条 → 把实时流接上。**
           *
           * 这条推送是「**别处**起了进程」唯一会即时到达本机的信号——别的设备发消息、
           * IM 机器人、自动化任务都不经过本机的 HTTP，也不会更新本地 `sessions` 快照。
           * 用户此刻可能正开着这条对话看历史：不接 WS 的话，转录回放之后模型吐的正文、
           * `result`、以及后端广播的 `prompt.echo`（别处发的那句话）一条都收不到，
           * 界面上只剩一个自己走字的计时器——用户报的「只有计时器、多少秒未响应，
           * 要刷新才看见」就是这个。
           *
           * 只接当前打开的那条：别的对话等打开时再连（`openConversation` 会判）。
           * 连接本身幂等（`ensureLiveConnection`）。
           */
          if (live && get().activeId === id) ensureLiveConnection(get, id);
          if (state === "ready" && autoFlushArmed.has(id)) void get().flushQueued(id);
          return;
        }
        case "session.state": {
          // 同一个事件既承载状态机流转，也承载 CLI 报上来的权限模式（system/status）。
          //
          // 同样要折回组合档位：后端 `resolveReportedMode` 只在「报回来的值正好是
          // 上一次请求的折算结果」时才折，而模型自己 ExitPlanMode 之后界面该信 CLI。
          // 前端这层用同一套规则再折一次，两处判据一致，不会出现「后端折了前端又改回去」。
          const data = ev.data as { state?: string; mode?: string } | undefined;
          if (data?.mode) {
            const wanted =
              get().conversations.find((c) => c.id === sid)?.permission_mode ??
              defaultPermissionModeFor(get().settings);
            const mode = foldReportedMode(data.mode, wanted);
            set((s) => ({ modes: { ...s.modes, [sid]: mode } }));
          }
          if (data?.state) {
            const state = data.state;
            set((s) => ({
              states: { ...s.states, [sid]: state },
              conversations: s.conversations.map((c) => (c.id === sid ? { ...c, live: state !== "closed", state } : c)),
            }));
            if (state === "ready" && autoFlushArmed.has(sid)) void get().flushQueued(sid);
          }
          return;
        }
        case "conversation.usage": {
          // 系统通道推来的「某条对话的用量投影变了」（`{id, usage}`）：host 在每条
          // 已结算请求 / 压缩边界 / result 窗口变化时推一份完整快照，前端只覆盖。
          // 与 `conversation.state` 同一条取舍：单行更新，不重扫转录；`updatedAt` 防
          // 迟到的旧快照盖回新值。
          const data = ev.data as { id?: string; usage?: UsageSnapshot } | undefined;
          const id = data?.id?.trim();
          const incoming = data?.usage;
          if (!id || !incoming) return;
          const prev = get().usage[id];
          const merged = newerUsage(prev, incoming);
          if (merged === prev) return;
          noteConversationPatch(id, { usage: merged });
          set((s) => ({
            usage: { ...s.usage, [id]: merged! },
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, usage: merged } : c)),
          }));
          return;
        }
        case "conversation.agents": {
          // 系统通道推来的「某条对话还有几个后台活在跑」（`{id, agents, jobs}`）。
          //
          // **为什么必须有这一条**：主任务把活交给后台子代理之后 CLI 会把主会话标回
          // `ready`，于是 `conversation.state` 一路都是 ready——没打开这条对话的设备上
          // 侧栏那一行会显示「空闲」，而子代理还在干活（用户报的「主对话已停止，子代理
          // 还在跑，左边的转圈没出现」）。`live` 也区分不出来：子代理跑在主会话的同一个
          // 进程里。判断落到 `conversationStatus` 的 `agents` / `jobs`。
          //
          // 与 `conversation.state` 同一条取舍：只改一行、记进在途补丁（列表快照可能比
          // 这条推送旧，回来时不能把刚点上的转圈盖掉），不重扫转录。
          const data = ev.data as { id?: string; agents?: number; jobs?: number } | undefined;
          const id = data?.id?.trim();
          if (!id) return;
          const count = (v: unknown) => (typeof v === "number" && Number.isFinite(v) ? Math.max(0, Math.floor(v)) : 0);
          const agents = count(data?.agents);
          const jobs = count(data?.jobs);
          noteConversationPatch(id, { agents, jobs });
          set((s) => ({
            conversations: s.conversations.map((c) => (c.id === id ? { ...c, agents, jobs } : c)),
          }));
          return;
        }
        case "session.attention": {
          // 系统通道推来的「这条对话现在有几条审批挂起」。**不能交给 sid 分桶的那套**
          // （`permission` 分支会写进 `perms[""]`）：它说的是**别的**对话，载荷里自带 id。
          const data = ev.data as { id?: string; pending?: number } | undefined;
          const id = data?.id;
          if (!id) return;
          const raw = typeof data?.pending === "number" && Number.isFinite(data.pending) ? data.pending : 0;
          const pending = Math.max(0, Math.floor(raw));
          // 记下推送时刻：列表刷新是整份快照，但它可能比这条推送更旧（NAS 上重扫
          // 转录要一两秒），别用旧计数把刚到的新计数盖回去（见 refreshConversations）。
          attentionAt.set(id, Date.now());
          set((s) => ({ attention: { ...s.attention, [id]: pending } }));
          return;
        }
        case "permission": {
          const p = ev.data as PermissionPayload | undefined;
          if (p?.request_id) {
            // 按 request_id 去重：重连快照与实时事件可能把同一条审批送两遍。
            set((s) => ({
              perms: {
                ...s.perms,
                [sid]: [...(s.perms[sid] ?? []).filter((x) => x.request_id !== p.request_id), p],
              },
            }));
          }
          return;
        }
        case "permission.resolved": {
          // 这条审批已经有结论了（很可能是别的设备/标签做掉的）。审批是会话级状态，
          // 后端在回包之后会广播一次；不处理的话本机卡片会一直挂着、一轮里越攒越多。
          const data = ev.data as { request_id?: string } | undefined;
          const rid = data?.request_id;
          if (!rid) return;
          clearAskProgress(rid);
          set((s) => ({
            perms: { ...s.perms, [sid]: (s.perms[sid] ?? []).filter((p) => p.request_id !== rid) },
          }));
          return;
        }
        case "error": {
          const data = ev.data as { message?: string } | undefined;
          set((s) => ({
            items: { ...s.items, [sid]: appendError(s.items[sid] ?? [], data?.message ?? "未知错误") },
          }));
          return;
        }
        case "prompt.echo": {
          // 别的设备/标签发出的提示词：CLI 不回显 stdin，本机又没做这次乐观插入，
          // 不补这条气泡的话界面上就只剩模型突然开始思考。
          const data = ev.data as WirePromptEcho | undefined;
          if (!data) return;
          const echo = promptEchoFromWire(data);
          set((s) => ({
            items: { ...s.items, [sid]: appendPromptEcho(s.items[sid] ?? [], echo, s.settings?.locale === "en" ? "File: " : "附件：") },
          }));
          return;
        }
        case "closed": {
          dropAskDrafts(get().perms[sid]);
          // 进程没了，「本地在干什么」的旧状态必须一起清掉：压缩中被杀 / hook 挂着被杀时
          // 不清的话，重连之后界面会一直以为还在压缩，沉默提示也跟着永久失效。
          //
          // **只清这一份**（不是 `forgetSilence`）：这条 `closed` 帧本身已经记成
          // 「刚才有声」，沉默要接着从进程退出那一刻算——两件一起清会让 `lastSound`
          // 变成 `undefined`，`silentFor` 退回本轮起点，沉默时长凭空虚长。
          forgetLocalWork(sid);
          set((s) => {
            const cur = s.items[sid];
            return {
              // 进程没了，这一轮不会再有 result：悬着的流式气泡必须收尾，
              // 否则界面会一直显示「还在写」的光标。
              ...(cur ? { items: { ...s.items, [sid]: settleStreaming(cur) } } : {}),
              states: { ...s.states, [sid]: "closed" },
              conns: { ...s.conns, [sid]: { state: "closed" } },
              // 进程已退出，挂起的审批永远不可能被批准：留着只会让人点到一条失效回包。
              perms: { ...s.perms, [sid]: [] },
              conversations: s.conversations.map((c) => (c.id === sid ? { ...c, live: false, state: "closed" } : c)),
            };
          });
          // 会话进程已退出，WS 再留着只会让界面显示「已连接」却发不出消息。
          clearFlushRetry(sid);
          clients.get(sid)?.close();
          clients.delete(sid);
          return;
        }
        case "cli": {
          // 子代理内部的帧（parent_tool_use_id 非空）单独归桶：它们既不能进主消息流，
          // 也不能污染主会话的用量统计。
          const sub = subagentFrame(ev.data);
          if (sub) {
            // **子代理的帧不改写「本地在干活」的状态**：`localWorkFrom` 把 `assistant`
            // 当成「上游出声了，压缩早已结束」，而子代理的正文恰恰也是 assistant 帧。
            // 压缩发生在主链上，子代理跑着的时候主会话仍在压缩——按子代理的帧清掉，
            // 计时行就会在压缩途中退回「上游 Ns 没有响应」。
            const tokens = messageTokens(ev.data);
            set((s) => {
              const byAgent = s.subagentItems[sid] ?? {};
              const prev = byAgent[sub.agentId] ?? [];
              return {
                subagentItems: {
                  ...s.subagentItems,
                  [sid]: { ...byAgent, [sub.agentId]: applyCLI(prev, ev.data) },
                },
                // 同一条帧顺手记实时用量：子代理的进度事件要等它调用过工具才来，
                // 只靠它的话列表上的 token 会一直空到任务结束。
                //
                // 这是**最后一次请求**的口径（CLI 的 subagent_tokens），不是累计消耗：
                // 累计值只能靠后端扫子代理转录（见 refreshSubagentUsage），转发帧在
                // 不少中转上 usage 全是 0，也没法用来累加。
                ...(tokens !== undefined
                  ? {
                      subagentTokens: {
                        ...s.subagentTokens,
                        [sid]: { ...(s.subagentTokens[sid] ?? {}), [sub.agentId]: tokens },
                      },
                    }
                  : {}),
              };
            });
            return;
          }
          // 「CLI 在自己干活」的状态要跟着每条帧更新（压缩中 / hook 在跑），
          // 它决定 TurnTimer 要不要说「上游 Ns 没有响应」——压缩与 hook 压根不等上游。
          // 必须放在子代理分流**之后**（见上一条：子代理的 assistant 帧会误清压缩态）。
          const work = localWorkFrom(localWork(sid), ev.data);
          if (work !== localWork(sid)) setLocalWork(sid, work);
          // 斜杠命令列表的中途变更（会话里发现新技能、加载了插件）：
          // CLI 的语义是「用这份**替换**你缓存的整份列表」。不接的话，会话中途装的
          // 技能永远不会出现在 `/` 菜单里，用户只能重开会话。
          const cmds = commandsChanged(ev.data);
          if (cmds) {
            set((s) => {
              const prev = s.inits[sid];
              if (!prev) return {};
              return { inits: { ...s.inits, [sid]: { ...prev, commands: cmds } } };
            });
            return;
          }
          // 一轮结束时给「没在看的对话」打上完成标记：正在看的对话结果就在眼前，
          // 再挂一个绿点只会让人以为自己漏了什么。
          //
          // **插话交棒那种 result 不算**：CLI 手上还压着用户的消息（`queued_turn_count > 0`），
          // 几十毫秒后就开新一轮。按它打标记的话，侧栏那行会在插话的瞬间闪一下绿点、
          // 随后被 init 推回「进行中」——与对话区收起行闪「已完成」是同一个根因。
          const finished = get().activeId !== sid && isTurnResult(ev.data) && !moreTurnsQueued(ev.data);
          // 新的一轮开始（`system/init`）：启动注入补读。
          //
          // **init 只是个起跑信号，不能就地读一次**：init 到达那一刻（0.483s）转录里
          // attachment 还是 0 条，10 条注入要到 0.574s 才落盘——早约 90ms。读一次就
          // 放弃的话，用户永远只能刷新之后才看见注入（第一版就是这么错的）。所以
          // `attachInjections` 内部是轮询：「等到落盘」而不是「读到就完」。
          //
          // 为什么不等 `result`：第一个 `stream_event` 要 3.19s 才来，注入比它早 2.6 秒。
          // 等 result（那一轮结束）等于让「这一轮准备了什么」整整晚一轮出现。
          //
          // **不挂在 WS 连上时**：`session.snapshot` 那条路径已经有整份转录回放
          // （`injection_sets` 就在里面），再补读一次只是重复扫一遍文件。
          if (isTurnInit(ev.data)) void attachInjections(sid);
          // 用量投影由 host 结算并经 `conversation.usage` 推送（见 backend usage_state.go），
          // 这里只管把消息帧归一化进消息流——不再从流式估算里攒用量。
          set((s) => ({
            items: { ...s.items, [sid]: applyCLI(s.items[sid] ?? [], ev.data, Date.now()) },
            ...(finished ? { doneIds: { ...s.doneIds, [sid]: true } } : {}),
          }));
          // 子代理的累计消耗只有后端扫转录才准（实时那条是估算，见 refreshSubagentUsage）。
          if (isTurnResult(ev.data)) void refreshSubagentUsage(sid);
          // 回合结束就有转录了：把这一轮实时条目的行号补齐，「从这条回复分叉」
          // 立刻可用，不必等用户刷新页面（见 store/rowLocate）。
          if (isTurnResult(ev.data)) void locateRows(sid);
          // `/goal` 的判定结果、Stop hook 的失败汇总都只写在磁盘转录里（stream-json
          // 不下发这两档，见 `tailGoalItems` 的注释），而它们就产生在这一刻——不补读
          // 的话「目标已达成 / 停止检查失败」要刷新页面才出现。
          if (isTurnResult(ev.data)) void attachTailGoal(sid);
          // 这一轮正常结束：给这条会话记上「已获准自动投递」，再发队首。
          // 只调一次 `flushQueued` 会在它看到 busy（状态帧还在补发缓冲 / 跨通道 ready 未到）
          // 或队首正在编辑时把唯一一次机会丢掉；autoFlushArmed + scheduleFlushRetry 负责补上。
          // 被中断 / 出错的 result 不发（shouldFlushAfter 判定），且**不能顺手重试**旧标记。
          if (shouldFlushAfter(ev.data)) {
            armFlushRetry(sid, get);
            void get().flushQueued(sid);
          }
          return;
        }
        default:
          return;
      }
    },

  };
}
