// 「设置 → 运行时」：本应用托管下载的全部运行时的下载、版本与管理。
//
// 为什么单独一页而不是塞进「部署」：部署页管的是 **claude 自己**（二进制从 npm
// 平台包按版本下）。这里管的是**本应用的依赖**——语言运行时（Node.js / Python /
// Python 库）以及建立在它们之上的内置能力运行时（内置浏览器 Playwright / Chromium、
// 内置 Office libreoffice-kit 引擎 / 中文字体）。两者的版本、镜像、升级节奏都不
// 一样，混在部署页会让人以为「装 claude 顺带把这些也装了」。
//
// **这一页是「安装与管理」的运行时的统一入口**：七样都走同一张 `RuntimeRow`
// （标题+版本 / 一句话描述 / 占用与元信息 / 状态 / 安装·重装·取消 / 清理旧版本·删除），
// 后续加「检查更新 / 更新」或新的运行时也只在行卡与 `rows` 清单上扩展，别为某个
// 运行时另写一套。设置 → MCP 的卡片仍留在 MCP 页——它们回答的是「这个内置服务是什么」，
// 运行时管理以本页为准。
//
// **基础运行时三行各自装、各自报错**：Node.js、Python、Python 库是三件独立的事，
// 下载物（node tarball / CPython 归档 / PyPI wheel）与失败原因都不同。以前是一个
// 按钮全装，库装失败会把已经装好的 node 一起清掉、三行全退回「未安装」。
//
// 这些运行时**不回退系统 PATH**（与 claude 二进制同一条约定）：飞牛上它们来自
// 应用商店的 nodejs_v24 与 Debian 的 python3.11，卸载/升级之后功能会莫名其妙地坏，
// 而「跑的是哪个版本」根本说不出来。
import { useEffect, useState, type ReactNode } from "react";
import { useT } from "../../lib/i18n";
import { useAppStore } from "../../store/useAppStore";
import { useRuntimesStore } from "../../store/useRuntimesStore";
import { useBrowserStore } from "../../store/useBrowserStore";
import { useOfficeStore } from "../../store/useOfficeStore";
import { askConfirm } from "../common/SystemDialogs";
import { Button } from "../common/Button";
import { IconAlert, IconCheck, IconDownload, IconRefresh, IconTrash } from "../common/Icons";
import { Section, SettingsPage } from "./settings/Section";
import type { RuntimeJobStatus, RuntimeTarget, RuntimeUpdateTarget } from "../../transport/types";

/** 字节数 → 人读的量级（小到 KB 的沙箱依赖也要有可读的大小）。 */
function humanSize(bytes: number): string {
  if (bytes <= 0) return "—";
  if (bytes < 1024 * 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  const mb = bytes / (1024 * 1024);
  return mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`;
}

/** 安装阶段的文案（后端给字符串，前端映射；认不出的原样显示）。 */
function phaseLabel(phase: string, t: (zh: string, en: string) => string): string {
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

/** 进度百分比；总长未知时返回 null（界面画不定长条，不假装知道进度）。 */
function percentOf(done: number, total: number): number | null {
  if (!(total > 0)) return null;
  return Math.max(0, Math.min(100, Math.round((done / total) * 100)));
}

/**
 * 一行托管运行时。**所有运行时都走这一张卡**（方便以后加新的）：
 *
 *   标题 + 版本                        状态 / 安装·重装·取消 / 管理动作
 *   一句话描述（必填，说明它是什么 / 谁依赖它）
 *   统一元信息：占用 X MB · 额外事实（来源 / 组件版本 / 旧版本）
 *
 * 动作放在行内而不是页级：七样是各自独立的事，页级一个「安装运行时」按钮
 * 既说不清装哪个，也会让「只想补装 Python 库」变成整轮重下 30MB 的 node。
 *
 * `loading`（还没拿到状态）时只报「读取中」、不挂任何动作——没拿到状态就显示
 * 「未安装 / 安装」是在猜，点了也必然失败。
 */
interface RuntimeRowProps {
  id: string;
  title: string;
  /** 一句话描述：每行都必须有，位置与字号统一。 */
  description: string;
  version: string;
  installed: boolean;
  /** 旧版本号：当前钉死版本没装、磁盘上只剩这个托管版本时显示「需要更新」。 */
  outdated?: string;
  size?: number;
  /** 统一元信息里的额外事实（来源 / 组件版本 / 旧版本号等）。 */
  details?: string[];
  /** 这一行自己的警告（缺 node/npm、引擎起不来、字体未装等）。 */
  warnings?: string[];
  job?: RuntimeJobStatus;
  /** 不属于安装进度的错误（加载 / 删除 / 清理失败）。 */
  errorText?: string | null;
  /** 0–100；null 表示总长未知。 */
  progressPercent?: number | null;
  /** 状态还没拿到：不展示状态与动作。 */
  loading?: boolean;
  onInstall: () => void;
  onCancel: () => void;
  installLabel: string;
  /** 安装按钮的禁用（平台不支持 / 缺依赖 / 别的请求在途）。 */
  disabled: boolean;
  /** 取消按钮的禁用（已有取消请求在途）。 */
  cancelDisabled: boolean;
  /** 安装完成后的管理动作（清理旧版本 / 删除），与安装按钮同一排。 */
  actions?: ReactNode;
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
  disabled,
  cancelDisabled,
  actions,
}: RuntimeRowProps) {
  const t = useT();
  const running = job?.running ?? false;
  const failed = !running && job?.phase === "error" && Boolean(job.error);
  const err = failed ? job?.error : errorText;
  // 只写占用与说明，不写绝对路径：装到哪个目录是部署细节，界面上没人用得上，
  // 长路径还会把手机上的这一行折成两行、盖住状态。
  const meta = [
    installed && size > 0 ? t(`占用 ${humanSize(size)}`, `${humanSize(size)} used`) : "",
    ...details,
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <div data-runtime={id} className="rounded-lg border border-line bg-panel/40 px-2.5 py-1.5">
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className="text-[12px] font-medium text-ink">{title}</span>
        {version && <span className="font-mono text-[11px] text-muted">{version}</span>}
        <span className="ml-auto flex items-center gap-1 text-[11px]">
          {loading ? (
            <span className="text-faint">{t("读取中…", "Loading…")}</span>
          ) : running ? (
            <span className="text-faint">{phaseLabel(job?.phase ?? "", t)}</span>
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
        {!loading && (
          <Button
            size="sm"
            variant={installed ? "ghost" : "secondary"}
            disabled={running ? cancelDisabled : disabled}
            onClick={running ? onCancel : onInstall}
            icon={running ? undefined : <IconDownload size={12} />}
          >
            {running ? t("取消", "Cancel") : installLabel}
          </Button>
        )}
        {!loading && !running && actions ? <span className="flex flex-wrap items-center gap-1">{actions}</span> : null}
      </div>
      <p className="mt-0.5 text-[11px] leading-relaxed text-muted">{description}</p>
      {meta && <div className="mt-0.5 w-full break-words text-[10px] text-faint">{meta}</div>}
      {warnings.map((w, i) => (
        <div key={i} className="mt-1 flex items-start gap-1 text-[10.5px] leading-relaxed text-warn">
          <IconAlert size={11} className="mt-0.5 shrink-0" />
          <span className="min-w-0 break-words">{w}</span>
        </div>
      ))}
      {running && (
        <div className="mt-1.5">
          <div className="h-1 w-full overflow-hidden rounded-full bg-panel-strong">
            <div
              className="h-full rounded-full bg-brand/60 transition-[width] duration-300"
              style={{ width: progressPercent != null ? `${progressPercent}%` : "35%" }}
            />
          </div>
          <div className="mt-1 flex items-center justify-between gap-2 text-[10.5px] text-muted">
            <span className="min-w-0 truncate" title={job?.note}>
              {job?.note || phaseLabel(job?.phase ?? "", t)}
            </span>
            {progressPercent != null && <span className="shrink-0 font-mono">{progressPercent}%</span>}
          </div>
        </div>
      )}
      {err && <div className="mt-1 break-words text-[11px] leading-relaxed text-danger">{err}</div>}
    </div>
  );
}

export function RuntimesSettings() {
  const t = useT();
  const status = useRuntimesStore((s) => s.status);
  const error = useRuntimesStore((s) => s.error);
  const busy = useRuntimesStore((s) => s.busy);
  const load = useRuntimesStore((s) => s.load);
  const install = useRuntimesStore((s) => s.install);
  const cancel = useRuntimesStore((s) => s.cancel);
  const remove = useRuntimesStore((s) => s.remove);
  const runtimesChecking = useRuntimesStore((s) => s.checking);
  const checkUpdates = useRuntimesStore((s) => s.checkUpdates);
  const update = useRuntimesStore((s) => s.update);

  // 内置浏览器与内置 Office 的运行时与语言运行时同页管理：各读各的状态 store。
  const browser = useBrowserStore((s) => s.status);
  const browserError = useBrowserStore((s) => s.error);
  const browserBusy = useBrowserStore((s) => s.busy);
  const browserChecking = useBrowserStore((s) => s.checking);
  const loadBrowser = useBrowserStore((s) => s.load);
  const installBrowser = useBrowserStore((s) => s.install);
  const cancelBrowser = useBrowserStore((s) => s.cancel);
  const removeBrowser = useBrowserStore((s) => s.remove);
  const pruneBrowser = useBrowserStore((s) => s.prune);
  const checkBrowserUpdates = useBrowserStore((s) => s.checkUpdates);
  const updateBrowser = useBrowserStore((s) => s.update);

  const office = useOfficeStore((s) => s.status);
  const officeError = useOfficeStore((s) => s.error);
  const officeBusy = useOfficeStore((s) => s.busy);
  const officeChecking = useOfficeStore((s) => s.checking);
  const loadOffice = useOfficeStore((s) => s.load);
  const installOffice = useOfficeStore((s) => s.install);
  const cancelOffice = useOfficeStore((s) => s.cancel);
  const removeOffice = useOfficeStore((s) => s.remove);
  const pruneOffice = useOfficeStore((s) => s.prune);
  const checkOfficeUpdates = useOfficeStore((s) => s.checkUpdates);
  const updateOffice = useOfficeStore((s) => s.update);
  const fontsBusy = useOfficeStore((s) => s.fontsBusy);
  const fontsError = useOfficeStore((s) => s.fontsError);
  const installFonts = useOfficeStore((s) => s.installFonts);
  const cancelFonts = useOfficeStore((s) => s.cancelFonts);
  const removeFonts = useOfficeStore((s) => s.removeFonts);
  const updateFonts = useOfficeStore((s) => s.updateFonts);

  // 命令沙箱依赖（bubblewrap）也属于「这台机器要装点什么才能用」：它的安装状态
  // 与开关在 useAppStore 里（开关仍在「设置 → CLI」），这里只管安装 / 重装 / 更新。
  const sandbox = useAppStore((s) => s.sandbox);
  const loadSandboxStatus = useAppStore((s) => s.loadSandboxStatus);
  const installSandbox = useAppStore((s) => s.installSandbox);
  const removeSandbox = useAppStore((s) => s.removeSandbox);
  const sandboxChecking = useAppStore((s) => s.sandboxChecking);
  const sandboxCheckError = useAppStore((s) => s.sandboxCheckError);
  const checkSandboxUpdates = useAppStore((s) => s.checkSandboxUpdates);
  const updateSandbox = useAppStore((s) => s.updateSandbox);
  const [sandboxBusy, setSandboxBusy] = useState(false);

  // 页级「检查更新」并发查所有通道；谁在查都禁用按钮，避免重复请求互相覆盖。
  const checking = runtimesChecking || browserChecking || officeChecking || sandboxChecking;

  useEffect(() => {
    void load();
    void loadBrowser();
    void loadOffice();
    void loadSandboxStatus();
  }, [load, loadBrowser, loadOffice, loadSandboxStatus]);

  const node = status?.node;
  const py = status?.python;
  const installs = status?.install;
  // 「任一步骤在跑」：轮询由 store 自己管（见 useRuntimesStore 的 pollTimer），
  // 这里只用来禁掉「删除」——删到一半的目录会让下一次安装看到半成品。
  const running = status?.running ?? false;
  // 平台不支持时一律禁掉（点了必然失败），而不是让按钮自己报错。
  const supported = status?.supported ?? false;

  // 浏览器 / Office 的安装是后台任务：只在它自己跑着的时候轮询。
  const browserRunning = browser?.running ?? false;
  useEffect(() => {
    if (!browserRunning) return;
    const timer = window.setInterval(() => void loadBrowser(), 1500);
    return () => window.clearInterval(timer);
  }, [browserRunning, loadBrowser]);

  // 引擎安装与字体安装共用 /api/office 这一份状态：任一个在跑都要继续轮询，
  // 否则字体装完之后那一行会一直停在「正在下载」，直到刷新页面。
  const officeRunning = Boolean(office?.running || office?.fonts?.running);
  useEffect(() => {
    if (!officeRunning) return;
    const timer = window.setInterval(() => void loadOffice(), 1500);
    return () => window.clearInterval(timer);
  }, [officeRunning, loadOffice]);

  const removeBase = async (target: RuntimeTarget) => {
    const opts =
      target === "node"
        ? {
            title: t("删除 Node.js 运行时？", "Remove the Node.js runtime?"),
            message: t(
              `会删掉托管的 Node.js（约 ${humanSize(node?.size_bytes ?? 0)}）。\n\n内置浏览器与内置 Office 都会立刻不可用，直到重新安装。`,
              `This deletes the hosted Node.js (~${humanSize(node?.size_bytes ?? 0)}).\n\nThe built-in browser and Office will stop working until you install it again.`,
            ),
          }
        : target === "python"
          ? {
              title: t("删除 Python 运行时？", "Remove the Python runtime?"),
              message: t(
                `会删掉托管的 Python 解释器、uv 与 Python 库所在的 venv（约 ${humanSize(py?.size_bytes ?? 0)}）。\n\n模型将不能再生成 Office 文档，直到重新安装。`,
                `This deletes the hosted Python interpreter, uv and the Python libs venv (~${humanSize(py?.size_bytes ?? 0)}).\n\nThe model will not be able to author Office documents until you install it again.`,
              ),
            }
          : {
              title: t("删除 Python 库？", "Remove the Python libs?"),
              message: t(
                "会删掉模型生成文档用的 Python 库所在的 venv。\n\n模型将不能再生成 Office 文档，直到重新安装。",
                "This deletes the venv that holds the Python libs used for document authoring.\n\nThe model will not be able to author Office documents until you install them again.",
              ),
            };
    const ok = await askConfirm({ ...opts, confirmText: t("删除", "Remove"), danger: true });
    if (ok) await remove(target);
  };

  const confirmRemoveBrowser = async () => {
    const ok = await askConfirm({
      title: t("删除浏览器运行时？", "Remove browser runtime?"),
      message: t(
        `会删掉已下载的 Playwright ${browser?.playwright ?? ""} 与 ${browser?.kernels.length ?? 0} 个内核（约 300MB）。\n\n已经打开浏览器的会话会失效，重开对话后需要重新安装。`,
        `This deletes Playwright ${browser?.playwright ?? ""} and ${browser?.kernels.length ?? 0} browser build(s) (~300MB).\n\nSessions with an open browser will break until you reinstall.`,
      ),
      confirmText: t("删除", "Remove"),
      danger: true,
    });
    if (ok) await removeBrowser();
  };

  const confirmRemoveOffice = async () => {
    const ok = await askConfirm({
      title: t("删除 Office 引擎运行时？", "Remove the Office engine runtime?"),
      message: t(
        `会删掉已下载的 LibreOffice 引擎（约 ${humanSize(office?.size_bytes ?? 0)}）。\n\n内置的渲染 / 转格式 / 重算公式会从 MCP 列表里消失；已经开着的对话要重开才会跟上。中文字体单独管理，不受影响。`,
        `This deletes the LibreOffice engine (~${humanSize(office?.size_bytes ?? 0)}).\n\nThe render / convert / recalculate tools will disappear from the MCP list; open conversations need a restart. Chinese fonts are managed separately and are not affected.`,
      ),
      confirmText: t("删除", "Remove"),
      danger: true,
    });
    if (ok) await removeOffice();
  };

  const confirmRemoveFonts = async () => {
    const ok = await askConfirm({
      title: t("删除中文字体？", "Remove Chinese fonts?"),
      message: t(
        `会删掉已下载的 Noto Serif / Sans CJK 中文字体（约 ${humanSize(office?.fonts?.size_bytes ?? 0)}）。\n\n中文文档会整页显示成方块（□），直到重新安装。`,
        `This deletes the Noto Serif / Sans CJK Chinese fonts (~${humanSize(office?.fonts?.size_bytes ?? 0)}).\n\nChinese documents will render as tofu blocks (□) until you install them again.`,
      ),
      confirmText: t("删除", "Remove"),
      danger: true,
    });
    if (ok) await removeFonts();
  };

  const installSandboxNow = async () => {
    setSandboxBusy(true);
    try {
      await installSandbox();
    } finally {
      setSandboxBusy(false);
    }
  };

  const updateSandboxNow = async () => {
    setSandboxBusy(true);
    try {
      await updateSandbox();
    } finally {
      setSandboxBusy(false);
    }
  };

  const confirmRemoveSandbox = async () => {
    const ok = await askConfirm({
      title: t("删除命令沙箱依赖？", "Remove the command sandbox dependency?"),
      message: t(
        `会删掉本应用托管的 bubblewrap（约 ${humanSize(sandbox?.size_bytes ?? 0)}）。\n\n删掉后「工作区内修改」与「仅查看」两档权限不可用，命令沙箱会自动关闭（正在运行的会话会被重开），直到重新安装。`,
        `This deletes the hosted bubblewrap binary (~${humanSize(sandbox?.size_bytes ?? 0)}).\n\nThe Edit workspace and Read only permission modes stop working and the command sandbox is turned off (running sessions are reopened) until you install it again.`,
      ),
      confirmText: t("删除", "Remove"),
      danger: true,
    });
    if (!ok) return;
    setSandboxBusy(true);
    try {
      await removeSandbox();
    } finally {
      setSandboxBusy(false);
    }
  };

  const nodeOutdated = !node?.installed ? (node?.outdated_version ?? "") : "";
  const pyOutdated = !py?.installed ? (py?.outdated_version ?? "") : "";
  const nodeLatest = node?.latest ?? "";
  const nodeUpdate = Boolean(node?.update_available && nodeLatest);
  const pyLatest = py?.latest ?? "";
  const pyUpdate = Boolean(py?.update_available && pyLatest);

  // updateVersion 非空：这一行有在线更新，安装按钮变成「更新到 X」并走 update
  // （更新成功后后端会自动删除旧版本目录）。
  const row = (target: RuntimeTarget, installed: boolean, outdated = "", updateVersion = "") => ({
    job: installs?.[target],
    onInstall: () => void (updateVersion ? update(target as RuntimeUpdateTarget) : install(target)),
    onCancel: () => void cancel(target),
    installLabel: updateVersion
      ? t(`更新到 ${updateVersion}`, `Update to ${updateVersion}`)
      : installed
        ? t("重新安装", "Reinstall")
        : outdated
          ? t("更新", "Update")
          : t("安装", "Install"),
    // 三步互不影响：别的步骤在跑不该挡住这一行（它们是不同的下载物与目录）。
    disabled: !supported,
    cancelDisabled: busy,
  });

  const deleteButton = (onClick: () => void, disabled: boolean) => (
    <Button size="sm" variant="ghost" disabled={disabled} onClick={onClick} icon={<IconTrash size={12} />}>
      {t("删除", "Remove")}
    </Button>
  );

  /* -------------------------------------------------- 内置浏览器 */

  const browserInstalled = Boolean(browser?.installed);
  const browserStale = browser?.stale_versions ?? [];
  const browserOutdated = Boolean(browser && !browser.installed && browserStale.length > 0);
  const browserLatest = browser?.latest ?? "";
  const browserUpdate = Boolean(browserInstalled && browser?.update_available && browserLatest);
  const browserLoading = !browser && !browserError;
  const browserWarnings: string[] = [];
  if (browser) {
    if (browser.check_error) {
      browserWarnings.push(
        t(`检查更新失败：${browser.check_error}`, `Update check failed: ${browser.check_error}`),
      );
    }
    if (!browser.node_path) {
      browserWarnings.push(
        t(
          "缺少 node：内置浏览器需要托管 Node.js，先在 Node.js 那一行安装。",
          "node is missing: the built-in browser needs hosted Node.js — install Node.js above first.",
        ),
      );
    }
    for (const k of browser.kernels) {
      if (k.installed && !k.available) {
        browserWarnings.push(
          t(
            `${k.label} ${k.version} 起不来：${k.problem || "启动失败"}`,
            `${k.label} ${k.version} cannot start: ${k.problem || "launch failed"}`,
          ),
        );
      }
    }
  }
  const browserJob: RuntimeJobStatus | undefined = browser
    ? { phase: browser.phase, note: browser.note, error: browser.error, running: browser.running }
    : undefined;
  const browserActions = browserInstalled ? (
    <>
      {browserStale.length > 0 && (
        <Button
          size="sm"
          variant="ghost"
          disabled={browserBusy}
          onClick={() => void pruneBrowser()}
          icon={<IconTrash size={12} />}
        >
          {t(`清理旧版本（${browserStale.join("、")}）`, `Remove old version(s) (${browserStale.join(", ")})`)}
        </Button>
      )}
      {deleteButton(() => void confirmRemoveBrowser(), browserBusy)}
    </>
  ) : null;

  /* -------------------------------------------------- 内置 Office */

  const officeInstalled = Boolean(office?.installed);
  const officeStale = office?.stale_versions ?? [];
  const officeOutdated = Boolean(office && !office.installed && officeStale.length > 0);
  const officeLatest = office?.latest ?? "";
  const officeUpdate = Boolean(officeInstalled && office?.update_available && officeLatest);
  const officeLoading = !office && !officeError;
  const officeWarnings: string[] = [];
  if (office) {
    if (office.check_error) {
      officeWarnings.push(
        t(`检查更新失败：${office.check_error}`, `Update check failed: ${office.check_error}`),
      );
    }
    if (!office.engine_package) {
      officeWarnings.push(
        t(
          "当前平台没有预编译的 LibreOffice 引擎（只提供 Linux x64 / arm64 glibc 构建）。",
          "No prebuilt LibreOffice engine for this platform (only Linux x64 / arm64 glibc builds exist).",
        ),
      );
    }
    if (office.engine_package && !office.node_path) {
      officeWarnings.push(
        t(
          "缺少 node：内置 Office 需要托管 Node.js，先在 Node.js 那一行安装。",
          "node is missing: the built-in Office needs hosted Node.js — install Node.js above first.",
        ),
      );
    } else if (office.engine_package && !office.npm_path) {
      officeWarnings.push(
        t(
          "缺少 npm：Office 引擎是一棵依赖树，只能经 npm 安装（托管 Node.js 自带 npm）。",
          "npm is missing: the Office engine is a dependency tree and can only be installed via npm (hosted Node.js ships npm).",
        ),
      );
    }
    if (office.installed && office.node_path && office.backend === "unavailable") {
      officeWarnings.push(
        t(
          "引擎起不来：运行时文件都在，但这台机器缺依赖的系统库，或 CPU / glibc 不匹配。",
          "The engine cannot start: the files are present, but this machine is missing a required library or the CPU/glibc does not match.",
        ),
      );
    }
  }
  const officeJob: RuntimeJobStatus | undefined = office
    ? { phase: office.phase, note: office.note, error: office.error, running: office.running }
    : undefined;
  const officeActions = officeInstalled ? (
    <>
      {officeStale.length > 0 && (
        <Button
          size="sm"
          variant="ghost"
          disabled={officeBusy}
          onClick={() => void pruneOffice()}
          icon={<IconTrash size={12} />}
        >
          {t(`清理旧版本（${officeStale.join("、")}）`, `Remove old version(s) (${officeStale.join(", ")})`)}
        </Button>
      )}
      {deleteButton(() => void confirmRemoveOffice(), officeBusy)}
    </>
  ) : null;

  /* -------------------------------------------------- 中文字体 */

  const fonts = office?.fonts;
  const fontsInstalled = Boolean(fonts?.installed);
  const fontsRunning = Boolean(fonts?.running);
  const fontsLatest = fonts?.latest ?? "";
  const fontsUpdate = Boolean(fontsInstalled && fonts?.update_available && fontsLatest);
  const fontsLoading = !office && !officeError;
  const fontsWarnings: string[] = [];
  if (fonts) {
    if (fonts.check_error) {
      fontsWarnings.push(
        t(`检查更新失败：${fonts.check_error}`, `Update check failed: ${fonts.check_error}`),
      );
    }
    if (!fontsInstalled) {
      fontsWarnings.push(
        t(
          "中文文档会整页显示成方块（□）。",
          "Chinese documents will render as whole pages of tofu blocks (□).",
        ),
      );
    }
  }
  const fontsJob: RuntimeJobStatus | undefined = fonts
    ? {
        phase: fontsRunning ? "downloading" : "",
        note: fontsRunning ? t("正在下载中文字体（约 57MB）", "Downloading Chinese fonts (~57 MB)") : "",
        error: "",
        running: fontsRunning,
      }
    : undefined;
  const fontsActions = fontsInstalled
    ? deleteButton(() => void confirmRemoveFonts(), fontsBusy || fontsRunning || Boolean(office?.running))
    : null;

  // 统一运行时清单：每一项必须给齐 description / version / installed / 动作。
  // 以后加新的运行时只在这里加一项，行内布局、状态、按钮与元信息不用另写。
  const sandboxVersion = sandbox?.available ? sandbox.version.replace(/^bubblewrap\s+/i, "") : "";
  const sandboxLatest = sandbox?.latest ?? "";
  const sandboxUpdate = Boolean(sandbox?.available && sandbox?.managed && sandbox?.update_available && sandboxLatest);
  const sandboxWarnings: string[] = [];
  const sandboxCheckFailure = sandboxCheckError || sandbox?.check_error || "";
  if (sandboxCheckFailure) {
    sandboxWarnings.push(
      t(`检查更新失败：${sandboxCheckFailure}`, `Update check failed: ${sandboxCheckFailure}`),
    );
  }
  const sandboxDetails = sandbox
    ? [
        ...(sandboxUpdate ? [t(`最新 ${sandboxLatest}`, `latest ${sandboxLatest}`)] : []),
        ...(sandbox.available
          ? sandbox.managed
            ? []
            : [t("来自系统", "from the system")]
          : sandbox.note
            ? [sandbox.note]
            : []),
      ]
    : [];
  const sandboxActions =
    sandbox?.available && sandbox.managed
      ? deleteButton(() => void confirmRemoveSandbox(), sandboxBusy)
      : null;

  const rows: RuntimeRowProps[] = [
    {
      id: "sandbox",
      title: t("命令沙箱依赖（bubblewrap）", "Command sandbox dependency (bubblewrap)"),
      description: t(
        "让「工作区内修改」与「仅查看」两档权限在系统沙箱里跑命令；装好后沙箱会自动开启。",
        "Lets the Edit workspace and Read only permission modes run commands inside the command sandbox; installing also turns the sandbox on.",
      ),
      version: sandboxVersion,
      installed: Boolean(sandbox?.available),
      outdated: sandboxUpdate ? sandboxLatest : "",
      size: sandbox?.size_bytes ?? 0,
      details: sandboxDetails,
      warnings: sandboxWarnings,
      loading: !sandbox,
      onInstall: () => void (sandboxUpdate ? updateSandboxNow() : installSandboxNow()),
      onCancel: () => {},
      installLabel: sandboxBusy
        ? t("安装中…", "Installing…")
        : sandboxUpdate
          ? t(`更新到 ${sandboxLatest}`, `Update to ${sandboxLatest}`)
          : sandbox?.available
            ? t("重新安装", "Reinstall")
            : t("安装", "Install"),
      disabled: sandboxBusy,
      cancelDisabled: true,
      actions: sandboxActions,
    },
    {
      id: "node",
      title: "Node.js",
      description: t(
        "内置浏览器与内置 Office 引擎共用的 Node.js 运行时（不回退系统 PATH）。",
        "Node.js runtime shared by the built-in browser and Office engine (no fallback to system PATH).",
      ),
      version: node?.version ?? "",
      installed: Boolean(node?.installed),
      outdated: nodeUpdate ? nodeLatest : nodeOutdated,
      size: node?.size_bytes ?? 0,
      details: [
        ...(nodeUpdate ? [t(`最新 ${nodeLatest}`, `latest ${nodeLatest}`)] : []),
        ...(nodeOutdated ? [t(`旧版本 ${nodeOutdated}`, `old ${nodeOutdated}`)] : []),
        ...(node?.version_actual && node.version_actual !== `v${node.version}`
          ? [t(`实测 ${node.version_actual}`, `actual ${node.version_actual}`)]
          : []),
      ],
      warnings: node?.check_error
        ? [t(`检查更新失败：${node.check_error}`, `Update check failed: ${node.check_error}`)]
        : [],
      loading: !status,
      actions: node?.installed ? deleteButton(() => void removeBase("node"), busy || running) : null,
      ...row("node", Boolean(node?.installed), nodeOutdated, nodeUpdate ? nodeLatest : ""),
    },
    {
      id: "python",
      title: "Python",
      description: t(
        "托管 Python 解释器与 uv；Python 库装在它的 venv 里。",
        "Hosted Python interpreter and uv; the Python libs live in its venv.",
      ),
      version: py?.py_version ?? "",
      installed: Boolean(py?.installed),
      outdated: pyUpdate ? pyLatest : pyOutdated,
      size: py?.size_bytes ?? 0,
      details: py
        ? [
            ...(pyUpdate ? [t(`最新 ${pyLatest}`, `latest ${pyLatest}`)] : []),
            ...(pyOutdated ? [t(`旧版本 ${pyOutdated}`, `old ${pyOutdated}`)] : []),
          ]
        : [],
      warnings: py?.check_error
        ? [t(`检查更新失败：${py.check_error}`, `Update check failed: ${py.check_error}`)]
        : [],
      loading: !status,
      actions: py?.installed ? deleteButton(() => void removeBase("python"), busy || running) : null,
      ...row("python", Boolean(py?.installed), pyOutdated, pyUpdate ? pyLatest : ""),
    },
    {
      id: "libs",
      title: t("Python 库（docx/xlsx/pptx）", "Python libs (docx/xlsx/pptx)"),
      description: t(
        "模型生成 docx / xlsx / pptx 用的 python-docx · openpyxl · python-pptx。",
        "python-docx, openpyxl and python-pptx for model-authored docx / xlsx / pptx.",
      ),
      version: py ? `Python ${py.py_version}` : "",
      installed: Boolean(py?.venv_installed),
      size: py?.venv_size_bytes ?? 0,
      warnings:
        py && !py.installed
          ? [t("先装 Python 解释器，再装库：库装在它的 venv 里。", "Install Python first: the libraries live in a venv built on it.")]
          : [],
      loading: !status,
      actions: py?.venv_installed ? deleteButton(() => void removeBase("libs"), busy || running) : null,
      ...row("libs", Boolean(py?.venv_installed)),
    },
    {
      id: "browser",
      title: t("内置浏览器（Playwright）", "Built-in browser (Playwright)"),
      description: t(
        "让模型用真实浏览器打开页面：JS 渲染、登录态、点击翻页、截图确认布局。",
        "Lets the model drive a real browser: JS-rendered pages, login state, clicking, screenshots.",
      ),
      version: browser ? `playwright ${browser.playwright}` : "",
      installed: browserInstalled,
      outdated: browserUpdate ? browserLatest : browserOutdated ? browserStale.join("、") : "",
      size: browser?.size_bytes ?? 0,
      details: browser
        ? [
            ...(browserUpdate ? [t(`最新 ${browserLatest}`, `latest ${browserLatest}`)] : []),
            ...(browserOutdated ? [t(`旧版本 ${browserStale.join("、")}`, `old ${browserStale.join(", ")}`)] : []),
            ...(!browserOutdated && browserInstalled && browserStale.length > 0
              ? [t(`旧版本 ${browserStale.join("、")} 仍占磁盘`, `old ${browserStale.join(", ")} still on disk`)]
              : []),
            ...(browserInstalled && browser.testing ? [t("内核自检中…", "Checking browser build…")] : []),
          ]
        : [],
      warnings: browserWarnings,
      loading: browserLoading,
      job: browserJob,
      errorText: browserError,
      progressPercent: browser ? percentOf(browser.progress, browser.total) : null,
      onInstall: () => void (browserUpdate ? updateBrowser() : installBrowser()),
      onCancel: () => void cancelBrowser(),
      installLabel: browserUpdate
        ? t(`更新到 ${browserLatest}`, `Update to ${browserLatest}`)
        : browserInstalled
          ? t("重新安装", "Reinstall")
          : browserOutdated
            ? t("更新", "Update")
            : t("安装", "Install"),
      disabled: !browser || !browser.node_path || browserBusy,
      cancelDisabled: browserBusy,
      actions: browserActions,
    },
    {
      id: "office",
      title: t("内置 Office 引擎（LibreOffice）", "Built-in Office engine (LibreOffice)"),
      description: t(
        "让模型渲染、转换与重算 Office 文档的 LibreOffice 引擎。",
        "LibreOffice engine for rendering, converting and recalculating Office documents.",
      ),
      version: office ? `libreoffice-kit ${office.kit_version}` : "",
      installed: officeInstalled,
      outdated: officeUpdate ? officeLatest : officeOutdated ? officeStale.join("、") : "",
      size: office?.size_bytes ?? 0,
      details: office
        ? [
            ...(officeUpdate ? [t(`最新 ${officeLatest}`, `latest ${officeLatest}`)] : []),
            ...(officeOutdated ? [t(`旧版本 ${officeStale.join("、")}`, `old ${officeStale.join(", ")}`)] : []),
            ...(!officeOutdated && officeInstalled && officeStale.length > 0
              ? [t(`旧版本 ${officeStale.join("、")} 仍占磁盘`, `old ${officeStale.join(", ")} still on disk`)]
              : []),
          ]
        : [],
      warnings: officeWarnings,
      loading: officeLoading,
      job: officeJob,
      errorText: officeError,
      onInstall: () => void (officeUpdate ? updateOffice() : installOffice()),
      onCancel: () => void cancelOffice(),
      installLabel: officeUpdate
        ? t(`更新到 ${officeLatest}`, `Update to ${officeLatest}`)
        : officeInstalled
          ? t("重新安装", "Reinstall")
          : officeOutdated
            ? t("更新", "Update")
            : t("安装", "Install"),
      disabled:
        !office ||
        !office.engine_package ||
        !office.node_path ||
        !office.npm_path ||
        officeBusy ||
        fontsRunning,
      cancelDisabled: officeBusy,
      actions: officeActions,
    },
    {
      id: "fonts",
      title: t("中文字体（Noto Serif / Sans CJK SC）", "Chinese fonts (Noto Serif / Sans CJK SC)"),
      description: t(
        "中文文档渲染用的 Noto Serif / Sans CJK SC 字体。",
        "Noto Serif / Sans CJK SC fonts for rendering Chinese documents.",
      ),
      version: fonts?.version ?? "",
      installed: fontsInstalled,
      outdated: fontsUpdate ? fontsLatest : "",
      size: fonts?.size_bytes ?? 0,
      details: fontsUpdate ? [t(`最新 ${fontsLatest}`, `latest ${fontsLatest}`)] : [],
      warnings: fontsWarnings,
      loading: fontsLoading,
      job: fontsJob,
      errorText: fontsError || officeError || fonts?.error,
      onInstall: () => void (fontsUpdate ? updateFonts() : installFonts()),
      onCancel: () => void cancelFonts(),
      installLabel: fontsUpdate
        ? t(`更新到 ${fontsLatest}`, `Update to ${fontsLatest}`)
        : fontsInstalled
          ? t("重新安装", "Reinstall")
          : t("安装", "Install"),
      disabled: !office || fontsBusy || Boolean(office.running),
      cancelDisabled: fontsBusy || Boolean(office?.running),
      actions: fontsActions,
    },
  ];

  // 页级「检查更新」：六项一起查。各 store 只负责发请求与落状态，汇总提示在这里
  // 统一弹一次（分散在各 store 里一次点击会连弹好几条 toast）。
  const checkAllUpdates = async () => {
    await Promise.allSettled([
      checkUpdates(),
      checkBrowserUpdates(),
      checkOfficeUpdates(),
      checkSandboxUpdates(),
    ]);
    const rs = useRuntimesStore.getState().status;
    const bs = useBrowserStore.getState().status;
    const os = useOfficeStore.getState().status;
    const sb = useAppStore.getState().sandbox;
    const updates: string[] = [];
    if (rs?.node.update_available && rs.node.latest) updates.push(`Node.js ${rs.node.latest}`);
    if (rs?.python.update_available && rs.python.latest) updates.push(`Python ${rs.python.latest}`);
    if (sb?.update_available && sb.latest) updates.push(`bubblewrap ${sb.latest}`);
    if (bs?.update_available && bs.latest) updates.push(`playwright ${bs.latest}`);
    if (os?.update_available && os.latest) updates.push(`libreoffice-kit ${os.latest}`);
    if (os?.fonts?.update_available && os.fonts.latest) updates.push(`fonts-noto-cjk ${os.fonts.latest}`);

    const showToast = useAppStore.getState().showToast;
    if (updates.length > 0) {
      showToast(t(`发现可用更新：${updates.join("、")}`, `Updates available: ${updates.join(", ")}`));
      return;
    }
    const failed = Boolean(
      rs?.node.check_error ||
        rs?.python.check_error ||
        bs?.check_error ||
        os?.check_error ||
        os?.fonts?.check_error ||
        sb?.check_error ||
        useAppStore.getState().sandboxCheckError ||
        useRuntimesStore.getState().error ||
        useBrowserStore.getState().error ||
        useOfficeStore.getState().error ||
        useOfficeStore.getState().fontsError,
    );
    if (failed) return;
    const allInstalled = Boolean(
      rs?.node.installed &&
        rs?.python.installed &&
        bs?.installed &&
        os?.installed &&
        os?.fonts?.installed &&
        sb?.available,
    );
    showToast(
      allInstalled
        ? t("运行时已是最新", "Runtimes are up to date")
        : t("更新检查完成（部分运行时尚未安装）", "Update check complete (some runtimes are not installed)"),
    );
  };

  return (
    <SettingsPage
      title={t("运行时", "Runtimes")}
      desc={t(
        "本应用自带的全部托管运行时：命令沙箱依赖（bubblewrap）、Node.js、Python、Python 库、内置浏览器、内置 Office 引擎与中文字体。",
        "Every hosted runtime shipped with this app: the command sandbox dependency (bubblewrap), Node.js, Python, Python libs, the built-in browser, the built-in Office engine and Chinese fonts.",
      )}
    >
      {error && (
        <div className="mb-3 flex items-start gap-1.5 rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-[11.5px] text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
          <IconAlert size={13} className="mt-0.5 shrink-0" />
          <span className="min-w-0 break-words">{error}</span>
        </div>
      )}

      {status && !status.supported && (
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

      <Section
        title={t("托管运行时", "Hosted runtimes")}
        actions={
          <Button
            size="sm"
            variant="secondary"
            icon={<IconRefresh size={13} />}
            disabled={checking || !status || running || browserBusy || officeBusy || fontsBusy || sandboxBusy}
            onClick={() => void checkAllUpdates()}
          >
            {checking ? t("检查中…", "Checking…") : t("检查更新", "Check for updates")}
          </Button>
        }
      >
        <div className="space-y-1.5">
          {rows.map((row) => (
            <RuntimeRow key={row.id} {...row} />
          ))}
        </div>
      </Section>
    </SettingsPage>
  );
}
