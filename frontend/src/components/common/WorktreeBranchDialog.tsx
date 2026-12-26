import { useEffect, useState } from "react";
import { useT } from "../../lib/i18n";
import {
  DEFAULT_WORKTREE_BRANCH_PREFIX,
  branchNameProblem,
  branchNameProblemText,
  getWorktreePrefixChoice,
  setWorktreePrefixChoice,
} from "../../lib/branchName";
import { Dialog } from "../common/Dialog";
import { Button } from "../common/Button";

export interface WorktreeBranchDialogProps {
  open: boolean;
  /** 传入后标题变成「改名后重试」，显示失败原因。 */
  retryMessage?: string;
  /** 初始分支名；空串表示「自动命名」。 */
  initial?: string;
  busy?: boolean;
  /**
   * 提交回调：name 为空串表示恢复自动命名。
   * 返回 true 关闭弹窗；返回字符串则作为服务端错误显示在输入框下方并保持弹窗打开。
   */
  onSubmit: (name: string) => Promise<boolean | string>;
  onClose: () => void;
}

/** 受控的分支名表单（输入 + 规则校验 + 前缀勾选），供独立弹窗与全局重试队列复用。 */
export function WorktreeBranchForm({
  value,
  onChange,
  error = "",
  disabled = false,
  autoFocus = false,
  retryMessage,
  onSubmit,
}: {
  value: string;
  onChange: (full: string) => void;
  error?: string;
  disabled?: boolean;
  autoFocus?: boolean;
  retryMessage?: string;
  /** 在输入框里按回车（非输入法组合期）时调用。 */
  onSubmit?: () => void;
}) {
  const t = useT();
  const prefix = DEFAULT_WORKTREE_BRANCH_PREFIX;
  const [prefixed, setPrefixed] = useState(() => value.startsWith(prefix) || (value === "" && getWorktreePrefixChoice()));
  const body = value.startsWith(prefix) ? value.slice(prefix.length) : value;

  const problem = value.trim() ? branchNameProblem(value.trim()) : null;
  const ruleError = problem ? branchNameProblemText(problem, t) : "";

  useEffect(() => {
    if (value && !value.startsWith(prefix) && prefixed) {
      // 外部把值重置为不带前缀的名称时跟随。
      setPrefixed(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value, prefix]);

  const compose = (nextBody: string, nextPrefixed: boolean) => {
    // 用户从外部粘贴了完整带前缀的名字时先剥掉一层，避免拼出 ccweb/ccweb/...。
    const trimmed = (nextBody.startsWith(prefix) ? nextBody.slice(prefix.length) : nextBody).trim();
    onChange(trimmed === "" ? "" : `${nextPrefixed ? prefix : ""}${trimmed}`);
  };

  const hint =
    retryMessage ||
    t("留空将自动命名：先用短编号，再按任务标题生成语义分支名。", "Leave empty for auto naming: a short code first, then renamed to a semantic slug from the session title.");

  return (
    <div className="space-y-2.5">
      <input
        type="text"
        autoFocus={autoFocus}
        spellCheck={false}
        autoCapitalize="off"
        autoComplete="off"
        value={value.startsWith(prefix) ? value.slice(prefix.length) : value}
        placeholder={t("例如 fix-login-retry（留空自动命名）", "e.g. fix-login-retry (empty for auto)")}
        aria-invalid={!!(ruleError || error)}
        aria-label={t("新分支名称", "New branch name")}
        onChange={(e) => compose(e.target.value, prefixed)}
        onKeyDown={(e) => {
          if (e.key !== "Enter" || e.nativeEvent.isComposing || !onSubmit) return;
          e.preventDefault();
          if (!ruleError && !error && !disabled) onSubmit();
        }}
        className={`w-full rounded-md border bg-canvas px-2.5 py-2 text-[13px] text-ink outline-none focus:border-brand/60 ${
          ruleError || error ? "border-danger/60" : "border-line"
        }`}
      />
      {(ruleError || error) && <p className="text-[11.5px] leading-relaxed break-words text-danger">{ruleError || error}</p>}
      <p className={`text-[11.5px] leading-relaxed break-words ${retryMessage ? "text-danger" : "text-muted"}`}>{hint}</p>
      <label className="flex items-center gap-2 text-[12px] text-ink-2 select-none cursor-pointer">
        <input
          type="checkbox"
          className="h-3.5 w-3.5 shrink-0 accent-brand"
          checked={prefixed}
          disabled={disabled}
          onChange={(e) => {
            setPrefixed(e.target.checked);
            setWorktreePrefixChoice(e.target.checked);
            compose(body, e.target.checked);
          }}
        />
        <span className="shrink-0">{t(`包含前缀 ${prefix}`, `Include prefix ${prefix}`)}</span>
        {value && <span className="ml-auto min-w-0 truncate font-mono text-[11px] text-muted">{value}</span>}
      </label>
    </div>
  );
}

export function branchInputError(value: string, t: (zh: string, en: string) => string): string {
  const code = value.trim() ? branchNameProblem(value.trim()) : null;
  return code ? branchNameProblemText(code, t) : "";
}

export function WorktreeBranchDialog({ open, retryMessage, initial = "", busy = false, onSubmit, onClose }: WorktreeBranchDialogProps) {
  const t = useT();
  const [value, setValue] = useState(initial);
  const [serverError, setServerError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    if (!open) return;
    setValue(initial);
    setServerError("");
    setSubmitting(false);
  }, [open, initial]);

  const working = busy || submitting;
  const ruleError = branchInputError(value, t);
  const canSubmit = !working && !ruleError;

  const doSubmit = (name: string) => {
    setSubmitting(true);
    setServerError("");
    void onSubmit(name).then(
      (res) => {
        setSubmitting(false);
        if (res === true) onClose();
        else if (typeof res === "string" && res) setServerError(res);
        else onClose();
      },
      (err) => {
        setSubmitting(false);
        setServerError(err instanceof Error ? err.message : String(err));
      },
    );
  };

  return (
    <Dialog
      open={open}
      onClose={onClose}
      size="sm"
      label={retryMessage ? t("修改分支名后重试", "Rename branch and retry") : t("指定新分支名称", "Specify new branch name")}
      title={retryMessage ? t("分支不可用，请换一个名称", "Branch unavailable — pick another name") : t("新分支名称", "New branch name")}
      description={t("分支会在首条消息发送时创建在 .claude/worktrees/ 下。", "The branch is created under .claude/worktrees/ when the first message is sent.")}
      bodyClassName="px-4 py-3"
      footer={
        <div className="flex items-center justify-between gap-2">
          <Button variant="ghost" disabled={working} onClick={() => doSubmit("")}>
            {t("自动命名", "Auto name")}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="secondary" disabled={working} onClick={onClose}>
              {t("取消", "Cancel")}
            </Button>
            <Button variant="primary" disabled={!canSubmit} onClick={() => doSubmit(value.trim())}>
              {working ? t("处理中…", "Working…") : retryMessage ? t("重试", "Retry") : t("确定", "OK")}
            </Button>
          </div>
        </div>
      }
    >
      <WorktreeBranchForm
        value={value}
        onChange={(next) => {
          setValue(next);
          setServerError("");
        }}
        error={serverError}
        disabled={working}
        retryMessage={retryMessage}
        autoFocus
        onSubmit={() => {
          if (canSubmit) doSubmit(value.trim());
        }}
      />
    </Dialog>
  );
}
