import { useT } from "../../lib/i18n";
import { useBotsStore } from "../../store/useBotsStore";
import { Button } from "../common/Button";
import { Select } from "../common/Select";
import type { BindTarget } from "./BotShared";
import { chatDisplayName } from "../../lib/chatIds";
import { ChatID } from "./BotCards";

export function BindForm({
  target,
  workspaceOptions,
  onChange,
  onDone,
}: {
  target: BindTarget;
  workspaceOptions: { value: string; label: string }[];
  onChange: (t: BindTarget) => void;
  onDone: () => void;
}) {
  const t = useT();
  const bind = useBotsStore((s) => s.bind);
  const busy = useBotsStore((s) => s.busy);

  const submit = async () => {
    const created = await bind(target.botID, {
      chat_id: target.chatID,
      kind: target.kind,
      title: target.title,
      workspace: target.workspace,
    });
    if (created) onDone();
  };

  return (
    <div className="space-y-3">
      <p className="text-[11px] leading-relaxed text-muted">
        {t(
          "把这个聊天换到另一个工作区：下一次收到消息时会在新工作区里新建一条对话，旧的那条留在列表里。",
          "Move this chat to another workspace: the next message creates a conversation there; the old one stays in the list.",
        )}
      </p>
      <div className="rounded-lg border border-line bg-panel/50 px-3 py-2">
        <div className="text-[12px] text-ink">{chatDisplayName(target.title, target.chatID)}</div>
        <div className="mt-0.5 flex flex-wrap items-center gap-x-1 gap-y-0.5 font-mono text-[10px] text-faint">
          <ChatID id={target.chatID} mono />
          <span className="font-sans">· {target.kind === "group" ? t("群聊", "Group") : t("单聊", "Direct")}</span>
          {target.botLabel ? <span className="font-sans">· {target.botLabel}</span> : null}
        </div>
      </div>
      <label className="block">
        <span className="mb-1 block text-[11px] text-muted">{t("工作区", "Workspace")}</span>
        <Select
          value={target.workspace}
          ariaLabel={t("工作区", "Workspace")}
          placeholder={t("选择工作区", "Pick a workspace")}
          options={workspaceOptions}
          onChange={(v) => onChange({ ...target, workspace: v })}
        />
      </label>
      <div className="flex justify-end gap-2 pt-1">
        <Button variant="ghost" size="sm" onClick={onDone}>
          {t("取消", "Cancel")}
        </Button>
        <Button variant="primary" size="sm" onClick={() => void submit()} disabled={busy || !target.workspace}>
          {t("保存", "Save")}
        </Button>
      </div>
    </div>
  );
}
