import { useCallback, useEffect, useState } from "react";
import { useAppStore } from "../../store/useAppStore";
import { useSidebarStore } from "../../store/useSidebarStore";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import {
  forgeLoginToken,
  forgeLogout,
  forgeOpenWebLoginTerminal,
  type ForgeToolStatus,
  type HostAuth,
} from "../../lib/forge";
import { SettingRow } from "../layout/settings/Section";
import { invalidateForgeAuth, refreshForgeAuth, useForgeAuthStatus } from "../../lib/forgeAuth";
import { openAppSettings } from "../../lib/openSettings";
import { Button } from "../common/Button";
import { Select } from "../common/Select";
import { askConfirm } from "../common/SystemDialogs";
import { IconCheck, IconDownload, IconExternal, IconRefresh, IconTrash } from "../common/Icons";

function StatusPill({ host }: { host: HostAuth }) {
  const t = useT();
  if (host.logged_in) {
    return (
      <span className="inline-flex items-center gap-1 rounded-full bg-ok/10 px-2 py-0.5 text-[11px] text-ok">
        <IconCheck size={11} />
        {t("已登录", "Signed in")}
      </span>
    );
  }
  return (
    <span className="inline-flex rounded-full bg-warn/10 px-2 py-0.5 text-[11px] text-warn">
      {t("未登录", "Signed out")}
    </span>
  );
}

function ToolAuthSection({
  title,
  tool,
  status,
  enabled,
  saving,
  onToggleEnabled,
  onChanged,
}: {
  title: string;
  tool: "gh" | "glab";
  status: ForgeToolStatus | undefined;
  enabled: boolean;
  saving: boolean;
  onToggleEnabled: (next: boolean) => void;
  onChanged: () => void;
}) {
  const t = useT();
  const showToast = useAppStore((s) => s.showToast);
  const activeId = useAppStore((s) => s.activeId);
  const currentWorkspace = useAppStore((s) => s.currentWorkspace);
  const requestOpenTerminal = useSidebarStore((s) => s.requestOpenTerminal);

  const [hostInput, setHostInput] = useState(tool === "gh" ? "github.com" : "gitlab.com");
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [addOpen, setAddOpen] = useState(false);
  const [authMethod, setAuthMethod] = useState<"token" | "web">("token");
  // 针对哪个已存在主机重新登录（null = 新增/首次登录）
  const [targetHost, setTargetHost] = useState<string | null>(null);

  const openLoginFormFor = (host: string | null) => {
    setTargetHost(host);
    if (host) setHostInput(host);
    setError("");
    setToken("");
    setAddOpen(true);
  };

  const doTokenLogin = async (host: string) => {
    const h = host.trim();
    if (!h || !token.trim()) return;
    setBusy(true);
    setError("");
    try {
      await forgeLoginToken(tool, h, token);
      setToken("");
      setAddOpen(false);
      setTargetHost(null);
      onChanged();
      showToast(t("已登录", "Signed in"));
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const doWebLogin = async (host: string) => {
    setBusy(true);
    setError("");
    try {
      const info = await forgeOpenWebLoginTerminal(tool, host, currentWorkspace);
      requestOpenTerminal(activeId ?? "", info.id, info.title || `${title} 登录`);
      setAddOpen(false);
      setTargetHost(null);
      showToast(
        t(
          "已在右侧栏打开登录终端，请按提示在浏览器完成授权",
          "Opened a login terminal in the sidebar; follow the prompt to authorize in a browser",
        ),
      );
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const doLogout = async (host: string) => {
    const ok = await askConfirm({
      title: t("退出登录？", "Sign out?"),
      message: t(`将移除 ccweb 托管 ${tool} 在 ${host} 上保存的登录凭据。`, `Removes stored credentials for ${host} from ccweb-managed ${tool}.`),
      danger: true,
      confirmText: t("退出登录", "Sign out"),
    });
    if (!ok) return;
    setBusy(true);
    setError("");
    try {
      await forgeLogout(tool, host);
      onChanged();
      showToast(t("已退出登录", "Signed out"));
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy(false);
    }
  };

  const openRuntimes = () => openAppSettings("runtimes");

  const installed = status?.installed === true;

  return (
    <div className="mb-4 rounded-lg border border-line p-2.5">
      <SettingRow
        title={title}
        desc={
          installed
            ? t("启用后，Git 面板会跟踪该平台的变更请求。", "When enabled, the Git panel tracks change requests from this provider.")
            : t("需先在「设置 → 运行时」安装 CLI 后才能开启。", "Install the CLI under Settings → Runtimes before enabling.")
        }
      >
        <Select
          variant="pill"
          ariaLabel={title}
          value={enabled && installed ? "on" : "off"}
          options={[
            { value: "on", label: installed ? t("启用", "On") : t("启用（需先安装）", "On (requires install)") },
            { value: "off", label: t("关闭", "Off") },
          ]}
          menuWidth={150}
          disabled={saving || (!installed && !enabled)}
          onChange={(v) => {
            if (v === "on" && !installed) {
              showToast(t("请先安装命令行工具再开启", "Please install the CLI tool before enabling"));
              return;
            }
            onToggleEnabled(v === "on");
          }}
        />
      </SettingRow>

      {!installed ? (
        <div className="mt-2 flex items-center justify-between gap-2 rounded-md bg-panel-strong/50 px-2.5 py-2 text-[11.5px] text-muted">
          <span>
            {tool === "gh" ? "gh" : "glab"} {t("尚未安装", "is not installed")}
          </span>
          <Button size="sm" variant="secondary" icon={<IconDownload size={12} />} onClick={openRuntimes}>
            {t("去运行时页安装", "Go to Runtimes")}
          </Button>
        </div>
      ) : (
        <div className="mt-2 space-y-2">
          <div className="flex flex-wrap items-center gap-1.5">
            {status?.version && <span className="text-[11px] text-faint">v{status.version}</span>}
            {(status?.hosts ?? []).length === 0 && (
              <span className="text-[11.5px] text-muted">{t("还没有登录任何主机", "No signed-in hosts yet")}</span>
            )}
          </div>

          {(status?.hosts ?? []).map((h) => (
            <div key={h.host} className="rounded-md border border-line/80 px-2.5 py-2">
              <div className="flex items-center justify-between gap-2">
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <StatusPill host={h} />
                    {h.user && <span className="truncate text-[12.5px] font-medium text-ink">@{h.user}</span>}
                    <span className="truncate text-[11px] text-muted">{h.host}</span>
                  </div>
                  {h.error && (
                    <p className="mt-1 break-all text-[10.5px] leading-snug text-faint" title={h.error}>
                      {h.error}
                    </p>
                  )}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                  <Button size="sm" variant="ghost" disabled={busy} onClick={() => openLoginFormFor(h.host)}>
                    {t("重新登录", "Re-login")}
                  </Button>
                  {h.logged_in && (
                    <Button size="sm" variant="ghost" disabled={busy} icon={<IconTrash size={12} />} onClick={() => void doLogout(h.host)}>
                      {t("登出", "Log out")}
                    </Button>
                  )}
                </div>
              </div>
            </div>
          ))}

          {/* 新增主机 / 首次登录入口：已登录主机后默认收起，可点击反复展开/收起 */}
          {((status?.hosts ?? []).some((h) => h.logged_in) || addOpen) ? (
            <button
              type="button"
              onClick={() => setAddOpen((v) => !v)}
              className="text-[11.5px] text-muted hover:text-brand"
              aria-expanded={addOpen}
            >
              {addOpen
                ? `− ${t("收起", "Collapse")}`
                : `+ ${t("添加主机", "Add host")}`}
            </button>
          ) : null}
          {(addOpen || !(status?.hosts ?? []).some((h) => h.logged_in)) && (
          <div className="space-y-2 rounded-md bg-panel-strong/30 p-2">
            <div className="flex items-center justify-between gap-2">
              <div className="inline-flex rounded-md bg-canvas p-0.5" role="tablist" aria-label={t("登录方式", "Sign-in method")}>
                <button
                  type="button"
                  role="tab"
                  aria-selected={authMethod === "token"}
                  onClick={() => setAuthMethod("token")}
                  className={`rounded px-2 py-0.5 text-[11px] ${authMethod === "token" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"}`}
                >
                  {t("Token 登录", "Token")}
                </button>
                <button
                  type="button"
                  role="tab"
                  aria-selected={authMethod === "web"}
                  onClick={() => setAuthMethod("web")}
                  className={`rounded px-2 py-0.5 text-[11px] ${authMethod === "web" ? "bg-panel-strong font-medium text-ink" : "text-muted hover:text-ink"}`}
                >
                  {tool === "gh" ? t("浏览器授权", "Browser") : t("设备码授权", "Device code")}
                </button>
              </div>
              {targetHost && (
                <button
                  type="button"
                  onClick={() => {
                    setTargetHost(null);
                    setHostInput(tool === "gh" ? "github.com" : "gitlab.com");
                  }}
                  className="text-[10.5px] text-muted hover:text-brand"
                >
                  {t("改为新增主机", "Add instead")}
                </button>
              )}
            </div>

            <div className="flex items-center gap-1.5">
              <span className="shrink-0 text-[11px] text-muted">{t("主机", "Host")}</span>
              <input
                type="text"
                aria-label={t("代码托管主机", "Hosting host")}
                value={hostInput}
                onChange={(e) => setHostInput(e.target.value)}
                placeholder={tool === "gh" ? "github.com 或企业主机" : "gitlab.com 或自建主机"}
                className="min-w-0 flex-1 rounded-md border border-line-strong bg-canvas px-2 py-1 text-[11.5px] text-ink outline-none"
              />
            </div>

            {authMethod === "token" ? (
              <div className="flex gap-1.5">
                <input
                  type="password"
                  value={token}
                  onChange={(e) => setToken(e.target.value)}
                  placeholder={
                    tool === "gh"
                      ? t("Personal Access Token（scope: repo）", "Personal Access Token (scope: repo)")
                      : t("Personal Access Token（scope: api）", "Personal Access Token (scope: api)")
                  }
                  autoComplete="off"
                  className="min-w-0 flex-1 rounded-md border border-line-strong bg-canvas px-2 py-1 text-[11.5px] text-ink outline-none"
                />
                <Button
                  size="sm"
                  variant="primary"
                  disabled={busy || !token.trim() || !hostInput.trim()}
                  onClick={() => void doTokenLogin(hostInput)}
                >
                  {busy ? t("登录中…", "Signing in…") : targetHost ? t("确认重新登录", "Re-login") : t("登录", "Sign in")}
                </Button>
              </div>
            ) : (
              <div className="flex items-center justify-between gap-2">
                <span className="text-[10.5px] text-faint">
                  {tool === "gh"
                    ? t("在打开的终端里按提示在浏览器完成授权", "Authorize in a browser from the opened terminal")
                    : t("使用设备码授权（GitLab 需 17.9+）", "OAuth device code flow (GitLab 17.9+)")}
                </span>
                <Button
                  size="sm"
                  variant="primary"
                  icon={<IconExternal size={12} />}
                  disabled={busy || !hostInput.trim()}
                  onClick={() => void doWebLogin(hostInput)}
                >
                  {tool === "gh" ? t("去浏览器授权", "Authorize") : t("获取设备码", "Get code")}
                </Button>
              </div>
            )}
          </div>
          )}
        </div>
      )}
      {error && (
        <div className="mt-2 rounded-md bg-danger/10 px-2 py-1.5 text-[11px] break-words text-danger">
          <p>{error}</p>
          <button type="button" onClick={() => openAppSettings("proxy")} className="mt-1 text-brand hover:underline">
            {t("下载/连接失败可前往「加速」页配置代理 →", "Network failed? Configure a proxy under Speed →")}
          </button>
        </div>
      )}
    </div>
  );
}

/** 右侧栏设置中的「代码托管」区块（供 RightSidebarSettings 直接渲染）。 */
export function CodeHostingSettings() {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const saving = useAppStore((s) => s.settingsSaving);
  const saveSettings = useAppStore((s) => s.saveSettings);
  const showToast = useAppStore((s) => s.showToast);

  const cached = useForgeAuthStatus();
  const overview = cached ? { gh: cached.gh, glab: cached.glab } : null;
  const [loading, setLoading] = useState(false);

  const reload = useCallback(async (force = false) => {
    setLoading(true);
    try {
      await refreshForgeAuth(force);
    } catch {
      // 失败时保留已缓存的 overview 展示，不清成空白。
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    // 首次挂载：有缓存且未过期时 refreshForgeAuth(false) 直接复用，不发起请求。
    void reload(false);
  }, [reload]);

  useEffect(() => {
    const onFocus = () => void reload(false);
    window.addEventListener("focus", onFocus);
    return () => window.removeEventListener("focus", onFocus);
  }, [reload]);

  const save = async (patch: Parameters<typeof saveSettings>[0]) => {
    const ok = await saveSettings(patch);
    showToast(ok ? t("已保存", "Saved") : t("保存失败", "Save failed"));
  };

  return (
    <div className="mt-4 border-t border-line pt-3">
      <div className="mb-2 flex items-center justify-between px-0.5">
        <h4 className="text-[12px] font-semibold text-ink">{t("代码托管（变更请求）", "Code hosting (change requests)")}</h4>
        <Button size="sm" variant="ghost" icon={<IconRefresh size={12} className={loading ? "animate-spin" : ""} />} onClick={() => void reload(true)}>
          {t("刷新", "Refresh")}
        </Button>
      </div>

      <ToolAuthSection
        title="GitHub（PR）"
        tool="gh"
        status={overview?.gh}
        enabled={settings?.github_enabled === true}
        saving={saving}
        onToggleEnabled={(next) => void save({ github_enabled: next })}
        onChanged={() => {
          invalidateForgeAuth();
          void reload(true);
        }}
      />
      <ToolAuthSection
        title="GitLab（MR）"
        tool="glab"
        status={overview?.glab}
        enabled={settings?.gitlab_enabled === true}
        saving={saving}
        onToggleEnabled={(next) => void save({ gitlab_enabled: next })}
        onChanged={() => {
          invalidateForgeAuth();
          void reload(true);
        }}
      />

      <SettingRow
        title={t("归档时清理工作树", "Clean up worktrees on archive")}
        desc={t(
          "归档对话时自动移除它创建的独立工作树目录；里面有未提交的修改时会保留目录。无论是否清理，分支和提交记录都会保留。",
          "When a conversation is archived, remove the separate worktree folder it created (kept if it has uncommitted changes). Branches and commits are always kept.",
        )}
      >
        <Select
          variant="pill"
          ariaLabel={t("归档时清理工作树", "Clean up worktrees on archive")}
          value={settings?.worktree_retain_on_archive ? "off" : "on"}
          options={[
            { value: "on", label: t("开启", "On") },
            { value: "off", label: t("关闭", "Off") },
          ]}
          menuWidth={110}
          disabled={saving}
          onChange={(v) => void save({ worktree_retain_on_archive: v !== "on" })}
        />
      </SettingRow>

    </div>
  );
}

