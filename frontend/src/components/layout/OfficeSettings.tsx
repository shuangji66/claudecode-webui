// 「设置 → MCP → 内置 Office」：内置 Office 能力的说明与状态展示。
//
// **这张卡不管理运行时**：LibreOffice 引擎、中文字体与生成文档用的 Python 库，
// 下载 / 更新 / 删除都在「设置 → 运行时」里统一做；MCP 页只回答「这个内置服务
// 是什么、现在能不能用」。不要在卡片里放安装 / 删除 / 进度条。
import { useEffect } from "react";
import { useT } from "../../lib/i18n";
import { useOfficeStore } from "../../store/useOfficeStore";
import { useRuntimesStore } from "../../store/useRuntimesStore";
import { Collapsible } from "../common/Collapsible";
import { IconFileText } from "../common/Icons";

/** 安装阶段的文案（只读状态展示用）。 */
function phaseLabel(phase: string, t: (zh: string, en: string) => string): string {
  switch (phase) {
    case "downloading":
      return t("正在下载", "Downloading");
    case "installing":
      return t("正在安装", "Installing");
    case "done":
      return t("已就绪", "Ready");
    default:
      return t("正在安装", "Installing");
  }
}

export function OfficeSettings() {
  const t = useT();
  const status = useOfficeStore((s) => s.status);
  const load = useOfficeStore((s) => s.load);
  const runtimes = useRuntimesStore((s) => s.status);
  const loadRuntimes = useRuntimesStore((s) => s.load);

  useEffect(() => {
    void load();
    void loadRuntimes();
  }, [load, loadRuntimes]);

  // 引擎 / 字体任一在装都要继续拉状态（缺字体的摘要装完要及时变成「已就绪」）。
  const running = Boolean(status?.running || status?.fonts?.running);
  useEffect(() => {
    if (!running) return;
    const timer = window.setInterval(() => void load(), 1500);
    return () => window.clearInterval(timer);
  }, [running, load]);

  const installed = status?.installed ?? false;
  const pyReady = runtimes?.python?.venv_installed ?? false;
  const fontsReady = status?.fonts ? status.fonts.installed : true;
  const backend = status?.backend ?? "";
  const stale = status?.stale_versions ?? [];
  const outdated = !installed && stale.length > 0;

  // 摘要要能一眼区分「装好了但缺库 / 缺字体」「引擎起不来」与各种没装的原因；
  // 详情与安装动作都在「设置 → 运行时」，这里只报结论。
  const summary = !status
    ? ""
    : running
      ? phaseLabel(status.phase, t)
      : installed
        ? backend === "unavailable"
          ? t("引擎起不来", "Engine unavailable")
          : !pyReady
            ? t("能看不能生成", "Read-only: libs missing")
            : !fontsReady
              ? t("缺少中文字体", "Chinese fonts missing")
              : t("已就绪", "Ready")
        : !status.engine_package
          ? t("本平台不支持", "Unsupported platform")
          : !status.node_path
            ? t("缺少 node", "node missing")
            : !status.npm_path
              ? t("缺少 npm", "npm missing")
              : outdated
                ? t("需要更新", "Update needed")
                : t("未安装", "Not installed");

  return (
    <div className="mb-5">
      <Collapsible
        title={t("内置 Office（ccweb-office）", "Built-in Office (ccweb-office)")}
        icon={<IconFileText size={13} />}
        summary={summary}
        tone="muted"
      >
        <p className="mb-2 text-[11px] leading-relaxed text-muted">
          {t(
            "让模型生成 docx / xlsx / pptx，并把它们渲染成图片自己看效果、导出 PDF、重算工作表公式。",
            "Lets the model create docx / xlsx / pptx documents, render them to images to check the layout, export PDF, and recalculate worksheet formulas.",
          )}
        </p>
        <p className="text-[11px] leading-relaxed text-faint">
          {t(
            "运行时（LibreOffice 引擎与中文字体）和生成文档用的 Python 库，都在「设置 → 运行时」里下载、更新与删除。",
            "The runtime (LibreOffice engine and Chinese fonts) and the Python libs for authoring are downloaded, updated and removed under Settings → Runtimes.",
          )}
        </p>
      </Collapsible>
    </div>
  );
}
