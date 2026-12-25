import { useCallback, useEffect, useState } from "react";
import { useT } from "../../lib/i18n";
import { errText } from "../../lib/errors";
import { fetchLocalDiff, type LocalDiffResult } from "../../lib/forge";
import { useT as _u } from "../../lib/i18n";
import { parseUnifiedDiff } from "../../lib/workspace";
import { Select } from "../common/Select";
import { WrapToggle } from "../common/WrapToggle";
import { IconChevronLeft, IconRefresh } from "../common/Icons";

void _u;

interface Props {
  cwd: string;
  active: boolean;
  branchRefs: { ref: string; name: string }[];
  onClose: () => void;
}

const SCOPES = [
  { id: "branch", zh: "分支", en: "Branch" },
  { id: "uncommitted", zh: "未提交", en: "Uncommitted" },
  { id: "unstaged", zh: "未暂存", en: "Unstaged" },
  { id: "staged", zh: "已暂存", en: "Staged" },
];

export function LocalScopePanel({ cwd, active, branchRefs, onClose }: Props) {
  const t = useT();
  const [scope, setScope] = useState("branch");
  const [base, setBase] = useState("");
  const [head] = useState("");
  const [data, setData] = useState<LocalDiffResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const [wrap, setWrap] = useState(true);

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const res = await fetchLocalDiff(cwd, scope, scope === "branch" ? base : "", head);
      setData(res);
      setSelected(null);
    } catch (e) {
      setError(errText(e));
      setData(null);
    } finally {
      setLoading(false);
    }
  }, [cwd, scope, base, head]);

  useEffect(() => {
    if (active) void load();
  }, [load, active]);

  const file = data?.files.find((f) => f.path === selected);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-1.5 border-b border-line px-2 py-1.5">
        <button
          type="button"
          onClick={onClose}
          className="flex items-center rounded-md px-1.5 py-0.5 text-[11px] text-muted hover:bg-black/5 hover:text-ink"
          aria-label={t("返回工作区变更", "Back to working tree changes")}
        >
          <IconChevronLeft size={13} />
        </button>
        <Select
          variant="pill"
          ariaLabel={t("本地 diff 范围", "Local diff scope")}
          value={scope}
          options={SCOPES.map((s) => ({ value: s.id, label: t(s.zh, s.en) }))}
          onChange={(v) => {
            setScope(v);
            setSelected(null);
          }}
          menuWidth={120}
        />
        {scope === "branch" && (
          <Select
            variant="pill"
            ariaLabel={t("对比基准分支", "Compare against base branch")}
            value={base}
            options={[
              { value: "", label: t("默认分叉点", "Default fork point") },
              ...branchRefs.map((b) => ({ value: b.ref, label: b.name })),
            ]}
            onChange={setBase}
            menuWidth={180}
          />
        )}
        <button
          type="button"
          onClick={() => void load()}
          disabled={loading}
          aria-label={t("刷新本地差异", "Refresh local diff")}
          className="ml-auto rounded-md p-1 text-muted hover:bg-black/5 hover:text-ink"
        >
          <IconRefresh size={13} className={loading ? "opacity-40" : ""} />
        </button>
      </div>

      {error && (
        <div className="m-2.5 rounded-md bg-danger/10 px-2.5 py-2 text-[11.5px] leading-relaxed text-danger">
          {error}
        </div>
      )}

      {file ? (
        <div className="flex min-h-0 flex-1 flex-col">
          <div className="flex shrink-0 items-center gap-2 border-b border-line px-2 py-1.5">
            <button
              type="button"
              onClick={() => setSelected(null)}
              className="rounded-md p-0.5 text-muted hover:bg-black/5 hover:text-ink"
              aria-label={t("返回文件列表", "Back to file list")}
            >
              <IconChevronLeft size={14} />
            </button>
            <span className="min-w-0 flex-1 truncate font-mono text-[11.5px] text-ink" title={file.path}>
              {file.path}
            </span>
            <span className="text-[11px] text-ok">+{file.additions}</span>
            <span className="text-[11px] text-danger">−{file.deletions}</span>
            <WrapToggle wrap={wrap} onToggle={() => setWrap((v) => !v)} />
          </div>
          <div className="dsh-scroll min-h-0 flex-1 overflow-auto">
            {file.binary ? (
              <p className="p-4 text-center text-[12px] text-muted">{t("二进制文件，无文本差异", "Binary file")}</p>
            ) : (
              parseUnifiedDiff(file.diff || "").map((line, i) => (
                <div
                  key={i}
                  className={`flex px-2 font-mono text-[11.5px] leading-[1.6] ${
                    line.kind === "add"
                      ? "bg-emerald-50 text-emerald-800 dark:bg-emerald-950/30 dark:text-emerald-300"
                      : line.kind === "del"
                        ? "bg-rose-50 text-rose-800 dark:bg-rose-950/30 dark:text-rose-300"
                        : "text-ink-2"
                  }`}
                >
                  <span className="mr-2 w-8 shrink-0 select-none text-right opacity-50">{line.newNo ?? line.oldNo ?? ""}</span>
                  <span className={`pr-2 ${wrap ? "whitespace-pre-wrap [overflow-wrap:anywhere]" : "whitespace-pre"}`}>
                    {line.text || " "}
                  </span>
                </div>
              ))
            )}
          </div>
        </div>
      ) : (
        <div className="dsh-scroll min-h-0 flex-1 overflow-y-auto p-2">
          {data && (
            <p className="mb-1.5 px-1 text-[10.5px] text-faint">
              {data.base ? t(`相对 ${data.base} 的分叉点`, `Since fork point with ${data.base}`) : t("当前检出", "Current checkout")}
              {data.files.length > 0 && ` · +${data.total_added} −${data.total_removed}`}
            </p>
          )}
          {data && data.files.length === 0 && !loading && (
            <p className="py-10 text-center text-[12px] text-muted">{t("该范围内没有变更", "No changes in this scope")}</p>
          )}
          {(data?.files ?? []).map((f) => (
            <button
              key={f.path + (f.untracked ? ":u" : "")}
              type="button"
              onClick={() => setSelected(f.path)}
              className="mb-1 flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left hover:bg-panel-strong"
            >
              <span className="w-4 shrink-0 font-mono text-[11px] text-muted">
                {f.status === "added" ? "A" : f.status === "deleted" ? "D" : f.status === "renamed" ? "R" : "M"}
              </span>
              <span className="min-w-0 flex-1 truncate font-mono text-[11.5px] text-ink" title={f.path}>
                {f.path}
              </span>
              {f.untracked && <span className="text-[10px] text-faint">{t("未跟踪", "untracked")}</span>}
              <span className="shrink-0 font-mono text-[10.5px] text-ok">+{f.additions}</span>
              <span className="shrink-0 font-mono text-[10.5px] text-danger">−{f.deletions}</span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
