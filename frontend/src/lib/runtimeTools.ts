// 内置增强 MCP（`ccweb`）里两个运行时工具的字段解析与展示辅助（纯函数，无 React）。
//
// 服务于三处：
//   1. 审批卡正文（`describeToolInput` 的 runtime_register 专属分支）——把 bins / source_type
//      翻成中文标签与胶囊，不再摊 `[{"name":..., "path":...}]` 原始 JSON；
//   2. `runtime_register` 结果卡片（解析「已注册自定义运行时 …」文本）；
//   3. `runtime_list` 结果卡片（解析后端 JSON 快照成内置表 + 自定义清单）。

export const RUNTIME_LIST_TOOL = "mcp__ccweb__runtime_list";
export const RUNTIME_REGISTER_TOOL = "mcp__ccweb__runtime_register";

export const RUNTIME_TOOLS = { list: RUNTIME_LIST_TOOL, register: RUNTIME_REGISTER_TOOL } as const;

export interface RuntimeBinSpec {
  name: string;
  path: string;
}

function record(v: unknown): Record<string, unknown> | null {
  return v && typeof v === "object" && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
}

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

export function runtimeNameOf(input: unknown): string {
  return str(record(input)?.name).trim();
}

export function runtimeVersionOf(input: unknown): string {
  return str(record(input)?.version).trim();
}

export function runtimeDescriptionOf(input: unknown): string {
  return str(record(input)?.description).trim();
}

export function runtimeSourceTypeOf(input: unknown): string {
  const v = str(record(input)?.source_type).trim();
  return v || "other";
}

export function runtimeSourceTypeLabel(sourceType: string, t: (zh: string, en?: string) => string): string {
  switch (sourceType) {
    case "url":
      return t("URL 直链", "Direct URL");
    case "npm":
      return t("npm 包", "npm package");
    case "pypi":
      return t("PyPI 包", "PyPI package");
    default:
      return t("其它来源", "Other source");
  }
}

export function runtimeSourceRefOf(input: unknown): string {
  return str(record(input)?.source_ref).trim();
}

export function runtimeStagingDirOf(input: unknown): string {
  return str(record(input)?.staging_dir).trim();
}

export function runtimeBinsOf(input: unknown): RuntimeBinSpec[] {
  const bins = record(input)?.bins;
  if (!Array.isArray(bins)) return [];
  const out: RuntimeBinSpec[] = [];
  for (const item of bins) {
    const r = record(item);
    if (!r) continue;
    const name = str(r.name).trim();
    const path = str(r.path).trim();
    if (name) out.push({ name, path });
  }
  return out;
}

export function runtimeForceOf(input: unknown): boolean {
  return record(input)?.force === true;
}

/** 已知的 schema 字段（结果/卡片里把剩下的塞进「其它参数」兜底块，不丢字段）。 */
const KNOWN_REGISTER_KEYS = new Set([
  "name",
  "version",
  "description",
  "source_type",
  "source_ref",
  "staging_dir",
  "bins",
  "force",
]);

export function runtimeRegisterUnknownJson(input: unknown): string {
  const rec = record(input);
  if (!rec) return "";
  const rest: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(rec)) {
    if (!KNOWN_REGISTER_KEYS.has(k) && v !== undefined) rest[k] = v;
  }
  return Object.keys(rest).length > 0 ? JSON.stringify(rest, null, 2) : "";
}

/* ------------------------------------------------------------ register 结果解析 */

export interface RegisterResultInfo {
  parsed: boolean;
  name: string;
  version: string;
  description: string;
  commands: string[];
  binDir: string;
}

/** 解析 mcpruntime.go 固定格式的成功回包；格式对不上时 parsed=false，调用方回退原文。 */
export function parseRuntimeRegisterResult(text: string | undefined): RegisterResultInfo {
  const empty: RegisterResultInfo = { parsed: false, name: "", version: "", description: "", commands: [], binDir: "" };
  if (!text) return empty;
  const head = text.match(/^已注册自定义运行时\s+(\S+?)@(\S+?)（([\s\S]*?)）。/);
  if (!head) return empty;
  const commands: string[] = [];
  for (const line of text.split("\n")) {
    const m = line.trim().match(/^-\s+(\S+)$/);
    if (m) commands.push(m[1]!);
  }
  const dirMatch = text.match(/命令软链也已放进\s+(\S+?)（/);
  return {
    parsed: true,
    name: head[1]!,
    version: head[2]!,
    description: head[3]!,
    commands,
    binDir: dirMatch ? dirMatch[1]! : "",
  };
}

/* ------------------------------------------------------------ runtime_list 解析 */

export interface BuiltinRuntimeSummary {
  id: string;
  version: string;
  installed: boolean;
  update_available: boolean;
}

export interface CustomRuntimeSummary {
  name: string;
  version: string;
  description: string;
  source_type: string;
  source_ref: string;
  installed: boolean;
  size_bytes: number;
  binNames: string[];
  missing: string[];
  commands: string[];
}

export interface RuntimeListInfo {
  parsed: boolean;
  binDir: string;
  builtin: BuiltinRuntimeSummary[];
  custom: CustomRuntimeSummary[];
  toolchain: Record<string, unknown>;
}

/** 解析 `runtime_list` 返回的 JSON 文本（后端 `handleInternalRuntimesList` 的响应）。 */
export function parseRuntimeListResult(text: string | undefined): RuntimeListInfo {
  const empty: RuntimeListInfo = { parsed: false, binDir: "", builtin: [], custom: [], toolchain: {} };
  if (!text) return empty;
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    return empty;
  }
  const r = record(raw);
  if (!r || (!Array.isArray(r.builtin) && !Array.isArray(r.custom))) return empty;

  const builtin: BuiltinRuntimeSummary[] = [];
  for (const item of Array.isArray(r.builtin) ? r.builtin : []) {
    const b = record(item);
    if (!b || !str(b.id)) continue;
    builtin.push({
      id: str(b.id),
      version: str(b.version),
      installed: b.installed === true,
      update_available: b.update_available === true,
    });
  }
  const custom: CustomRuntimeSummary[] = [];
  for (const item of Array.isArray(r.custom) ? r.custom : []) {
    const c = record(item);
    if (!c || !str(c.name)) continue;
    custom.push({
      name: str(c.name),
      version: str(c.version),
      description: str(c.description),
      source_type: str(c.source_type) || "other",
      source_ref: str(c.source_ref),
      installed: c.installed !== false,
      size_bytes: typeof c.size_bytes === "number" ? c.size_bytes : 0,
      binNames: Array.isArray(c.bins)
        ? (c.bins as unknown[]).map((b) => str(record(b)?.name)).filter(Boolean)
        : [],
      missing: Array.isArray(c.missing) ? (c.missing as unknown[]).map(str).filter(Boolean) : [],
      commands: Array.isArray(c.commands) ? (c.commands as unknown[]).map(str).filter(Boolean) : [],
    });
  }
  return {
    parsed: true,
    binDir: str(r.bin_dir),
    builtin,
    custom,
    toolchain: record(r.toolchain) ?? {},
  };
}

/** 内置 id → 中文名（紧凑展示用，避免把内部 id 当标题）。 */
export function builtinShortName(id: string, t: (zh: string, en?: string) => string): string {
  switch (id) {
    case "sandbox":
      return t("沙箱依赖", "Sandbox");
    case "node":
      return "Node.js";
    case "python":
      return "Python";
    case "libs":
      return t("Python 库", "Python libs");
    case "browser":
      return t("浏览器", "Browser");
    case "office":
      return "Office 引擎";
    case "fonts":
      return t("中文字体", "CJK fonts");
    case "gh":
      return "gh";
    case "glab":
      return "glab";
    case "lark-cli":
      return "lark-cli";
    case "dws":
      return "dws";
    default:
      return id;
  }
}

/** 审批面板里的友好工具名（把 CLI 的 `Runtime Register` 换成中文名）。 */
export function runtimePermissionTitle(toolName: string, t: (zh: string, en?: string) => string): string | null {
  if (toolName === RUNTIME_REGISTER_TOOL || toolName === "runtime_register") {
    return t("注册自定义运行时", "Register custom runtime");
  }
  if (toolName === RUNTIME_LIST_TOOL || toolName === "runtime_list") {
    return t("查看运行时列表", "View runtime list");
  }
  return null;
}
