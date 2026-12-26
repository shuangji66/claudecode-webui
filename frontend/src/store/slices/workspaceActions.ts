// 会话与对话列表刷新、工作区增删改、目录授权与文件补全 action。
import type { AppState, StoreSet } from "../appTypes";

import { adoptLiveSession } from "../liveReconcileStore";
import { pruneConversationPatches } from "../sessionMisc";
import { attentionAt, conversationPatches, listSeqBox, selfMutating, serverConversations } from "../sessionRuntime";
import { newerUsage } from "../sessionSync";

import { rebindDraftAttachments } from "../../lib/draftAttachmentStore";
import { moveDraftAttachments } from "../../lib/draftAttachments";
import { carryDraft, draftKeyFor } from "../../lib/drafts";
import { errText } from "../../lib/errors";
import { authorizeFnosDir, openFnosFileManager } from "../../lib/fnos";
import { activeConversationFate } from "../../lib/liveReconcile";
import { apiFetch } from "../../lib/runtime";
import type { ConversationInfo, FsAccess, FsListing, FsPickListing, HostFile, SessionInfo, WorkspacesPayload } from "../../transport/types";

export function createWorkspaceActions(set: StoreSet, get: () => AppState): Pick<AppState, "refreshSessions" | "refreshConversations" | "refreshWorkspaces" | "addWorkspace" | "removeWorkspace" | "renameWorkspace" | "startConversationIn" | "openWorkspaceInFiles" | "probeDir" | "authorizeWorkspace" | "mkdirDir" | "browseDirs" | "readHostFile" | "completePaths"> {
  return {
    refreshSessions: async () => {
      try {
        const r = await apiFetch<{ sessions: SessionInfo[] }>("/api/sessions");
        const list = r.sessions ?? [];
        set({ sessions: list });
        // 列表里有进程、而本机没接上实时流的那几条，要顺手接上。
        //
        // **这是「别处起进程之后，界面只看到计时器」的收口点**：`openConversation`
        // 建不建 WS 曾经只读本地 `sessions` 快照，而进程完全可能在那份快照之后才起来
        // （别的设备发消息、IM 机器人、自动化任务都不经过本机）——本机列表里没有它，
        // 于是打开这条对话时**一条 WS 都没连**：转录回放是磁盘上那一刻的样子，
        // 之后模型吐的正文、那条 `result`、别处发的那句话一条都收不到，界面上只剩
        // 一个自己走字的计时器，要刷新整页（重放转录）才看见。
        //
        // 只接**用户正看着的那条**：别的对话等打开时再连（`openConversation` 自己会判）。
        // 不设这个限制就是给每个后台任务都挂一条 WS。
        adoptLiveSession(get);
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    refreshConversations: async (includeSuperseded?: boolean) => {
      // 显式传参就是「切视图」：干掉历史页时由它的卸载 effect 传 `false` 切回去。
      // 不传沿用当前视图，理由见 `listSeqBox.includeSuperseded` 的注释。
      if (includeSuperseded !== undefined) listSeqBox.includeSuperseded = includeSuperseded;
      const wantSuperseded = listSeqBox.includeSuperseded;
      // 每次请求带一个单调序号，只认最后一次发出去的结果。
      // 这个函数现在被系统通道、`conversations.changed`、WS 重连一起调用，很容易并发：
      // 先发的那次（比如删除前）晚回来，就会把已经删掉的对话又摆回侧栏。
      const seq = ++listSeqBox.conversations;
      const askedAt = Date.now();
      try {
        const r = await apiFetch<{ conversations: ConversationInfo[] }>(
          wantSuperseded ? "/api/conversations?include_superseded=1" : "/api/conversations",
        );
        if (seq !== listSeqBox.conversations) return;
        // 同一份回包里按 `superseded_by` 拆两路：侧栏只认清空后的那条，历史页两条都要。
        // 拆在这里（唯一写入点）而不是让各组件的 filter 各自记一遍规则。
        const all = r.conversations ?? [];
        const list = wantSuperseded ? all.filter((c) => !c.superseded_by) : all;
        const superseded = wantSuperseded ? all.filter((c) => c.superseded_by) : [];
        // 审批条数跟着列表整份对齐：列表是唯一知道「从没打开过的对话」的地方。
        // 但请求发出之后到达的 `session.attention` 比这份快照新，逐条比对时刻后
        // 保留较新的那份；列表里没有的 id 顺手丢掉（对话被删/归档之后不留残值）。
        const prev = get().attention;
        const ids = new Set(list.map((c) => c.id));
        const next: Record<string, number> = {};
        for (const c of list) {
          const fromList = Math.max(0, c.pending ?? 0);
          const pushedAt = attentionAt.get(c.id) ?? 0;
          const kept = pushedAt >= askedAt && prev[c.id] !== undefined ? prev[c.id] : fromList;
          if (kept > 0) next[c.id] = kept;
        }
        for (const id of [...attentionAt.keys()]) {
          if (!ids.has(id)) attentionAt.delete(id);
        }
        // 同一份回包里的 live/state 是**请求发出那一刻**算的：这期间到达的
        // `conversation.state` / `conversation.title` 比它新，不能被盖回去——否则
        // 「别的设备刚开始跑」的转圈会闪一下就不见、刚生成的标题又退回首条消息
        // （见 conversationPatches）。
        for (const c of list) {
          const pushed = conversationPatches.get(c.id);
          if (!pushed || pushed.at < askedAt) continue;
          Object.assign(c, pushed.patch);
        }
        // 比这份快照更旧的补丁已经作废（快照里那份就是它的结果）。
        // 更新那些留着：那一行可能还不在这份回包里（别的设备刚新建），
        // 下一次刷新时再叠。
        for (const [id, pushed] of [...conversationPatches]) {
          if (pushed.at < askedAt) conversationPatches.delete(id);
        }
        pruneConversationPatches(Date.now());
        // **当前打开的那条在别处被归档 / 删除了**：只更新列表而不收口「打开着的那一页」
        // 的话，用户停在一条后端已经不认的对话上——能看见历史、输入框也可用，
        // 但按发送只会得到一条「对话不存在」，而计时器可能还在走（见 liveReconcile）。
        //
        // 判据是「**服务端回包**曾经列出过它 → 这次不列了 / 变成归档」这种转移，
        // 不是「本地列表里没有它」（理由见 `activeConversationFate`）。
        const active = get().activeId;
        const fate = activeConversationFate({
          activeId: active,
          // 本机正在删 / 归档的那条由它自己的入口收口，不走「别处」这条路。
          known: active !== null && serverConversations.has(active) && !selfMutating.has(active),
          after: all,
          keep: all.filter((c) => c.superseded_by).map((c) => c.id),
        });
        // 判定基准**只由侧栏视图（不带 include_superseded）的回包维护**。
        //
        // 拿历史页那份回包更新的话会污染基准：历史页会带回被 `/clear` 取代的墓碑，
        // 而侧栏那份**永远**不含墓碑——用户从历史页点开一条墓碑对话、切回侧栏时，
        // 按「基准里有它、这次不在」就会判成「刚被别处删除」，把用户从一份还在磁盘上的
        // 历史里踢走。反过来，历史页开着时用侧栏那份基准判「普通对话被别处删了」仍然
        // 成立（`after` 用的是这次的 `all`，墓碑那几条有 `keep` 兜着）。
        if (!wantSuperseded) {
          serverConversations.clear();
          for (const c of all) serverConversations.add(c.id);
        }
        set((s) => {
          // 列表行带的 host 用量投影同步进 usage map：断线期间漏掉的推送靠这次重拉补上
          // （实时更新仍走 `conversation.usage` 单行推送）。
          let usage = s.usage;
          for (const c of all) {
            if (!c.usage) continue;
            const merged = newerUsage(usage[c.id], c.usage);
            if (merged && merged !== usage[c.id]) {
              if (usage === s.usage) usage = { ...s.usage };
              usage[c.id] = merged;
            }
          }
          return { conversations: list, supersededConversations: superseded, attention: next, usage };
        });
        if (fate) get().handleActiveFate(fate.id, fate.kind);
      } catch (e) {
        if (seq !== listSeqBox.conversations) return;
        set({ error: errText(e) });
      }
    },

    refreshWorkspaces: async () => {
      try {
        const r = await apiFetch<WorkspacesPayload>("/api/workspaces");
        set({
          workspaces: r.workspaces ?? [],
          currentWorkspace: r.current ?? "",
          workspaceRoot: r.root ?? get().workspaceRoot,
        });
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    addWorkspace: async (path, open = true) => {
      set({ workspaceBusy: true, error: null });
      try {
        const r = await apiFetch<WorkspacesPayload>("/api/workspaces", {
          method: "POST",
          body: JSON.stringify({ path }),
        });
        set({
          workspaces: r.workspaces ?? [],
          currentWorkspace: r.current ?? "",
          workspaceRoot: r.root ?? get().workspaceRoot,
        });
        if (open) await get().ensureSession(r.current, false);
        else await get().refreshConversations();
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      } finally {
        set({ workspaceBusy: false });
      }
    },

    removeWorkspace: async (path) => {
      set({ workspaceBusy: true, error: null });
      const previous = get().currentWorkspace;
      try {
        const r = await apiFetch<WorkspacesPayload>(`/api/workspaces?path=${encodeURIComponent(path)}`, {
          method: "DELETE",
        });
        set({
          workspaces: r.workspaces ?? [],
          currentWorkspace: r.current ?? "",
          workspaceRoot: r.root ?? get().workspaceRoot,
        });
        // 只有移除的正好是当前工作区时才自动拉起下一个；移除别的目录
        // 不应打断用户当前会话。
        if (r.current && r.current !== previous) {
          await get().ensureSession(r.current, false);
        } else if (!r.current && previous) {
          const active = get().activeId;
          if (active) get().disconnect(active);
          get().openNewChatDraft();
        }
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      } finally {
        set({ workspaceBusy: false });
      }
    },

    renameWorkspace: async (path, name) => {
      set({ workspaceBusy: true, error: null });
      try {
        const r = await apiFetch<WorkspacesPayload>("/api/workspaces/rename", {
          method: "POST",
          body: JSON.stringify({ path, name }),
        });
        set({
          workspaces: r.workspaces ?? [],
          currentWorkspace: r.current ?? get().currentWorkspace,
          workspaceRoot: r.root ?? get().workspaceRoot,
        });
        return true;
      } catch (e) {
        set({ error: errText(e) });
        return false;
      } finally {
        set({ workspaceBusy: false });
      }
    },

    startConversationIn: async (path, opts) => {
      const target = path || get().currentWorkspace;
      if (!target) {
        set({ error: "请先添加并选择一个授权目录" });
        return;
      }
      /**
       * 站在**新对话页**用工作区胶囊换工作区时，草稿跟着走（对齐 DSH 的
       * `selectWorkspace`，`dsh-client-ui-conversation/src/client/apply.ts:367`）：
       *   - 正文/引用：源非空就覆盖目标那份，源清空；源空则目标原样不动；
       *   - 附件：合并（目标原有的留着，源的接在后面；同内容地址去重）；
       *   - 只在「站在新对话页」时搬（`activeId === null`，草稿键是 `ws:<工作区>`）。
       *     新对话页没有进程、没有在途提交，所以不必再判 busy。
       *
       * 侧栏「+」（不传 `carryDraft`）不搬：那是「换一个工作区开新对话」，与
       * `draftKeyFor` 的按工作区分桶一致——A 的字留在 A。
       */
      // 先切当前工作区，否则侧栏高亮和会话归属会跟新对话错位。
      if (target !== get().currentWorkspace) {
        set({ workspaceBusy: true, error: null });
        try {
          const r = await apiFetch<WorkspacesPayload>("/api/workspaces/current", {
            method: "POST",
            body: JSON.stringify({ path: target }),
          });
          // 搬迁的判据在 await 之后重新取：切工作区的往返期间用户可能已经进了
          // 某条对话（`activeId` 不再是空），那时就不该搬草稿了。
          const nextWorkspace = r.current ?? target;
          const fromKey = draftKeyFor(get().activeId, get().currentWorkspace);
          const toKey = draftKeyFor(null, nextWorkspace);
          // **搬迁必须和 `set({ currentWorkspace })` 在同一个同步段里、且排在它前面**：
          // Composer 的 `draftKey` 一变就会重读草稿（`useEffect([draftKey])`），先 set
          // 再搬的话界面会先读到目标那份旧的（或空），搬完也不会再读一次。
          if (opts?.carryDraft === true && get().activeId === null && fromKey !== toKey) {
            // 正文/引用：源有内容就覆盖目标那份并清空源；源空不动目标。
            carryDraft(fromKey, toKey);
            // 附件：清单合并（目标原有的留着，源的接在后面，同内容地址去重）；
            // 服务端引用账同步搬。
            moveDraftAttachments(fromKey, toKey);
            void rebindDraftAttachments(fromKey, toKey);
          }
          set({
            workspaces: r.workspaces ?? [],
            currentWorkspace: nextWorkspace,
            workspaceRoot: r.root ?? get().workspaceRoot,
          });
        } catch (e) {
          set({ error: errText(e) });
          return;
        } finally {
          set({ workspaceBusy: false });
        }
      }
      await get().createSession(target);
    },

    openWorkspaceInFiles: async (path) => {
      const r = await openFnosFileManager(path);
      if (r.ok) return;
      set({
        error:
          r.reason === "standalone"
            ? "当前不在飞牛宿主中，无法打开文件管理器"
            : r.reason === "bridge"
              ? "飞牛宿主连接不可用，无法打开文件管理器"
              : `打开目录失败：${r.reason ?? "未知错误"}`,
      });
    },

    probeDir: async (path) => {
      return apiFetch<FsAccess>("/api/fs/access", {
        method: "POST",
        body: JSON.stringify({ path }),
      });
    },

    authorizeWorkspace: async (path) => {
      const target = path.trim();
      if (!target) return { state: "denied", reason: "目录为空" };
      // 不能直接登记：应用以独立用户运行，**能浏览 ≠ 能读写**。先探测这一层能不能
      // 真落一个文件（`project.CheckWritable`），能写就直接登记——应用自己的数据目录、
      // 已授权过的共享、刚建的空文件夹都属于这种，再弹一次飞牛确认框是纯噪音。
      let writable = false;
      try {
        writable = (await get().probeDir(target)).writable;
      } catch {
        // 探测失败按「未授权」处理：交给飞牛授权兜底，不要因为探测挂了就加不了目录。
        writable = false;
      }
      if (!writable) {
        // 写不进去才请飞牛把 ACL 授予应用用户：ACL 没写进去，claude 起来后读写真目录
        // 会被 trim_acl 拒掉（表现为一切都没权限）。
        // 宿主内走 authorizeUserFile 桥接；独立 Web（挂在飞牛网关下）走路由授权页。
        const verdict = await authorizeFnosDir(target, { appName: get().info?.trim_app });
        if (verdict.state === "denied") {
          return {
            state: "denied",
            reason:
              verdict.reason === "cancel"
                ? "已取消飞牛目录授权，未添加工作区。"
                : `飞牛目录授权失败：${verdict.message}`,
          };
        }
        // skipped = 不在飞牛宿主里（直连端口 / 本地开发）：按旧行为继续，不阻塞添加。
      }
      const ok = await get().addWorkspace(target, false);
      // 登记失败的原因已经由 `addWorkspace` 写进全局错误条：这里再回一句 `reason`，
      // 调用方照着弹 toast / 内联提示就是同一句话说两遍。所以只报「该不该由调用方
      // 说话」——`shown: true` 表示原因已经上屏了，调用方安静收场。
      if (!ok) return { state: "denied", shown: true };
      return { state: "added" };
    },

    mkdirDir: async (parent, name) => {
      const r = await apiFetch<{ path: string }>("/api/fs/mkdir", {
        method: "POST",
        body: JSON.stringify({ path: parent, name }),
      });
      return r.path;
    },

    browseDirs: async (path, hidden) => {
      const q = new URLSearchParams();
      if (path) q.set("path", path);
      if (hidden) q.set("hidden", "1");
      return apiFetch<FsPickListing>(`/api/fs/list?${q.toString()}`);
    },

    readHostFile: async (path) => {
      return apiFetch<HostFile>("/api/fs/host-file", {
        method: "POST",
        body: JSON.stringify({ path }),
      });
    },

    completePaths: async (cwd, query, signal) => {
      const params = new URLSearchParams({ cwd, q: query });
      return apiFetch<FsListing>(`/api/fs/complete?${params.toString()}`, { signal });
    },

  };
}
