// 全局状态入口：保留唯一的 useAppStore 实例与原有全部导出签名。
//
// 模块划分：
//   - appTypes.ts：AppState 与对外返回类型
//   - sessionRuntime.ts / wsRegistry.ts：模块级共享连接表、水位、计数器与缓冲队列（不进 state）
//   - sessionSync.ts / liveReconcileStore.ts / streamBatch.ts：WS 对齐补发、状态核对与流式合帧
//   - slices/*Actions.ts：按业务域拆出的 action 集合（在同一个 store 内合并，共享 set/get）

import { create } from "zustand";
import type { WireEvent } from "../transport/types";
import type { AppState } from "./appTypes";
import { dropStreamQueue } from "./streamBatch";
import type { ConnInfo } from "./appTypes";
import { injectPolls } from "./historyAttach";
import { __resetLiveReconcile } from "./liveReconcileStore";
import { appliedSeq, attentionAt, autoFlushArmed, awaitingReplay, conversationPatches, eventEpoch, eventSeq, flushPending, flushRetryTimers, flushing, historyRefresh, hydrated, listSeqBox, modeSyncBox, pendingLive, queueEditBox, restartPromises, resumePromises, runtimeBoxes, runtimeCounters, serverConversations, spawnPromises, syncTimers, toastBox, uiSeqBox, windowTimedOut } from "./sessionRuntime";
import { appStore, endSyncWindow, runtimeSync } from "./sessionSync";
import { createConversationActions } from "./slices/conversationActions";
import { createEventActions } from "./slices/eventActions";
import { createPromptActions } from "./slices/promptActions";
import { createSessionLifecycleActions } from "./slices/sessionLifecycleActions";
import { createSettingsActions } from "./slices/settingsActions";
import { createUiActions } from "./slices/uiActions";
import { createWorkspaceActions } from "./slices/workspaceActions";
import { streamBox, streamDeps, streamQueue, streamQueued } from "./streamBatch";
import { clients } from "./wsRegistry";
import { __resetLiveState } from "./liveState";

export type { SessionInfo } from "../transport/types";
export type { AppState, InfoResponse, ProjectEntry, ConnInfo, SettingsPatch, HistoryPage } from "./appTypes";
export { TOAST_MS } from "./sessionRuntime";
export { refreshSubagentUsage, __attachInjectionsForTest } from "./historyAttach";
export {
  __reconcileLiveForTest,
  bindLiveReconcile,
  __resetLiveReconcile,
} from "./liveReconcileStore";
export { __putClientForTest, __hasClientForTest, __clearClientsForTest } from "./wsRegistry";

const initialState = {
  info: null,
  settings: null,
  settingsSaving: false,
  claude: null,
  claudeError: null,
  sandbox: null,
  sandboxChecking: false,
  sandboxCheckError: null,
  runtimesMissing: false,
  runtimesOutdated: false,
  runtimeCoreMissing: false,
  runtimeCoreOutdated: false,
  runtimeBrowserOutdated: false,
  runtimeOfficeOutdated: false,
  diskSkills: {},
  workspaces: [],
  workspaceRoot: "",
  currentWorkspace: "",
  workspaceBusy: false,
  starting: false,
  // 历史回放在途的会话（见 `replayingHistory` 的注释）。
  replayingHistory: {},
  // 分页游标与整份轮清单，见 `historyPages` 的注释。**不进 localStorage**：
  // 它描述的是「这一份转录现在加载到哪」，刷新后重新拉首屏就对了。
  historyPages: {},
  projects: [],
  sessions: [],
  conversations: [],
  supersededConversations: [],
  activeId: null,
  items: {},
  subagentItems: {},
  subagentTokens: {},
  subagentView: null,
  perms: {},
  attention: {},
  inits: {},
  states: {},
  liveTasks: {},
  conns: {},
  blocked: {},
  queued: {},
  doneIds: {},
  modes: {},
  // null = 没在新对话页上临时选过，用设置里那一档（见 `newChatMode` 的注释）。
  newChatMode: null,
  // null = 没在新对话页上临时选过权限档位，用设置里那一份默认（见 `newChatPermission`）。
  newChatPermission: null,
  newChatWorktree: null,
  // 草稿态新对话页开着没有（见 `newChatDraft` 的注释）。首屏由 bootstrap 决定。
  newChatDraft: false,
  usage: {},
  loading: false,
  error: null,
  toast: null,
  shortcutsOpen: false,
  mentionRequest: null,
  quoteRequest: null,
  scrollRequest: null,
  focusRequest: 0,
};

export const useAppStore = create<AppState>()((set, get) => ({
  ...initialState,
  ...createUiActions(set, get),
  ...createSettingsActions(set, get),
  ...createWorkspaceActions(set, get),
  ...createSessionLifecycleActions(set, get),
  ...createConversationActions(set, get),
  ...createPromptActions(set, get),
  ...createEventActions(set, get),
}));

// 跨模块晚绑定句柄：所有模块函数都通过这里回到唯一的 useAppStore 单例，
// 与原文件里直接调用 `useAppStore.getState()` 的语义完全一致。
const applyDispatch = (sid: string, ev: WireEvent) => useAppStore.getState().applyEvent(sid, ev);
streamDeps.applyEvent = applyDispatch;
runtimeSync.applyEvent = applyDispatch;
runtimeSync.dropStreamQueue = dropStreamQueue;
appStore.getState = () => useAppStore.getState();
appStore.setState = (p) => useAppStore.setState(p);

/** 供 UI 读取当前会话连接状态。 */
export function connState(s: AppState, id: string | null): ConnInfo {
  if (!id) return { state: "idle" };
  return s.conns[id] ?? { state: "idle" };
}

export function __resetSyncState(): void {
  for (const id of [...eventSeq.keys()]) endSyncWindow(id);
  eventSeq.clear();
  eventEpoch.clear();
  appliedSeq.clear();
  pendingLive.clear();
  syncTimers.clear();
  awaitingReplay.clear();
  historyRefresh.clear();
  hydrated.clear();
  // 兜底计时器已经放行过的会话：漏清的话，下一个用例里**迟到的补发帧**会被当成
  // 「窗口被兜底冲掉了」而改走整份重放转录——而那个用例可能根本没打算测这条路径。
  windowTimedOut.clear();
  // 攒着还没落地的流式增量：漏清的话，上一个用例的增量会在下一个用例的第一次
  // set 之后突然冒出来（或者被 flush 进一个别的会话的消息流）。
  streamQueue.clear();
  streamQueued.clear();
  streamBox.flushing = false;
  // 打开中 / 重开中的会话闸门：留下一个 pending 的 promise，下一个用例走
  // 「这条已经在起了」的分支，于是根本不发请求、断言拿不到调用记录。
  resumePromises.clear();
  spawnPromises.clear();
  restartPromises.clear();
  // 正在发待发送队首：留下的标记会让下一次 flushQueued 直接 return false。
  flushing.clear();
  for (const timer of flushRetryTimers.values()) window.clearTimeout(timer);
  flushRetryTimers.clear();
  autoFlushArmed.clear();
  flushPending.clear();
  queueEditBox.queuedId = null;
  queueEditBox.sessionId = null;
  // 「这条对话最近一次审批条数推送」：列表刷新靠它比新旧，残留会让新用例的推送被旧时刻盖掉。
  attentionAt.clear();
  // 同上：在途单行补丁残留会让新用例的列表被上一轮的 live/state 覆盖。
  conversationPatches.clear();
  // 打开/新建的意图序号与「启动中」计数：不清的话序号接着上个用例长，
  // 而用例里的「本次请求序号是否过期」判定依赖它从同一起点出发。
  runtimeCounters.openSeq = 0;
  runtimeCounters.startingCount = 0;
  runtimeBoxes.createTask = null;
  runtimeBoxes.bootstrapPromise = null;
  listSeqBox.conversations = 0;
  listSeqBox.settings = 0;
  listSeqBox.includeSuperseded = false;
  serverConversations.clear();
  // 残留的会话客户端会在下一个用例的 reconcileLive 里被当成「后端没了」或反过来
  // 挡住 startSession；测试间必须清掉。
  for (const c of clients.values()) {
    try {
      c.close();
    } catch {
      // 测试清理绝不让异常冒泡
    }
  }
  clients.clear();
  modeSyncBox.task = null;
  // 几种「请某某做一件事」的请求序号：只增不减，跨用例不清没有害处，
  // 但清了才与「刚进页面」的状态一致（`scrollRequest` 这类值本身也由各用例 setState 置空）。
  uiSeqBox.subagentView = 0;
  uiSeqBox.mention = 0;
  uiSeqBox.quote = 0;
  uiSeqBox.scroll = 0;
  uiSeqBox.focus = 0;
  // 注入轮询的「正在跑」标记：残留会让下一个用例的 attachInjections 直接 return，
  // 而那个用例正是在验「轮询会不会真的等到东西」。
  injectPolls.clear();
  // toast 的计时器要真的撤销，否则它会在这个文件跑完之后还挂着一条 setTimeout。
  if (toastBox.timer !== null) {
    window.clearTimeout(toastBox.timer);
    toastBox.timer = null;
  }
  toastBox.seq = 0;
  // 安装进度轮询同理：不撤的话会继续对着（已 mock 掉的）apiFetch 打请求。
  if (runtimeBoxes.claudePollTimer !== null) {
    window.clearTimeout(runtimeBoxes.claudePollTimer);
    runtimeBoxes.claudePollTimer = null;
  }
  __resetLiveState();
  // 「页面重新可见 → 核对」那对监听：真的要解绑，否则下一个用例再挂一次就有了两份，
  // 而其中一份闭包指着上一个用例的 store 快照。
  __resetLiveReconcile();
}
