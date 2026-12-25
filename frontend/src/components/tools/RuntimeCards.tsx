// 内置运行时管理两个 MCP 工具（`mcp__ccweb__runtime_register` / `runtime_list`）的专属卡片。
//
// 为什么要专属卡片：兜底卡片把结果原样塞进等宽文本——`runtime_list` 是一百多行 JSON，
// `runtime_register` 是一长串带绝对路径的说明文字。用户真正关心的是「哪个工具哪个版本、
// 装没装成、暴露了哪几条命令、内置底座是否就绪」，用紧凑行 + 胶囊展示即可。
import type { ToolItem } from "../../lib/model";
import { useT } from "../../lib/i18n";
import { toolLabel } from "../../lib/tools";
import {
  parseRuntimeListResult,
  parseRuntimeRegisterResult,
  runtimeDescriptionOf,
  runtimeNameOf,
  runtimeSourceTypeLabel,
  runtimeVersionOf,
  builtinShortName,
} from "../../lib/runtimeTools";
import { IconCheck, IconDownload, IconChecklist } from "../common/Icons";
import { Collapsible } from "../common/Collapsible";
import { CodeBlock } from "../common/CodeBlock";
import { InputBody } from "../permission/InputBody";
import { describeToolInput } from "../../lib/toolInput";
import { PANEL_BOX, ToolResultBlock } from "./McpBody";
import { ToolShell, type ToolStatus } from "./ToolShell";

type T = (zh: string, en?: string) => string;

/* --------------------------------------------------------- runtime_register */

export function runtimeRegisterTitle(item: ToolItem, t: T): string {
  const name = runtimeNameOf(item.input);
  const version = runtimeVersionOf(item.input);
  const base = t("注册自定义运行时", "Register runtime");
  if (name && version) return `${base} · ${name}@${version}`;
  if (name) return `${base} · ${name}`;
  return toolLabel(item.name, t);
}

export function runtimeRegisterSummary(item: ToolItem): string {
  return runtimeDescriptionOf(item.input);
}

export function runtimeRegisterStatus(item: ToolItem, t: T): ToolStatus {
  if (item.result === undefined) {
    return { label: t("注册中…", "Registering…"), className: "bg-brand-soft text-brand", tone: "run" };
  }
  if (item.isError) {
    return { label: t("失败", "Failed"), className: "bg-rose-50 text-danger dark:bg-rose-950/30", tone: "fail" };
  }
  return { label: t("已注册", "Registered"), className: "bg-panel-strong text-muted", tone: "ok" };
}

export function RuntimeRegisterBody({ item }: { item: ToolItem }) {
  const t = useT();
  const info = parseRuntimeRegisterResult(item.result);
  return (
    <div className="space-y-2 px-3 py-2.5">
      <InputBody
        parts={describeToolInput(item.input, t, undefined, { toolName: item.name, keepDescription: true })}
        tone="neutral"
        className="space-y-2"
      />

      {item.result === undefined ? (
        <p className="chat-secondary text-faint">{t("（等待用户审批与注册结果）", "(waiting for approval and result)")}</p>
      ) : item.isError ? (
        <ToolResultBlock item={item} text={item.result} />
      ) : info.parsed ? (
        <div className={`${PANEL_BOX} px-3 py-2`}>
          <div className="flex flex-wrap items-center gap-1.5 chat-secondary font-medium text-ink">
            <IconCheck size={13} className="text-brand" />
            <span>{t("已注册到运行时目录", "Registered into runtimes directory")}</span>
            <span className="font-mono text-muted">
              {info.name}@{info.version}
            </span>
          </div>
          {info.commands.length > 0 && (
            <div className="mt-2 space-y-1">
              <div className="chat-caption text-faint">{t("可执行路径（本轮可直接调用）", "Executable paths (usable now)")}</div>
              {info.commands.map((cmd) => (
                <div key={cmd} className="rounded-md bg-panel-strong/70 px-2 py-1 font-mono text-[11px] text-ink-2 [overflow-wrap:anywhere]">
                  {cmd}
                </div>
              ))}
            </div>
          )}
          <p className="mt-2 chat-caption leading-relaxed text-faint">
            {t(
              "命令软链已放入 custom/bin（新会话可直接敲命令名）；同名旧版本已自动清理。",
              "Command links are in custom/bin (available by name in new sessions); previous versions cleaned up.",
            )}
          </p>
        </div>
      ) : (
        <ToolResultBlock item={item} text={item.result} />
      )}
    </div>
  );
}

export function RuntimeRegisterCard({ item }: { item: ToolItem }) {
  const t = useT();
  const desc = runtimeDescriptionOf(item.input);
  return (
    <ToolShell
      item={item}
      icon={<IconDownload size={14} />}
      title={runtimeRegisterTitle(item, t)}
      subtitle={desc ? <span className="min-w-0 truncate">{desc}</span> : undefined}
      status={runtimeRegisterStatus(item, t)}
      titleHint={item.name}
    >
      <RuntimeRegisterBody item={item} />
    </ToolShell>
  );
}

/* --------------------------------------------------------- runtime_list */

export function runtimeListTitle(item: ToolItem, t: T): string {
  const info = parseRuntimeListResult(item.result);
  const base = t("查看运行时列表", "Runtime list");
  if (info.parsed && info.custom.length > 0) {
    return `${base} · ${t(`${info.custom.length} 个自定义`, `${info.custom.length} custom`)}`;
  }
  return base;
}

export function runtimeListSummary(item: ToolItem): string {
  const info = parseRuntimeListResult(item.result);
  if (!info.parsed) return "";
  return info.custom.map((c) => c.name).join("、");
}

export function runtimeListStatus(item: ToolItem, t: T): ToolStatus {
  if (item.result === undefined) {
    return { label: t("查询中…", "Loading…"), className: "bg-brand-soft text-brand", tone: "run" };
  }
  if (item.isError) {
    return { label: t("失败", "Failed"), className: "bg-rose-50 text-danger dark:bg-rose-950/30", tone: "fail" };
  }
  return { label: t("已读取", "Loaded"), className: "bg-panel-strong text-muted", tone: "ok" };
}

export function RuntimeListBody({ item }: { item: ToolItem }) {
  const t = useT();
  const info = parseRuntimeListResult(item.result);

  if (!info.parsed) {
    return (
      <div className="px-3 py-2.5">
        <ToolResultBlock item={item} text={item.result ?? ""} />
      </div>
    );
  }

  return (
    <div className="space-y-2.5 px-3 py-2.5">
      {/* 自定义运行时列表：这是用户最关心的部分，排最前。 */}
      <div className={`${PANEL_BOX} px-3 py-2`}>
        <div className="flex items-center justify-between chat-caption font-medium text-muted">
          <span>{t("自定义运行时", "Custom runtimes")}</span>
          <span>{info.custom.length}</span>
        </div>
        {info.custom.length === 0 ? (
          <p className="mt-1 chat-secondary text-faint">{t("暂无已注册的自定义运行时", "No custom runtimes registered yet")}</p>
        ) : (
          <ul className="mt-1.5 space-y-1.5">
            {info.custom.map((c) => (
              <li key={c.name} className="rounded-lg border border-line/60 px-2.5 py-1.5">
                <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                  <span className="chat-reading font-medium text-ink">{c.name}</span>
                  <span className="font-mono chat-caption text-muted">{c.version}</span>
                  <span className="rounded bg-panel-strong px-1.5 py-0.5 text-[10px] text-faint">
                    {runtimeSourceTypeLabel(c.source_type, t)}
                  </span>
                  <span className={`ml-auto text-[10.5px] ${c.installed ? "text-brand" : "text-warn"}`}>
                    {c.installed ? t("就绪", "Ready") : t("文件缺失", "Missing files")}
                  </span>
                </div>
                {c.description && <p className="mt-0.5 chat-caption leading-relaxed text-muted">{c.description}</p>}
                <div className="mt-1 flex flex-wrap gap-1">
                  {c.binNames.map((n) => (
                    <span key={n} className="rounded bg-panel-strong/80 px-1.5 py-0.5 font-mono text-[10.5px] text-ink-2">
                      {n}
                    </span>
                  ))}
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>

      {/* 内置托管运行时紧凑两列网格：一眼看哪些底座就绪。 */}
      {info.builtin.length > 0 && (
        <div className={`${PANEL_BOX} px-3 py-2`}>
          <div className="mb-1.5 chat-caption font-medium text-muted">{t("内置托管运行时", "Built-in runtimes")}</div>
          <div className="grid grid-cols-2 gap-x-3 gap-y-1">
            {info.builtin.map((b) => (
              <div key={b.id} className="flex min-w-0 items-center gap-1.5 text-[11.5px]">
                <span className="min-w-0 truncate text-ink-2">{builtinShortName(b.id, t)}</span>
                <span className={`ml-auto shrink-0 ${b.installed ? "text-muted" : "text-warn"}`}>
                  {b.installed ? b.version || t("就绪", "Ready") : t("未安装", "Missing")}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}

      {item.result && (
        <Collapsible title={t("原始响应", "Raw response")} summary="JSON">
          <CodeBlock
            code={item.result}
            lang="json"
            banner={false}
            frame={false}
            preClassName="max-h-72 thin-scroll overflow-auto font-mono text-[11px] text-ink-2"
          />
        </Collapsible>
      )}
    </div>
  );
}

export function RuntimeListCard({ item }: { item: ToolItem }) {
  const t = useT();
  return (
    <ToolShell
      item={item}
      icon={<IconChecklist size={14} />}
      title={t("查看运行时列表", "Runtime list")}
      status={runtimeListStatus(item, t)}
      titleHint={item.name}
    >
      <RuntimeListBody item={item} />
    </ToolShell>
  );
}

