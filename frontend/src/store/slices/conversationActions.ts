// 对话列表行级操作：重命名、置顶、分叉、归档、续期、删除与「在别处被归档/删除」收口。
import type { AppState, StoreSet } from "../appTypes";

import { dropArchiveQueue } from "../sessionMisc";
import { listSeqBox, runtimeCounters, selfMutating } from "../sessionRuntime";
import { purgeSession } from "../sessionSync";

import { askConfirm } from "../../components/common/SystemDialogs";
import { ARCHIVED_ELSEWHERE_EN, ARCHIVED_ELSEWHERE_ZH, type ArchiveBlocker, DELETED_ELSEWHERE_EN, DELETED_ELSEWHERE_ZH, archiveBlockersOf, archiveWarning, belongs, conversationTime, localArchiveBlockers, timeValue, workspaceFor } from "../../lib/conversations";
import { dropDraftAttachmentsOnServer } from "../../lib/draftAttachmentStore";
import { dropDraftAttachments } from "../../lib/draftAttachments";
import { dropDraft } from "../../lib/drafts";
import { errText } from "../../lib/errors";
import { tr } from "../../lib/i18n";
import { dropRightTabsScope } from "../../lib/rightTabs";
import { apiFetch } from "../../lib/runtime";
import { dropTimelineEntry } from "../useTimelineStore";

export function createConversationActions(set: StoreSet, get: () => AppState): Pick<AppState, "renameConversation" | "pinConversation" | "forkConversation" | "archiveConversation" | "extendConversation" | "deleteConversation" | "deleteConversations" | "handleActiveFate"> {
  return {
    renameConversation: async (id, title) => {
      try {
        await apiFetch("/api/conversations", {
          method: "PATCH",
          body: JSON.stringify({ id, title }),
        });
        await get().refreshConversations();
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      }
    },

    /** 置顶/取消置顶：纯列表偏好，不动进程、不动归档状态。 */
    pinConversation: async (id, pinned) => {
      try {
        await apiFetch("/api/conversations", {
          method: "PATCH",
          body: JSON.stringify({ id, pinned }),
        });
        await get().refreshConversations();
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      }
    },

    /**
     * 分叉会话（对齐 DSH）：后端把原转录复制成新 id 的一份（**起进程之前**，
     * 见 `manager.ForkWithModel`），新 id 由后端生成并落元数据，回来后直接打开新对话。
     *
     * `atSeq > 0` 表示「从某条回答处分叉」：只复制到那一行为止（转录行号，见
     * `Item.row`）。省略或 0 = 复制整份（侧栏菜单）。
     *
     * 新会话要「继承」的是上下文，不是权限：fork 是独立进程，会话级授权要重新审批。
     */
    forkConversation: async (id, title, atSeq) => {
      try {
        const res = await apiFetch<{ id?: string }>("/api/conversations/fork", {
          method: "POST",
          body: JSON.stringify(atSeq && atSeq > 0 ? { id, title, at_seq: atSeq } : { id, title }),
        });
        await get().refreshConversations();
        // 没有新 id 等于分叉没成（正常情况下后端一定给）：别让调用方以为开了一条新对话。
        if (!res?.id) {
          set({ error: "分叉失败：后端没有返回新会话 id" });
          return false;
        }
        // 用 openConversation 的结果：它可能因为 cwd 未授权 / 会话起不来而失败，
        // 那时它自己已经写了 error，这里再返回 true 就和界面不一致了。
        return await get().openConversation(res.id);
      } catch (e) {
        set({ error: errText(e) });
        return false;
      }
    },

    archiveConversation: async (id, archived, force = false) => {
      /**
       * 乐观更新那一半：先就地改这一行、归档当前对话时立刻回「新对话」页。
       *
       * **不碰连接与队列**：那两件事只在请求真的成功之后才做（见 `finalize`）——
       * 请求被 409 挡回来或者网络失败时，队列里那几条还得留着。
       */
      const optimistic = (wasActive: boolean) => {
        // 作废在途的列表刷新：归档请求发出前发出、之后才回来的那一份会把
        // `archived:false` 又写回来（「隐藏已归档」下那一行重新冒出来）。
        listSeqBox.conversations += 1;
        set((s) => ({
          // 归档时后端会顺手结束进程：`live` 一起改掉，否则「显示已归档」的行仍按
          // conversationStatus 画「进行中」绿点，一直到后台那次刷新回来。
          conversations: s.conversations.map((c) => (c.id === id ? { ...c, archived, ...(archived ? { live: false } : {}) } : c)),
        }));
        // 归档当前对话后回「新对话」页，不替用户挑下一条打开：那个「下一条」是按最近活跃
        // 猜的，用户归档完想停下时却会被拉进另一个对话、又起一个 claude 进程。
        // 同时作废在途的 open：慢 `--resume` 回来时会把这条刚归档的对话又设成 active
        // 并 `connect` 上去，等于把用户刚收起的对话重新拉起来。
        if (archived && wasActive) {
          runtimeCounters.openSeq += 1;
          get().openNewChatDraft();
        }
      };
      /**
       * 请求成功之后的收尾：断连接、丢掉待发送队列、后台重建列表。
       *
       * 两个成功分支共用（确认之后重发、静默归档），各写一遍必然漂移。
       */
      const finalize = () => {
        // 归档时后端顺手结束了进程，本机这条连接跟着断。
        get().disconnect(id);
        if (archived) dropArchiveQueue(id);
        // 列表重建（live/state、最近活跃）放到后台：它只是对齐状态，不挡这一刻的交互。
        void get().refreshConversations();
      };
      /**
       * 问一句「这条对话还有活在跑，确认停止并归档吗」。
       *
       * 归档在这里等价于杀进程：这一轮（含工具、子代理、后台命令）作废，而且
       * **不会自动继续**。文案由 `archiveWarning` 从活动清单生成，来源有两个（本机状态、
       * 后端 409），形状相同所以只有一份。
       */
      const confirmStop = async (activity: ArchiveBlocker[]): Promise<boolean> => {
        const locale = get().settings?.locale;
        return askConfirm({
          title: tr(locale, "停止并归档这条对话？", "Stop and archive this conversation?"),
          message: archiveWarning(activity, locale),
          danger: true,
          confirmText: tr(locale, "停止并归档", "Stop and archive"),
        });
      };
      // **本机先判**：归档一条还有活在跑的对话要先问一句。判据本机就有时当场问，
      // 不必先发一次注定被拒的请求（后端要 `Manager.Close` 等进程退出，往返不便宜）。
      // 判不出来（别人的设备上在跑、状态还没同步过来）照常发，由后端的 409 兜底。
      if (archived && !force) {
        const local = localArchiveBlockers({
          state: get().states[id],
          pending: get().perms[id]?.length,
          tasks: get().liveTasks[id],
        });
        if (local.length > 0) {
          if (!(await confirmStop(local))) return false;
          force = true;
        }
      }
      // **乐观更新**：先把这一行改掉（「隐藏已归档」的筛选、行上的归档态跟着立刻变），
      // 请求发出去之后不等回包——回包后面那次 `refreshConversations()` 会把
      // `~/.claude/projects` 下每一份转录重扫一遍（NAS 上可到秒级），等它等于让一次
      // 勾选动作卡住一屏。失败再把这一行改回来。
      const target = get().conversations.find((c) => c.id === id);
      const wasArchived = target?.archived ?? !archived;
      const wasLive = target?.live ?? false;
      const wasActive = get().activeId === id;
      optimistic(wasActive);
      selfMutating.add(id);
      try {
        await apiFetch("/api/conversations", {
          method: "PATCH",
          body: JSON.stringify({ id, archived, ...(force ? { force: true } : {}) }),
        });
        finalize();
        return true;
      } catch (e) {
        // **409 兜底**：本机判不出来（挂在别的设备上的那一轮、刚同步过来的后台任务）
        // 时后端会把请求挡回来，并附上它看到的活动清单。这时先回滚刚才那次乐观更新，
        // 把清单问给用户；确认之后带 force 重发。
        const activity = archived && !force ? archiveBlockersOf(e) : null;
        listSeqBox.conversations += 1; // 回滚同样要压住在途的那份列表
        set((s) => ({
          conversations: s.conversations.map((c) => (c.id === id ? { ...c, archived: wasArchived, live: wasLive } : c)),
        }));
        if (activity) {
          if (!(await confirmStop(activity))) {
            // 用户选了取消：这一行已经回滚，不该再留在「新对话」页上。
            if (archived && wasActive && get().activeId === null) get().setActive(id);
            return false;
          }
          return get().archiveConversation(id, archived, true);
        }
        // 归档失败时把用户放回原来那条对话（只在没人抢先切走时）：让他停在一个
        // 空的「新对话」页上、原来那段对话不见了，比报个错更让人困惑。
        if (archived && wasActive && get().activeId === null) get().setActive(id);
        set({ error: errText(e) });
        return false;
      } finally {
        selfMutating.delete(id);
      }
    },

    extendConversation: async (id) => {
      try {
        await apiFetch("/api/conversations", {
          method: "PATCH",
          body: JSON.stringify({ id, extend: true }),
        });
        // 列表整份重拉：倒计时是从**后端下发的 `file_mod_time`** 算的，本地没有别的
        // 途径知道新的 mtime。不发乐观更新是因为它本来就没有「先改一行」的余地——
        // 唯一会变的就是那个时间戳。
        await get().refreshConversations();
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      }
    },

    deleteConversation: async (id, opts) => {
      const conv = get().conversations.find((c) => c.id === id);
      selfMutating.add(id);
      try {
        await apiFetch(`/api/conversations?id=${encodeURIComponent(id)}`, { method: "DELETE" });
        get().disconnect(id);
        // 对话没了，草稿也别留在 localStorage 里（它按会话 id 存）。
        dropDraft(id);
        // 右侧栏那份标签（连同里面挂着的终端）也按会话 id 记：对话都没了，
        // 留着它只会让一个 shell 在后台跑到页面关闭。
        dropRightTabsScope(id);
        // 时间线视图缓存也按会话 id 分桶，对话没了就一起清。
        dropTimelineEntry(id);
        // 附件清单同理；服务端的字节也要释放引用（没有别的草稿引用它时后端就地删掉，
        // 不然一份截图会一直躺在附件目录里——不自动清理之后它再没人来收）。
        dropDraftAttachments(id);
        void dropDraftAttachmentsOnServer(id);
        set((s) => {
          const buckets = {
            items: { ...s.items },
            subagentItems: { ...s.subagentItems },
            subagentTokens: { ...s.subagentTokens },
            perms: { ...s.perms },
            attention: { ...s.attention },
            states: { ...s.states },
            inits: { ...s.inits },
            conns: { ...s.conns },
            usage: { ...s.usage },
            doneIds: { ...s.doneIds },
            modes: { ...s.modes },
            queued: { ...s.queued },
            liveTasks: { ...s.liveTasks },
            blocked: { ...s.blocked },
            historyPages: { ...s.historyPages },
          };
          purgeSession(buckets, id);
          return buckets;
        });
        if (opts?.skipRefresh) {
          // 批量路径：先在本地摘掉这一行，循环结束后由 `deleteConversations` 统一刷新。
          // 这样界面上那一行立刻消失，而列表接口与摘要缓存都只重建一次。
          set((s) => ({ conversations: s.conversations.filter((c) => c.id !== id) }));
        } else {
          await get().refreshConversations();
        }
        if (get().activeId === id) {
          runtimeCounters.openSeq += 1; // 同归档：作废在途的 open
          const root = conv ? workspaceFor(conv.cwd, get().workspaces) || conv.cwd : get().currentWorkspace;
          const next = get()
            .conversations.filter((c) => c.id !== id && !c.archived && belongs(c.cwd, root))
            .sort((a, b) => timeValue(conversationTime(b)) - timeValue(conversationTime(a)))[0];
          if (next) await get().openConversation(next.id);
          else get().openNewChatDraft();
        }
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      } finally {
        // 请求结束（成功或失败）就不再算「本机在动它」：失败时那一行还在列表里，
        // 下次刷新照常按「别处」判定（用户可能在另一台设备上刚删掉它）。
        selfMutating.delete(id);
      }
    },

    /**
     * 批量删除（历史记录页的多选）。
     *
     * **逐条串行调用 `deleteConversation`**，不另开一条并发路径：
     * - 后端 `DELETE` 本身要等 `Manager.Close`（进程真正退出）才返回，并发发出去只是
     *   让几条 `Manager.Close` 抢同一把锁，快不了多少；
     * - 每一条都要走「disconnect → purgeSession → 落点重选」那一整套，重写一遍必然漂移。
     *
     * **落点只算一次**：`deleteConversation` 在 `activeId` 被删掉时会自己打开同工作区的
     * 下一条；批量时那条「下一条」可能也在这次要删的名单里，于是它被打开又立刻删掉，
     * 界面上闪一下、还多起一个 claude 进程。所以先把当前对话切走（或置空），再逐条删。
     *
     * 返回成功删除的条数；失败的留在列表里（`error` 已经由单条路径设过）。
     */
    deleteConversations: async (ids) => {
      const targets = [...new Set(ids.filter(Boolean))];
      if (targets.length === 0) return 0;
      const wasActive = get().activeId;
      if (wasActive && targets.includes(wasActive)) {
        // 先选好落点：同工作区里第一条**不在删除名单里**的未归档对话。
        runtimeCounters.openSeq += 1; // 作废在途的 open
        const conv = get().conversations.find((c) => c.id === wasActive);
        const root = conv ? workspaceFor(conv.cwd, get().workspaces) || conv.cwd : get().currentWorkspace;
        const next = get()
          .conversations.filter((c) => !targets.includes(c.id) && !c.archived && belongs(c.cwd, root))
          .sort((a, b) => timeValue(conversationTime(b)) - timeValue(conversationTime(a)))[0];
        if (next) await get().openConversation(next.id);
        else get().openNewChatDraft();
        // 落点没打开成功（进程起不来等）时 activeId 还停在要删的那条上：
        // 直接置空，别让后面每一轮 `deleteConversation` 各自再挑一次下一条
        // （挑出来的可能也在名单里，等于白起一个进程再删掉）。
        const still = get().activeId;
        if (still && targets.includes(still)) get().openNewChatDraft();
      }
      let done = 0;
      for (const id of targets) {
        if (await get().deleteConversation(id, { skipRefresh: true })) done += 1;
      }
      // **整批只刷一次**：逐条刷新会让后端每删一份转录都整份回写摘要缓存，
      // 50 条就是 50 次 `/api/conversations` + 50 次 ~177 KB 的写。
      await get().refreshConversations();
      return done;
    },

    /**
     * 用户当前正看着的那条对话，在**别处**（别的设备 / 别的标签页）被归档或删除了。
     *
     * 一收到列表就收口，不要等用户按了发送才发现「对话不存在」：
     *   - **归档**：和本机归档同一条落点——回草稿态新对话页（`openNewChatDraft`）。
     *     不替用户挑下一条：那一条是按最近活跃猜的，可能把他拉进一段陌生上下文里。
     *   - **删除**：同 `deleteConversation` 的落点——同工作区里最近的一条（不含归档），
     *     没有了就摆新对话页。
     *
     * 三件事一件都不能省：断开那条 WS（后端已经没有这个会话，它会 404 → 无脑重试）、
     * 清掉本机按 id 存的桶（消息流 / 审批 / 状态），以及**说一句话**——这条对话是
     * 用户正看着的东西，它无声消失比报错更让人以为是自己点错了。
     */
    handleActiveFate: (id, kind) => {
      // 只在用户还没切走时才动界面：列表刷新可能晚到（NAS 上一两秒很常见），
      // 那期间他可能已经点开别的对话了。
      if (get().activeId !== id) return;
      runtimeCounters.openSeq += 1; // 作废在途的 open，别让慢 `--resume` 把它又拉回来
      get().disconnect(id);
      set((s) => {
        const buckets = {
          items: { ...s.items },
          subagentItems: { ...s.subagentItems },
          subagentTokens: { ...s.subagentTokens },
          perms: { ...s.perms },
          attention: { ...s.attention },
          states: { ...s.states },
          inits: { ...s.inits },
          conns: { ...s.conns },
          usage: { ...s.usage },
          doneIds: { ...s.doneIds },
          modes: { ...s.modes },
          queued: { ...s.queued },
          liveTasks: { ...s.liveTasks },
          blocked: { ...s.blocked },
          historyPages: { ...s.historyPages },
        };
        purgeSession(buckets, id);
        return buckets;
      });
      // 在别处被**删除**：本机右栏那份标签（连同挂着的终端）也一起丢，与
      // `deleteConversation` 同一条落点。**归档不丢**：那条对话还能从历史记录页打开，
      // 它的标签该留着（归档只是不进侧栏列表，不代表用户不想再回来）。
      if (kind === "deleted") {
        dropRightTabsScope(id);
        dropTimelineEntry(id);
      }
      const locale = get().settings?.locale;
      if (kind === "archived") {
        get().openNewChatDraft();
        get().showToast(tr(locale, ARCHIVED_ELSEWHERE_ZH, ARCHIVED_ELSEWHERE_EN));
        return;
      }
      get().showToast(tr(locale, DELETED_ELSEWHERE_ZH, DELETED_ELSEWHERE_EN));
      const conv = get().conversations.find((c) => c.id === id);
      const root = conv ? workspaceFor(conv.cwd, get().workspaces) || conv.cwd : get().currentWorkspace;
      const next = get()
        .conversations.filter((c) => c.id !== id && !c.archived && belongs(c.cwd, root))
        .sort((a, b) => timeValue(conversationTime(b)) - timeValue(conversationTime(a)))[0];
      if (next) void get().openConversation(next.id);
      else get().openNewChatDraft();
    },

  };
}
