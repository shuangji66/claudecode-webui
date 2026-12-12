// 用量页的区间与数字格式化：**纯函数**，所有时间换算出这一处。
//
// 一条总原则：后端账本按 **UTC 整点** 存（`internal/usagestat` 的 TimeBucket），
// 而界面上的「今日 / 近 3 天 / 近 7 天 / 近 30 天」是**浏览器所在时区的自然日**。
// 所以「今天 00:00」这个时刻只能在这里算——后端不知道用户在哪个时区，也不该猜
// （猜错的症状是「今天」把昨天下午那几小时算进来）。
//
// 自定义区间同理：用户选的是「2026-11-16 00:00 → 2026-12-12 20:29」这样的
// **本地墙上时间**，`datetime-local` 输入给出来的就是这种字符串，这里负责把它
// 变成绝对时刻。

/** 预设区间。`custom` 由用户自己给起止时刻。 */
export type UsageRange = "today" | "3d" | "7d" | "30d" | "all" | "custom";

/**
 * `today` / `3d` / `7d` / `30d` 的语义是**自然日**，不是「最近 N×24 小时」。
 *
 * 差别很实际：周一上午看「近 7 天」，如果是滚动 168 小时，起点会落在上周二上午，
 * 于是上周二上午那几个小时算进来、本周一上午算一半——而用户心里的「近 7 天」是
 * 上周一到今天这七个自然日。用量统计本来就是对账用的，边界必须能对得上日历。
 */
export const RANGE_DAYS: Record<Exclude<UsageRange, "custom" | "all">, number> = {
  today: 1,
  "3d": 3,
  "7d": 7,
  "30d": 30,
};

/**
 * 后端允许的最长查询区间（天）。与 `gateway/usage_api.go` 的 400 天一致。
 *
 * 两边都写了一份常数：前端用它夹「全部」的左端，后端用它拒绝离谱的请求。
 * 改其中一个必须同时改另一个，否则「全部」要么被拒、要么少查一段。
 */
export const MAX_RANGE_DAYS = 400;

/** 一个查询区间：半开区间 [from, to)，单位毫秒。 */
export interface RangeWindow {
  from: number;
  to: number;
}

/**
 * 把某个时刻所在自然日的 0 点算出来（本地时区）。
 *
 * 不用 `setHours(0,0,0,0)`：那在夏令时切换当天会得到 23:00 或 01:00 的前一天——
 * 本地时区里确实存在「0 点」不存在的那一天（巴西、部分中东国家）。用「按年月日
 * 重新构造」是最稳的：`new Date(y, m, d)` 在那一刻会落到当天最早的合法时刻。
 */
export function startOfLocalDay(at: number): number {
  const d = new Date(at);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
}

/** 往某个本地日加 n 天（按日历加，不是加 86400000 毫秒）。 */
export function addLocalDays(at: number, n: number): number {
  const d = new Date(at);
  return new Date(d.getFullYear(), d.getMonth(), d.getDate() + n).getTime();
}

/**
 * 把预设区间折成 [from, to) 绝对时刻。
 *
 * `all` 用 `earliest`（账本里最早那一天，来自后端）：不知道最早是哪天时退回 30 天，
 * 免得把 1970 到今天当成查询区间（那会被后端按「最长 400 天」拒掉）。
 */
export function rangeWindow(range: UsageRange, now: number, earliest?: string): RangeWindow {
  if (range === "custom") {
    // 自定义区间由调用方给，这里只兜一个默认值（今天）。
    return { from: startOfLocalDay(now), to: addLocalDays(startOfLocalDay(now), 1) };
  }
  if (range === "all") {
    const start = earliestDayToLocalMs(earliest) ?? addLocalDays(startOfLocalDay(now), -30);
    // **左端要夹到后端的区间上限之内**（见 gateway/usage_api.go 的 400 天）：
    // 账本留了两年的话，「全部」直接发过去就是一个 400；用户点「全部」却只看到
    // 一条红字「时间区间过长」。夹到上限之后仍然覆盖了所有有数据的天（再早的
    // 记录已经超出后端允许的范围，那本来就查不出来）。
    const floor = addLocalDays(startOfLocalDay(now), -(MAX_RANGE_DAYS - 1));
    return { from: Math.max(start, floor), to: now };
  }
  const days = RANGE_DAYS[range];
  const todayStart = startOfLocalDay(now);
  // `today` 的右端是「现在」而不是明天 0 点：否则柱状图上会多出一根空的「明天」。
  // 其余区间同样截到「现在」——未来的桶本来就不存在。
  return { from: addLocalDays(todayStart, -(days - 1)), to: now };
}

/**
 * 后端给的 `earliest`（`20060102`，UTC 日）→ 本地时刻。
 *
 * 注意它是个 **UTC 日期**：账本按 UTC 分文件，而「最早那天」在用户时区里可能是
 * 前一天（UTC 00:00 落进东八区已经是当天 08:00 了）。这里把它当作「那天的 UTC
 * 0 点」再转成本地时刻——偏一天不影响「全部」区间的效果（多/少那一小时的桶
 * 本来就用不上）。
 */
export function earliestDayToLocalMs(earliest: string | undefined): number | undefined {
  if (!earliest || !/^\d{8}$/.test(earliest)) return undefined;
  const y = Number(earliest.slice(0, 4));
  const m = Number(earliest.slice(4, 6));
  const d = Number(earliest.slice(6, 8));
  const utc = Date.UTC(y, m - 1, d);
  return Number.isFinite(utc) ? utc : undefined;
}

/** `datetime-local` 输入值（本地墙上时间）→ 绝对毫秒；解析不出来返回 undefined。 */
export function parseLocalInput(value: string): number | undefined {
  if (!value) return undefined;
  // `2026-11-16T00:00`：不带时区的写法，`new Date` 会按**本地**时区解释它，
  // 正是我们要的语义（用户选的是墙上时间）。
  const ms = new Date(value).getTime();
  return Number.isFinite(ms) ? ms : undefined;
}

/** 绝对毫秒 → `datetime-local` 输入值（本地墙上时间，精确到分钟）。 */
export function toLocalInput(ms: number): string {
  if (!Number.isFinite(ms)) return "";
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** 预设区间的中文/英文标签（与界面顺序一致）。 */
export const RANGE_LABELS: { value: UsageRange; zh: string; en: string }[] = [
  { value: "today", zh: "今日", en: "Today" },
  { value: "3d", zh: "3 天", en: "3 days" },
  { value: "7d", zh: "7 天", en: "7 days" },
  { value: "30d", zh: "30 天", en: "30 days" },
  { value: "all", zh: "全部", en: "All" },
  { value: "custom", zh: "自定义", en: "Custom" },
];

/**
 * token 数的简短写法：与底栏一致（`lib/usage.formatTokens`）。
 *
 * 这里单独实现一份会漂移——所以直接转发那个函数，只在它返回 undefined 时兜底。
 */
export { formatTokens } from "./usage";

/**
 * 图表刻度用的数字写法：**保留一位小数**，与 `formatTokens` 的取舍不同。
 *
 * 为什么不能直接复用 `formatTokens`：它把小数抹掉（4.37M → 「4M」）。用在「合计」
 * 上没问题（差 8% 没人会去核对），但用在**坐标轴刻度**上就骗人了——图例写着
 * 「≤ 4M」，而实际最大值是 4.37M，柱子顶到 100% 时读者会以为刻度错了。
 * 这里非整数倍时保留一位小数（`4.4M`），只有恰好整除才写整数。
 */
export function formatScale(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  const units: [number, string][] = [
    [1e9, "B"],
    [1e6, "M"],
    [1e3, "K"],
  ];
  for (const [size, suffix] of units) {
    if (n >= size) {
      const v = n / size;
      // 恰好整数（如 2.0M）不写小数位；否则保留一位。
      const text = Number.isInteger(v) ? String(v) : v.toFixed(1);
      return `${text}${suffix}`;
    }
  }
  return String(Math.round(n));
}

/**
 * 按**本地时区**把小时键（`2026030114`，UTC）切成日桶。
 *
 * 后端给的是 UTC 小时字符串，直接按字符串前 8 位分组会得到 **UTC 日**——
 * 东八区用户看到的「今日」会从早上 8 点开始。这里按小时还原成时刻再取本地日期。
 */
export function groupHoursByLocalDay(
  hours: { hour: string; model?: string; usage: { in: number; cr: number; cw: number; out: number; think?: number; req: number } }[],
): { day: string; input: number; output: number; total: number }[] {
  const byDay = new Map<string, { input: number; output: number }>();
  for (const h of hours) {
    const at = utcHourToMs(h.hour);
    if (at === undefined) continue;
    const key = localDayKey(at);
    const cur = byDay.get(key) ?? { input: 0, output: 0 };
    cur.input += h.usage.in + h.usage.cr + h.usage.cw;
    cur.output += h.usage.out;
    byDay.set(key, cur);
  }
  return [...byDay.entries()]
    .map(([day, v]) => ({ day, ...v, total: v.input + v.output }))
    .sort((a, b) => (a.day < b.day ? -1 : a.day > b.day ? 1 : 0));
}

/**
 * 后端的小时键 → 毫秒（UTC 整点）。
 *
 * 键的形状是 `2026030114T`（`Date.UTC` 那套 `20060102T15` 布局），**不是**纯数字。
 * 只认 `^\d{10}$` 的话每一行都会被判成非法、整张柱状图空着——而「按模型」那张表
 * 仍然有数，看起来像「数据在，图画不出来」，很难一眼看出是解析问题。
 *
 * 同时接受不带 `T` 的 10 位数字：这是这个函数早些时候的写法，留着以防别处
 * （日志、手工构造的测试数据）给出那种形状。
 */
export function utcHourToMs(key: string): number | undefined {
  const m = /^(\d{4})(\d{2})(\d{2})T?(\d{2})$/.exec(key);
  if (!m) return undefined;
  const ms = Date.UTC(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]));
  return Number.isFinite(ms) ? ms : undefined;
}

/** 本地日键 `2026-03-01`。 */
export function localDayKey(at: number): string {
  const d = new Date(at);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** 缓存命中率（与底栏同一个口径：cache_read / 输入侧）。 */
export function usageCacheHit(u: { in: number; cr: number; cw: number }): number | undefined {
  const total = u.in + u.cr + u.cw;
  if (total <= 0) return undefined;
  return u.cr / total;
}
