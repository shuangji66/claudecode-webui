import { createContext, useContext, useEffect } from "react";
import { IconSpeaker, IconStopOutline } from "../common/Icons";
import { useT } from "../../lib/i18n";
import {
  currentReadAloudTargetKey,
  preloadReadAloudVoices,
  speechSynthesisSupported,
  startReadAloud,
  stopReadAloud,
  useReadAloudState,
} from "../../lib/readAloud";
import { useReadAloudMode } from "../../lib/readAloudPref";
import { useAppStore } from "../../store/useAppStore";

/**
 * 这份消息流所属会话的 id：作为朗读标识的前缀，切换对话卸载时按前缀停掉本组朗读，
 * 且切到别的对话再回来时同名条目不会和旧朗读串号。
 */
export const ReadAloudGroupContext = createContext<string>("default");

const BUTTON = "flex h-7 w-7 shrink-0 items-center justify-center rounded-md";
const BUTTON_IDLE = "text-faint hover:bg-panel-strong hover:text-ink active:text-brand";

/**
 * 回复旁的「朗读」按钮：用浏览器自带的免费语音合成逐段朗读（先清洗掉代码块/表格等）。
 *
 * 只在「通用设置 → 语音朗读」开启、且当前浏览器支持 `speechSynthesis` 时出现。
 * 正在朗读时显示静态停止图标 + 「朗读中」字样（不用循环动画，遵守坑库规则 11）；
 * 关闭开关或目标所在列表卸载（切对话）时停止朗读，不留后台声音。
 */
export function ReadAloudButton({ text, id }: { text: string; id: string }) {
  const group = useContext(ReadAloudGroupContext);
  const targetKey = `${group}:${id}`;
  const t = useT();
  const mode = useReadAloudMode();
  const state = useReadAloudState();
  const showToast = useAppStore((s) => s.showToast);

  useEffect(() => {
    if (mode === "off") stopReadAloud();
    else preloadReadAloudVoices(); // 开关开着时提前连上系统 TTS 服务、预热音色列表
  }, [mode]);

  useEffect(() => {
    const group = targetKey.split(":")[0];
    return () => {
      const cur = currentReadAloudTargetKey();
      if (cur && cur.startsWith(`${group}:`)) stopReadAloud();
    };
  }, [targetKey]);

  if (mode !== "on" || !speechSynthesisSupported() || !text.trim()) return null;

  const active = state.targetKey === targetKey;
  const label = active ? t("停止朗读", "Stop reading") : t("朗读回复", "Read aloud");

  return (
    <span className="inline-flex shrink-0 items-center gap-1">
      <button
        type="button"
        onClick={() => {
          if (active) {
            stopReadAloud();
            return;
          }
          const ok = startReadAloud(text, targetKey, {
            onError: (kind) => {
              if (kind === "no-voice") {
                showToast(t("当前设备没有可用的语音引擎或音色", "No speech voice is available on this device"));
              } else {
                showToast(t("朗读中断，请重试", "Reading stopped unexpectedly; try again"));
              }
            },
          });
          if (!ok) showToast(t("没有可朗读的正文", "There is no readable text"));
        }}
        aria-label={label}
        aria-pressed={active}
        title={label}
        className={`${BUTTON} ${active ? "bg-brand-soft text-brand" : BUTTON_IDLE}`}
      >
        {active ? <IconStopOutline size={14} /> : <IconSpeaker size={14} />}
      </button>
      {active && (
        <span className="text-brand chat-caption">
          {state.segmentCount > 1
            ? t(`朗读中 ${state.segmentIndex}/${state.segmentCount}`, `Reading ${state.segmentIndex}/${state.segmentCount}`)
            : t("朗读中", "Reading")}
        </span>
      )}
    </span>
  );
}
