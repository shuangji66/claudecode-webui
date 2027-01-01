// 会话生命周期与连接管理：草稿新对话落地、打开/加载更早历史、启动/重开/关闭进程、connect/disconnect。
import type { AppState, StoreSet } from "../appTypes";

import { token, writeActiveId, writeDraftNewChat } from "../appStorage";
import type { HistoryPage } from "../appTypes";
import { refreshSubagentUsage } from "../historyAttach";
import { reconcileLive, sessionLiveOnServer , withTimeout } from "../liveReconcileStore";
import { resolveNewChatMode } from "../newChatModeSync";
import { dropAskDrafts, upsertConversation } from "../sessionMisc";
import { historyPromises, hydrated, restartPromises, resumePromises, runtimeBoxes, runtimeCounters, spawnPromises } from "../sessionRuntime";
import { newerUsage, runningNow } from "../sessionSync";
import { clients } from "../wsRegistry";

import { ARCHIVED_NOTICE_EN, ARCHIVED_NOTICE_ZH, UNAUTHORIZED_CWD_MARKER, UNAUTHORIZED_CWD_NOTICE_EN, UNAUTHORIZED_CWD_NOTICE_ZH, latestConversation, workspaceFor } from "../../lib/conversations";
import { rebindDraftAttachments } from "../../lib/draftAttachmentStore";
import { moveDraftAttachments } from "../../lib/draftAttachments";
import { draftKeyFor, moveDraft } from "../../lib/drafts";
import { errText, httpStatusOf } from "../../lib/errors";
import { tr } from "../../lib/i18n";
import { askWorktreeBranch } from "../../components/common/SystemDialogs";
import { worktreeNameErrorCode } from "../../lib/branchName";
import { blankConversations, isNewChat } from "../../lib/newChat";
import { mergeReplayed, settleStreaming } from "../../lib/normalize";
import { effortApply } from "../../lib/providerForm";
import { adoptDraftRightTabsScope } from "../../lib/rightTabs";
import { apiFetch } from "../../lib/runtime";
import { normalizeSessionMode } from "../../lib/sessionMode";
import { contentItemCount } from "../../lib/titles";
import { itemsFromTranscript, prependOlderPage } from "../../lib/transcript";
import { clearWorktreeDraft, readWorktreeDraft } from "../../lib/worktreeDraft";
import { ClaudeClient } from "../../transport/client";
import type { SessionInfo, TranscriptPayload, WorkspacesPayload } from "../../transport/types";
import { forgetSilence } from "../liveState";

export function createSessionLifecycleActions(set: StoreSet, get: () => AppState): Pick<AppState, "ensureSession" | "createSession" | "materializeNewChat" | "openConversation" | "loadOlderPage" | "startSession" | "restartSession" | "closeSession" | "applyEffortChange" | "connect" | "disconnect" | "setActive" | "openNewChatDraft"> {
  return {
    ensureSession: async (cwd, createIfEmpty = true) => {
      const dir = cwd || get().currentWorkspace;
      if (!dir) {
        set({ error: "请先添加并选择一个授权目录" });
        return null;
      }
      let latest = latestConversation(dir, get().conversations);
      if (!latest) {
        // 新添加/切换到的目录可能已有历史对话，但本地列表还没拉过。
        await get().refreshConversations();
        latest = latestConversation(dir, get().conversations);
      }
      if (latest) {
        const ok = await get().openConversation(latest.id);
        if (!ok) return null;
        const id = get().activeId;
        if (!id) return null;
        return get().sessions.find((s) => s.id === id) ?? { id, cwd: latest.cwd, state: "starting" };
      }
      if (!createIfEmpty) {
        // 切到一个还没有对话的工作区：保持空态，由用户点「+」或直接输入消息再创建。
        get().openNewChatDraft();
        return null;
      }
      // 没有历史对话、也不该保持空态（`createIfEmpty`）：进入草稿态新对话页。
      // **不再 spawn**——「切到一个空工作区」本来就不该起一个没人用的进程。
      // 返回 null 是正确的：此刻确实没有会话，调用方（`addWorkspace` /
      // `removeWorkspace`）只关心界面落在哪里。
      await get().createSession(dir);
      return null;
    },

    createSession: async (cwd, mode) => {
      /**
       * 「新对话」= 进入一张**还没有 claude 进程、也还没有会话 id** 的新对话页。
       *
       * 以前这里会立刻 `POST /api/session` 把进程起起来。代价有三块，现在都不再付：
       *   ① 每按一次「+」就 spawn 一个约 176MB 的常驻进程，只为等一句还没打的消息；
       *      它占「常驻会话数」的一格，关标签页之后变成没人管的空壳（实测库里攒下了
       *      6 条无转录、无标题、无消息时间的记录）；
       *   ② 起进程就得定下**四个进程启动参数**（模型 / 提供商 / 推理档位 / 权限档位 /
       *      会话模式），于是在这张页上每动一次选择器都触发 `restartSession`——先关
       *      进程再重启，几秒钟白等，还可能打断别的东西；
       *   ③ 空对话不落元数据（见 AGENTS「空对话不要落元数据」），可一旦拿到 id，
       *      权限档位那类 PATCH 就会把它写成一条 `--resume` 不起来的幽灵记录。
       *
       * 现在只有**发第一条消息**才落地（见 `materializeNewChat`）。在那之前：没有进程、
       * 没有 id、选择器只写全局设置（`selectModel` / `setPermissionMode` 本来就有
       * 「没有活跃会话就只存设置」那条分支），于是切档完全不重启——因为没东西可重启。
       *
       * **已有的空壳仍然复用**（旧版本留下的）：它们带着一个活进程，不进去的话用户
       * 会同时看到两条「新对话」。这条路径会自然消亡——新版本不再产生空壳。
       */
      const sessionMode = resolveNewChatMode(mode);
      // 连点「新对话」或「新建等待中再次点击」：等落地任务收尾，避免两次 POST 起两个进程。
      if (runtimeBoxes.createTask) {
        const created = await runtimeBoxes.createTask.catch(() => null);
        const dir = cwd || get().currentWorkspace;
        if (created && (!dir || created.cwd === dir) && get().activeId) return;
      }
      const dir = cwd || get().currentWorkspace;
      if (!dir) {
        set({ error: "请先添加并选择一个授权目录" });
        return;
      }
      const previousId = get().activeId;
      // 判「本机有没有内容」用 `contentItemCount` 而不是条数：一条 error / system
      // 提示不是谁说过话，按它算的话空对话挨过一次红字就再也复用不到。
      const itemCount = (id: string) => contentItemCount(get().items[id]);
      const { reusable, stale: staleAll } = blankConversations(dir, get().conversations, itemCount);
      /**
       * 空壳的模式与本机偏好不一致时**不能复用**它：模式是进程启动参数，复用等于
       * 「进了那条按另一个模式起的对话」，用户在新对话页选的档位会被静默忽略。
       */
      const reusableMode = normalizeSessionMode(reusable?.mode);
      const stale = reusable && reusableMode !== sessionMode ? [...staleAll, reusable] : staleAll;
      const reuse = reusable && reusableMode === sessionMode ? reusable : null;
      /**
       * 别的工作区留下的空壳：进新对话页时一并收掉（它们没有转录、收掉等于消失）。
       *
       * **只关 `live` 的那些**：这条路径发的是 `DELETE /api/session`，它只能结束进程。
       * 没有进程的空壳（后端重启过、被空闲回收过，或者压根是别的设备 / 旧版本留下的
       * 记录）发了必定 404，而且**关不掉**——列表里那一行由转录与元数据决定，跟进程
       * 无关，下一次点「新对话」它还会被算进 stale，于是同一个 id 反复被点名、反复
       * 报错。`live` 为假的空壳本来就不该出现在侧栏（`handleListConversations` 跳过
       * 「无转录 + 无标题 + 没在跑」），留着也无害。
       */
      const reclaim = () => {
        for (const c of stale) {
          if (c.id !== get().activeId && c.live) void get().closeSession(c.id);
        }
      };
      if (reuse) {
        // 已经站在这条空对话上：再点一次是 no-op（不然会先关连接再重连，界面闪一下）。
        if (reuse.id === previousId && clients.get(reuse.id)?.ready) {
          reclaim();
          // 临时选的两档都只属于「上一张新对话页」：进这条空壳之后它们不再生效
          // （空壳的档位走 `setPermissionMode` 的 blank 分支，见那里）。
          set({ newChatMode: null, newChatPermission: null });
          return;
        }
        // 站在「新对话页」（草稿按工作区分桶）打过的字不能因为这次换来一个 id 就看不见。
        moveDraft(draftKeyFor(null, dir), reuse.id);
        // 附件清单与草稿键一起搬（清单在 localStorage，字节的引用账在服务端）。
        // 只搬正文不搬附件 = 「新对话页粘的图，进了会话就没了」。
        moveDraftAttachments(draftKeyFor(null, dir), reuse.id);
        void rebindDraftAttachments(draftKeyFor(null, dir), reuse.id);
        // 与新建那条同一条规矩：先把「新对话页」摆出来再等后端（openConversation 要
        // `--resume`，进程被回收过时还有冷启动握手）。
        if (previousId && previousId !== reuse.id) get().openNewChatDraft();
        const opened = await get().openConversation(reuse.id);
        // 起不来就放回原来那条：别把原对话藏起来。
        if (!opened && previousId && get().activeId === null) get().setActive(previousId);
        if (opened) reclaim();
        // 已有空壳不是工作树草稿：新对话页上勾的工作树对它无效（发首条消息不会再
        // 建工作树），别让勾选残留成「看起来会建」的样子；草稿缓存也随落地消费掉。
        clearWorktreeDraft(dir);
        set({ newChatMode: null, newChatPermission: null, newChatWorktree: null });
        return;
      }
      /**
       * 纯草稿态：**什么都不 spawn**。
       *
       * 正在进行的 open 必须作废，否则慢 `--resume` 回来会把 activeId 又设回去、
       * `connect` 上去，用户看到的是「点了新对话，几秒后却跳进旧对话」。
       */
      runtimeCounters.openSeq += 1;
      get().openNewChatDraft();
      // 草稿、`@` 补全的根跟着变（`draftKeyFor(null, dir)`），首条消息落地时迁到新 id。
      reclaim();
      set({ error: null });
    },

    /**
     * 把「草稿态新对话页」变成一条真正的会话：**发第一条消息时**才走这里。
     *
     * 五个进程启动参数在这一刻才定下来，全部来自当前状态，所以在这之前无论用户
     * 怎么改选择器都不需要重启（也没有东西可重启）：
     *   - `cwd` / `mode`：`currentWorkspace` 与 `resolveNewChatMode()`（新对话页的胶囊）；
     *   - 模型 / 提供商 / 推理档位 / 权限档位：**已经在全局设置里**——新对话页上的
     *     选择器走的是 `saveSettings`（没有活跃会话时的既有分支），后端 `createWith`
     *     在没有 `ref.Set` 时正是从 `settings` 取这几项。所以请求体不需要多带字段。
     *
     * 返回新会话 id；失败返回 null（错误已写进 `error`）。
     */
    materializeNewChat: async () => {
      const live = get().activeId;
      if (live) return live;
      // 已经有一次落地在跑：等它，别起第二个进程。
      if (runtimeBoxes.createTask) {
        const info = await runtimeBoxes.createTask.catch(() => null);
        if (info?.id) return info.id;
      }
      const dir = get().currentWorkspace;
      if (!dir) {
        set({ error: "请先添加并选择一个授权目录" });
        return null;
      }
      const sessionMode = resolveNewChatMode();
      // 新对话页上临时选的权限档位（`newChatPermission`）：**只管这一次新建**，
      // 没选过就不带——后端按设置里那一份默认（沙箱开 / 关各一份）起。
      //
      // 写进请求而不是设置：用户在草稿页换一档不该改掉「新建对话的默认权限」，
      // 那只有设置页「默认权限」那一行能动（见 `setPermissionMode` 的注释）。
      // 请求里的值只在**没有记录**时才被后端采用（`handleCreateSession` 记录优先），
      // 而这正是草稿态的情形：空对话按约定不落元数据。
      const permissionMode = get().newChatPermission || "";
      const wantWorktree = get().newChatWorktree;
      let created = false;
      runtimeCounters.startingCount += 1;
      set({ starting: true, error: null });
      const task = (async (): Promise<SessionInfo | null> => {
        try {
          let wtBranch = wantWorktree?.branch ?? "";
          for (let attempt = 0; ; attempt++) {
            try {
              const info = await apiFetch<SessionInfo>("/api/session", {
                method: "POST",
                body: JSON.stringify({
                  cwd: dir,
                  mode: sessionMode,
                  ...(permissionMode ? { permission_mode: permissionMode } : {}),
                  ...(wantWorktree ? { worktree: { branch: wtBranch, from: wantWorktree.from } } : {}),
                }),
              });
              created = true;
              // 会话列表要重建（新会话 live）；对话列表也要（后端在首条消息前后会推）。
              // 只等会话列表：对话列表在 NAS 上要重扫全部转录（秒级），首条消息不该等它。
              await get().refreshSessions();
              // 草稿键从「按工作区分桶」迁到新 id，否则输入框里的字会被新 id 的空草稿顶掉。
              moveDraft(draftKeyFor(null, dir), info.id);
              // 右侧栏同理：新对话页那一排标签（可能已经有终端在跑）搬到新 id 下，
              // 否则 activeId 一变，右栏作用域从 `c:<cwd>` 换成 `s:<id>`，那排当场消失。
              adoptDraftRightTabsScope(info.cwd || dir, info.id);
              // 附件清单与服务端的引用账一起迁：首条消息往往就带着那张截图，不迁的话
              // 发出去之后切回来，图会从输入框里消失（清单还在旧键下）。
              moveDraftAttachments(draftKeyFor(null, dir), info.id);
              void rebindDraftAttachments(draftKeyFor(null, dir), info.id);
              // 先 `setActive`：它把草稿行撤掉（`newChatDraft` → false），紧接着下面那行
              // 补上真实的一行。两步在同一个同步段里，中间不渲染——顺序反了会有一帧
              // 两条「新对话」并排（草稿行还在，真实行已经插进去）。
              get().setActive(info.id);
              /**
               * **乐观插入这一行**，不等 `/api/conversations`：它是唯一权威来源，但一次
               * 往返（NAS 上要重扫全部转录，实测几百毫秒到秒级）期间列表里什么都没有。
               * 草稿行已经撤掉、真实那一行又还没到，用户看到的就是「新对话」原地消失、
               * 过一会儿再冒出一行标题，中间那一帧工作区组还会写「暂无对话」。
               *
               * 标题与「有没有消息」都先按空的算（新对话就是空的），随后那次
               * `refreshConversations` 会整份覆盖成后端那份（标题来自转录首条消息）。
               */
              upsertConversation(info.id, {
                id: info.id,
                cwd: info.cwd || dir,
                title: "",
                created_at: info.created_at ?? new Date().toISOString(),
                last_active: info.last_active ?? new Date().toISOString(),
                messages: 0,
                archived: false,
                live: true,
                state: info.state,
                provider: info.provider,
                model: info.model,
                effort: info.effort,
                mode: info.mode ?? sessionMode,
                permission_mode: info.permission_mode,
              });
              void get().refreshConversations();
              get().connect(info.id);
              return info;
            } catch (e) {
              const code = wantWorktree && attempt < 3 ? worktreeNameErrorCode(e) : null;
              if (!code) throw e;
              const next = await askWorktreeBranch({
                title: tr(get().settings?.locale, "分支名冲突", "Branch name conflict"),
                message: errText(e),
                initial: wtBranch,
                confirmText: tr(get().settings?.locale, "重试", "Retry"),
              });
              if (next === null) return null; // 用户取消：不发消息，留在草稿页。
              wtBranch = next;
            }
          }
        } catch (e) {
          // 起不来就退回草稿态（用户还在那张页上，字也还在），别把他扔到一个空页上
          // 连错误都看不懂。
          set({ error: errText(e) });
          return null;
        } finally {
          runtimeCounters.startingCount = Math.max(0, runtimeCounters.startingCount - 1);
          // 临时选的两档都只属于这一次新建：落地结束就复位，下一张新对话页回到设置里
          // 那两份默认（`newChatPermission` 同理，见 `setPermissionMode`）。
          //
          // 工作树勾选只在**成功落地**后清掉缓存并复位（草稿已消费）；失败或用户
          // 取消改名冲突时保留勾选与已选分支，继续停在这张草稿页上还能直接重试。
          if (runtimeCounters.startingCount === 0) {
            if (created) {
              clearWorktreeDraft(dir);
              set({ starting: false, newChatMode: null, newChatPermission: null, newChatWorktree: null });
            } else {
              set({ starting: false, newChatMode: null, newChatPermission: null });
            }
          }
        }
      })();
      runtimeBoxes.createTask = task;
      try {
        const info = await task;
        return info?.id ?? null;
      } finally {
        if (runtimeBoxes.createTask === task) runtimeBoxes.createTask = null;
      }
    },

    openConversation: async (id, force = false, onHistory) => {
      const seq = ++runtimeCounters.openSeq;
      // 新对话还在创建时先等它落定，避免创建完成后的 setActive 覆盖用户新选的对话。
      if (runtimeBoxes.createTask) await runtimeBoxes.createTask.catch(() => null);
      // **两份列表都要查**：被 `/clear` 取代的旧历史只存在于 `supersededConversations`
      // （历史记录页那一份），而「点开它」正是恢复动作——后端 `Touch` 会把墓碑清掉，
      // 它随后自己回到侧栏。只查 `conversations` 的话这里会报「对话不存在或已被删除」，
      // 于是历史页里那唯一一条找回入口点了没反应。
      const conv =
        get().conversations.find((c) => c.id === id) ??
        get().supersededConversations.find((c) => c.id === id);
      if (!conv) {
        set({ error: "对话不存在或已被删除" });
        return false;
      }
      // 已归档的对话不能进入：它已经从当前视图收起了，打开等于把用户刚收起的那条
      // 又拉回来（还会起一个进程）。判断放在这里而不是各个入口，是因为入口不止两个
      // ——侧栏、历史记录页、定时任务页、断线重试都能走到这条路上。
      if (conv.archived) {
        const locale = get().settings?.locale;
        get().showToast(tr(locale, ARCHIVED_NOTICE_ZH, ARCHIVED_NOTICE_EN));
        return false;
      }

      // 对话可能属于另一个授权工作区：先把「当前工作区」切过去。
      const wsPath = workspaceFor(conv.cwd, get().workspaces);
      if (wsPath && wsPath !== get().currentWorkspace) {
        try {
          const r = await apiFetch<WorkspacesPayload>("/api/workspaces/current", {
            method: "POST",
            body: JSON.stringify({ path: wsPath }),
          });
          // 期间用户已经点了别的对话：旧请求的响应不能把工作区/active 改回去。
          if (seq !== runtimeCounters.openSeq) return false;
          set({
            workspaces: r.workspaces ?? get().workspaces,
            currentWorkspace: r.current ?? wsPath,
            workspaceRoot: r.root ?? get().workspaceRoot,
          });
        } catch (e) {
          if (seq === runtimeCounters.openSeq) set({ error: errText(e) });
          return false;
        }
      }
      if (seq !== runtimeCounters.openSeq) return false;
      get().setActive(id);
      void get().loadQueued(id);
      // 打开 = 一次最近打开（后端 `touch` 只刷新 `last_active`，即「默认恢复哪一条」）。
      // **它不推进侧栏那一行的时间**：那条时间由 `last_message_at` 决定，只有用户真的
      // 发了消息才动。所以打开一条三个月前的对话，它仍然显示「3 个月前」、也仍然留在
      // 原来的位置，不会被顶到列表最前。
      //
      // 空的新对话等首条消息再落元数据，避免重启后出现「有列表项但没有转录、
      // --resume 必然失败」的幽灵对话。判「本机有内容」同样只看对话内容：一条
      // error / system 提示不是谁说过话，按它 touch 等于给空对话补一条元数据
      // （AGENTS 4.4 的幽灵条目）。
      if (conv.messages > 0 || conv.title || contentItemCount(get().items[id]) > 0) {
        /**
         * 只有「墓碑」需要回列表：后端 `Touch` 会清掉 `superseded_by`，这条被 `/clear`
         * 取代的旧历史要重新出现在侧栏里，所以得重拉一次。
         *
         * 其余情况一次 `touch` 只改 `last_active`，而那份时间**前端不显示、也不参与
         * 排序**（侧栏那一行的时间与顺序走 `lib/conversations.conversationTime()`）。
         * 无条件刷新换不到界面上任何变化，代价却是每次打开对话都多打一次
         * `/api/conversations`——后端那条要扫一遍转录目录、逐份 stat；冷启动时它紧跟在
         * 首屏那次列表请求后面，等于把同一份列表取两遍。
         */
        const wasSuperseded = Boolean(conv.superseded_by);
        void apiFetch("/api/conversations", { method: "PATCH", body: JSON.stringify({ id, touch: true }) })
          .then(() => {
            if (wasSuperseded) get().refreshConversations();
          })
          .catch(() => undefined);
      }

      // 「历史已经铺好」只报一次：本地已有 items、转录落定、转录读不到（新对话 / 404）
      // 都算这个时刻——调用方（历史记录页）据此收起自己，剩下的最多是进程还没握手。
      let historyNotified = false;
      const notifyHistory = () => {
        if (historyNotified) return;
        historyNotified = true;
        onHistory?.();
      };

      const loadTranscript = async () => {
        try {
          // **只认「这次页面生命周期里回放过没有」**，不要看 items 是否为空：
          // 用户点开一条别的设备正在跑的对话时，WS 先落几条实时帧就足以让 items 非空，
          // 按它跳过回放等于把更早的历史（包括那一轮的用户消息）永久丢掉——界面上
          // 只剩进入之后的内容，标题也退回「新对话」。
          // 「已经回放过」还要 items 还在：测试或外部清空 items 之后必须能重新回放。
          if (hydrated.has(id) && (get().items[id] ?? []).length > 0) return;
          // 也不用元数据预判「有没有转录」：本机的对话列表可能比磁盘旧（另一台设备
          // 刚发的消息、还没刷新到的 `messages`/`title`），那样会把整份历史跳过去。
          // 真没有转录时后端回 404，一次请求的代价远小于丢一段对话。
          try {
            // **分页**：后端只回尾部几轮（`DEFAULT_PAGE_TURNS`），更早的按需再要。
            // 不带参数就是「最近几轮 + 整份轮清单」——首屏要的就是这个。
            const tr = await apiFetch<TranscriptPayload>(`/api/history/transcript?id=${encodeURIComponent(id)}`);
            if ((get().items[id] ?? []).length > 0 && hydrated.has(id)) return;
            const next = itemsFromTranscript(tr, runningNow(get(), id));
            const snap = tr.usage ?? conv.usage;
            // 分页游标与轮清单：**即使这一页为空也要记**（空对话的 more 是 false，
            // 记下来才能立刻知道「没有更早的了」，不必等用户点一次才发现）。
            const page: HistoryPage = {
              before: tr.first_row ?? 0,
              more: Boolean(tr.more_before),
              turns: tr.turns ?? [],
              loading: false,
            };
            if (next.length > 0) {
              set((s) => ({
                // 已经由实时帧落地的那几条也并进来：转录为主，本地更晚的条目接在后面。
                items: { ...s.items, [id]: mergeReplayed(next, s.items[id] ?? []) },
                historyPages: { ...s.historyPages, [id]: page },
                ...(snap ? { usage: { ...s.usage, [id]: newerUsage(s.usage[id], snap)! } } : {}),
              }));
              hydrated.set(id, Date.now());
            } else {
              // 转录为空（刚建的对话还没有内容）时不记 `hydrated`：下一次进入再试一次。
              // 但分页状态要记——它带着整份轮清单，界面靠它判断「有没有更早的」。
              set((s) => ({ historyPages: { ...s.historyPages, [id]: page } }));
            }
          } catch {
            // 新对话还没有转录；实时 WS 会补上后续消息。不记 `hydrated`——下次打开
            // 转录已经存在（另一台设备发过消息），那时必须回放。
          }
        } finally {
          notifyHistory();
        }
        /**
         * **回放之后再补一次子代理状态**（不管转录读没读到）。
         *
         * 运行中的子代理在主转录里**还没有 `tool_result`**，所以回放出来的 Agent 卡片
         * 上没有 `subagent`——而页头的「子智能体 N」、卡片上的「查看对话」「停止」、
         * 累计用量全都读它。不补的话，重进前端之后这几块一起消失，直到子代理吐出
         * 下一帧才突然出现，而且累计用量从 0 重新算（用户截图报过）。
         *
         * 放在 `finally` 里是因为「转录为空」也可能有子代理在跑（首条消息刚派出去）；
         * 后端那条接口只扫 `subagents/`，代价很小。
         */
        void refreshSubagentUsage(id);
      };

      if (!force && clients.get(id)?.ready) {
        await loadTranscript();
        get().connect(id);
        return true;
      }

      // 上一次打开曾因「目录未授权」失败：这次先撤掉那条结论，真失败了会重新写回。
      // 不撤的话，用户在别处（设置 → 目录 / 添加授权目录）把目录加回来之后，
      // 横幅会一直挂在这条对话上，而进程其实早就能起来了。
      if (get().blocked[id]) {
        set((s) => {
          const next = { ...s.blocked };
          delete next[id];
          return { blocked: next };
        });
      }

      const pending = resumePromises.get(id);
      if (pending) {
        // 同一条对话正在回放：历史由那次负责。这里只等**转录落定**就回调。
        const history = historyPromises.get(id);
        if (history) await history.catch(() => undefined);
        notifyHistory();
        const ok = await pending;
        // 并发打开同一条时，第一次的 seq 可能已被第二次顶掉而跳过 setActive/connect；
        // 由最后一次意图在这里补上（否则 activeId 有值却没有 WS）。
        if (ok && seq === runtimeCounters.openSeq) {
          get().setActive(id);
          let live = get().conversations.find((c) => c.id === id)?.live || get().sessions.some((s) => s.id === id);
          if (!live) live = await sessionLiveOnServer(id);
          if (seq === runtimeCounters.openSeq && live) get().connect(id);
        }
        return ok;
      }
      /**
       * 要不要摆出 `settling`（历史回放中，先别下结论）。
       *
       * 豁免条件对齐 DSH 的 `summaryBlank === true`：对话列表**已经**证明这条是空对话
       * （`messages === 0` 且没有标题、本机也没有消息流）时，它只可能落在新对话页上，
       * 压住不回放只会让整列白等一次往返——那正是「启动时自动选中」的闪烁。
       */
      const proveBlank = isNewChat(conv, contentItemCount(get().items[id]));
      const promise = (async () => {
        // **不点亮 `starting`**：它表示「claude 进程在起」，而这条路径不 spawn。
        // 挂上它的话，进入一条已停止的对话会先闪一句「正在启动 Claude…」（输入框与
        // 「新对话」按钮还会跟着禁用），而进程其实要等用户发消息才起。
        // 回放中那一档由 `replayingHistory` 表达（只压布局），见下面的 set。
        set((s) => ({
          error: null,
          ...(proveBlank ? {} : { replayingHistory: { ...s.replayingHistory, [id]: true } }),
        }));
        try {
          // **只回放历史，不起进程**：打开一条对话是「看」，不是「跑」。
          //
          // 以前这里会 `POST /api/session {resume}` 把 claude 拉起来，代价是每点开一条
          // 历史对话就 spawn 一个约 176MB 的常驻进程（切十次对话就是十个，都占着常驻
          // 槽位），而用户可能只是想翻一眼三个月前那段对话。进程现在只在**发消息**时
          // 起（`sendPrompt` → `startSession`），或用户显式点「重开」。
          //
          // 唯一需要接 WS 的情形是**进程已经在跑**（别的设备刚起过、本机还没关过）：
          // 那时接上去才能看到这一轮的实时流，否则界面只有磁盘上的历史。
          const transcript = loadTranscript();
          historyPromises.set(id, transcript);
          // 超时兜底：半开 TCP / NAS 休眠挂起 fetch 时，20s 后强制结束本次回放并撤回 settling 标记。
          await withTimeout(transcript, 20_000, "加载对话历史");
          /**
           * 这条对话现在有没有进程。
           *
           * 三个来源依次退让，**都不能只看 `sessions`**：
           *   ① `conv.live`：对话列表里那一份，后端每次现算（`Manager.List()`），
           *      而且「别处起进程」会由 `conversation.state` 推送即时写到它上面。
           *      这是最便宜、也最不容易过期的一份。
           *   ② 本地 `sessions` 快照：只有发消息 / 重启 / 刚连上过才会更新，
           *      机器人与自动化任务起进程时**不会**动它。
           *   ③ 问一次后端：`conv.live` 也可能过期（推送丢过、本机列表是旧的）。
           *
           * 漏掉 ①③ 的后果（用户报的）：IM 机器人或**别的设备**在没人看着的时候
           * 起了进程，本机按旧 `sessions` 判成「没进程」，于是**一条 WS 都不连**——
           * 之后模型吐的正文、`result`、`prompt.echo` 全部收不到，界面上只剩一个
           * 自己走字的计时器，要刷新整页才看见。
           */
          let live = conv.live || get().sessions.some((s) => s.id === id);
          if (!live) live = await sessionLiveOnServer(id);
          // 只有这仍是用户最后一次意图时才改 activeId / 建连接：用户可能已经点了别的
          // 对话、新建了一条、或者把这条归档了。
          if (seq === runtimeCounters.openSeq) {
            get().setActive(id);
            if (live) get().connect(id);
          }
          return true;
        } catch (e) {
          // 转录读不到（磁盘故障 / 权限）不等于对话没了：报出来，但界面仍停在
          // 这条对话上（activeId 已经设过），用户可以点「添加为工作区」之类补救。
          if (seq === runtimeCounters.openSeq) set({ error: errText(e) });
          return false;
        } finally {
          resumePromises.delete(id);
          historyPromises.delete(id);
          // 只撤回放标记，不碰 `starting`（这次没点亮它；碰了会把别处正在起的那次关掉）。
          set((s) => {
            const next = { ...s.replayingHistory };
            delete next[id];
            return { replayingHistory: next };
          });
        }
      })();
      resumePromises.set(id, promise);
      return promise;
    },

    loadOlderPage: async (id) => {
      /**
       * 往前再要一页（分页的「加载更早」）。
       *
       * 三个必须处理的点：
       *   ① **游标来自 store，不来自 dom**：`historyPages[id].before` 是已加载部分的
       *      左边界。用错（比如拿 `items[0].row`）就会重复拉同一段，表现是「点了
       *      半天，内容原地踏步」。
       *   ② **追加而不是替换**：新页接在 `items[id]` 前面，`seq` 要重排（见
       *      `prependOlderPage`）——两套从 0 起的编号混在一起会让刻度条指错轮。
       *   ③ **去重按 `row`**：交界处那一轮可能被分到两页（后端按轮切，但插话 /
       *      attachment 之类的零散行可能落在边界两侧），按行号去重最直接。
       *
       * 失败不弹红条：这是「往上翻」的附带动作，用户还可以重试；错误留在 console
       * 就够，横幅会打断阅读（与滚动加载一贯的做法一致）。
       */
      const page = get().historyPages[id];
      if (!page || page.loading) return 0;
      // `before === 0` 表示已经到文件头。不挡的话每次点都会把整个文件重扫一遍、
      // 回一份和现在一样的页。
      if (page.before === 0 || !page.more) return 0;

      set((s) => ({ historyPages: { ...s.historyPages, [id]: { ...page, loading: true } } }));
      try {
        const tr = await apiFetch<TranscriptPayload>(
          `/api/history/transcript?id=${encodeURIComponent(id)}&before=${page.before}`,
        );
        const older = itemsFromTranscript(tr);
        const olderSeqs = new Set(tr.rows ?? []);
        set((s) => {
          const existing = s.items[id] ?? [];
          // 交界处去重：新页里那些行号已经在本地的条目不要重复插进来。`row` 是物理
          // 行号（`itemsFromTranscript` 逐行写上的），比按内容比可靠。
          const deduped = existing.filter((it) => it.row === undefined || !olderSeqs.has(it.row));
          const nextPage: HistoryPage = {
            before: tr.first_row ?? 0,
            more: Boolean(tr.more_before),
            // 轮清单永远是整份的，这里直接覆盖（后端每页都回全量）。
            turns: tr.turns ?? page.turns,
            loading: false,
          };
          // 一页都没拉到（后端说没有更早的了）：把游标归零，免得下次再点同一个请求。
          if (older.length === 0) nextPage.before = 0;
          return {
            items: { ...s.items, [id]: prependOlderPage(older, deduped) },
            historyPages: { ...s.historyPages, [id]: nextPage },
          };
        });
        return older.length;
      } catch {
        set((s) => ({ historyPages: { ...s.historyPages, [id]: { ...page, loading: false } } }));
        return 0;
      }
    },

    startSession: async (id, mode, permissionMode) => {
      /**
       * 按对话 id 把进程拉起来（**发送消息时**才走到这里）。
       *
       * 与 `openConversation` 的分工：那边只管历史（磁盘上的 jsonl），这边才 spawn。
       * 两条理由：① 打开历史不该占常驻槽位（见 `openConversation` 的注释）；
       * ② 起进程要定下五个启动参数（cwd / 模型 / 提供商 / 推理档位 / 权限档位 / 模式），
       *    用户可能只是在翻旧对话，没理由为它做这些决定。
       *
       * 幂等：进程已经在跑就直接接上 WS 返回 true——`openConversation` 之后紧接着发送
       * 是常态，那条路径不该再发一次 `POST /api/session`。
       */
      const conv =
        get().conversations.find((c) => c.id === id) ?? get().supersededConversations.find((c) => c.id === id);
      if (!conv) {
        set({ error: "对话不存在或已被删除" });
        return false;
      }
      // 进程已经在跑（`sessions` 是后端的存活会话列表）：直接接上，不重复 spawn。
      if (get().sessions.some((s) => s.id === id)) {
        if (!clients.get(id)) get().connect(id);
        return true;
      }
      // 同一条对话正在起：等那次的结果，别起第二个进程。
      //
      // **查 `spawnPromises` 而不是 `resumePromises`**：后者装的是「历史正在读」，
      // 拿到 true 只说明转录铺好了、进程一个都没起。混用的话，「点开一条对话、
      // 趁转录还在读就发消息」会静默不发（随后 `waitForOpen` 超时报「连接尚未就绪」）。
      const pending = spawnPromises.get(id);
      if (pending) return pending;
      // 起之前先撤掉旧的「目录未授权」结论：真起不来会重新写回。
      if (get().blocked[id]) {
        set((s) => {
          const next = { ...s.blocked };
          delete next[id];
          return { blocked: next };
        });
      }
      const promise = (async () => {
        runtimeCounters.startingCount += 1;
        set({ starting: true, error: null });
        try {
          /**
           * 权限档位同样只在**空对话**时带（与 `mode` 同一条规矩）：有记录的对话后端
           * 一律按记录起，带了也不会生效。空壳（新建后还没发过消息、按约定不落
           * 元数据）在列表里看着是有 id 的，所以判据用 `isNewChat` 而不是「有没有 id」。
           */
          const draftPermission = isNewChat(conv, contentItemCount(get().items[id]))
            ? permissionMode || get().newChatPermission || ""
            : "";
          const info = await apiFetch<SessionInfo>("/api/session", {
            method: "POST",
            // 带上这条对话的模式：后端以 conversations.json 里记的为准，**没有记录时**
            // （还没发过消息的空对话——它按约定不落元数据）才用这里这个。
            body: JSON.stringify({
              cwd: conv.cwd,
              resume: id,
              mode: mode ?? conv.mode,
              ...(draftPermission ? { permission_mode: draftPermission } : {}),
            }),
          });
          await Promise.all([get().refreshSessions(), get().refreshConversations()]);
          // 用户可能已经切走：仍然接上（发送方还在等这条连接），但不去抢 activeId。
          get().connect(info.id);
          return true;
        } catch (e) {
          const reason = errText(e);
          // 「目录未授权」要摆成对话区里那条带入口的横幅，**不是**一条转瞬即逝的
          // 全局错误条：它不会自己好，用户必须把目录加进工作区，而那条横幅上就有
          // 按钮。其余原因（claude 未安装 / 409）照旧走错误条。
          if (reason.includes(UNAUTHORIZED_CWD_MARKER)) {
            set((s) => ({
              blocked: {
                ...s.blocked,
                [id]: {
                  cwd: conv.cwd,
                  text: tr(get().settings?.locale, UNAUTHORIZED_CWD_NOTICE_ZH, UNAUTHORIZED_CWD_NOTICE_EN),
                },
              },
            }));
          } else {
            set({ error: reason });
          }
          return false;
        } finally {
          spawnPromises.delete(id);
          runtimeCounters.startingCount = Math.max(0, runtimeCounters.startingCount - 1);
          if (runtimeCounters.startingCount === 0) set({ starting: false });
        }
      })();
      spawnPromises.set(id, promise);
      return promise;
    },

    restartSession: async (id, mode) => {
      // 同一 id 只跑一份：切提供商与切档位都会走到这里，连点两次模型菜单时
      // 两次 DELETE + POST 会互相把对方刚起的进程关掉。
      const running = restartPromises.get(id);
      if (running) return running;
      const task = (async (): Promise<boolean> => {
        const sess = get().sessions.find((s) => s.id === id);
        const conv = get().conversations.find((c) => c.id === id);
        const cwd = sess?.cwd || conv?.cwd;
        if (!cwd) return false;
        /**
         * 权限档位：**空对话（还没落元数据）也要重开成用户刚选的那一档**。
         *
         * 已有记录时不用带——后端 `handleCreateSession` 里记录优先于请求，带了也没用。
         * 但草稿态空对话按约定不落元数据（AGENTS 4.4），后端那边只有 `req.PermissionMode`
         * 这一条路，漏了就是「界面上切到仅查看、重开之后进程仍是工作区内修改」
         * （沙箱配置是启动参数，这一下没带上就整段失效）。
         *
         * 判据用 `isNewChat`（与居中布局、侧栏 blank 行同一套）：空壳在列表里是有的
         * （后端把 live 会话也列出来），不能只看 `conv` 在不在。
         */
        const blank = isNewChat(conv, contentItemCount(get().items[id]));
        const draftPermission = blank ? get().newChatPermission || "" : "";
        // 先断开自己的 WS：重开前旧进程会广播 closed，收下它等于把界面标成已结束。
        // 同时把连接标成 connecting：重开期间发送按钮必须禁用，否则消息会写进旧管道。
        //
        // 主动断开之后 **不会** 再收到那条 `closed`（见 applyEvent 的 closed 分支），
        // 所以这里要自己把「进程没了」的收尾做掉：悬着的流式光标、挂起审批、本回合用量、
        // 本地「正在压缩 / hook 在跑」的状态。少了这一步，切提供商 / 主动重启时正在跑的
        // 那一轮会留下一个永远在闪的光标，审批卡片也会一直挂到下次快照。
        get().disconnect(id);
        const cur = get().items[id];
        dropAskDrafts(get().perms[id]);
        // 沉默计时与「本地在干什么」一起清掉：新进程还没出声，留着上一轮的旧时刻会让
        // 计时行一上来就报「上游 Ns 没有响应」（沉默取「本轮起点」与「最后有声」的更晚者）。
        forgetSilence(id);
        set((s) => ({
          ...(cur ? { items: { ...s.items, [id]: settleStreaming(cur) } } : {}),
          perms: { ...s.perms, [id]: [] },
          conns: { ...s.conns, [id]: { state: "connecting" } },
          states: { ...s.states, [id]: "starting" },
        }));
        // DELETE 的「会话不存在」不是错误：进程可能已经被空闲回收 / 别的设备关掉了，
        // 那时我们要做的仍然是把它按同一 id 拉起来。只有真的失败才中止。
        try {
          await apiFetch(`/api/session?id=${encodeURIComponent(id)}`, { method: "DELETE" });
        } catch {
          /* 进程已经不在了：继续重开 */
        }
        try {
          // **同一个 id** 重新拉起：有转录走 `--resume`；还没发过消息的空对话没有转录，
          // 后端会改用 `StartFresh` 用同一个 UUID `--session-id` 新建（见根 AGENTS 4.4）。
          // 不要在这里换成新 id：那会凭空多出一条「新对话」，用户正在看的这条却被丢下。
          const info = await apiFetch<SessionInfo>("/api/session", {
            method: "POST",
            // 带上这条对话的模式：切换提供商 / 推理强度要重开进程，重开之后必须还是
            // 原来那一档（否则一次切档就把极简对话换成了标准，模型突然能调 MCP）。
            //
            // `mode` 参数只给「新对话页换档」用（那条空对话还没有转录，用户刚在胶囊上
            // 选了另一档，重开就该按新的来）。普通重启不传，沿用 `conv.mode`。
            //
            // `permission_mode` 只给空对话带（见上面 `draftPermission` 那段）：有记录的
            // 对话后端一律按记录起，带了也不会生效。
            body: JSON.stringify({
              cwd,
              resume: id,
              mode: mode ?? conv?.mode,
              ...(draftPermission ? { permission_mode: draftPermission } : {}),
            }),
          });
          await Promise.all([get().refreshSessions(), get().refreshConversations()]);
          get().connect(info.id);
          return true;
        } catch (e) {
          // 起不来就把界面从「正在启动」放下来，否则输入框会一直禁用、连接横幅一直转：
          // 那个状态只由新的 connect 收掉，而这次根本没连上。
          set((s) => ({
            error: errText(e),
            states: { ...s.states, [id]: "closed" },
            conns: { ...s.conns, [id]: { state: "closed" } },
          }));
          return false;
        }
      })();
      restartPromises.set(id, task);
      try {
        return await task;
      } finally {
        if (restartPromises.get(id) === task) restartPromises.delete(id);
      }
    },

    closeSession: async (id) => {
      try {
        await apiFetch(`/api/session?id=${encodeURIComponent(id)}`, { method: "DELETE" });
      } catch (e) {
        // 「会话不存在」（404）不是失败：结束一个已经不在跑的进程，结果就是它不在跑。
        // 这条路径有两个常客——空闲回收 / 别的设备已经关掉，以及**从来没起过进程**的
        // 空壳（`reclaim` 会挨个点名）。以前一律报红条，于是点一次「新对话」就弹一条
        // `manager: 会话 … 不存在`，而那条空壳下次还会被算进 stale，反复报。
        // `restartSession` 早就按同一口径处理（见那里 DELETE 那段的注释）。
        if (httpStatusOf(e) !== 404) set({ error: errText(e) });
      }
      get().disconnect(id);
      // 进程已经结束：审批、状态、用量快照都作废；消息历史保留（下次打开会重新回放）。
      dropAskDrafts(get().perms[id]);
      set((s) => ({
        perms: { ...s.perms, [id]: [] },
        states: { ...s.states, [id]: "closed" },
        conns: { ...s.conns, [id]: { state: "closed" } },
      }));
      await Promise.all([get().refreshSessions(), get().refreshConversations()]);
    },

    // 切档位之后让它在**当前**会话生效：claude 的控制协议里没有 set_effort，
    // `--effort` 只在进程启动时固定，所以按同一 id 关掉进程再 --resume 拉起来
    // （上下文在转录里，对话 id 不变）。
    //
    // **不延迟到「这一轮结束」**：档位是全局设置，而延迟重开是逐会话的状态——两者
    // 一叠加，别的对话也会挂上一条「将在重开会话后生效」的提示（曾经就是这个症状）。
    // 是否打断正在进行的一轮由界面在调用前二次确认（ChatPane 的 onSelectEffort）。
    applyEffortChange: async (id, effort) => {
      const sess = get().sessions.find((s) => s.id === id);
      if (!sess) return;
      const state = get().states[id] ?? sess.state;
      if (effortApply(state, sess.effort, effort) === "none") return;
      await get().restartSession(id);
    },

    connect: (id) => {
      const existing = clients.get(id);
      if (existing) {
        // 只有彻底停掉（failed/closed）的旧客户端才替换；connecting/reconnecting/open
        // 都交给它自己（重连会恢复）。不替换 closed 的话显式 disconnect 后再 connect
        // 会被这里的早退挡住。
        if (existing.status !== "failed" && existing.status !== "closed") return;
        existing.close();
        clients.delete(id);
      }
      set((s) => ({ conns: { ...s.conns, [id]: { state: "connecting" } } }));
      const client = new ClaudeClient(id, token(), {
        onEvent: (ev) => get().applyEvent(id, ev),
        onStatus: (status, detail) => {
          set((s) => ({ conns: { ...s.conns, [id]: { state: status, ...detail } } }));
          if (status === "open") {
            // 重连后服务端可能已经重启并换了会话 id：核对一次。
            //
            // 断线期间漏掉的事件不在这里补：要等 session.snapshot 给出「会话对象身份 +
            // 当前序号」之后才知道能不能补（见 applyEvent 的 session.snapshot 分支）。
            // 提前按本地水位发 sync 会有两个问题：新页面第一次连上时水位是空的，
            // 补回来的事件会和刚回放的转录叠成两份。
            //
            // **核对走 `reconcileLive`**（以前是「刷新列表 → 不在就 `recoverSession`」）：
            // 那条路径在「会话还在、只是这一轮已经结束」时什么都不做，于是本地停在
            // `busy` 的那份状态没人收——锁屏期间在别的设备上跑完／被归档／被删除之后，
            // 计时器会一直走下去。现在它一次对齐整份会话列表，并把陈旧的 running 状态
            // 一起收口（见 `reconcileLiveStates`）。
            void reconcileLive(get);
          }
          // 断线重连本身不再「用尽即放弃」（`SESSION_RETRY` 是无限、退避顶到 10 秒），
          // 所以这里没有 `failed` 收事的分支。连不上也不该在这里重起进程——那只说明
          // 这条 WS 没握手成，进程还在不在由 `reconcileLive` 用 HTTP 回答。
          // 早先这里会 `--resume` 把进程拉起来，等于「看一眼旧对话就在后台 spawn 一个」。
        },
      });
      clients.set(id, client);
      client.connect();
    },

    disconnect: (id) => {
      clients.get(id)?.close();
      clients.delete(id);
    },

    setActive: (id) => {
      set((s) => {
        if (!id || !s.doneIds[id]) return { activeId: id };
        const next = { ...s.doneIds };
        delete next[id];
        return { activeId: id, doneIds: next };
      });
      writeActiveId(id);
      // 两个标记互斥：站在一条真实对话上就不能再是「新对话页」。
      writeDraftNewChat(false);
      if (id) set({ newChatDraft: false });
    },

    /**
     * 回到「还没开始的新对话页」：`activeId` 置空 + 记住这个意图（刷新后还停在这儿）。
     *
     * 不要直接 `setActive(null)` 代替它：那样刷新一次就会被 `bootstrap` 的
     * 「打开最近一条」接走（见 `DRAFT_NEW_KEY` 的注释）。
     */
    openNewChatDraft: () => {
      // `newChatDraft` 是给侧栏看的（它据此插一条虚拟的「新对话」行）；localStorage 那份
      // 是给刷新之后看的。两者必须在同一处写，否则「刷新前有那行、刷新后没有」。
      //
      // `newChatPermission` 一起清掉：上一次在新对话页上临时选的权限档位不该跟到
      // 这张新的上来（它只属于那一次新建，与 `newChatMode` 同一条规矩）。
      //
      // 工作树勾选相反：它是按工作区缓存的草稿态（`lib/worktreeDraft`），从别的对话
      // 或工作区草稿切回来、刷新页面都要恢复，不能被「回到新对话页」清掉。
      set({
        activeId: null,
        newChatDraft: true,
        newChatPermission: null,
        newChatMode: null,
        newChatWorktree: readWorktreeDraft(get().currentWorkspace),
      });
      writeActiveId(null);
      writeDraftNewChat(true);
    },

  };
}
