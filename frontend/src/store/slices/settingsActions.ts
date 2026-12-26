// 首屏 bootstrap、设置保存、模型/沙箱/代理切换与托管 claude / bwrap 部署 action。
import type { AppState, StoreSet } from "../appTypes";

import { readActiveId, readDraftNewChat } from "../appStorage";
import type { InfoResponse } from "../appTypes";
import { bindLiveReconcile } from "../liveReconcileStore";
import { applyRuntimeNotice, capacityRestartNeededFor, setRuntimesMissing, staleUpgrade } from "../runtimeNotice";
import { seedAttention } from "../sessionMisc";
import { inflightDiskSkills, listSeqBox, runtimeBoxes, serverConversations } from "../sessionRuntime";
import { openSystemChannel } from "../systemChannel";
import { clients } from "../wsRegistry";

import { askConfirm } from "../../components/common/SystemDialogs";
import { diskSkillCommands } from "../../lib/commands";
import { errText } from "../../lib/errors";
import { tr } from "../../lib/i18n";
import { isNewChat } from "../../lib/newChat";
import { normalizeSettings } from "../../lib/providerForm";
import { apiFetch, setToken } from "../../lib/runtime";
import { contentItemCount } from "../../lib/titles";
import type { BrowserStatus, ClaudeCheck, ClaudeStatus, ConversationInfo, OfficeStatus, PublicSettings, RuntimesStatus, SandboxStatus, SessionInfo, SkillsPayload, WorkspacesPayload } from "../../transport/types";

export function createSettingsActions(set: StoreSet, get: () => AppState): Pick<AppState, "bootstrap" | "loadSettings" | "loadInfo" | "logout" | "saveSettings" | "selectModel" | "applyProxy" | "applySandbox" | "applyRestartAll" | "loadSandboxStatus" | "checkSandboxUpdates" | "updateSandbox" | "loadRuntimesStatus" | "setRuntimesMissing" | "setBrowserRuntimeStatus" | "setOfficeRuntimeStatus" | "loadDiskSkills" | "removeSandbox" | "installSandbox" | "loadClaudeStatus" | "checkClaudeUpdate" | "installClaude" | "cancelClaudeInstall" | "clearClaudeJob" | "deleteClaudeVersion" | "setClaudeActive" | "setClaudeSource"> {
  return {
    bootstrap: async () => {
      if (runtimeBoxes.bootstrapPromise) return runtimeBoxes.bootstrapPromise;
      // 页面重新可见 / 网络恢复时的核对监听：**在首屏请求之前就挂**。
      // 挂在下面对 `claude_installed === false` 的早退之后的话，那种部署里
      // （以及首屏请求失败时）就再也没有入口把它装上了。
      bindLiveReconcile(get);
      runtimeBoxes.bootstrapPromise = (async () => {
        set({ loading: true, error: null });
        try {
          const info = await apiFetch<InfoResponse>("/api/info");
          const [settings, ws, sessions, conversationsRes] = await Promise.all([
            apiFetch<PublicSettings>("/api/settings").catch(() => null),
            apiFetch<WorkspacesPayload>("/api/workspaces").catch(() => null),
            apiFetch<{ sessions: SessionInfo[] }>("/api/sessions").catch(() => ({ sessions: [] })),
            apiFetch<{ conversations: ConversationInfo[] }>("/api/conversations").then(
              (r) => ({ ok: true as const, conversations: r.conversations ?? [] }),
              (err) => ({ ok: false as const, error: err }),
            ),
          ]);
          const workspacePayload: WorkspacesPayload = ws ?? {
            workspaces: [],
            current: info.current_workspace ?? "",
            root: info.projects_root ?? "",
          };
          if (!conversationsRes.ok) {
            // 列表请求失败不能当成「没有对话」：那样会清掉 ccweb-active-session 并摆
            // 到草稿态新对话页，用户刷新后也回不到原对话。保留本地标记、如实报错。
            set({
              info,
              settings: normalizeSettings(settings),
              workspaces: workspacePayload.workspaces ?? [],
              workspaceRoot: workspacePayload.root ?? info.projects_root ?? "",
              currentWorkspace: workspacePayload.current ?? "",
              sessions: sessions.sessions ?? [],
              conversations: [],
              attention: {},
              loading: false,
              error: errText(conversationsRes.error),
            });
            return;
          }
          const conversationList = conversationsRes.conversations;
          set({
            info,
            settings: normalizeSettings(settings),
            workspaces: workspacePayload.workspaces ?? [],
            workspaceRoot: workspacePayload.root ?? info.projects_root ?? "",
            currentWorkspace: workspacePayload.current ?? "",
            sessions: sessions.sessions ?? [],
            conversations: conversationList,
            // 首屏就把「哪几条对话在等审批」铺上：刷新页面时本机还没有任何会话
            // 连接，收不到 `permission` 事件，列表里的 pending 是唯一来源。
            attention: seedAttention(conversationList),
            loading: false,
          });
          // 首屏列表也要写进「服务端曾经列出过」基线：否则第一次 refreshConversations
          // 时 known=false、判不出「当前这条已被别处删除/归档」，之后基线更新就永远漏掉。
          serverConversations.clear();
          for (const c of conversationList) serverConversations.add(c.id);

          // 部署状态独立拉取：失败不影响主流程（离线时只是拿不到「有更新」提示）。
          void get().loadClaudeStatus();
          // 沙箱依赖同理：它决定权限菜单给哪一套档位，拿不到就按「不可用」处理，
          // 菜单会退回原生那几档（那是能跑的那一套）。
          void get().loadSandboxStatus();
          // 托管运行时（Node.js + Python）：缺了不会让面板坏掉，但内置浏览器与
          // Office 会静默不可用。与沙箱同一形态——首屏查一次，缺了挂横幅。
          void get().loadRuntimesStatus();
          // 后端每小时查一次新版本，有更新就通过系统通道推过来。
          openSystemChannel();

          // 没有可用的 claude 时不要自动建会话：后端必然失败，只会弹一条红条，
          // 而首屏的安装引导已经把话说清楚了。
          if (info.claude_installed === false) return;

          // 只恢复**上次打开的那条**（`ccweb-active-session`），且必须仍未归档。
          //
          // **没有「回落到当前工作区最近一条」这一步**：那条回落会让「记忆里的对话已经
          // 不存在/被归档/被删」变成「悄悄站进另一条旧对话」，用户在里面接着说的时候
          // 上下文是别人的。首屏说不清「你上次在哪」就摆新对话页——那是唯一一个
          // 「什么都没替你猜」的状态，要进旧对话用户自己点一下就行。
          // `ensureSession` 的「打开该目录最近一条」是另一回事（切工作区顺手接上），
          // 别把两条混起来。
          //
          // **先看「上次停在草稿态新对话页」这个标记**：它比 `saved` 优先，否则用户
          // 按了「新对话」、刷新一下就被旧对话接走（`openNewChatDraft` 同时清掉了
          // `ACTIVE_KEY`，不认这个标记的话 `saved` 为空也会走到下面同样的结果，
          // 但语序上必须先判它：将来若有人把回落加回来，这里也不能被绕过）。
          // 这个标记只在我们自己摆出草稿态时写（`openNewChatDraft`），站到任何一条真实
          // 对话上就清掉（`setActive`），所以两者不会互相干扰。
          if (readDraftNewChat()) {
            get().openNewChatDraft();
            return;
          }
          const savedConv = conversationList.find((c) => c.id === readActiveId() && !c.archived);
          if (savedConv) {
            await get().openConversation(savedConv.id);
            return;
          }
          // 没有可恢复的对话（首次使用 / 上次那条已归档或删除）：摆出新对话页，
          // **不 spawn**——等用户发第一条消息。
          if (workspacePayload.current) get().openNewChatDraft();
        } catch (e) {
          set({ loading: false, error: errText(e) });
        } finally {
          runtimeBoxes.bootstrapPromise = null;
        }
      })();
      return runtimeBoxes.bootstrapPromise;
    },

    loadSettings: async () => {
      // 只认最后一次发出去的结果：这条现在会被 `settings.changed` 推送、WS 重连
      // 一起调用，而且**保存的 PUT 回包与在途的 GET 会撞车**——用户保存提供商时，
      // 恰好有一条推送触发的 GET 还在路上，它回来就会把刚保存的值盖回旧的那份。
      const seq = ++listSeqBox.settings;
      try {
        const s = normalizeSettings(await apiFetch<PublicSettings>("/api/settings"));
        if (seq !== listSeqBox.settings) return;
        set({ settings: s });
      } catch (e) {
        if (seq !== listSeqBox.settings) return;
        set({ error: errText(e) });
      }
    },

    loadInfo: async () => {
      try {
        set({ info: await apiFetch<InfoResponse>("/api/info") });
      } catch (e) {
        set({ error: errText(e) });
      }
    },

    logout: async () => {
      // 后端不可达也要退出：本地凭据必须清掉，否则用户以为已经注销。
      try {
        await apiFetch("/api/auth/logout", { method: "POST" });
      } catch {
        /* 忽略：本地照样清 */
      }
      setToken("");
      // 整页重载最干净：顺带断掉所有 WS、清空内存里的会话状态，回到鉴权页。
      window.location.reload();
    },

    saveSettings: async (patch) => {
      set({ settingsSaving: true, error: null });
      try {
        const s = await apiFetch<PublicSettings>("/api/settings", {
          method: "PUT",
          body: JSON.stringify(patch),
        });
        // 作废在途的 `loadSettings`：它的回包比这次 PUT 旧（见 `listSeqBox.settings`）。
        listSeqBox.settings += 1;
        set({ settings: normalizeSettings(s), settingsSaving: false });
        return true;
      } catch (e) {
        set({ settingsSaving: false, error: errText(e) });
        return false;
      }
    },

    // 切换模型 / 推理等级。
    //
    // **模型是逐对话的**：全局 `settings.selected` 只决定**新建对话**用哪个模型。
    // 在一条已有对话里选模型只改这一条（落进 conversations.json、必要时重开它的
    // 进程），绝不写回全局——写全局的话，所有对话的输入框都会跟着显示新模型，
    // 用户看到的就是「切换模型时列表所有对话的模型都同步切换了」（踩过）。
    //
    // 新对话页（没有对话、或者还没发过消息的空壳）相反：这里选的就是「新建时用
    // 哪一档」，写进全局设置；空壳已经起了进程的，按新选择重开同一条。
    selectModel: async (provider, model, effort) => {
      const id = get().activeId;
      const conv = id ? (get().conversations.find((c) => c.id === id) ?? null) : null;
      const items = id ? (get().items[id] ?? []) : [];
      // `isNewChat` 与「新对话页」、空壳复用共用同一套判据（见 lib/newChat）。
      if (!id || isNewChat(conv, contentItemCount(items))) {
        const ok = await get().saveSettings({ selected: { provider, model, effort } });
        if (!ok || !id) return; // 没有活动会话：新会话会用新选择，不必做什么
        const sess = get().sessions.find((s) => s.id === id);
        if (!sess) return; // 空壳已被回收：下次新建自然按新设置起
        // 同一提供商：模型只是请求参数，热切换即可。
        if ((sess.provider ?? "") === provider) {
          clients.get(id)?.send({ kind: "model", model });
          await get().refreshSessions();
          // 服务端 meta 由那条控制请求更新，但 refreshSessions 可能抢在它之前返回；
          // 本机先把显示补上，否则输入框会退回旧模型直到下次刷新。
          set((s) => ({
            sessions: s.sessions.map((x) => (x.id === id ? { ...x, provider, model } : x)),
          }));
          // 空壳同样要判容量：它可能已经起了进程（新建后还没发消息但进程在跑），
          // 那时换到容量不同的模型，热切换只会换模型名、窗口仍是旧的。
          if (capacityRestartNeededFor(get(), id, sess, provider, model)) {
            await get().restartSession(id);
            return;
          }
          await get().applyEffortChange(id, effort ?? "");
          return;
        }
        // 提供商不同（含「会话创建时还没选模型」这种 provider 为空的情况）：
        // 重开同一 id。空对话没有记录，后端按更新后的全局设置起。
        await get().restartSession(id);
        return;
      }

      // 已有对话：先把这次选择落进它自己的记录，再决定怎么让它生效。
      // 顺序不能反：重启时后端读的是记录（全局设置不参与），先重启再写会起回旧模型。
      const curSess = get().sessions.find((s) => s.id === id);
      // 没传 effort = 沿用这条对话当前的档位（调用方只换模型时不能顺手把它清回默认）。
      const nextEffort = effort ?? curSess?.effort ?? conv?.effort ?? "";
      try {
        await apiFetch("/api/conversations", {
          method: "PATCH",
          body: JSON.stringify({ id, provider, model, effort: nextEffort }),
        });
      } catch (e) {
        set({ error: errText(e) });
        return;
      }
      // 同时更新「新建对话的默认值」：在 A 里选的模型就是下一张新对话页默认用的
      // 那一档。**已有对话不受影响**——B/C 各自读自己的记录，这正是它与旧行为的
      // 区别（旧行为靠全局 Selected 重开所有人）。
      await get().saveSettings({ selected: { provider, model, effort: nextEffort } });
      // 输入框下一次渲染就从这条记录取值；进程还没重启时至少显示意图。
      set((s) => ({
        conversations: s.conversations.map((c) => (c.id === id ? { ...c, provider, model, effort: nextEffort } : c)),
      }));

      // 没有存活的进程：记录已经写好，下次打开这条对话时按它起。
      // **不要在这里顺手 spawn 一个**——用户可能只是在看历史，切个模型不该把
      // claude 拉起来（以前 `if (!sess) return` 也是这个语义）。
      if (!curSess) return;
      // 同一提供商：模型热切换；档位或容量变了则按记录重开。
      if ((curSess.provider ?? "") === provider) {
        clients.get(id)?.send({ kind: "model", model });
        await get().refreshSessions();
        // 同新对话那条：refreshSessions 可能抢在服务端更新 meta 之前回来。
        set((s) => ({
          sessions: s.sessions.map((x) => (x.id === id ? { ...x, provider, model } : x)),
        }));
        // 上下文窗口 / 最大输出是进程启动参数（`CLAUDE_CODE_MAX_*_TOKENS`），热切换
        // 只换了模型名：CLI 仍按旧模型的窗口压缩、`modelUsage.contextWindow` 也照旧
        // 报旧值。与档位同理，只能按同一 id 重开——界面在调用前已二次确认。
        if (capacityRestartNeededFor(get(), id, curSess, provider, model)) {
          await get().restartSession(id);
          return;
        }
        await get().applyEffortChange(id, nextEffort);
        return;
      }
      // 跨提供商：按同一 id 重开，后端从记录里读到新的选择。
      await get().restartSession(id);
    },

    applyProxy: (url, npmMirror) =>
      get().applyRestartAll("/api/settings/proxy", npmMirror === undefined ? { proxy_url: url } : { proxy_url: url, npm_mirror: npmMirror }),

    applySandbox: (enabled) => get().applyRestartAll("/api/sandbox/config", { enabled, restart: true }),

    /**
     * 「改进程启动参数 → 后端把所有存活会话重开一遍」这一类的共用后半段
     * （代理、命令沙箱）：保存设置、按**对话 id**重新接上 WS、刷新列表。
     *
     * 抽出来是因为两处各写一遍必然漂移——尤其「重开之后 activeId 指向哪」这条：
     * 旧连接会广播 `closed`，不主动断开的话界面会先把那条对话标成「已结束」。
     *
     * **一个会话都没被重开时（重启前就没有存活的）不碰 activeId**：那种情况
     * `res.sessions` 是空数组，按「列表里挑一个」的写法会把它清成 null，用户正在
     * 看的那条对话被踢回新对话页——而它根本没被动过（`activeId` 指向的对话可以
     * 是已结束、只是被打开着的）。
     */
    applyRestartAll: async (path, body) => {
      set({ settingsSaving: true, error: null });
      const oldActive = get().activeId;
      const oldCwd =
        get().conversations.find((c) => c.id === oldActive)?.cwd ||
        get().sessions.find((s) => s.id === oldActive)?.cwd ||
        get().currentWorkspace;
      const hadSessions = get().sessions.length > 0;
      try {
        const res = await apiFetch<{ settings: PublicSettings; sessions: SessionInfo[]; warning?: string }>(path, {
          method: "POST",
          body: JSON.stringify(body),
        });
        // 作废在途的 `loadSettings`：它的回包比这次保存旧（见 `listSeqBox.settings`）。
        listSeqBox.settings += 1;
        set({
          settings: normalizeSettings(res.settings),
          sessions: res.sessions ?? [],
          settingsSaving: false,
          error: res.warning || null,
        });
        const list = res.sessions ?? [];
        if (!hadSessions && list.length === 0) {
          // 重启前就没有存活的会话、后端也没起出任何一条：什么都没被动过，
          // 别去碰 activeId（那个值可以指向一条已结束、只是被打开着的对话）。
          await get().refreshConversations();
          return { ok: !res.warning, warning: res.warning };
        }
        // 旧进程被关掉了：它那条 WS 会广播 closed，收下等于把界面标成「已结束」。
        // 先主动断开，再按对话 id 重新接上（后端已经用同一个 id resume 过了）。
        if (oldActive) {
          clients.get(oldActive)?.close();
          clients.delete(oldActive);
        }
        const next =
          list.find((s) => s.id === oldActive) ??
          list.find((s) => s.cwd === oldCwd) ??
          list[0] ??
          null;
        get().setActive(next?.id ?? null);
        if (next) get().connect(next.id);
        await get().refreshConversations();
        return { ok: !res.warning, warning: res.warning };
      } catch (e) {
        set({ settingsSaving: false, error: errText(e) });
        return { ok: false, warning: errText(e) };
      }
    },

    loadSandboxStatus: async () => {
      try {
        const st = await apiFetch<SandboxStatus>("/api/sandbox");
        const prev = get().sandbox;
        set({ sandbox: st });
        // 依赖缺失只提示一次：启动时后端已经把沙箱自动关掉了（缺 bwrap 会让 claude
        // 拒绝启动），用户需要知道「工作区那两档权限为什么不见了」以及去哪装。
        //
        // 判据是「本次页面生命周期里第一次拿到状态」（`prev` 为空）：运行时页打开、
        // 安装后重探都会再进这个函数，每次都弹就是噪音。**不用 localStorage 去重**
        // ——那样第一次弹完之后就再也不提，而这件事需要一直可见；常驻的那份提示
        // 交给对话页顶部的横幅（`ChatPane` 的 `sandboxMissing`）。
        if (!st.available && !prev) {
          get().showToast(
            tr(
              get().settings?.locale,
              "沙箱环境未安装，已自动关闭命令沙箱（设置 → 运行时 可安装）",
              "The sandbox dependency is not installed, so the command sandbox was turned off (install it under Settings → Runtimes)",
            ),
          );
        }
      } catch {
        // 静默：拿不到状态只影响「运行时页能不能显示依赖」，不该弹错误条。
        // 沙箱开没开由 settings.sandbox_enabled 说了算，与这里的探测无关。
      }
    },

    checkSandboxUpdates: async () => {
      set({ sandboxChecking: true, sandboxCheckError: null });
      try {
        const st = await apiFetch<SandboxStatus>("/api/sandbox/check", { method: "POST" });
        set({ sandbox: st });
      } catch (e) {
        // 失败原因留在状态里（运行时页那一行的警告），由页级汇总一起判断。
        set({ sandboxCheckError: errText(e) });
      } finally {
        set({ sandboxChecking: false });
      }
    },

    updateSandbox: async () => {
      try {
        const st = await apiFetch<SandboxStatus>("/api/sandbox/update", { method: "POST" });
        set({ sandbox: st });
        return true;
      } catch (e) {
        get().showToast(errText(e));
        void get().loadSandboxStatus();
        return false;
      }
    },

    loadRuntimesStatus: async () => {
      // 三路分别拉、分别回写：任何一路失败只影响它对应的判定，不该弹错误条。
      // 浏览器与 Office 的「升级后旧版本还在」也和语言运行时一样合进这条横幅，
      // 否则首屏只会看到 Node/Python 的提示，内置浏览器的另一条提示藏在设置里。
      const [runtimes, browser, office] = await Promise.allSettled([
        apiFetch<RuntimesStatus>("/api/runtimes"),
        apiFetch<BrowserStatus>("/api/browser"),
        apiFetch<OfficeStatus>("/api/office"),
      ]);
      if (runtimes.status === "fulfilled") get().setRuntimesMissing(runtimes.value);
      if (browser.status === "fulfilled") get().setBrowserRuntimeStatus(browser.value);
      if (office.status === "fulfilled") get().setOfficeRuntimeStatus(office.value);
    },

    /**
     * 用一份**已经拿到**的运行时状态更新横幅（设置页的 store 直接调它）。
     *
     * 为什么不复用 `loadRuntimesStatus`：设置页那一路本来就是靠轮询 `/api/runtimes`
     * 拿状态的，再打一次接口既浪费、又可能让横幅比安装进度慢一拍。共用这个方法
     * 才能保证「缺不缺」的判定与「第一次发现弹一次」的语义只有一份。
     */
    setRuntimesMissing: (st: RuntimesStatus) => {
      setRuntimesMissing(st, set, get);
    },

    setBrowserRuntimeStatus: (st: BrowserStatus) => {
      applyRuntimeNotice({ runtimeBrowserOutdated: staleUpgrade(st) }, set, get);
    },

    setOfficeRuntimeStatus: (st: OfficeStatus) => {
      applyRuntimeNotice({ runtimeOfficeOutdated: staleUpgrade(st) }, set, get);
    },

    loadDiskSkills: async (cwd, force = false) => {
      // 没有 cwd（还没选工作区）就没法算项目技能；个人技能照理能读，但菜单上的技能
      // 本来就要跟着工作区走，为一个空工作区去读一份再换掉只是多一次闪烁。
      if (!cwd) return;
      if (!force && get().diskSkills[cwd] !== undefined) return;
      // 同一个 cwd 的并发请求要合并：`ChatPane` 的 effect 会随 `init` 变化重跑，
      // 而 `init` 到位之前连着翻几页就会各发一次，最后一个回来的覆盖前面的，
      // 中间那几次纯属浪费（NAS 上读盘不算快）。
      if (inflightDiskSkills.has(cwd)) return;
      inflightDiskSkills.add(cwd);
      try {
        // 不带 cwd 时后端只回个人 + synced；带上才连同 `<cwd>/.claude/skills` 一起读。
        // 与「设置 → 技能」走同一个接口（`internal/gateway.skills_api`），它已经过了
        // `authorizedCwd`——cwd 没授权时后端会 4xx，这里静默吞掉即可。
        const data = await apiFetch<SkillsPayload>(`/api/skills?cwd=${encodeURIComponent(cwd)}`);
        const all = [...(data.personal ?? []), ...(data.synced ?? []), ...(data.project ?? [])];
        set((s) => ({ diskSkills: { ...s.diskSkills, [cwd]: diskSkillCommands(all) } }));
      } catch {
        // 静默：这是给 `/` 菜单兜底的数据源，读不到就只剩白名单那几条内置指令（改造前就是这样）。
        //
        // **失败不写缓存**：最常见的失败是「目录还没授权」（`authorizedCwd` 回 4xx），
        // 而那是**可恢复**的——用户添加工作区之后应该还能读出来。写进空数组就等于
        // 把结论钉死，而 `cwd` 没变、effect 不会重跑，只能刷新页面才恢复。
        // 不写缓存也不会打爆接口：`ChatPane` 那个 effect 的依赖是
        // `[cwdOfPane, hasInit, loadDiskSkills]`，失败后三者都没变，它不会重跑。
      } finally {
        inflightDiskSkills.delete(cwd);
      }
    },

    removeSandbox: async () => {
      try {
        const st = await apiFetch<SandboxStatus>("/api/sandbox", { method: "DELETE" });
        set({ sandbox: st });
        // 删掉托管那份后没有可用 bwrap 了，而沙箱开关还开着：走 applySandbox(false)
        // 统一落盘并重开存活会话（沙箱配置是进程启动参数，不重开会话的话它们下一次
        // 命令会因为 bwrap 没了而失败）。applyRestartAll 同时负责设置/会话/activeId 回写。
        if (!st.available && (get().settings?.sandbox_enabled ?? false)) {
          const res = await get().applySandbox(false);
          if (!res.ok) get().showToast(res.warning || errText(new Error("关闭命令沙箱失败")));
        }
        return true;
      } catch (e) {
        get().showToast(errText(e));
        void get().loadSandboxStatus();
        return false;
      }
    },

    installSandbox: async () => {
      try {
        const st = await apiFetch<SandboxStatus>("/api/sandbox/install", { method: "POST" });
        set({ sandbox: st });
        if (!st.available) {
          get().showToast(
            tr(get().settings?.locale, "沙箱依赖装好了，但没能跑起来", "Installed, but it does not run"),
          );
          return false;
        }
        // 装好之后把沙箱打开：用户点「安装」的意图就是「我要用这个功能」，
        // 装完还要再去拨一次开关是多余的一步。
        //
        // 打开等于「切到沙箱那套权限档位」，而沙箱是**进程启动参数**——所以和
        // `CliSettings` 那颗开关走同一条路（`applySandbox`：保存 + 重开存活会话）。
        // 有会话在跑时先问一句：安装这个动作本身不暗示「可以打断我手上的活」。
        //
        // **本来就是开着的（点的是「重新安装」）就到此为止**：开关没变，没有任何
        // 进程需要重开，再走一次 applySandbox 只是白打断一轮，而「仍关闭」那句
        // 提示在用户取消时还会说谎。
        if (get().settings?.sandbox_enabled ?? true) return true;
        if (get().sessions.length > 0) {
          const ok = await askConfirm({
            title: tr(get().settings?.locale, "开启命令沙箱并重开会话？", "Enable the sandbox and reopen sessions?"),
            message: tr(
              get().settings?.locale,
              `沙箱是进程启动参数，开启后要重开 ${get().sessions.length} 个正在运行的会话。这一轮正在进行的工作会被中断，对话记录保留并自动恢复。`,
              `The sandbox is a process startup setting, so enabling it reopens ${get().sessions.length} running session(s). Work in progress is interrupted; conversations are kept and resumed.`,
            ),
            confirmText: tr(get().settings?.locale, "继续并重开", "Continue and reopen"),
            cancelText: tr(get().settings?.locale, "取消", "Cancel"),
          });
          if (!ok) {
            get().showToast(
              tr(get().settings?.locale, "依赖已安装，命令沙箱仍关闭", "Installed; the command sandbox stays off"),
            );
            return true;
          }
        }
        const res = await get().applySandbox(true);
        get().showToast(
          res.warning
            ? res.warning
            : tr(get().settings?.locale, "命令沙箱已启用", "Command sandbox enabled"),
        );
        return true;
      } catch (e) {
        get().showToast(errText(e));
        void get().loadSandboxStatus();
        return false;
      }
    },

    loadClaudeStatus: async () => {
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/status");
        set({ claude: st, claudeError: null });
        // /api/info 里的安装状态是启动时算的：装完/切版本后要同步，
        // 否则「未安装」弹窗和侧栏更新标记会一直停在旧值。
        const cur = get().info;
        const usable = st.installed.length > 0;
        if (cur && (cur.claude_installed !== usable || cur.claude_active !== st.active)) {
          set({
            info: {
              ...cur,
              claude_installed: usable,
              claude_active: st.active,
              claude_version: st.active || cur.claude_version,
            },
          });
        }
      } catch (e) {
        set({ claudeError: errText(e) });
      }
    },

    checkClaudeUpdate: async () => {
      set({ claudeError: null });
      try {
        const res = await apiFetch<ClaudeCheck>("/api/claude/check", { method: "POST" });
        await get().loadClaudeStatus();
        return res;
      } catch (e) {
        set({ claudeError: errText(e) });
        return null;
      }
    },

    installClaude: async (version, source) => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/install", {
          method: "POST",
          body: JSON.stringify({ version, source: source ?? "" }),
        });
        set({ claude: st });
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
      // 后台安装：轮询到终态为止。失败也停在 claude.job.error 上，由部署页展示。
      return new Promise<boolean>((resolve) => {
        if (runtimeBoxes.claudePollTimer !== null) window.clearTimeout(runtimeBoxes.claudePollTimer);
        const tick = async () => {
          runtimeBoxes.claudePollTimer = null;
          try {
            const st = await apiFetch<ClaudeStatus>("/api/claude/status");
            set({ claude: st });
            const phase = st.job?.phase;
            if (phase === "done" || phase === "error" || phase === "cancelled") {
              await get().loadClaudeStatus();
              if (phase === "error") set({ claudeError: st.job?.error ?? "安装失败" });
              resolve(phase === "done");
              return;
            }
          } catch {
            // 轮询期间的网络抖动不当作失败，继续下一轮
          }
          runtimeBoxes.claudePollTimer = window.setTimeout(() => void tick(), 800);
        };
        runtimeBoxes.claudePollTimer = window.setTimeout(() => void tick(), 400);
      });
    },

    cancelClaudeInstall: async () => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/cancel", { method: "POST" });
        set({ claude: st });
        return true;
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
    },

    clearClaudeJob: async () => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/job/clear", { method: "POST" });
        set({ claude: st });
        return true;
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
    },

    deleteClaudeVersion: async (version) => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>(`/api/claude/version?version=${encodeURIComponent(version)}`, {
          method: "DELETE",
        });
        set({ claude: st });
        return true;
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
    },

    setClaudeActive: async (version) => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/active", {
          method: "POST",
          body: JSON.stringify({ version }),
        });
        set({ claude: st });
        await get().loadClaudeStatus();
        return true;
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
    },

    setClaudeSource: async (source) => {
      set({ claudeError: null });
      try {
        const st = await apiFetch<ClaudeStatus>("/api/claude/source", {
          method: "POST",
          body: JSON.stringify({ source }),
        });
        set({ claude: st });
        return true;
      } catch (e) {
        set({ claudeError: errText(e) });
        return false;
      }
    },

  };
}
