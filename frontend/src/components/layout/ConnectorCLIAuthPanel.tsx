// MCP 页「官方连接器」里的厂商 CLI 连接器行（飞书 lark-cli / 钉钉 dws）。
//
// 为什么不走 mcpConnectors 的 OAuth / Header：
//   - 这两家用的是厂商官方 CLI 而不是远程 MCP 服务：授权走 CLI 自带的设备流
//     （浏览器打开链接确认即可，不需要回调到 NAS 的某个端口，绕开 DCR 的 localhost 白名单），
//     凭据由 CLI 自己保管并自动刷新，模型经 Bash 调绝对路径执行，配合自动挂载的 SKILL.md 工作。
// - 运行时安装只在「未安装」时出现；登录/关联应用/退出在这里做，「管理运行时」跳到「设置 → 运行时」。
import { useCallback, useEffect, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { apiFetch } from "../../lib/runtime";
import { openAppSettings } from "../../lib/openSettings";
import { Button } from "../common/Button";
import { askConfirm } from "../common/SystemDialogs";
import type {
  ConnectorCLIAccount,
  ConnectorCLIFlow,
  ConnectorCLIStatus,
} from "../../transport/types";

export type ConnectorCLIToolId = "lark-cli" | "dws";

/** 运行时内置 id 是否属于官方连接器里的 CLI。 */
export function isConnectorCLIRuntime(id: string): id is ConnectorCLIToolId {
  return CONNECTOR_CLI_ITEMS.some((i) => i.id === id);
}

/** CLI 连接器静态目录（对应运行时页内置项 id）。 */
export const CONNECTOR_CLI_ITEMS: { id: ConnectorCLIToolId; title: string; runtimeTitleZh: string; desc: { zh: string; en: string } }[] = [
  {
    id: "lark-cli",
    title: "飞书 CLI（lark-cli）",
    runtimeTitleZh: "飞书 CLI（lark-cli）（可选）",
    desc: {
      zh: "通过飞书官方 CLI 操作云文档、多维表格、电子表格、消息、日历、邮件、审批等（技能自动挂载，走设备流授权，不受 2 小时 Token 过期困扰）。",
      en: "Use the official Feishu/Lark CLI for docs, Base, sheets, messages, calendar, mail and approvals (auto-installed skill, device-flow sign-in, no 2-hour token expiry).",
    },
  },
  {
    id: "dws",
    title: "钉钉 CLI（dws）",
    runtimeTitleZh: "钉钉 CLI（dws）（可选）",
    desc: {
      zh: "通过钉钉官方 Workspace CLI 操作日程、待办、群聊、通讯录、文档、钉盘、知识库、AI 表格、邮箱、听记、审批等（需组织管理员开启 CLI 访问权限）。",
      en: "Use the official DingTalk Workspace CLI for calendar, tasks, chats, contacts, docs, drive, wiki, AI tables, mail, minutes and approvals (org admin must enable CLI access).",
    },
  },
];

export function ConnectorCLIAuthRow({ tool }: { tool: ConnectorCLIToolId }) {
  const t = useT();
  const meta = CONNECTOR_CLI_ITEMS.find((i) => i.id === tool)!;
  const [installed, setInstalled] = useState<boolean | null>(null);
  const [runtimeRunning, setRuntimeRunning] = useState(false);
  const [account, setAccount] = useState<ConnectorCLIAccount | null>(null);
  const [flow, setFlow] = useState<ConnectorCLIFlow | null>(null);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  // 用户点过登录/关联并离开页面后又回来时，流程状态也要能看到（后端存了最近一次的 flow）。
  const mounted = useRef(true);

  const loadStatus = useCallback(async () => {
    try {
      const [st, reg] = await Promise.all([
        apiFetch<ConnectorCLIStatus>("/api/connector-cli"),
        apiFetch<{ builtin: { id: string; installed: boolean; job?: { running: boolean } }[] }>("/api/runtimes/registry"),
      ]);
      if (!mounted.current) return;
      setAccount(st.accounts.find((a) => a.tool === tool) ?? null);
      setFlow(st.flows?.[tool] ?? null);
      const b = reg.builtin.find((x) => x.id === tool);
      setInstalled(Boolean(b?.installed));
      setRuntimeRunning(Boolean(b?.job?.running));
    } catch {
      // 读取失败只保留上次状态
    }
  }, [tool]);

  useEffect(() => {
    mounted.current = true;
    void loadStatus();
    return () => {
      mounted.current = false;
    };
  }, [loadStatus]);

  const flowRunning = flow?.phase === "running";
  // 轮询判据：有授权流程在跑、运行时在下载安装、初始未加载，或后台正在首次查询账号状态
  // （后端首查改异步返回 checking，不轮询的话卡片会永远停在「读取中…」）。
  const shouldPoll = flowRunning || runtimeRunning || installed === null;
  const checkingAccount = account?.state === "checking";
  useEffect(() => {
    if (!checkingAccount) return;
    // checking 最多轮询 15 秒（7~8 次），超时停住等用户手动刷新或焦点切回，防服务端永不返回时无限轮询。
    const timer = setInterval(() => void loadStatus(), 2000);
    const stop = setTimeout(() => clearInterval(timer), 15_000);
    return () => {
      clearInterval(timer);
      clearTimeout(stop);
    };
  }, [checkingAccount, loadStatus]);
  useEffect(() => {
    if (!shouldPoll) return;
    const timer = setInterval(() => void loadStatus(), 2000);
    return () => clearInterval(timer);
  }, [shouldPoll, loadStatus]);

  // 页面重新获得焦点 / 从授权页回来：补查一次账号状态
  useEffect(() => {
    const onVis = () => {
      if (document.visibilityState === "visible") void loadStatus();
    };
    window.addEventListener("focus", loadStatus);
    document.addEventListener("visibilitychange", onVis);
    return () => {
      window.removeEventListener("focus", loadStatus);
      document.removeEventListener("visibilitychange", onVis);
    };
  }, [loadStatus]);

  const installRuntime = async () => {
    setBusy(true);
    setActionError(null);
    try {
      await apiFetch("/api/runtimes/builtin/install", {
        method: "POST",
        body: JSON.stringify({ id: tool }),
      });
      setRuntimeRunning(true);
      await loadStatus();
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const runAuthConfirmed = async (kind: "link_app" | "sign_in" | "sign_out", extraNote?: string) => {
    if (kind === "link_app") {
      const ok = await askConfirm({
        title: t("关联 / 更换飞书应用？", "Link or change Feishu app?"),
        message: t(
          "这会运行 lark-cli config init --new 并替换当前 lark-cli 关联的应用配置。原应用关联下的登录态会被替换（不影响你的飞书账号本身）。",
          "This runs lark-cli config init --new and replaces the linked app configuration for lark-cli. Existing sign-ins under the previous app are replaced (your Feishu account itself is unaffected).",
        ) + (extraNote ? "\n" + extraNote : ""),
        confirmText: t("继续关联", "Continue"),
      });
      if (!ok) return;
    } else if (kind === "sign_out") {
      const ok = await askConfirm({
        title: tool === "dws" ? t("退出当前钉钉账号？", "Sign out current DingTalk account?") : t("退出当前飞书账号？", "Sign out current Feishu account?"),
        message: tool === "dws"
          ? t(
              "只退出当前生效的钉钉账号（按 corpId + userId 精确退出），不影响你在其他组织或账号下的登录。",
              "Signs out only the current DingTalk profile (corpId + userId), without affecting accounts in other organizations.",
            )
          : t(
              "会清除 lark-cli 当前已登录用户的访问凭据，需要重新扫码授权才能再次使用。",
              "Clears the current lark-cli user credentials. You will need to authorize again to use it.",
            ),
        confirmText: t("退出登录", "Sign out"),
        danger: true,
      });
      if (!ok) return;
    } else if (extraNote) {
      // 已登录时「添加 / 切换账号」提示多账号语义
      const ok = await askConfirm({
        title: t("添加或切换钉钉账号？", "Add or switch DingTalk account?"),
        message: extraNote,
        confirmText: t("去授权", "Authorize"),
      });
      if (!ok) return;
    }
    await runAuth(kind);
  };

  const runAuth = async (kind: "link_app" | "sign_in" | "sign_out") => {
    setBusy(true);
    setActionError(null);
    try {
      await apiFetch("/api/connector-cli/auth", {
        method: "POST",
        body: JSON.stringify({ tool, kind }),
      });
      await loadStatus();
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const cancelAuth = async () => {
    setBusy(true);
    try {
      await apiFetch("/api/connector-cli/auth/cancel", {
        method: "POST",
        body: JSON.stringify({ tool }),
      });
      await loadStatus();
    } finally {
      setBusy(false);
    }
  };

  const copyLink = async (url: string) => {
    try {
      await navigator.clipboard.writeText(url);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setActionError(t("复制失败，请长按链接手动复制", "Copy failed — copy the URL manually"));
    }
  };

  const state = account?.state ?? (installed ? "checking" : "not_installed");
  const badgeText =
    !installed && installed !== null
      ? t("未安装 CLI", "CLI not installed")
      : runtimeRunning
        ? t("正在安装…", "Installing…")
        : state === "connected"
          ? t("已登录", "Signed in")
          : state === "unconfigured"
            ? t("未关联应用", "App not linked")
            : state === "signed_out"
              ? t("未登录", "Signed out")
              : t("读取中…", "Checking…");

  const badgeClass =
    state === "connected" && installed
      ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-950/40 dark:text-emerald-300"
      : installed && state !== "unconfigured"
        ? "bg-amber-50 text-warn dark:bg-amber-950/30"
        : "bg-panel-strong text-muted";

  return (
    <div className="rounded-xl border border-line bg-panel/40 p-2.5" data-testid={`connector-cli-${tool}`}>
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[12.5px] font-medium text-ink">{meta.title}</span>
            <span className={`rounded-full px-1.5 py-0.5 text-[10px] ${badgeClass}`}>{badgeText}</span>
            {account?.user_name && (
              <span className="text-[11px] text-muted">
                {account.user_name}
                {account.corp_name ? `（${account.corp_name}）` : ""}
              </span>
            )}
          </div>
          <p className="mt-0.5 text-[11px] leading-relaxed text-muted">{t(meta.desc.zh, meta.desc.en)}</p>
        </div>

        <div className="flex shrink-0 flex-wrap items-center justify-end gap-1.5">
          {installed === false && (
            <Button size="sm" variant="primary" disabled={busy || runtimeRunning} onClick={() => void installRuntime()}>
              {runtimeRunning ? t("安装中…", "Installing…") : t("安装", "Install")}
            </Button>
          )}
          {installed && !flowRunning && (
            <>
              {tool === "lark-cli" && state === "unconfigured" && (
                <Button size="sm" variant="primary" disabled={busy} onClick={() => void runAuthConfirmed("link_app")}>
                  {t("关联应用", "Link app")}
                </Button>
              )}
              {tool === "lark-cli" && state !== "unconfigured" && state !== "checking" && (
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => void runAuthConfirmed("link_app")}>
                  {t("更换应用", "Change app")}
                </Button>
              )}
              {(state === "signed_out" || state === "unverified") && (
                <Button size="sm" variant="primary" disabled={busy} onClick={() => void runAuthConfirmed("sign_in")}>
                  {tool === "dws" ? t("连接钉钉", "Connect DingTalk") : t("登录", "Sign in")}
                </Button>
              )}
              {state === "connected" && tool === "dws" && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={busy}
                  onClick={() =>
                    void runAuthConfirmed(
                      "sign_in",
                      t(
                        "dws 支持同时保留多个组织/账号的登录。完成新授权后，新账号会成为当前默认账号；旧账号仍保留在 profile 列表中。",
                        "dws keeps multiple accounts signed in. After authorizing, the new account becomes the active default; previous accounts stay in the profile list.",
                      ),
                    )
                  }
                >
                  {t("添加 / 切换账号", "Add / switch account")}
                </Button>
              )}
              {state === "connected" && (
                <Button size="sm" variant="ghost" disabled={busy} onClick={() => void runAuthConfirmed("sign_out")}>
                  {t("退出登录", "Sign out")}
                </Button>
              )}
            </>
          )}
          {flowRunning && (
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void cancelAuth()}>
              {t("取消授权", "Cancel")}
            </Button>
          )}
          {installed && (
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void loadStatus()}>
              {t("刷新状态", "Refresh")}
            </Button>
          )}
          {installed !== null && (
            <Button size="sm" variant="ghost" onClick={() => openAppSettings("runtimes")}>
              {t("CLI 管理", "CLI settings")}
            </Button>
          )}
        </div>
      </div>

      {flowRunning && (
        <div className="mt-2 space-y-1.5 rounded-lg bg-canvas/70 px-2.5 py-2 text-[11.5px]">
          <div className="text-muted">
            {flow.kind === "link_app"
              ? t("打开下面的链接完成飞书应用配置（手机或电脑浏览器均可）：", "Open the link below to finish app setup (phone or desktop browser):")
              : t("打开下面的链接并确认授权（手机或电脑浏览器均可，无需回调到本机）：", "Open the link below and approve (works on any device, no localhost callback):")}
          </div>
          {flow.auth_url ? (
            <div className="flex flex-wrap items-center gap-2">
              <a
                href={flow.auth_url}
                target="_blank"
                rel="noopener noreferrer"
                className="font-medium text-brand underline underline-offset-2 break-all"
              >
                {t("打开授权页面", "Open authorization page")}
              </a>
              <Button size="sm" variant="ghost" onClick={() => void copyLink(flow.auth_url!)}>
                {copied ? t("已复制", "Copied") : t("复制链接", "Copy link")}
              </Button>
              {flow.user_code && <span className="font-mono text-[11px] text-muted">code: {flow.user_code}</span>}
            </div>
          ) : (
            <div className="text-faint">{t("正在获取授权链接…", "Fetching authorization link…")}</div>
          )}
        </div>
      )}

      {!flowRunning && flow?.phase === "done" && flow.message && (
        <p className="mt-1.5 text-[10.5px] text-emerald-600 dark:text-emerald-400">{flow.message}</p>
      )}
      {!flowRunning && flow?.phase === "error" && flow.error && (
        <div className="mt-1.5 space-y-1 text-[11px] leading-relaxed text-warn">
          <p className="break-words">{flow.error}</p>
          {flow.admin_url && (
            <p>
              <a href={flow.admin_url} target="_blank" rel="noopener noreferrer" className="text-brand underline underline-offset-2">
                {t("打开钉钉开发者后台「CLI 访问管理」", "Open DingTalk developer settings (CLI access)")}
              </a>
            </p>
          )}
        </div>
      )}
      {actionError && <p className="mt-1.5 break-words text-[10.5px] text-warn">{actionError}</p>}
      {account?.note && <p className="mt-1 text-[10.5px] text-faint">{account.note}</p>}
    </div>
  );
}
