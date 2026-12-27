// 「设置 → 运行时」：内置托管 / 内置可选 / 自定义添加三个页签，注册制管理。
//
// ## 注册制结构
//
// 这一页不再到处硬编码某一行的布局：内置项通过 `BUILTIN_REGISTRY`（id → 文案、
// 警告与确认文案的描述符）注册，页面遍历描述符渲染统一的 `RuntimeRow`；新增内置
// 运行时在注册表加一项即可，描述符上带 `optional: true` 的进「内置可选」页签。
// 自定义运行时不写死在数组里，直接由后端 `/api/runtimes/registry` 的 `custom` 清单驱动。
//
// 三个页签的形态与插件页 / MCP 页一致（`role="tablist"` + 底部细线），「检查更新」
// 挂在 `SettingsPage` 的页头 `status` 上——它查的是**全部**内置项，不归某个页签。
//
// ## 数据与权限边界
//
// - **内置托管**：统一走 `POST /api/runtimes/builtin/{action}`（安装/取消/检查更新/更新），
//   安装与更新按钮全部保留。`libs` 无独立更新线、`sandbox` 无后台取消，由后端 `can_*`
//   能力位控制按钮显隐。
// - **自定义添加**：由模型先用 Bash 把工具下载备货到暂存目录，再调 MCP 工具
//   `runtime_register` 落位注册。**面板不下载、不安装、不给重装/更新按钮**，只负责
//   按规矩展示（名称+版本、description、占用、来源、命令名、缺失警告）并提供「删除」。
//   更新与重装由模型再次调 `runtime_register` 完成。
import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { useT } from "../../lib/i18n";
import { useAppStore } from "../../store/useAppStore";
import { useRuntimeRegistryStore } from "../../store/useRuntimeRegistryStore";
import { askConfirm } from "../common/SystemDialogs";
import { Button } from "../common/Button";
import { IconAlert, IconCheck, IconDownload, IconRefresh, IconTrash } from "../common/Icons";
import { SettingsPage } from "./settings/Section";
import { useSettingsNotice } from "./settings/SettingsToast";
import { openAppSettings } from "../../lib/openSettings";
import type {
  BuiltinRuntimeId,
  BuiltinRuntimeItem,
  CustomRuntimeItem,
} from "../../transport/types";

type Translate = (zh: string, en: string) => string;

/** 三个页签：基础内置 / 可选内置 / 自定义添加。 */
type RuntimeTab = "builtin" | "optional" | "custom";

/** 字节数 → 人读的量级。 */
function humanSize(bytes: number): string {
  if (bytes <= 0) return "—";
  if (bytes < 1024 * 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  const mb = bytes / (1024 * 1024);
  return mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`;
}

/** 安装阶段的文案（后端给字符串，前端映射；认不出的原样显示）。 */
function phaseLabel(phase: string, t: Translate): string {
  switch (phase) {
    case "downloading":
      return t("正在下载", "Downloading");
    case "extracting":
      return t("正在解包", "Extracting");
    case "installing":
      return t("正在安装", "Installing");
    case "error":
      return t("安装失败", "Failed");
    case "cancelled":
      return t("已取消", "Cancelled");
    case "done":
      return t("已安装", "Installed");
    default:
      return "";
  }
}

/** 进度百分比；总长未知时返回 null（画不定长条）。 */
function percentOf(done?: number, total?: number): number | null {
  if (!(total && total > 0)) return null;
  return Math.max(0, Math.min(100, Math.round(((done ?? 0) / total) * 100)));
}

/** 统一行属性（内置与自定义共用这张卡）。 */
export interface RuntimeRowProps {
  id: string;
  title: string;
  description: string;
  version: string;
  installed: boolean;
  outdated?: string;
  size?: number;
  details?: string[];
  warnings?: string[];
  job?: RuntimeJobLike;
  errorText?: string | null;
  progressPercent?: number | null;
  loading?: boolean;
  /** 不给 installLabel 表示这一行没有安装/重装按钮（自定义运行时只有删除）。 */
  installLabel?: string;
  onInstall?: () => void;
  onCancel?: () => void;
  disabled?: boolean;
  cancelDisabled?: boolean;
  actions?: ReactNode;
}

interface RuntimeJobLike {
  phase: string;
  note: string;
  error: string;
  running: boolean;
}

function RuntimeRow({
  id,
  title,
  description,
  version,
  installed,
  outdated,
  size = 0,
  details = [],
  warnings = [],
  job,
  errorText,
  progressPercent = null,
  loading = false,
  onInstall,
  onCancel,
  installLabel,
  disabled = false,
  cancelDisabled = false,
  actions,
}: RuntimeRowProps) {
  const t = useT();
  const running = job?.running ?? false;
  const failed = !running && job?.phase === "error" && Boolean(job.error);
  const err = failed ? job?.error : errorText;
  const meta = [installed && size > 0 ? t(`占用 ${humanSize(size)}`, `${humanSize(size)} used`) : "", ...details]
    .filter(Boolean)
    .join(" · ");
  const showMainButton = !loading && (running || Boolean(installLabel && onInstall));

  return (
    <div data-runtime={id} className="rounded-lg border border-line bg-panel/40 px-2.5 py-1.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="text-[12px] font-medium text-ink">{title}</span>
          {version && <span className="font-mono text-[11px] text-muted">{version}</span>}
        </div>
        {/* 状态 + 全部按钮收在同一组里整体换行，宽度不够时一起下移，不拆散 */}
        <div className="ml-auto flex flex-wrap items-center justify-end gap-x-2 gap-y-1">
          <span className="flex items-center gap-1 text-[11px]">
            {loading ? (
              <span className="text-faint">{t("读取中…", "Loading…")}</span>
            ) : running && job?.phase !== "done" ? (
              <span className="text-faint">{phaseLabel(job?.phase ?? "", t) || t("正在安装", "Installing")}</span>
            ) : outdated ? (
              <>
                <IconAlert size={12} className="text-warn" />
                <span className="text-warn">{t("需要更新", "Update needed")}</span>
              </>
            ) : installed ? (
              <>
                <IconCheck size={12} className="text-brand" />
                <span className="text-muted">{t("已安装", "Installed")}</span>
              </>
            ) : (
              <span className="text-faint">{t("未安装", "Not installed")}</span>
            )}
          </span>
          {showMainButton && (
            <Button
              size="sm"
              variant={installed && !outdated ? "ghost" : "secondary"}
              disabled={running ? cancelDisabled : disabled}
              onClick={running ? onCancel : onInstall}
              icon={running ? undefined : <IconDownload size={12} />}
            >
              {running ? t("取消", "Cancel") : installLabel}
            </Button>
          )}
          {!loading && actions ? <span className="flex items-center gap-1">{actions}</span> : null}
        </div>
      </div>
      <p className="mt-0.5 text-[11px] leading-relaxed text-muted">{description}</p>
      {meta && <div className="mt-0.5 w-full break-words text-[10px] text-faint">{meta}</div>}
      {warnings.map((w, i) => (
        <div key={i} className="mt-1 flex items-start gap-1 text-[10.5px] leading-relaxed text-warn">
          <IconAlert size={11} className="mt-0.5 shrink-0" />
          <span className="min-w-0 break-words">{w}</span>
        </div>
      ))}
      {running && (job?.note || progressPercent != null) && (
        <div className="mt-1.5">
          <div className="h-1 w-full overflow-hidden rounded-full bg-panel-strong">
            <div
              className="h-full rounded-full bg-brand/60 transition-[width] duration-300"
              style={{ width: progressPercent != null ? `${progressPercent}%` : "35%" }}
            />
          </div>
          {job?.note && (
            <div className="mt-1 flex items-center justify-between gap-2 text-[10.5px] text-muted">
              <span className="min-w-0 truncate" title={job.note}>
                {job.note}
              </span>
              {progressPercent != null && <span className="shrink-0 font-mono">{progressPercent}%</span>}
            </div>
          )}
        </div>
      )}
      {err && <div className="mt-1 break-words text-[11px] leading-relaxed text-danger">{err}</div>}
    </div>
  );
}

/* ---------------------------------------------------------------- 内置注册表 */

interface BuiltinDescriptor {
  id: BuiltinRuntimeId;
  title: (t: Translate) => string;
  description: (t: Translate) => string;
  removeConfirm: (item: BuiltinRuntimeItem, t: Translate) => { title: string; message: string };
  /**
   * 可选运行时（gh / glab / lark-cli / dws / wecom-cli）：不在基本功能链上，
   * 页面把它们归到「内置可选」页签，与基础运行时分开。
   */
  optional?: boolean;
}

/**
 * 内置托管运行时注册表：新增一项只在这里追加描述符（后端 runtimereg.order 同步加 id）。
 */
export const BUILTIN_REGISTRY: BuiltinDescriptor[] = [
  {
    id: "sandbox",
    title: (t) => t("命令沙箱依赖（bubblewrap）", "Command sandbox dependency (bubblewrap)"),
    description: (t) =>
      t(
        "让「工作区内修改」与「仅查看」两档权限在系统沙箱里跑命令；装好后沙箱会自动开启。",
        "Lets the Edit workspace and Read only permission modes run commands inside the command sandbox; installing also turns the sandbox on.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除命令沙箱依赖？", "Remove the command sandbox dependency?"),
      message: t(
        "会删掉本应用托管的 bubblewrap。\n\n删掉后「工作区内修改」与「仅查看」两档权限不可用，命令沙箱会自动关闭（正在运行的会话会被重开），直到重新安装。",
        "This deletes the hosted bubblewrap binary.\n\nThe Edit workspace and Read only permission modes become unavailable and the command sandbox is turned off (running sessions are reopened) until you install it again.",
      ),
    }),
  },
  {
    id: "node",
    title: () => "Node.js",
    description: (t) =>
      t(
        "内置浏览器与内置 Office 引擎共用的 Node.js 运行时（不回退系统 PATH）。",
        "Node.js runtime shared by the built-in browser and Office engine (no fallback to system PATH).",
      ),
    removeConfirm: (item, t) => ({
      title: t("删除 Node.js 运行时？", "Remove the Node.js runtime?"),
      message: t(
        `会删掉托管的 Node.js（约 ${humanSize(item.size_bytes)}）。\n\n内置浏览器与内置 Office 都会立刻不可用，直到重新安装。`,
        `This deletes the hosted Node.js (~${humanSize(item.size_bytes)}).\n\nThe built-in browser and Office will stop working until you install it again.`,
      ),
    }),
  },
  {
    id: "python",
    title: () => "Python",
    description: (t) =>
      t("托管 Python 解释器与 uv；Python 库装在它的 venv 里。", "Hosted Python interpreter and uv; the Python libs live in its venv."),
    removeConfirm: (item, t) => ({
      title: t("删除 Python 运行时？", "Remove the Python runtime?"),
      message: t(
        `会删掉托管的 Python 解释器、uv 与 Python 库所在的 venv（约 ${humanSize(item.size_bytes)}）。\n\n模型将不能再生成 Office 文档，直到重新安装。`,
        `This deletes the hosted Python interpreter, uv and the Python libs venv (~${humanSize(item.size_bytes)}).\n\nThe model will not be able to author Office documents until you install it again.`,
      ),
    }),
  },
  {
    id: "libs",
    title: (t) => t("Python 库（docx/xlsx/pptx）", "Python libs (docx/xlsx/pptx)"),
    description: (t) =>
      t(
        "模型生成 docx / xlsx / pptx 用的 python-docx · openpyxl · python-pptx。",
        "python-docx, openpyxl and python-pptx for model-authored docx / xlsx / pptx.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除 Python 库？", "Remove the Python libs?"),
      message: t(
        "会删掉模型生成文档用的 Python 库所在的 venv。\n\n模型将不能再生成 Office 文档，直到重新安装。",
        "This deletes the venv that holds the Python libs used for document authoring.\n\nThe model will not be able to author Office documents until you install it again.",
      ),
    }),
  },
  {
    id: "browser",
    title: (t) => t("内置浏览器（Playwright）", "Built-in browser (Playwright)"),
    description: (t) =>
      t(
        "让模型用真实浏览器打开页面：JS 渲染、登录态、点击翻页、截图确认布局。",
        "Lets the model drive a real browser: JS-rendered pages, login state, clicking, screenshots.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除浏览器运行时？", "Remove browser runtime?"),
      message: t(
        "会删掉已下载的 Playwright 与浏览器内核（约 300MB）。\n\n已经打开浏览器的会话会失效，重开对话后需要重新安装。",
        "This deletes Playwright and the downloaded browser builds (~300MB).\n\nSessions with an open browser will break until you reinstall.",
      ),
    }),
  },
  {
    id: "office",
    title: (t) => t("内置 Office 引擎（LibreOffice）", "Built-in Office engine (LibreOffice)"),
    description: (t) =>
      t(
        "让模型渲染、转换与重算 Office 文档的 LibreOffice 引擎。",
        "LibreOffice engine for rendering, converting and recalculating Office documents.",
      ),
    removeConfirm: (item, t) => ({
      title: t("删除 Office 引擎运行时？", "Remove the Office engine runtime?"),
      message: t(
        `会删掉已下载的 LibreOffice 引擎（约 ${humanSize(item.size_bytes)}）。\n\n内置的渲染 / 转格式 / 重算公式会从 MCP 列表里消失；已经开着的对话要重开才会跟上。中文字体单独管理，不受影响。`,
        `This deletes the LibreOffice engine (~${humanSize(item.size_bytes)}).\n\nThe render / convert / recalculate tools will disappear from the MCP list; open conversations need a restart. Chinese fonts are managed separately and are not affected.`,
      ),
    }),
  },
  {
    id: "fonts",
    title: (t) => t("中文字体（Noto Serif / Sans CJK SC）", "Chinese fonts (Noto Serif / Sans CJK SC)"),
    description: (t) =>
      t("中文文档渲染用的 Noto Serif / Sans CJK SC 字体。", "Noto Serif / Sans CJK SC fonts for rendering Chinese documents."),
    removeConfirm: (item, t) => ({
      title: t("删除中文字体？", "Remove Chinese fonts?"),
      message: t(
        `会删掉已下载的 Noto Serif / Sans CJK 中文字体（约 ${humanSize(item.size_bytes)}）。\n\n中文文档会整页显示成方块（□），直到重新安装。`,
        `This deletes the Noto Serif / Sans CJK Chinese fonts (~${humanSize(item.size_bytes)}).\n\nChinese documents will render as tofu blocks (□) until you install them again.`,
      ),
    }),
  },
  {
    id: "gh",
    optional: true,
    title: (t) => t("GitHub CLI（gh）（可选）", "GitHub CLI (gh) (optional)"),
    description: (t) =>
      t(
        "GitHub 变更请求（PR）跟踪与查询依赖的命令行工具，建议通过「设置 → 加速」配置 HTTP 代理下载。装好后在右侧栏「设置 → 代码托管」里登录。",
        "CLI tool for GitHub PR tracking. Downloading via an HTTP proxy in Settings → Speed is recommended. Sign in under Sidebar Settings → Code Hosting once installed.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除托管的 GitHub CLI？", "Remove the managed GitHub CLI?"),
      message: t(
        "会删掉本应用托管的 gh 二进制；已保存的登录凭据保留，重新安装后无需重新登录。",
        "This deletes the managed gh binary. Saved credentials are kept and reused after reinstalling.",
      ),
    }),
  },
  {
    id: "glab",
    optional: true,
    title: (t) => t("GitLab CLI（glab）（可选）", "GitLab CLI (glab) (optional)"),
    description: (t) =>
      t(
        "GitLab 合并请求（MR）跟踪与查询依赖的命令行工具，建议通过「设置 → 加速」配置 HTTP 代理下载。装好后在右侧栏「设置 → 代码托管」里登录。",
        "CLI tool for GitLab MR tracking. Downloading via an HTTP proxy in Settings → Speed is recommended. Sign in under Sidebar Settings → Code Hosting once installed.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除托管的 GitLab CLI？", "Remove the managed GitLab CLI?"),
      message: t(
        "会删掉本应用托管的 glab 二进制；已保存的登录凭据保留，重新安装后无需重新登录。",
        "This deletes the managed glab binary. Saved credentials are kept and reused after reinstalling.",
      ),
    }),
  },
  {
    id: "lark-cli",
    optional: true,
    title: (t) => t("飞书 CLI（lark-cli）（可选）", "Feishu/Lark CLI (lark-cli) (optional)"),
    description: (t) =>
      t(
        "飞书官方命令行工具，覆盖文档、多维表格、电子表格、消息、日历、邮件、审批等，装好后自动挂载技能。安装后到「MCP → 官方连接器」里登录（设备流授权，手机也能完成）。",
        "Official Feishu/Lark CLI covering docs, Base, sheets, messages, calendar, mail and approvals. Installs its skill automatically. Sign in under MCP → Official connectors via browser device flow.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除托管的飞书 CLI？", "Remove the managed Feishu CLI?"),
      message: t(
        "会删掉本应用托管的 lark-cli 二进制与挂载的飞书技能；已保存的应用配置与登录凭据保留，重新安装后无需重新登录。",
        "This deletes the managed lark-cli binary and its skill. App configuration and credentials are kept for reinstallation.",
      ),
    }),
  },
  {
    id: "dws",
    optional: true,
    title: (t) => t("钉钉 CLI（dws）（可选）", "DingTalk CLI (dws) (optional)"),
    description: (t) =>
      t(
        "钉钉官方 Workspace CLI，覆盖日程、待办、群聊、通讯录、文档、钉盘、知识库、AI 表格、邮箱、听记、审批等，附官方子指南技能。需组织管理员已开启 CLI 访问权限。",
        "Official DingTalk Workspace CLI covering calendar, tasks, chats, contacts, docs, drive, wiki, AI tables, mail, minutes and approvals, with official guides. Requires your org admin to enable CLI access.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除托管的钉钉 CLI？", "Remove the managed DingTalk CLI?"),
      message: t(
        "会删掉本应用托管的 dws 二进制与钉钉技能；已保存的登录凭据保留，重新安装后无需重新登录。",
        "This deletes the managed dws binary and DingTalk skills. Saved credentials are kept for reinstallation.",
      ),
    }),
  },
  {
    id: "wecom-cli",
    optional: true,
    title: (t) => t("企业微信 CLI（wecom-cli）（可选）", "WeCom CLI (wecom-cli) (optional)"),
    description: (t) =>
      t(
        "企业微信官方命令行工具，覆盖消息、通讯录、日程、会议、待办、邮件、微盘、文档与表格等，安装后自动挂载官方技能。安装后到「MCP → 官方连接器」扫码连接。",
        "Official WeCom CLI for messages, contacts, calendar, meetings, to-dos, mail, disk, docs and sheets. Installs official skills automatically. Connect via QR scan under MCP → Official connectors.",
      ),
    removeConfirm: (_item, t) => ({
      title: t("删除托管的企业微信 CLI？", "Remove the managed WeCom CLI?"),
      message: t(
        "会删掉本应用托管的 wecom-cli 二进制与企业微信技能；已保存的授权凭据保留，重新安装后无需重新扫码。",
        "This deletes the managed wecom-cli binary and WeCom skills. Saved credentials are kept for reinstallation.",
      ),
    }),
  },
];

/** 内置项 flags → 本地化警告文案。 */
function builtinWarnings(item: BuiltinRuntimeItem, t: Translate): string[] {
  const out: string[] = [];
  // 未安装的运行时不做更新检查：历史遗留的 check_error 也不在行上提示。
  if (item.installed && item.check_error) out.push(t(`检查更新失败：${item.check_error}`, `Update check failed: ${item.check_error}`));
  for (const f of item.flags ?? []) {
    if (f === "need_python") {
      out.push(t("先装 Python 解释器，再装库：库装在它的 venv 里。", "Install Python first: the libraries live in a venv built on it."));
    } else if (f === "need_node") {
      out.push(
        t(
          "缺少 node：这一运行时依赖托管 Node.js，先在 Node.js 那一行安装。",
          "node is missing: install the hosted Node.js runtime above first.",
        ),
      );
    } else if (f === "need_npm") {
      out.push(t("缺少 npm：托管 Node.js 自带 npm，请先安装 Node.js。", "npm is missing: the hosted Node.js runtime ships npm — install Node.js first."));
    } else if (f === "unsupported_engine") {
      out.push(
        t(
          "当前平台没有预编译的 LibreOffice 引擎（只提供 Linux x64 / arm64 glibc 构建）。",
          "No prebuilt LibreOffice engine for this platform (only Linux x64 / arm64 glibc builds exist).",
        ),
      );
    } else if (f === "backend_unavailable") {
      out.push(
        t(
          "引擎起不来：运行时文件都在，但这台机器缺依赖的系统库，或 CPU / glibc 不匹配。",
          "The engine cannot start: the files are present, but this machine is missing a required library or CPU/glibc does not match.",
        ),
      );
    } else if (f === "testing") {
      out.push(t("内核自检中…", "Checking browser build…"));
    } else if (f.startsWith("kernel_broken:")) {
      const label = f.slice("kernel_broken:".length);
      out.push(t(`${label} 起不来（内核文件在但启动失败）`, `${label} cannot start (installed, but failed to launch)`));
    } else if (f === "font_missing_warn") {
      out.push(t("中文文档会整页显示成方块（□）。", "Chinese documents will render as whole pages of tofu blocks (□)."));
    }
  }
  return out;
}

function deleteButton(label: string, onClick: () => void, disabled: boolean) {
  return (
    <Button size="sm" variant="ghost" disabled={disabled} onClick={onClick} icon={<IconTrash size={12} />}>
      {label}
    </Button>
  );
}

export function RuntimesSettings() {
  const t = useT();
  const [tab, setTab] = useState<RuntimeTab>("builtin");
  const snap = useRuntimeRegistryStore((s) => s.snapshot);
  const error = useRuntimeRegistryStore((s) => s.error);
  const checking = useRuntimeRegistryStore((s) => s.checking);
  const busyIds = useRuntimeRegistryStore((s) => s.busyIds);
  const load = useRuntimeRegistryStore((s) => s.load);
  const runBuiltin = useRuntimeRegistryStore((s) => s.runBuiltin);
  const removeBuiltin = useRuntimeRegistryStore((s) => s.removeBuiltin);
  const removeCustom = useRuntimeRegistryStore((s) => s.removeCustom);
  const checkAll = useRuntimeRegistryStore((s) => s.checkAll);
  const notify = useSettingsNotice();

  useEffect(() => {
    void load();
  }, [load]);

  // 打开页面时也拉一次沙箱探测（与设置 → CLI 的沙箱开关保持一致）。
  useEffect(() => {
    void useAppStore.getState().loadSandboxStatus();
  }, []);

  const byId = Object.fromEntries((snap?.builtin ?? []).map((b) => [b.id, b])) as Partial<
    Record<BuiltinRuntimeId, BuiltinRuntimeItem>
  >;
  const supported = snap?.supported ?? false;

  const onInstallBuiltin = async (item: BuiltinRuntimeItem) => {
    await runBuiltin(item.id, item.update_available && item.latest ? "update" : "install");
    // 沙箱依赖装好后若沙箱开关原本是关的，沿用原交互：有会话在跑先确认再开沙箱并重开。
    if (item.id === "sandbox") {
      const app = useAppStore.getState();
      if (app.sandbox?.available && !(app.settings?.sandbox_enabled ?? false)) {
        const count = app.sessions.length;
        const ok =
          count === 0
            ? true
            : await askConfirm({
                title: t("开启命令沙箱并重开会话？", "Enable the sandbox and reopen sessions?"),
                message: t(
                  `沙箱是进程启动参数，开启后要重开 ${count} 个正在运行的会话。这一轮正在进行的工作会被中断，对话记录保留并自动恢复。`,
                  `The sandbox is a process startup setting. Enabling it reopens ${count} running session(s); in-progress work is interrupted and transcripts are kept.`,
                ),
                confirmText: t("继续并重开", "Continue and reopen"),
              });
        if (ok) await app.applySandbox(true);
      }
    }
  };

  const builtinRows: RuntimeRowProps[] = BUILTIN_REGISTRY.map((desc) => {
    const item = byId[desc.id];
    if (!item) {
      return {
        id: desc.id,
        title: desc.title(t),
        description: desc.description(t),
        version: "",
        installed: false,
        loading: !snap,
        onInstall: () => {},
      };
    }
    const updateLabel =
      item.update_available && item.latest && item.can_update
        ? t(`更新到 ${item.latest}`, `Update to ${item.latest}`)
        : !item.installed && item.outdated
          ? t("更新", "Update")
          : item.installed
            ? t("重新安装", "Reinstall")
            : t("安装", "Install");

    const details: string[] = [];
    if (item.update_available && item.latest && item.can_update) {
      details.push(t(`最新 ${item.latest}`, `latest ${item.latest}`));
    }
    if (!item.installed && item.outdated) {
      details.push(t(`旧版本 ${item.outdated}`, `old ${item.outdated}`));
    }
    for (const n of item.notes ?? []) details.push(n);
    const stale = item.stale_versions ?? [];
    if (item.installed && stale.length > 0) {
      details.push(t(`旧版本 ${stale.join("、")} 仍占磁盘`, `old ${stale.join(", ")} still on disk`));
    }
    if ((item.flags ?? []).includes("system")) {
      details.push(t("来自系统", "from the system"));
    }

    const actions: ReactNode[] = [];
    if (item.can_prune && stale.length > 0) {
      actions.push(
        <Button
          key="prune"
          size="sm"
          variant="ghost"
          disabled={item.job?.running || busyIds[`${item.id}:prune`]}
          onClick={() => void runBuiltin(item.id, "prune")}
          icon={<IconTrash size={12} />}
        >
          {t(`清理旧版本（${stale.length}）`, `Clean old (${stale.length})`)}
        </Button>,
      );
    }
    if (item.can_remove) {
      actions.push(
        deleteButton(t("删除", "Remove"), () => {
          void (async () => {
            const opts = desc.removeConfirm(item, t);
            const ok = await askConfirm({ ...opts, confirmText: t("删除", "Remove"), danger: true });
            if (ok) await removeBuiltin(item.id);
          })();
        }, item.job?.running || Boolean(busyIds[`${item.id}:remove`]) || (item.id === "fonts" && Boolean(byId.office?.job?.running))),
      );
    }

    return {
      id: item.id,
      title: desc.title(t),
      description: desc.description(t),
      version: item.version,
      installed: item.installed,
      outdated: item.update_available && item.latest && item.can_update ? item.latest : !item.installed ? item.outdated : "",
      size: item.size_bytes,
      details,
      warnings: builtinWarnings(item, t),
      job: item.job,
      errorText: null, // 接口报错统一由页面顶部横幅展示，不再同时塞到每一行（会让 gh 的错误出现在 glab 下）
      progressPercent: percentOf(item.job?.progress, item.job?.total),
      loading: !snap,
      installLabel: updateLabel,
      onInstall: () => void onInstallBuiltin(item),
      onCancel: () => void runBuiltin(item.id, "cancel"),
      disabled: !supported || !item.can_install || Object.entries(busyIds).some(([k, v]) => v && k.startsWith(`${item.id}:`)),
      cancelDisabled: !item.can_cancel || Boolean(busyIds[`${item.id}:cancel`]),
      actions: actions.length > 0 ? <>{actions}</> : undefined,
    };
  });

  // 自定义运行时：按规矩只展示信息 + 删除按钮（无安装/重装/更新）。
  const sourceTypeLabel = (st: CustomRuntimeItem["source_type"]): string => {
    switch (st) {
      case "npm":
        return t("npm 包", "npm package");
      case "pypi":
        return t("PyPI 包", "PyPI package");
      case "url":
        return t("URL 直链", "Direct URL");
      default:
        return t("其它来源", "Other source");
    }
  };

  const customRows: RuntimeRowProps[] = (snap?.custom ?? []).map((c) => {
    const details: string[] = [sourceTypeLabel(c.source_type)];
    if (c.source_ref) details.push(c.source_ref);
    const names = c.bins.map((b) => b.name).join("、");
    if (names) details.push(t(`命令：${names}`, `Commands: ${names}`));
    const warnings: string[] = [];
    if (!c.installed) {
      warnings.push(
        t(
          `部分或全部命令文件已不在磁盘上（${(c.missing ?? []).join("、") || "未知"}）：可让模型重新下载并调 runtime_register 注册，或点「删除」清理这条记录。`,
          `Command files are missing on disk (${(c.missing ?? []).join(", ") || "unknown"}): ask the model to download and re-register it, or remove this entry.`,
        ),
      );
    }
    return {
      id: `custom-${c.name}`,
      title: c.name,
      description: c.description,
      version: c.version,
      installed: c.installed,
      size: c.size_bytes,
      details,
      warnings,
      loading: false,
      // 不给 installLabel：界面绝不出现「安装 / 重新安装 / 更新」按钮。
      actions: deleteButton(
        t("删除", "Remove"),
        () => {
          void (async () => {
            const ok = await askConfirm({
              title: t(`删除自定义运行时 ${c.name}？`, `Remove custom runtime ${c.name}?`),
              message: t(
                `会删掉已注册的 ${c.name} ${c.version}（释放 ${humanSize(c.size_bytes)}），并移除它的命令软链。\n\n如果模型或项目脚本正在使用它，需要先让模型改用别的版本或重新注册。`,
                `This deletes ${c.name} ${c.version} (${humanSize(c.size_bytes)}) and removes its command links.\n\nAnything relying on it will need another version or a fresh registration.`,
              ),
              confirmText: t("删除", "Remove"),
              danger: true,
            });
            if (ok) await removeCustom(c.name);
          })();
        },
        Boolean(busyIds[`custom:${c.name}`]),
      ),
    };
  });

  const checkAllUpdates = async () => {
    await checkAll();
    const st = useRuntimeRegistryStore.getState().snapshot?.builtin ?? [];
    // 未安装的运行时不参与「已是最新 / 有更新」的判断与汇总提示。
    const installedCheckable = st.filter((b) => b.installed && b.can_check);
    if (installedCheckable.length === 0) return;
    const updates = installedCheckable
      .filter((b) => b.update_available && b.latest && b.can_update)
      .map((b) => {
        const label =
          b.id === "node"
            ? "Node.js"
            : b.id === "python"
              ? "Python"
              : b.id === "browser"
                ? "playwright"
                : b.id === "office"
                  ? "libreoffice-kit"
                  : b.id === "sandbox"
                    ? "bubblewrap"
                    : b.id === "fonts"
                      ? "fonts-noto-cjk"
                      : b.id;
        return `${label} ${b.latest}`;
      });
    const failed = installedCheckable.some((b) => b.check_error) || Boolean(useRuntimeRegistryStore.getState().error);
    if (failed) return;
    notify(
      updates.length > 0
        ? t(`发现可用更新：${updates.join("、")}`, `Updates available: ${updates.join(", ")}`)
        : t("已安装的运行时均为最新版本", "All installed runtimes are up to date"),
    );
  };

  // 可选运行时（gh / glab / lark-cli / dws / wecom-cli）单独归到「内置可选」页签，
  // 基础运行时（沙箱 / Node / Python / 库 / 浏览器 / Office / 字体）留在「内置托管」。
  const optionalIds = new Set<string>(BUILTIN_REGISTRY.filter((d) => d.optional).map((d) => d.id));
  const basicRows = builtinRows.filter((r) => !optionalIds.has(r.id));
  const optionalRows = builtinRows.filter((r) => optionalIds.has(r.id));

  const hasAnyRunning = (snap?.builtin ?? []).some((b) => b.job?.running);

  const tabs = [
    ["builtin", t("内置托管", "Built-in managed"), basicRows.length],
    ["optional", t("内置可选", "Built-in optional"), optionalRows.length],
    ["custom", t("自定义添加", "Custom additions"), customRows.length],
  ] as const;

  return (
    <SettingsPage
      title={t("运行时", "Runtimes")}
      desc={t(
        "内置托管运行时在本页统一安装与管理；自定义运行时可让模型在对话里下载注册后出现在清单中。",
        "Managed runtimes are installed and updated here. Custom runtimes appear in their own tab after the model downloads and registers them.",
      )}
      // 「检查更新」放页头右端（与插件页的「刷新」同一位置）：它管的是**全部内置项**
      // （基础 + 可选），不再挂在某一个分区的标题上。
      status={
        <Button
          size="sm"
          variant="secondary"
          icon={<IconRefresh size={13} />}
          disabled={checking || !snap || hasAnyRunning}
          onClick={() => void checkAllUpdates()}
        >
          {checking ? t("检查中…", "Checking…") : t("检查更新", "Check for updates")}
        </Button>
      }
    >
      {error && (
        <div className="mb-3 flex flex-wrap items-start gap-1.5 rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-[11.5px] text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
          <IconAlert size={13} className="mt-0.5 shrink-0" />
          <span className="min-w-0 flex-1 break-words">{error}</span>
          <Button size="sm" variant="ghost" onClick={() => openAppSettings("proxy")}>
            {t("检查加速代理", "Check proxy")}
          </Button>
        </div>
      )}

      {snap && !snap.supported && (
        <div className="mb-3 flex items-start gap-1.5 rounded-lg border border-amber-200 bg-amber-50 px-2.5 py-1.5 text-[11.5px] text-warn dark:border-amber-900/60 dark:bg-amber-950/30">
          <IconAlert size={13} className="mt-0.5 shrink-0" />
          <span className="min-w-0 break-words">
            {t(
              "当前平台没有预编译的运行时（目前只提供 Linux x64 / arm64 的构建）。",
              "No prebuilt runtimes for this platform (only Linux x64 / arm64 builds exist).",
            )}
          </span>
        </div>
      )}

      {/* 页签与正文包在同一块里：`SettingsPage` 的 children 之间有 `space-y-6`，
          拆开会让页签线到第一行之间多出一截空白（插件页 / MCP 页是 `pt-4`）。 */}
      <div>
        {/* 页签：与插件页 / MCP 页同一形态——一行文字、底部一条细线、选中项压一条
            2px 的实线。三类运行时分页显示，默认停在「内置托管」。 */}
        <div role="tablist" aria-label={t("运行时", "Runtimes")} className="flex items-end gap-5 border-b border-line">
          {tabs.map(([key, label, count]) => {
            const active = tab === key;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={`relative -mb-px shrink-0 border-b-2 pb-2 pt-1.5 text-[13px] transition ${
                  active ? "border-ink font-medium text-ink" : "border-transparent text-muted hover:text-ink"
                }`}
              >
                {label}
                {count > 0 && <span className="ml-1.5 text-[11px] font-normal text-faint">{count}</span>}
              </button>
            );
          })}
        </div>

        <div className="pt-4">
          {tab === "builtin" && (
            <div className="space-y-1.5">
              {basicRows.map((row) => (
                <RuntimeRow key={row.id} {...row} />
              ))}
            </div>
          )}

          {tab === "optional" && (
            <div className="space-y-2">
              <p className="text-[11px] leading-relaxed text-muted">
                {t(
                  "按需安装的托管命令行工具，不装不影响对话、文件与 Office 功能。",
                  "Optional managed CLI tools — chat, files and Office keep working without them.",
                )}
              </p>
              <div className="space-y-1.5">
                {optionalRows.map((row) => (
                  <RuntimeRow key={row.id} {...row} />
                ))}
              </div>
            </div>
          )}

          {tab === "custom" && (
            <div className="space-y-2">
              <p className="text-[11px] leading-relaxed text-muted">
                {t(
                  "由模型在对话中按规范安装并注册的运行时环境。",
                  "Runtime environments installed and registered by the model in conversation.",
                )}
              </p>
              {customRows.length === 0 ? (
                <div className="rounded-lg border border-dashed border-line px-3 py-3 text-[11.5px] leading-relaxed text-muted">
                  {t(
                    "还没有自定义运行时。需要额外命令行工具时，直接告诉模型（例如「帮我装一下 ffmpeg 和 ruff」），模型下载验证后会请求你批准注册。",
                    "No custom runtimes yet. Ask the model in chat for extra CLI tools (e.g. \"install ffmpeg and ruff\") — after downloading and verifying them, it will ask your approval to register.",
                  )}
                </div>
              ) : (
                <div className="space-y-1.5">
                  {customRows.map((row) => (
                    <RuntimeRow key={row.id} {...row} />
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </SettingsPage>
  );
}
