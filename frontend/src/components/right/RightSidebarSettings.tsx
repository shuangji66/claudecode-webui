import { useT } from "../../lib/i18n";
import { LINK_TARGETS, setLinkOpen, useLinkOpen, type LinkOpenTarget } from "../../lib/linkOpen";
import { useAppStore } from "../../store/useAppStore";
import { IconChevronLeft } from "../common/Icons";
import { Select } from "../common/Select";
import { SettingRow } from "../layout/settings/Section";
import { CodeHostingSettings } from "./CodeHostingSettings";

/**
 * 右侧栏开始页的「右侧栏设置」。
 *
 * 只放与右侧栏 / 新会话能力直接相关的三项：链接打开方式（本机偏好）、
 * 时间线与持久终端（后端 settings，只对新建会话生效）。
 */
export function RightSidebarSettings({ onBack }: { onBack: () => void }) {
  const t = useT();
  const settings = useAppStore((s) => s.settings);
  const saving = useAppStore((s) => s.settingsSaving);
  const saveSettings = useAppStore((s) => s.saveSettings);
  const showToast = useAppStore((s) => s.showToast);
  const linkTarget = useLinkOpen();

  const save = async (patch: Parameters<typeof saveSettings>[0]) => {
    const ok = await saveSettings(patch);
    showToast(ok ? t("已保存", "Saved") : t("保存失败", "Save failed"));
  };

  const linkTargetHint =
    linkTarget === "tab"
      ? t(
          "点对话里的链接，在右侧栏的浏览器标签里打开，不离开当前页。",
          "Links in the chat open in the sidebar browser tab, without leaving this page.",
        )
      : t(
          "点对话里的链接，在浏览器的新标签页里打开。",
          "Links in the chat open in a new browser tab.",
        );

  return (
    <div className="flex h-full min-h-0 flex-col bg-canvas">
      <div className="flex h-[42px] shrink-0 items-center gap-1 border-b border-line px-2 pointer-coarse:h-[48px]">
        <button
          type="button"
          onClick={onBack}
          className="rounded-md p-1.5 text-muted hover:bg-black/5 hover:text-ink pointer-coarse:p-2"
          aria-label={t("返回开始页", "Back to start")}
          title={t("返回开始页", "Back to start")}
        >
          <IconChevronLeft size={15} className="pointer-coarse:h-[17px] pointer-coarse:w-[17px]" />
        </button>
        <h3 className="min-w-0 flex-1 truncate text-[12px] font-medium text-ink pointer-coarse:text-[13px]">
          {t("右侧栏设置", "Right sidebar settings")}
        </h3>
      </div>

      <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto px-3 pb-[calc(var(--ccweb-safe-bottom)+16px)]">
        <SettingRow
          title={t("链接打开方式", "Where links open")}
          desc={linkTargetHint}
        >
          <Select
            variant="pill"
            ariaLabel={t("链接打开方式", "Where links open")}
            value={linkTarget}
            onChange={(next) => setLinkOpen(next as LinkOpenTarget)}
            options={LINK_TARGETS.map((target) => ({
              value: target,
              label: target === "tab" ? t("侧栏标签", "Sidebar tab") : t("浏览器标签页", "Browser tab"),
            }))}
            menuWidth={148}
          />
        </SettingRow>

        <SettingRow
          title={t("时间线", "Timeline")}
          desc={t(
            "开启后维护持久任务树，输入框上方与右侧栏显示进度；会取代 Todo / Tasks 工具，并按 15 分钟 / 1 小时 / 4 小时在后台生成进展报告（会额外消耗 token）。",
            "Maintains a persistent task tree with progress above the composer and in the sidebar; replaces Todo / Tasks tools and generates progress reports in the background at 15 min / 1 hour / 4 hours (uses extra tokens).",
          )}
        >
          <Select
            variant="pill"
            ariaLabel={t("时间线", "Timeline")}
            value={settings?.timeline_enabled ? "on" : "off"}
            options={[
              { value: "off", label: t("关闭", "Off") },
              { value: "on", label: t("开启", "On") },
            ]}
            menuWidth={140}
            disabled={saving}
            onChange={(next) => void save({ timeline_enabled: next === "on" })}
          />
        </SettingRow>

        <SettingRow
          title={t("持久终端", "Persistent terminal")}
          desc={t(
            "开启后在右侧栏的可见终端里运行长命令或交互式程序，你可以旁观、接管输入或交还给 Agent；沙箱内免审批，沙箱外逐次审批。仅对新建会话生效。",
            "Runs long-running or interactive work in visible sidebar terminals; you can watch, take over, or hand back. Pre-approved only inside the sandbox, otherwise approved per call. Applies to new sessions.",
          )}
        >
          <Select
            variant="pill"
            ariaLabel={t("持久终端", "Persistent terminal")}
            value={settings?.terminal_enabled ? "on" : "off"}
            options={[
              { value: "off", label: t("关闭", "Off") },
              { value: "on", label: t("开启", "On") },
            ]}
            menuWidth={140}
            disabled={saving}
            onChange={(next) => void save({ terminal_enabled: next === "on" })}
          />
        </SettingRow>

        <CodeHostingSettings />
      </div>
    </div>
  );
}
