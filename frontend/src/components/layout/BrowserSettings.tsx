// 「设置 → MCP → 内置浏览器」：内置浏览器能力的说明与状态展示。
//
// **这张卡不管理运行时**：Playwright 与 Chromium 内核的下载 / 更新 / 删除统一在
// 「设置 → 运行时」里；MCP 页只回答「这个内置服务是什么、现在能不能用」。
// 不要在卡片里放安装 / 删除 / 进度条——两个地方都能装会让「到底装的是哪一份」
// 变得说不清，而且运行时页才是统一管理更新与清理的入口。
import { useEffect } from "react";
import { useT } from "../../lib/i18n";
import { useBrowserStore } from "../../store/useBrowserStore";
import { Collapsible } from "../common/Collapsible";
import { IconMonitor } from "../common/Icons";

/** 安装阶段的文案（只读状态展示用；认不出的原样显示）。 */
function phaseLabel(phase: string, t: (zh: string, en: string) => string): string {
  switch (phase) {
    case "downloading":
      return t("正在下载", "Downloading");
    case "extracting":
      return t("正在解包", "Extracting");
    case "installing":
      return t("正在安装内核", "Installing browsers");
    case "done":
      return t("已就绪", "Ready");
    default:
      return t("正在安装", "Installing");
  }
}

export function BrowserSettings() {
  const t = useT();
  const status = useBrowserStore((s) => s.status);
  const load = useBrowserStore((s) => s.load);

  useEffect(() => {
    void load();
  }, [load]);

  // 只读状态也要跟着跑完：安装中的那一刻摘要不能一直停在「未安装」。
  const running = status?.running ?? false;
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => void load(), 1500);
    return () => window.clearInterval(timer);
  }, [running, load]);

  const installed = status?.installed ?? false;
  const broken = (status?.kernels ?? []).some((k) => k.installed && !k.available);
  const stale = status?.stale_versions ?? [];
  const outdated = !installed && stale.length > 0;

  const summary = !status
    ? ""
    : running
      ? phaseLabel(status.phase, t)
      : installed
        ? broken
          ? t("内核起不来", "Cannot start")
          : t("已就绪", "Ready")
        : !status.node_path
          ? t("缺少 node", "node missing")
          : outdated
            ? t("需要更新", "Update needed")
            : t("未安装", "Not installed");

  return (
    <div className="mb-5">
      <Collapsible
        title={t("内置浏览器（ccweb-browser）", "Built-in browser (ccweb-browser)")}
        icon={<IconMonitor size={13} />}
        summary={summary}
        tone="muted"
      >
        <p className="mb-2 text-[11px] leading-relaxed text-muted">
          {t(
            "让模型用真实浏览器打开页面：JS 渲染、登录态、点击翻页、截图确认布局。",
            "Lets the model drive a real browser: JS-rendered pages, login state, clicking, screenshots.",
          )}
        </p>
        <p className="text-[11px] leading-relaxed text-faint">
          {t(
            "运行时（Playwright 与 Chromium 内核）在「设置 → 运行时」里下载、更新与删除。",
            "The runtime (Playwright and Chromium builds) is downloaded, updated and removed under Settings → Runtimes.",
          )}
        </p>
      </Collapsible>
    </div>
  );
}
