// 发消息与待发送队列（入队/编辑/插话/轮末自动发送）、权限档位与审批回包 action。
import type { AppState, StoreSet } from "../appTypes";

import { reconcileLive } from "../liveReconcileStore";
import { applyBlankChatMode, resolveNewChatMode } from "../newChatModeSync";
import { dropAskDrafts } from "../sessionMisc";
import { autoFlushArmed, armFlushRetry, clearFlushRetry, flushPending, flushing, queueEditBox, restartPromises, runtimeBoxes, scheduleFlushRetry } from "../sessionRuntime";
import { clients, waitForOpen } from "../wsRegistry";

import { clearAskProgress } from "../../lib/askDrafts";
import { userBubblePayload } from "../../lib/attachments";
import { errText } from "../../lib/errors";
import { isNewChat } from "../../lib/newChat";
import { appendUser } from "../../lib/normalize";
import { MAX_QUEUED, headPrompt, enqueuePrompt as pushQueued, removePrompt, updatePrompt } from "../../lib/queue";
import { apiFetch } from "../../lib/runtime";
import { type SessionMode, normalizeSessionMode } from "../../lib/sessionMode";
import { contentItemCount } from "../../lib/titles";
import { notePrompt } from "../liveState";

export function createPromptActions(set: StoreSet, get: () => AppState): Pick<AppState, "sendPrompt" | "enqueuePrompt" | "dropQueued" | "editQueued" | "setEditingQueued" | "steerQueued" | "flushQueued" | "interrupt" | "setPermissionMode" | "switchPermissionModeAndRestart" | "stopTask" | "replyPermission"> {
  return {
    // 返回「这条消息是否真的发出去了」：输入框据此决定要不要清空草稿。
    // 之前是 void，发送失败（WS 重连中）也照样清空，用户的提示词与附件就没了。
    sendPrompt: async (text, attachments = [], attachmentLabel = "附件：", opts) => {
      if (!text.trim() && attachments.length === 0) return false;
      // 后台队列投递（opts.sessionId !== activeId）不能碰当前对话页的临时模式与权限草稿。
      const targetActive = !opts?.sessionId || opts.sessionId === get().activeId;
      // 这一档必须在**任何**落地之前读出来：落地结束时会把 `newChatMode` 清回 null
      // （临时选择只属于一次新建），之后再读就只剩本机偏好了。
      const want = targetActive ? resolveNewChatMode() : normalizeSessionMode(get().conversations.find((c) => c.id === opts?.sessionId)?.mode);
      // 刚点「新对话」时 active 还没切过去：等创建完成，避免把消息发给上一个对话。
      // 指定了目标会话的后台投递不等这张草稿页的创建任务。
      if (targetActive && runtimeBoxes.createTask) {
        const created = await runtimeBoxes.createTask.catch(() => null);
        if (!created) return false;
      }
      let id = opts?.sessionId ?? get().activeId;
      if (!id) {
        /**
         * 站在「新对话页」上发首条消息 = **现在才落地**（spawn + 生成 id）。
         *
         * `materializeNewChat` 而不是 `createSession`：后者只负责把界面摆到草稿态
         * （不 spawn）。也不能走 `ensureSession()`——它的第一步是「打开该目录最近一条
         * 对话」，于是归档后输入的第一句话会被静默投进旧对话（曾经的 bug）。
         */
        id = await get().materializeNewChat();
      }
      if (!id) return false;
      // 切模型 / 切权限档 / 手动「重启进程」正在重开这条对话时（restartSession 不置全局
      // starting，输入框仍可点发送）：先等它把同一 id 的新进程拉起来，否则会在 DELETE→POST
      // 的空窗里对着刚 disconnect 的连接发消息（`clients.get(id)` 缺席或还没 open）。
      // 每次取最新一次（等待期间用户又切了一次档会换新的 promise），至多等 3 轮。
      for (let i = 0; i < 3; i++) {
        const restarting = restartPromises.get(id);
        if (!restarting) break;
        const restarted = await restarting.catch(() => false);
        if (!restarted) return false;
      }
      /**
       * 兜底：把这一档落到进程上。
       *
       * 两条路分开：
       *   - **没有存活进程**（常态：打开一条已停止的对话只回放了历史）：不需要重开，
       *     直接把这一档交给 `startSession` 带下去——它就是「起进程」的那一刻。
       *   - **有存活进程**（遗留空壳：旧版本点「+」时就 spawn 了）：进程按当时偏好起，
       *     用户在胶囊上改档之后它的 `--bare` 与界面不符，只能按同一 id 重开一次。
       *     判据与主路径同一套（`isNewChat` + 进程报的模式）：已经有内容的对话模式早已
       *     定死，那时悄悄换掉它等于把用户正在跑的对话改了形态。
       */
      const conv = get().conversations.find((c) => c.id === id);
      const blank = isNewChat(conv, contentItemCount(get().items[id]));
      // 空对话要用哪一档起：新对话页上选的那一档（`want`），否则沿用记录里的。
      let startMode: SessionMode | undefined;
      // 权限档位必须在下面清空 `newChatPermission` 之前拿出来：遗留空壳（有 id、
      // 没进程）走的是 `startSession`，清完再读就只剩空串、进程按默认档起。
      let startPermission: string | undefined;
      if (blank && targetActive) {
        startPermission = get().newChatPermission || undefined;
        const running = get().sessions.some((s) => s.id === id);
        const reported = normalizeSessionMode(conv?.mode ?? get().sessions.find((s) => s.id === id)?.mode);
        if (reported !== want) {
          if (running) {
            await applyBlankChatMode(get);
            // 还是没换过来（重开失败 / 版本不支持 `--bare`）：别把消息喂进那条档位
            // 不对的进程——界面上写着极简，模型却拿着 MCP 与全量工具。原因已经由
            // `applyBlankChatMode` 放进 error 了。
            const now = get().conversations.find((c) => c.id === id);
            if (normalizeSessionMode(now?.mode ?? get().sessions.find((s) => s.id === id)?.mode) !== want) {
              return false;
            }
          } else {
            // 没有进程可重开：这一档等会儿起进程时带下去。
            startMode = want;
          }
        }
        // 这一档（连同权限档位）只属于刚刚那次新建：用完清回 null，下一张新对话页
        // 才会回到设置里那份默认（与 `createSession` 的 finally 同一条规矩）。
        //
        // **权限档位也要清**：它由 `startSession` 当作 `permission_mode` 带给后端
        // （`setPermissionMode` 在空对话上只写这一格），留着的话用户下一次在这条
        // 已落地的对话上再切档，会有一条过期的草稿值被顺手带上。
        set({ newChatMode: null, newChatPermission: null });
      }
      if (!clients.get(id)) {
        /**
         * **进程还没起**（打开一条已停止的对话 = 只回放了历史，见 `openConversation`）：
         * 发送这一刻才 spawn。
         *
         * 走 `startSession` 而不是 `openConversation(id, true)`：后者现在是「回放历史」，
         * 里面不再有 `POST /api/session`（那是「看一眼旧对话就 spawn 一个进程」的来源）。
         */
        const ok = await get().startSession(id, startMode, startPermission);
        if (!ok) return false;
      }
      if (!clients.get(id)?.ready) {
        // 刚 resume / 新建的会话，HTTP 已经返回但 WS 还在握手；等它真正 open 再发。
        let ok = await waitForOpen(id);
        if (!ok && clients.get(id)) {
          // 可能是一条残留连接（后端进程早已回收/重启，WS 一直 404 无限重连）：
          // 核对一次后端；确认进程没了就清掉旧连接、按同一 id 重新拉起再等握手。
          await reconcileLive(get);
          // reconcileLive 只删「后端已没进程」的连接；进程还在但这条 WS 卡死时它不会被删，
          // 主动重开这条 WS（startSession 见到后端存活会话会走 connect 而不重复 spawn）。
          const stuck = clients.get(id);
          if (stuck && !stuck.ready) {
            stuck.close();
            if (clients.get(id) === stuck) clients.delete(id);
          }
          if (!clients.get(id)) {
            const started = await get().startSession(id, startMode, startPermission);
            if (!started) return false;
            ok = await waitForOpen(id);
          }
        }
        if (!ok) {
          set({ error: "连接尚未就绪，请再发送一次重试" });
          return false;
        }
      }
      const client = clients.get(id);
      const frame = {
        kind: "prompt" as const,
        text,
        attachments: attachments.length > 0 ? attachments : undefined,
        priority: opts?.priority,
      };
      if (!client?.send(frame)) {
        set({ error: "发送失败：连接已断开" });
        return false;
      }
      // 图片进气泡本体（可点开预览），其余附件仍以「附件：名字」的正文出现。
      const bubble = userBubblePayload(text, attachments, attachmentLabel);
      const now = new Date().toISOString();
      // `priority=now` 是插话：它并入当前回合，**不切轮**（切了会把这一轮的思考与工具
      // 劈成两半，前半截被当成「已完成」收起来）。
      const interjected = opts?.priority === "now";
      notePrompt(id);
      // 乐观更新**只推进 `last_message_at`**（侧栏显示与排序用的那条时间轴）：
      // 用户刚发了一句话，这条对话确实是最新的。`last_active`（打开时间）不动——
      // 它不是「这一行显示什么时间」的依据，改它反而会让打开的旧对话跳字。
      // 后端随后会用 `NoteMessage` 记下真正的时间，600ms 后那次刷新会覆盖这里的值。
      set((s) => ({
        items: { ...s.items, [id!]: appendUser(s.items[id!] ?? [], bubble.text, bubble.images, interjected) },
        // 发送成功就立刻乐观标 busy：后端要等 prompt 帧到达、拍完轮初基线、写进 stdin
        // 才推 `session.state=busy`，那之前 `states[id]` 还停在 ready。这一小段里
        // 新插入的用户消息会让 `turnSpans` 把新一轮误判成「已结束」，轮末改动卡的
        // `useGitTurnChanges` 会立刻去问 `/api/session/turn-changes`——后端若在那一
        // 下把轮初（空）的结果算出来冻结，整轮结束后的卡片就会拿着空结果把本轮改动
        // 全部丢掉（「已编辑」闪现一下之后自动隐藏）。真正的状态仍以 CLI 的
        // `session.state` 为准（写失败时后端会推回原状态）。
        states: { ...s.states, [id!]: "busy" },
        conversations: s.conversations.map((c) => (c.id === id ? { ...c, last_message_at: now } : c)),
      }));
      window.setTimeout(() => void get().refreshConversations(), 600);
      return true;
    },

    enqueuePrompt: (text, attachments = [], attachmentLabel = "附件：") => {
      const id = get().activeId;
      if (!id) return false;
      const next = pushQueued(get().queued[id] ?? [], text, attachments, attachmentLabel);
      if (!next) {
        set({ error: `待发送最多 ${MAX_QUEUED} 条，先发掉或删掉一条` });
        return false;
      }
      set((s) => ({ queued: { ...s.queued, [id]: next } }));
      // 空闲时 Enter 本来就是「发送」：入队后立刻发队首，语义与原来一致。
      // 回合进行中 flushQueued 会自己按掉，留给回合结束事件触发。
      if ((get().states[id] ?? "") !== "busy") void get().flushQueued(id);
      return true;
    },

    dropQueued: (qid) => {
      const id = get().activeId;
      if (!id) return;
      set((s) => ({ queued: { ...s.queued, [id]: removePrompt(s.queued[id] ?? [], qid) } }));
      if ((get().queued[id] ?? []).length === 0) clearFlushRetry(id);
    },

    editQueued: (qid, text, attachments) => {
      const id = get().activeId;
      if (!id) return;
      set((s) => ({ queued: { ...s.queued, [id]: updatePrompt(s.queued[id] ?? [], qid, text, attachments) } }));
      if ((get().queued[id] ?? []).length === 0) clearFlushRetry(id);
    },

    setEditingQueued: (qid) => {
      queueEditBox.queuedId = qid;
      if (qid) {
        // 记下「这次编辑是在哪条会话上开始的」：结束编辑时用户可能已经切到别的对话了。
        queueEditBox.sessionId = get().activeId;
        return;
      }
      // 编辑结束：把刚才因为编辑而跳过的那一次自动发送补上。
      //
      // **必须补在开始编辑的那条会话上，不是此刻的 activeId**：切对话时 Composer 的
      // 清理 effect 会在**新**对话上调用一次 `onEditingQueued(null)`，用 activeId 的话
      // `flushPending.delete(新会话)` 删了个空，老会话那条永远留着——那一轮结束之后
      // 队首再也不会自动发出去，用户只能手动点箭头。
      const sid = queueEditBox.sessionId ?? get().activeId;
      queueEditBox.sessionId = null;
      if (!sid) return;
      // 本轮已经拿到正常 result 的投递许可（记过 flushPending 或 autoFlushArmed）时，
      // 结束编辑就把队首发出去；若用户已经切到别的对话，flushQueued 会留给切回时补发。
      const pending = flushPending.delete(sid);
      if (pending || autoFlushArmed.has(sid)) void get().flushQueued(sid);
    },

    steerQueued: async (qid) => {
      const id = get().activeId;
      if (!id) return false;
      const item = (get().queued[id] ?? []).find((q) => q.id === qid);
      if (!item) return false;
      // 先摘出队列再发：发送期间又点一次「立即插话」不该把同一条发两遍。
      set((s) => ({ queued: { ...s.queued, [id]: removePrompt(s.queued[id] ?? [], qid) } }));
      /**
       * priority=now 只在这一轮确实在跑时才是「插话」。
       *
       * 空闲时同一个箭头按钮的文案是「发送这条 / Send this now」（Composer 按 busy 切换），
       * 那是「中断之后逐条把队列发出去」的正常路径——它开的是**新的一轮**。
       * 无条件标 now 的话，sendPrompt 会给这条消息打上 `interjected: true`，
       * 结果两轮被压成一整轮（`turnsOf` / `turnSpans` 各少一格、ChatPane 的「N 轮」少一格、
       * 计时行取到上一轮的提问时间），而「仅最终回答」那一档会按合并后的轮切，
       * 把上一轮真正的结论藏掉。这不是启发式误判，是必然发生的逻辑错误。
       */
      const busy = (get().states[id] ?? "") === "busy" || (get().states[id] ?? "") === "starting";
      const ok = await get().sendPrompt(item.text, item.attachments, item.label, busy ? { priority: "now", sessionId: id } : { sessionId: id });
      if (!ok) set((s) => ({ queued: { ...s.queued, [id]: [item, ...(s.queued[id] ?? [])] } }));
      return ok;
    },

    flushQueued: async (sid) => {
      if (!sid || flushing.has(sid)) return false;
      if ((get().queued[sid] ?? []).length === 0) {
        clearFlushRetry(sid);
        return false;
      }
      // 对齐 DSH：队列跟着对话走、在当前轮正常结束后自动发下一条，**不要求用户正开着这条对话**。
      // 投递必须带目标会话 `sessionId: sid`——sendPrompt 默认发给 activeId，不带的话切到 B 后
      // 会把 A 排队的消息错发到 B 里。
      const state = get().states[sid] ?? "";
      if (state === "busy" || state === "starting") {
        if (autoFlushArmed.has(sid)) scheduleFlushRetry(sid, get);
        return false;
      }
      const head = headPrompt(get().queued[sid] ?? []);
      if (!head) {
        clearFlushRetry(sid);
        return false;
      }
      // 队首正在被编辑：先按住，等编辑结束再发，别把改到一半的旧文本发出去。
      if (head.id === queueEditBox.queuedId) {
        flushPending.add(sid);
        if (autoFlushArmed.has(sid)) scheduleFlushRetry(sid, get, 2000);
        return false;
      }
      // 一次正常 `result` 只授权发队首这一条：发出去就消费许可，下一条等下一轮 result
      // （或用户手动点箭头）。失败时保留许可重试，但不让后续轮次空转。
      const armed = autoFlushArmed.has(sid);
      if (armed) clearFlushRetry(sid);
      flushing.add(sid);
      set((s) => ({ queued: { ...s.queued, [sid]: removePrompt(s.queued[sid] ?? [], head.id) } }));
      try {
        const ok = await get().sendPrompt(head.text, head.attachments, head.label, { sessionId: sid });
        // 发失败（连接断开等）：放回队首，消息不能凭空消失；已获准投递的稍后重试。
        if (!ok) {
          set((s) => ({ queued: { ...s.queued, [sid]: [head, ...(s.queued[sid] ?? [])] } }));
          if (armed) armFlushRetry(sid, get);
        }
        return ok;
      } finally {
        flushing.delete(sid);
      }
    },

    interrupt: () => {
      const id = get().activeId;
      if (!id) return;
      // 手动中断是「停手」：撤销尚未落地的自动投递许可（已写进 stdin 的那条收不回，
      // 但队列里剩下的绝不能在这轮被打断后自己跑出去）。
      clearFlushRetry(id);
      clients.get(id)?.send({ kind: "interrupt" });
      // 中断之后这轮的审批请求就作废了：不清掉的话卡片会一直挂在输入框上方，
      // 点「允许」只会把一条 request_id 早已失效的 control_response 写进 CLI。
      dropAskDrafts(get().perms[id]);
      set((s) => ({ perms: { ...s.perms, [id]: [] } }));
    },

    setPermissionMode: (mode) => {
      if (!mode) return;
      const id = get().activeId;
      const client = id ? clients.get(id) : undefined;
      /**
       * **空对话（草稿态新对话页 / 还没落元数据的空壳）另走一条路**：用户这次选择
       * 只作用于**这一次新建**，记在 `newChatPermission`。
       *
       * 为什么不写设置：`settings.permission_mode` / `permission_mode_no_sandbox` 是
       * 「新建对话时默认用哪一档」，只有设置页「默认权限」那一行能动它。这里曾经在
       * 没有活进程时顺手 `saveSettings`，于是用户在某条对话里（或新对话页上）切一次档，
       * 以后所有新建对话的默认值都跟着变了——用户报的正是这个。
       *
       * 为什么不 PATCH 记录：空对话按约定不落元数据（AGENTS 4.4），PATCH 会回 404。
       * 这一档由 `materializeNewChat` / `startSession` / `restartSession` 在起进程时
       * 作为 `permission_mode` 带给后端（后端只在没有记录时采用）。
       *
       * 判据用 `isNewChat`（与居中布局、侧栏 blank 行、空壳复用同一套）：空壳在列表里
       * 是有 id 的，光看「有没有 id / 有没有记录」会把它们当成已有对话。
       */
      const blank = isNewChat(
        id ? get().conversations.find((c) => c.id === id) ?? null : null,
        id ? contentItemCount(get().items[id]) : 0,
      );
      if (blank) {
        // 空壳可能已经有活进程（首屏 / 旧版本建出来的），那条控制请求照发——它让这一轮
        // 的工具判定立刻对，而 `newChatPermission` 负责「进程被重开之后还是这一档」。
        //
        // **即使没有活进程也要同步 modes / conversations**：遗留空壳（列表里有 id、
        // 但没有 WS 连接）的权限菜单读的是 `modes[id]` 与记录里的 permission_mode，
        // 只写 newChatPermission 的话界面不显示、发送时又被清掉。
        set((s) => ({
          newChatPermission: mode,
          ...(id
            ? {
                modes: { ...s.modes, [id]: mode },
                conversations: s.conversations.map((c) => (c.id === id ? { ...c, permission_mode: mode } : c)),
              }
            : {}),
        }));
        if (id && client) {
          client.send({ kind: "permission_mode", mode });
        }
        return;
      }
      if (id && client) {
        // 先乐观更新：控制请求的回包在几百毫秒内就到，CLI 的 system/status 会再校正一次。
        //
        // **同时改 conversations 里这条的 permission_mode**：界面「当前选中哪一档」
        // 读的是它（见 ChatPane），只改 `modes` 的话下一次重连 / 刷新页面又会退回旧值。
        // 后端在 `set_permission_mode` 成功之后也会落盘（ws.go 的 permission_mode 分支），
        // 这里只是把界面提前对齐，省掉一次「点了没反应」。
        set((s) => ({
          modes: { ...s.modes, [id]: mode },
          conversations: s.conversations.map((c) => (c.id === id ? { ...c, permission_mode: mode } : c)),
        }));
        client.send({ kind: "permission_mode", mode });
        return;
      }
      /**
       * 已有对话但进程没在跑：没有 control_request 可发，档位只能落进**这条对话**的
       * 记录，下一次拉起进程时按它起。
       *
       * **只写对话记录，不写设置**：两份默认各存各的（`permission_mode` /
       * `permission_mode_no_sandbox`），要改默认值请去设置页。
       */
      if (id) {
        set((s) => ({
          modes: { ...s.modes, [id]: mode },
          conversations: s.conversations.map((c) => (c.id === id ? { ...c, permission_mode: mode } : c)),
        }));
        if (get().conversations.some((c) => c.id === id)) {
          void apiFetch("/api/conversations", {
            method: "PATCH",
            body: JSON.stringify({ id, permission_mode: mode }),
          }).catch((e) => set({ error: errText(e) }));
        }
      }
    },

    switchPermissionModeAndRestart: async (mode) => {
      if (!mode) return;
      // 1) 先落到当前这条对话：切档本身要发给 CLI（它决定 Write/Edit 怎么判）。
      get().setPermissionMode(mode);
      const id = get().activeId;
      if (!id) return;
      // 2) **等档位真的写进 conversations.json 再重开**。
      //
      // 后端 `handleCreateSession` 的顺序是「记录优先于请求里带的值」（那是那条对话
      // 的用户选择，不能被一次带默认值的 resume 盖掉），而 `set_permission_mode`
      // 的落盘在 WS 的另一条 goroutine 里、要等 CLI 回包（最长 ModeTimeout = 10s）。
      // 所以「发完切档命令 → 睡 150ms → DELETE/POST」是一场竞速：记录还没写完时
      // 重开拿到的是**旧档位**，重启出来一个沙箱配置不对的进程，而界面写着新档位。
      // 这里直接 PATCH 一次并等回包，顺序就确定了；WS 那条落盘留着做幂等兜底
      // （它同时也覆盖「运行中切档但不重启」的路径）。
      //
      // **空对话（草稿态 / 还没落元数据）没有记录可 PATCH**：按约定空对话不落元数据
      // （AGENTS 4.4），PATCH 会回 404。那一档走 `newChatPermission`，由
      // `restartSession` 在起进程时作为 `permission_mode` 带给后端——它自己也只在
      // 没有记录时才采用请求里那份。
      const blank = isNewChat(
        get().conversations.find((c) => c.id === id) ?? null,
        contentItemCount(get().items[id]),
      );
      if (!blank && get().conversations.some((c) => c.id === id)) {
        try {
          await apiFetch("/api/conversations", {
            method: "PATCH",
            body: JSON.stringify({ id, permission_mode: mode }),
          });
        } catch (e) {
          // 写不进记录就别重开了：重开出来一定是旧档位，那比不重开更糟
          // （界面已经显示新档位，而进程按旧的跑）。
          set({ error: errText(e) });
          return;
        }
      }
      // 3) 重开**当前这条**会话，让沙箱配置按新档位重新推导。
      //
      // 只动当前这条：档位是逐对话的（`conversations.json` 的 permission_mode），
      // 用户在 A 里切档不该把 B 里正在跑的一轮打断。别的对话下次被拉起时
      // 按它自己记录的档位起，本来就各是各的。
      //
      // **没有存活进程就不重开**：沙箱配置是进程启动参数，没有进程就没有要改的东西；
      // 档位已经落进记录，下次 `startSession` 起进程时自然按它来。反过来做的话，
      // 「在一条已停止的对话上切档」会凭空 spawn 一个进程——与「只在发消息时起进程」
      // 的约定冲突。
      if (!get().sessions.some((s) => s.id === id)) return;
      await get().restartSession(id);
    },

    stopTask: async (taskId) => {
      const id = get().activeId;
      if (!id || !taskId) return;
      try {
        await apiFetch("/api/session/task", {
          method: "POST",
          body: JSON.stringify({ id, action: "stop", task_id: taskId }),
        });
      } catch (err) {
        set({ error: err instanceof Error ? err.message : "停止任务失败" });
      }
    },

    replyPermission: (req, allow, updatedInput, updatedPermissions, message) => {
      const id = get().activeId;
      if (!id) return;
      const sent = clients.get(id)?.send({
        kind: "permission",
        request_id: req.request_id,
        allow,
        updated_input: updatedInput,
        updated_permissions: updatedPermissions,
        message,
      });
      if (!sent) {
        // 连接已经断了（重连中 / 重连用尽）：帧根本没发出去。保留卡片，否则用户以为批准了，
        // 而 CLI 仍挂在 can_use_tool 上，界面上再也点不到。
        set({ error: "连接已断开，重连之后再批准一次" });
        return;
      }
      clearAskProgress(req.request_id);
      set((s) => ({
        perms: { ...s.perms, [id]: (s.perms[id] ?? []).filter((p) => p.request_id !== req.request_id) },
      }));
    },

  };
}
