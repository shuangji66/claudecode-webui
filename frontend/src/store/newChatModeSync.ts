// 新对话页会话模式收敛与默认权限档位折算。

import { normalizeSessionMode, sessionModePref, type SessionMode } from "../lib/sessionMode";
import { newSessionPermissionMode } from "../lib/permissionModes";
import { isNewChat } from "../lib/newChat";
import { contentItemCount } from "../lib/titles";
import type { PublicSettings } from "../transport/types";
import { appStore } from "./sessionSync";
import { modeSyncBox } from "./sessionRuntime";

import type { AppState } from "./appTypes";

/**
 * 这条新对话页最终会用哪一档起进程。
 *
 * 优先级与 `createSession` 完全一致（显式参数 → `newChatMode` → 本机偏好），
 * 两处必须同源：胶囊显示的档位、发消息前那次「空壳要不要重开」的判断、
 * 真正发给后端的 `mode` 只要有一处走岔，界面就会写着极简而进程跑着全量工具。
 */
export function resolveNewChatMode(explicit?: SessionMode | null): SessionMode {
  return normalizeSessionMode(explicit ?? appStore.getState().newChatMode ?? sessionModePref());
}

/**
 * 「新建对话时用哪一档权限」：设置里**按当前沙箱开关**取对应的那一份默认。
 *
 * 两份各存各的（`permission_mode` 沙箱开 / `permission_mode_no_sandbox` 沙箱关，
 * 见 `lib/permissionModes.newSessionPermissionMode`）。折回组合档位时用它当
 * 「界面上选的那一档」，而不是硬取 `settings.permission_mode`——沙箱关着时那一份
 * 里躺着的可能是 `workspaceEdit` / `readOnly`，拿它折不出来。
 */
export function defaultPermissionModeFor(settings: PublicSettings | null | undefined): string {
  return newSessionPermissionMode(settings, settings?.sandbox_enabled ?? true);
}

/**
 * 把新对话页上刚选的那一档**立刻**落到进程上（按同一个对话 id 重开）。
 *
 * 为什么不在「发第一条消息」时才做：新对话页几乎总已经站着一条空壳——首屏
 * bootstrap 与点「+」都按「设置里那一档」把进程起好了。胶囊改档只写
 * `newChatMode`，而把 `mode` 发给后端的只有 `createSession`，那时它根本不会再跑
 * 一次：发消息走的是这条**已经在跑的标准进程**。界面写着「极简模式」，模型却能调
 * MCP——模式是 `--bare` 这种启动参数，不重开进程就等于没选。
 *
 * 放在点选的这一刻，而不是发送那一刻：用户刚在胶囊上动手，输入框立刻显示
 * 「正在启动 Claude…」，因果就贴在一起了。等到按回车才重启，第一条消息会莫名慢
 * 几秒，而用户根本不知道刚才那一下点选做了什么。
 *
 * 用 `restartSession`（同一 id）而不是 `createSession`：后者会把这条空壳当
 * 「别处的空壳」收掉再新建一条，对话 id 就变了——而草稿此刻正按这个 id 存
 * （`draftKeyFor(activeId, …)`），换 id 等于把用户刚打完的那段话弄丢。
 * 空对话本来也没有任何内容可丢，按同一 id 重开是干净的。
 *
 * 只在「还是新对话」时动手：已经有内容说明模式早就定死，那时悄悄换掉它
 * 等于把用户正在跑的对话改了形态（`isNewChat` 与居中布局、侧栏 blank 行同一套判据）。
 */
export async function applyBlankChatMode(get: () => AppState): Promise<void> {
  // 同一时刻只跑一条收敛循环：连点两档时，第二次不能另起一轮（两轮各自重开会
  // 互相把对方刚起的进程关掉，`restartSession` 的按 id 去重也挡不住这种交叉）。
  // 在跑的那一轮每轮开头都重新读「此刻用户想要哪一档」，所以后点的那一档会被
  // 它接过去——第二次调用只需要等它跑完。
  if (modeSyncBox.task) return modeSyncBox.task;
  const task = (async () => {
    /**
     * 收敛到「此刻用户想要的那一档」为止，而不是「重开一次就完事」。
     *
     * 每一轮都重新读 `newChatMode`（而不是在开头算一次 `want`）：用户可能在这一轮
     * 重启的几秒里又改了主意，按开头那份判断就会把它停在上一个档位上，而界面
     * 已经写着新的——正是这次要修的那个「界面与进程不一致」。
     *
     * 上限 3 次：每次都要先关进程再等握手，反复重试只会让用户盯着「正在启动」。
     */
    for (let attempt = 0; attempt < 3; attempt++) {
      const id = get().activeId;
      // 草稿态新对话页（没有 id、也没有进程）：模式会在 `materializeNewChat` 落地时
      // 由 `resolveNewChatMode()` 带给后端，这里什么都不用做——切档天然零成本。
      // 下面这条分支只服务**遗留空壳**（旧版本建出来的、带着活进程的那种）。
      if (!id) return;
      const conv = get().conversations.find((c) => c.id === id);
      // 只在「还是新对话」时动手：已经有内容说明模式早就定死，那时悄悄换掉它
      // 等于把用户正在跑的对话改了形态（`isNewChat` 与居中布局、侧栏 blank 行同一套判据）。
      if (!isNewChat(conv, contentItemCount(get().items[id]))) return;
      /**
       * **没有存活进程就什么都不用做**：模式是进程启动参数，没有进程就没有要改的东西。
       * 这一档会在真正起进程时带下去（`startSession` 的 `mode`，见 `sendPrompt`），
       * 所以「切档 → 再发消息」起出来的就是新那一档，中间不必为了一个还不存在的
       * 进程先 spawn 一个再重启一次。
       */
      if (!get().sessions.some((s) => s.id === id)) return;
      const want = resolveNewChatMode();
      // 空对话按约定不落元数据，那时以进程报的那份为准（与 sendPrompt 里的判断同源）。
      if (normalizeSessionMode(conv?.mode ?? get().sessions.find((s) => s.id === id)?.mode) === want) return;
      if (!(await get().restartSession(id, want))) return;
      // 重开成功也要核对**进程实际报的那一份**：老版本 claude 不认识 `--bare` 时
      // manager 会按标准模式起（见 supportsFlag），`Info.Mode` 也如实报 standard。
      // 这时界面继续写着「极简」就是骗人——下一轮的判断会再试一次，试满就报原因。
      if (resolveNewChatMode() !== want) continue; // 用户又改了：接着收敛
      const after = get().conversations.find((c) => c.id === id);
      const running = normalizeSessionMode(after?.mode ?? get().sessions.find((s) => s.id === id)?.mode);
      if (running === want) return;
      // 要的是极简 / 聊天而进程没起来那一档：重试也不会有别的结果（`--bare` 或
      // `--tools` 探测不过时 manager 恒按标准起），直接收尾报事实。用户又改主意的
      // 情形已经在上面 `resolveNewChatMode() !== want` 那一行接走了。
      if (want === "minimal" || want === "chat") break;
    }
    // 收敛不上：把**观察到的事实**说出来，别猜原因。
    //
    // 至少有两条路径会走到这里，前端分辨不出来：
    //   1. 老版本 claude 不认识 `--bare`（聊天模式还要 `--tools`），manager 按标准起
    //      （`supportsFlag`）；
    //   2. 这条对话在 `conversations.json` 里已经有记录，而后端 resume 时**记录里
    //      的模式优先于请求里的**（见 `handleCreateSession` 那段）——空对话本来按
    //      约定不落记录，但转录被删、或记录先于 mode 字段建立时会有残留。
    // 猜错原因比不说更糟：用户会去升级 claude，然后发现还是不行。
    const id = get().activeId;
    const conv = id ? get().conversations.find((c) => c.id === id) : undefined;
    const want = resolveNewChatMode();
    if (!id || normalizeSessionMode(conv?.mode ?? get().sessions.find((s) => s.id === id)?.mode) === want) return;
    appStore.setState({
      error:
        want === "minimal"
          ? "本条对话未能切换到极简模式，进程仍按标准模式运行。可新建一条对话再试；若仍不行，请在「设置 → 部署」确认 claude 版本支持 --bare"
          : want === "chat"
            ? "本条对话未能切换到聊天模式，进程仍按标准模式运行。可新建一条对话再试；若仍不行，请在「设置 → 部署」确认 claude 版本支持 --bare 与 --tools"
            : "本条对话未能切回标准模式，请新建一条对话再试",
    });
  })();
  modeSyncBox.task = task;
  try {
    await task;
  } finally {
    if (modeSyncBox.task === task) modeSyncBox.task = null;
  }
}
