// 系统通道（不带会话 id 的 /ws）连接与事件白名单转发。

import { ClaudeClient, SYSTEM_RETRY } from "../transport/client";
import { attachGitWatchVisibility, bindGitWatchSender, notifyGitChanged, sendGitWatch, watchedGitCwds } from "./gitWatch";
import { useScheduleStore } from "./useScheduleStore";
import { useTurnResumeStore } from "./useTurnResumeStore";
import { token } from "./appStorage";
import { sysChanBox } from "./wsRegistry";
import { runtimeSync, appStore } from "./sessionSync";

/** 打开系统通道（幂等）。系统通道只收应用级事件（claude 更新、对话列表变化），事件交给 applyEvent 统一处理。 */
export function openSystemChannel(): void {
  if (sysChanBox.client) return;
  let firstOpen = true;
  const client = new ClaudeClient("", token(), {
    // 只放行应用级事件：别的 kind 落到 applyEvent 会带着空 sid 写进各会话的桶里。
    onEvent: (ev) => {
      // 自动化任务可能在没人看屏幕时新建对话，这里收到就刷新列表。
      // `session.attention` 也要放行：那条载荷自带会话 id，与「打开着哪条」无关。
      if (
        ev.kind === "claude.update" ||
        ev.kind === "conversations.changed" ||
        ev.kind === "conversation.title" ||
        ev.kind === "conversation.worktree" ||
        ev.kind === "conversation.mode" ||
        // 「用户的最后一句消息时间推进了」：别的设备 / IM 机器人 / 定时任务往已有
        // 对话里发消息时，侧栏那一行要立刻按新时间重排（折叠在「展开其余」里也要
        // 跳到顶部），不能等本轮结束的整份列表刷新。
        ev.kind === "conversation.activity" ||
        ev.kind === "conversation.state" ||
        // 「这条对话还有几个后台活在跑」：主任务收尾后子代理仍在跑时，`state` 已经
        // 回到 ready，侧栏那一行只能靠这条把转圈点上 / 收掉（见 conversationStatus）。
        ev.kind === "conversation.agents" ||
        // host 结算后的用量投影（上下文占用 / 会话累计 / decode 速度）。
        ev.kind === "conversation.usage" ||
        ev.kind === "git.changed" ||
        ev.kind === "session.attention" ||
        ev.kind === "settings.changed" ||
        // 「自动化任务列表变了」：别的设备增删改、到点投递记账、模型通过
        // mcp-ccweb 建任务，都要让开着这一页的设备重拉一次（见坑库 schedule-titles）。
        ev.kind === "schedules.changed" ||
        // 上次被中断会话的候选变化（别的设备忽略/继续了其中几条，或本条会话开始新回合自动出列）。
        ev.kind === "turnresume.changed" ||
        ev.kind === "queue.changed" ||
        // 模型 terminal_open 打开的 agent 终端：载荷自带对话 id，切到那条对话时补开标签。
        ev.kind === "terminal.open" ||
        // 模型通过 runtime_register 注册、或别的设备删了运行时：重拉运行时注册表。
        ev.kind === "runtimes.changed"
      ) {
        runtimeSync.applyEvent("", ev);
      }
    },
    onStatus: (status) => {
      if (status !== "open") return;
      // 服务端的订阅跟着连接走，旧连接一断就没了：每次连上都要把发送函数重新
      // 绑给这条连接，再整份补发一次（`sent` 集合在断开时已经清空）。
      bindGitWatchSender((cmd) => client.send(cmd));
      sendGitWatch(true);
      // 首次连接后的状态由 bootstrap 自己拉；重连成功后补一次——断线期间可能有新版，
      // 也可能有自动化任务新建/跑完了一条对话（不补拉的话侧栏停在「新对话 + 转圈」）。
      if (firstOpen) {
        firstOpen = false;
        return;
      }
      void appStore.getState().loadClaudeStatus();
      void appStore.getState().refreshConversations();
      // 断线期间别的设备改的设置（新增提供商 / 换模型）不会有推送补上，重连后补拉一次。
      void appStore.getState().loadSettings();
      // 自动化任务同理：断线期间的增删改与投递记账都不会补推。
      void useScheduleStore.getState().load();
      void useTurnResumeStore.getState().load();
      // 待发送队列在断线期间可能被别的设备改 / 被后端自动投递：重拉本地已知有队列或正打开的那条。
      const active = appStore.getState().activeId;
      const known = new Set(Object.keys(appStore.getState().queued));
      if (active) known.add(active);
      for (const sid of known) void appStore.getState().loadQueued(sid);
      // 断线期间的仓库变化不会有推送补上，重新连上时主动把每个订阅的仓库刷一次。
      for (const cwd of watchedGitCwds()) notifyGitChanged(cwd);
    },
    // 系统通道不设次数上限：它跟对话无关，长期离线（NAS 关机、手机在飞行模式）时
    // 也必须在恢复之后自己接上，否则「有新版本 / 别的设备新建了对话」永远收不到。
    // **会话通道现在也是无限的**（见 `SESSION_RETRY`）：那条的「用尽即停」原本靠一条
    // 早就被删掉的红条兜着，剩下的只有「永远不再重试」。界面的正确性改由
    // `reconcileLive` 用 HTTP 负责，WS 只管实时流。
  }, SYSTEM_RETRY);
  sysChanBox.client = client;
  client.connect();
  // 可见性只在系统通道打开后才有意义（订阅本身挂在它上面）：挂一次，进程内常驻。
  attachGitWatchVisibility();
}
