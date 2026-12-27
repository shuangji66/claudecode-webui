// MCP 页「官方连接器」里的厂商 CLI 连接器行（飞书 lark-cli / 钉钉 dws）。
//
// 为什么不走 mcpConnectors 的 OAuth / Header：
//   - 这两家用的是厂商官方 CLI 而不是远程 MCP 服务：授权走 CLI 自带的设备流
//     （浏览器打开链接确认即可，不需要回调到 NAS 的某个端口，绕开 DCR 的 localhost 白名单），
//     凭据由 CLI 自己保管并自动刷新，模型经 Bash 调绝对路径执行，配合自动挂载的 SKILL.md 工作。
// - 二进制的安装/卸载统一在「设置 → 运行时」管理（本卡片不放安装与跳转按钮）：
//   未安装时本卡片只用一句话提示去运行时页安装；登录/关联应用/退出在这里做。
import { useCallback, useEffect, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { apiFetch } from "../../lib/runtime";
import { useConnectorCLIStore } from "../../store/useConnectorCLIStore";
import { Button } from "../common/Button";
import { qrSvg } from "../../lib/qr";
import { askConfirm } from "../common/SystemDialogs";

export type ConnectorCLIToolId = "lark-cli" | "dws" | "wecom-cli";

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
    id: "wecom-cli",
    title: "企业微信 CLI（wecom-cli）",
    runtimeTitleZh: "企业微信 CLI（wecom-cli）（可选）",
    desc: {
      zh: "通过企业微信官方 CLI 收发消息、查通讯录、管日程与会议、待办、邮件、微盘、文档、表格等（企业微信扫码绑定机器人，凭据自动刷新；需企业管理员允许成员创建/使用智能机器人）。",
      en: "Use the official WeCom CLI for messages, contacts, calendar, meetings, to-dos, mail, disk, docs and sheets (scan QR with WeCom to bind a bot, auto-refreshed credentials).",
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
  const sharedStatus = useConnectorCLIStore((s) => s.status);
  const loadStore = useConnectorCLIStore((s) => s.load);
  const [runtimeReg, setRuntimeReg] = useState<{ builtin: { id: string; installed: boolean; job?: { running: boolean } }[] } | null>(null);
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [botId, setBotId] = useState("");
  const [botSecret, setBotSecret] = useState("");
  const [doctorResult, setDoctorResult] = useState<{ ok: boolean; summary: { pass: number; fail: number; skip: number }; checks: { id: string; group: string; status: string; detail: string }[] } | null>(null);
  const mounted = useRef(true);

  const account = sharedStatus?.accounts.find((a) => a.tool === tool) ?? null;
  const flow = sharedStatus?.flows?.[tool] ?? null;

  const installedFromReg = runtimeReg?.builtin.find((x) => x.id === tool)?.installed;
  const accountInstalled = account ? account.installed : undefined;
  const installed = installedFromReg !== undefined ? installedFromReg : (accountInstalled ?? null);
  const runtimeRunning = Boolean(runtimeReg?.builtin.find((x) => x.id === tool)?.job?.running);

  const loadStatus = useCallback(async () => {
    await loadStore();
    try {
      const reg = await apiFetch<{ builtin: { id: string; installed: boolean; job?: { running: boolean } }[] }>("/api/runtimes/registry");
      if (mounted.current) setRuntimeReg(reg);
    } catch {
      // 忽略，保留上次 runtime 状态
    }
  }, [loadStore]);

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
        title: tool === "dws" ? t("退出当前钉钉账号？", "Sign out current DingTalk account?") : tool === "wecom-cli" ? t("解除本机企业微信授权？", "Clear local WeCom authorization?") : t("退出当前飞书账号？", "Sign out current Feishu account?"),
        message: tool === "dws"
          ? t(
              "只退出当前生效的钉钉账号（按 corpId + userId 精确退出），不影响你在其他组织或账号下的登录。",
              "Signs out only the current DingTalk profile (corpId + userId), without affecting accounts in other organizations.",
            )
          : tool === "wecom-cli"
            ? t(
                "wecom-cli 没有服务端登出命令：这里会清除本机保存的机器人授权凭据（服务器上的机器人本身仍在，如需彻底删除请到企业微信管理后台）。重新使用需要重新扫码。",
                "wecom-cli has no server-side logout command: this clears the local bot credentials on this machine (the bot itself remains on the server). You will need to scan QR again to use it.",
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

  const submitManualBot = async () => {
    setBusy(true);
    setActionError(null);
    try {
      const res = await apiFetch<{ ok: boolean; error?: string }>("/api/connector-cli/wecom/manual", {
        method: "POST",
        body: JSON.stringify({ bot_id: botId.trim(), secret: botSecret.trim() }),
      });
      if (!res.ok) {
        setActionError(res.error || t("连接失败，请检查凭据", "Connection failed — check credentials"));
      } else {
        setBotSecret("");
        setManualOpen(false);
      }
      await loadStatus();
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  const runDoctor = async () => {
    setBusy(true);
    setActionError(null);
    try {
      const res = await apiFetch<NonNullable<typeof doctorResult>>("/api/connector-cli/wecom/doctor", {
        method: "POST",
        body: "{}",
      });
      setDoctorResult(res);
    } catch (e) {
      setActionError(e instanceof Error ? e.message : String(e));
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
              : state === "unverified"
                ? t("状态待确认", "Status unknown")
                : t("读取中…", "Checking…");

  const badgeClass =
    state === "connected" && installed
      ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-950/40 dark:text-emerald-300"
      : installed && state !== "unconfigured"
        ? "bg-amber-50 text-warn dark:bg-amber-950/30"
        : "bg-panel-strong text-muted";

  // 未安装 CLI：保留基本卡片（标题 + 状态徽标 + 一句提示），不放操作按钮，也不放安装/跳转按钮。
  if (installed === false && !flowRunning) {
    return (
      <div className="rounded-xl border border-line bg-panel/40 p-2.5" data-testid={`connector-cli-${tool}`}>
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
          <span className="whitespace-nowrap text-[12.5px] font-medium text-ink">{meta.title}</span>
          <span className="shrink-0 whitespace-nowrap rounded-full bg-panel-strong px-1.5 py-0.5 text-[10px] text-muted">
            {t("CLI 未安装", "CLI not installed")}
          </span>
        </div>
        <p className="mt-1 text-[11px] leading-relaxed text-muted">
          {tool === "wecom-cli"
            ? t(
                "尚未安装该 CLI，到「设置 → 运行时」安装后即可在此连接账号。注：其技能包需从 GitHub 下载，建议先在「设置 → 加速」配置 HTTP 代理后再安装，避免技能包下载超时。",
                "Not installed yet — install it in Settings → Runtimes first. Note: its skill pack downloads from GitHub, so configure an HTTP proxy under Settings → Speed before installing to avoid download timeouts.",
              )
            : t("尚未安装该 CLI，到「设置 → 运行时」安装后即可在此连接账号。", "This CLI is not installed yet. Install it under Settings → Runtimes to connect an account here.")}
        </p>
      </div>
    );
  }

  return (
    <div className="rounded-xl border border-line bg-panel/40 p-2.5" data-testid={`connector-cli-${tool}`}>
      {/* 标题 + 徽标一行，操作按钮独立一行换行排列：不把按钮塞进标题右侧 shrink-0 容器（窄屏会把标题挤成竖排）。 */}
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="whitespace-nowrap text-[12.5px] font-medium text-ink">{meta.title}</span>
        <span className={`shrink-0 whitespace-nowrap rounded-full px-1.5 py-0.5 text-[10px] ${badgeClass}`}>{badgeText}</span>
        {account?.user_name && (
          <span className="min-w-0 truncate text-[11px] text-muted" title={`${account.user_name}${account.corp_name ? `（${account.corp_name}）` : ""}`}>
            {account.user_name}
            {account.corp_name ? `（${account.corp_name}）` : ""}
          </span>
        )}
      </div>
      <p className="mt-1 text-[11px] leading-relaxed text-muted">{t(meta.desc.zh, meta.desc.en)}</p>

      <div className="mt-2 flex flex-wrap items-center gap-1.5">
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
                {tool === "dws" ? t("连接钉钉", "Connect DingTalk") : tool === "wecom-cli" ? t("连接企业微信", "Connect WeCom") : t("登录", "Sign in")}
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
            {state === "connected" && tool === "wecom-cli" && (
              <Button size="sm" variant="secondary" disabled={busy} onClick={() => void runAuthConfirmed("sign_in", t("重新扫码会绑定新的企业微信机器人，并替换当前绑定的机器人。", "Scanning a new QR code binds a different WeCom bot and replaces the current one."))}>
                {t("更换机器人", "Change bot")}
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
        {tool === "wecom-cli" && installed && !flowRunning && (
          <>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setManualOpen((v) => !v)}>
              {manualOpen ? t("收起手动填写", "Hide manual form") : t("填 Bot ID / Secret", "Use Bot ID / Secret")}
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => void runDoctor()}>
              {t("自检", "Doctor")}
            </Button>
          </>
        )}
        {installed && (
          <Button size="sm" variant="ghost" disabled={busy || flowRunning} onClick={() => void loadStatus()}>
            {t("刷新", "Refresh")}
          </Button>
        )}
      </div>

      {flowRunning && (
        <div className="mt-2 space-y-1.5 rounded-lg bg-canvas/70 px-2.5 py-2 text-[11.5px]">
          <div className="text-muted">
            {flow.kind === "link_app"
              ? t("打开下面的链接完成飞书应用配置（手机或电脑浏览器均可）：", "Open the link below to finish app setup (phone or desktop browser):")
              : tool === "wecom-cli"
                ? t("请用企业微信 App 扫描下方二维码（或点击链接）完成授权：", "Scan the QR code below with the WeCom app (or open the link) to authorize:")
                : t("打开下面的链接并确认授权（手机或电脑浏览器均可，无需回调到本机）：", "Open the link below and approve (works on any device, no localhost callback):")}
          </div>
          {tool === "wecom-cli" && flow.auth_url && (
            <div
              className="w-fit rounded-lg border border-line bg-white p-2 text-ink [&>svg]:h-36 [&>svg]:w-36"
              // 与 BOT 扫码弹窗同一来源（lib/qr.ts 的 qrSvg）：几何 SVG 由链接字符串本地生成
              // eslint-disable-next-line react/no-danger
              dangerouslySetInnerHTML={{ __html: qrSvg(flow.auth_url) }}
            />
          )}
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
      {tool === "wecom-cli" && manualOpen && !flowRunning && (
        <div className="mt-2 space-y-1.5 rounded-lg bg-canvas/70 p-2 text-[11px]">
          <p className="text-muted">
            {t("适合不方便扫码、已有现成机器人凭据的场景：在企业微信「智能机器人」详情页复制 Bot ID 与 Secret 填入。会替换当前本机绑定的机器人。", "For when you already have bot credentials instead of scanning: copy Bot ID and Secret from the WeCom Smart Bot page. Replaces the current local bot.")}
          </p>
          <input
            className="w-full rounded-md border border-line-strong bg-canvas px-2 py-1 font-mono text-[11.5px] text-ink outline-none focus:border-brand/60"
            placeholder="Bot ID"
            value={botId}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setBotId(e.target.value)}
          />
          <input
            type="password"
            className="w-full rounded-md border border-line-strong bg-canvas px-2 py-1 font-mono text-[11.5px] text-ink outline-none focus:border-brand/60"
            placeholder="Secret"
            value={botSecret}
            autoComplete="off"
            onChange={(e) => setBotSecret(e.target.value)}
          />
          <div className="flex items-center gap-1.5 pt-0.5">
            <Button size="sm" variant="primary" disabled={busy || !botId.trim() || !botSecret.trim()} onClick={() => void submitManualBot()}>
              {busy ? t("连接中…", "Connecting…") : t("验证并连接", "Verify & connect")}
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => { setManualOpen(false); setBotSecret(""); }}>
              {t("取消", "Cancel")}
            </Button>
          </div>
        </div>
      )}

      {tool === "wecom-cli" && doctorResult && (
        <div className="mt-2 rounded-lg bg-canvas/70 px-2.5 py-1.5 text-[11px] leading-relaxed">
          <div className="flex items-center justify-between gap-2">
            <span className={doctorResult.ok ? "text-emerald-600 dark:text-emerald-400" : "text-warn"}>
              {doctorResult.ok
                ? t(`自检通过（${doctorResult.summary.pass} 项正常，${doctorResult.summary.skip} 项跳过）`, `Doctor passed (${doctorResult.summary.pass} ok, ${doctorResult.summary.skip} skipped)`)
                : t(`自检发现 ${doctorResult.summary.fail} 项异常（共 ${doctorResult.summary.pass} 项正常）`, `Doctor found ${doctorResult.summary.fail} issue(s)`)}
            </span>
            <button type="button" className="text-muted underline" onClick={() => setDoctorResult(null)}>{t("关闭", "Dismiss")}</button>
          </div>
          {doctorResult.checks.filter((c) => c.status !== "PASS").length > 0 && (
            <ul className="mt-1 space-y-0.5 text-warn">
              {doctorResult.checks.filter((c) => c.status !== "PASS").map((c) => (
                <li key={c.id} className="break-words">[{c.group}] {c.detail}</li>
              ))}
            </ul>
          )}
        </div>
      )}

      {actionError && <p className="mt-1.5 break-words text-[10.5px] text-warn">{actionError}</p>}
      {account?.note && <p className="mt-1 text-[10.5px] text-faint">{account.note}</p>}
    </div>
  );
}
