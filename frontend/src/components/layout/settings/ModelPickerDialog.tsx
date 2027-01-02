// 「获取可用模型」的选择弹窗：搜索 + 全选 + 勾选，确认时用勾选结果更新提供商的模型列表。
//
// 以前这一整块是嵌在提供商卡片里的内联面板（`max-h-52` 的一小条）：网关常返回
// 几十上百个模型（实测一个中转给 9~40 个，官方目录更多），在卡片里滚那一小条
// 既看不清、又会把下面的模型列表挤到屏幕外。抽成弹窗后选择区拿到整块高度，
// 并且能在确认前反复改选（取消不改任何配置）。
//
// 语义对齐 DSH：勾选的模型即为模型列表——已添加的默认勾上，取消勾选的会从列表移除；
// 目录本次没列出的已添加模型（手动添加的 / 网关这次没返回的）保持不动。

import { useEffect, useMemo, useState } from "react";
import { useT } from "../../../lib/i18n";
import { NO_AUTOFILL } from "../../../lib/autofill";
import { hasFinePointer } from "../../../lib/pointer";
import { formatTokens } from "../../../lib/usage";
import type { GatewayModel } from "../../../transport/types";
import { Button } from "../../common/Button";
import { Dialog } from "../../common/Dialog";

export function ModelPickerDialog({
  open,
  onClose,
  providerName,
  source = "gateway",
  models,
  selected,
  loading,
  error,
  attempts,
  raw,
  onUpdate,
}: {
  open: boolean;
  onClose: () => void;
  /** 标题里显示的提供商名（可能为空，回落到 ID）。 */
  providerName: string;
  /**
   * 候选从哪来：网关端点，还是本地预置目录。
   *
   * 没填 API 地址或密钥时端点是问不出东西的（只会回 401），那时改用目录里的
   * 清单；用户需要知道这一屏不是端点回答的，否则会以为这家真的只有这些模型。
   */
  source?: "gateway" | "local";
  /** 网关返回的完整目录（未过滤）。 */
  models: GatewayModel[];
  /** 提供商当前已有的模型：打开时默认勾上（再加一次不会重复）。 */
  selected: string[];
  /** 正在向网关拉列表。 */
  loading: boolean;
  error: string | null;
  attempts: { path: string; status: number; note: string }[];
  raw: string;
  /** 只回传勾选的 model id；元数据由调用方按网关字段补。 */
  onUpdate: (ids: string[]) => void;
}) {
  const t = useT();
  const [search, setSearch] = useState("");
  const [picked, setPicked] = useState<Set<string>>(() => new Set(selected));

  // 每次打开都从「当前已有的模型 + 空搜索」重来：上一次关掉前的勾选是草稿，
  // 留到下一次会让人以为新拉的目录里那些模型已经加过了。
  useEffect(() => {
    if (!open) return;
    setSearch("");
    setPicked(new Set(selected));
    // selected 每次渲染都是新数组，只跟着 open 重置。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return models;
    return models.filter((m) => m.id.toLowerCase().includes(q) || (m.display_name ?? "").toLowerCase().includes(q));
  }, [models, search]);

  // 全选只作用于**当前筛选出的那些**：搜 `deepseek` 时点全选，不该把目录里
  // 另一个厂商的模型也一起勾上。
  const allSelected = filtered.length > 0 && filtered.every((m) => picked.has(m.id));
  const toggleAll = () => {
    setPicked((prev) => {
      const next = new Set(prev);
      for (const m of filtered) {
        if (allSelected) next.delete(m.id);
        else next.add(m.id);
      }
      return next;
    });
  };

  // 「更新列表」会移除目录里取消勾选的已添加模型。选区为空时只要还有能移除的就仍可确认
  // （本项目的空列表就是「没有模型」，不像 DSH 那样表示继承整份目录）。
  const catalogIds = useMemo(() => new Set(models.map((m) => m.id)), [models]);
  const wouldRemove = selected.some((id) => catalogIds.has(id) && !picked.has(id));
  const nothingToApply = picked.size === 0 && !wouldRemove;

  return (
    <Dialog
      open={open}
      onClose={onClose}
      label={t("选择模型", "Choose models")}
      title={t("选择模型", "Choose models")}
      description={
        source === "local"
          ? t(
            "本地预置目录：这个提供商还没填 API 地址或密钥。条目来自 DSH 的模型目录，未必都已开通——更新列表后可以用模型行的 ✓ 逐条验证。填好凭据再获取，就会改为读端点自己的列表。",
            "Local preset catalog: this provider has no API base URL or key yet. Entries come from the DSH model catalog and may not all be enabled — after updating the list, verify them one by one with the ✓ on each model row. Fill in the credentials and fetch again to read the endpoint's own list.",
          )
          : providerName
            ? t(
              `以下是「${providerName}」的可用模型，勾选的模型即为模型列表。`,
              `Available models of "${providerName}"; the checked ones are the model list.`,
            )
            : t("以下是模型提供商的可用模型，勾选的模型即为模型列表。", "Available models of the provider; the checked ones are the model list.")
      }
      size="lg"
      bodyScroll={false}
      bodyClassName="flex flex-col"
      footer={
        <div className="flex items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-[11px] text-muted">
            {t(`已选 ${picked.size} 个`, `${picked.size} selected`)}
          </span>
          <Button variant="ghost" onClick={onClose}>
            {t("取消", "Cancel")}
          </Button>
          <Button variant="primary" disabled={nothingToApply} onClick={() => onUpdate([...picked])}>
            {t("更新列表", "Update list")}
          </Button>
        </div>
      }
    >
      <div className="flex min-h-0 flex-1 flex-col px-4 py-3">
        <div className="flex items-center gap-2">
          <input
            {...NO_AUTOFILL}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("搜索模型…", "Search models…")}
            aria-label={t("搜索模型", "Search models")}
            // 桌面上聚焦搜索框：目录动辄几十条，键盘直接筛比找滚动条快。
            // 手机上不能自动聚焦——弹窗一开就弹键盘，把大半个列表顶走
            // （与历史记录页的搜索框同一条规矩）。
            autoFocus={hasFinePointer()}
            className="min-w-0 flex-1 rounded-md border border-line-strong bg-canvas px-2 py-1.5 text-[11.5px] outline-none focus:border-brand/60"
          />
          <Button size="sm" variant="secondary" disabled={filtered.length === 0} onClick={toggleAll}>
            {allSelected ? t("取消全选", "Clear all") : t("全选", "Select all")}
          </Button>
        </div>

        <div className="dsh-scroll mt-2 min-h-0 flex-1 space-y-0.5 overflow-y-auto">
          {loading && <p className="px-2 py-6 text-center text-[11px] text-muted">{t("正在获取模型列表…", "Fetching models…")}</p>}
          {!loading && filtered.length === 0 && (
            <p className="px-2 py-6 text-center text-[11px] text-muted">
              {models.length === 0
                ? source === "local"
                  ? t("本地预置目录里没有这个提供商的模型。", "The local preset catalog has no models for this provider.")
                  : t("网关没有返回任何模型。", "The gateway returned no models.")
                : t("没有匹配的模型。", "No matching models.")}
            </p>
          )}
          {!loading &&
            filtered.map((m) => (
              <label
                key={m.id}
                title={m.display_name && m.display_name !== m.id ? m.display_name : undefined}
                className="flex items-center gap-2 rounded-md px-2 py-1 text-[11.5px] hover:bg-panel-strong"
              >
                <input
                  type="checkbox"
                  className="accent-[var(--c-brand)]"
                  checked={picked.has(m.id)}
                  onChange={(e) => {
                    setPicked((prev) => {
                      const next = new Set(prev);
                      if (e.target.checked) next.add(m.id);
                      else next.delete(m.id);
                      return next;
                    });
                  }}
                />
                {/* 主标题只放完整 id（对齐 DSH）：display_name 与 id 并排容易看成两个不同模型，
                    显示名放悬停提示；右侧保留窗口大小便于挑选。 */}
                <span className="min-w-0 flex-1 truncate font-mono text-ink">{m.id}</span>
                {m.context_length ? <span className="shrink-0 text-[10px] text-faint">{formatTokens(m.context_length)}</span> : null}
              </label>
            ))}
        </div>

        {!loading && error && (
          <div className="mt-2 shrink-0 rounded-md bg-amber-50 px-2 py-1.5 text-[10.5px] text-warn dark:bg-amber-950/20">
            <p className="break-words">{error}</p>
            {attempts.length > 0 && (
              <ul className="mt-0.5 space-y-0.5 font-mono opacity-80">
                {attempts.map((a) => (
                  <li key={`${a.path}#${a.status}`} className="break-all">
                    {a.path} → {a.status || "-"}
                    {a.note ? `（${a.note}）` : ""}
                  </li>
                ))}
              </ul>
            )}
            {raw && (
              <details className="mt-0.5">
                <summary className="cursor-pointer opacity-70">{t("查看网关返回", "Show response")}</summary>
                <pre className="-mr-2 thin-scroll mt-0.5 max-h-24 overflow-auto whitespace-pre-wrap break-all pr-2 font-mono text-[10px]">{raw}</pre>
              </details>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
