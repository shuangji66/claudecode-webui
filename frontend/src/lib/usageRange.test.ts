import { describe, expect, it } from "vitest";
import {
  addLocalDays,
  earliestDayToLocalMs,
  groupHoursByLocalDay,
  localDayKey,
  parseLocalInput,
  rangeWindow,
  startOfLocalDay,
  toLocalInput,
  formatScale,
  usageCacheHit,
  utcHourToMs,
} from "./usageRange";

// 这些用例都**显式给本地时刻**（`new Date(y, m, d, h)`），不写死 UTC 字符串：
// 断言依赖的是「浏览器所在时区的自然日」这层语义，写死 UTC 会在别的时区机器上翻车。

describe("startOfLocalDay / addLocalDays", () => {
  it("把任意时刻折成当天 0 点", () => {
    const at = new Date(2026, 2, 1, 15, 30, 45, 123).getTime();
    const start = new Date(startOfLocalDay(at));
    expect(start.getHours()).toBe(0);
    expect(start.getMinutes()).toBe(0);
    expect(start.getSeconds()).toBe(0);
    expect(start.getMilliseconds()).toBe(0);
    expect(start.getDate()).toBe(1);
  });

  it("按日历加天，跨月跨年都对", () => {
    const d1 = new Date(2026, 0, 31, 10, 0).getTime();
    const next = new Date(addLocalDays(d1, 1));
    expect(next.getMonth()).toBe(1); // 2 月
    expect(next.getDate()).toBe(1);

    const dec = new Date(2025, 11, 31, 23, 0).getTime();
    const jan = new Date(addLocalDays(dec, 1));
    expect(jan.getFullYear()).toBe(2026);
    expect(jan.getMonth()).toBe(0);
    expect(jan.getDate()).toBe(1);
  });

  it("负方向也按日历走", () => {
    const d = new Date(2026, 2, 1, 12, 0).getTime();
    const prev = new Date(addLocalDays(d, -1));
    expect(prev.getMonth()).toBe(1);
    expect(prev.getDate()).toBe(28);
  });
});

describe("rangeWindow", () => {
  const now = new Date(2026, 2, 10, 14, 30).getTime(); // 2026-03-10 14:30 本地

  it("今日 = 今天 0 点到现在", () => {
    const w = rangeWindow("today", now);
    expect(new Date(w.from).getHours()).toBe(0);
    expect(new Date(w.from).getDate()).toBe(10);
    expect(w.to).toBe(now);
  });

  it("3 天 = 含今天在内的三个自然日", () => {
    const w = rangeWindow("3d", now);
    expect(new Date(w.from).getDate()).toBe(8);
    expect(new Date(w.from).getHours()).toBe(0);
    expect(w.to).toBe(now);
  });

  it("7 天与 30 天同理", () => {
    expect(new Date(rangeWindow("7d", now).from).getDate()).toBe(4);
    // 3 月 10 日往前 29 天 = 2 月 9 日（2026 不是闰年，2 月 28 天）。
    const m = new Date(rangeWindow("30d", now).from);
    expect(m.getMonth()).toBe(1);
    expect(m.getDate()).toBe(9);
  });

  it("全部：有 earliest 就用它，没有退回 30 天", () => {
    // 2026-03-10 往前 400 天里，1 月 1 日在范围内 → 就用它。
    const w = rangeWindow("all", now, "20260101");
    expect(w.from).toBe(Date.UTC(2026, 0, 1));
    const fallback = rangeWindow("all", now);
    expect(fallback.from).toBe(addLocalDays(startOfLocalDay(now), -30));
  });

  it("全部：earliest 超出后端 400 天上限时夹到上限内（否则请求被拒）", () => {
    const w = rangeWindow("all", now, "20200101");
    const days = (w.to - w.from) / 86_400_000;
    expect(days).toBeLessThanOrEqual(400);
    // 夹完仍然是「从最早能查的那天到现在」，不能退化成 30 天。
    expect(days).toBeGreaterThan(390);
  });

  it("全部：区间右端是现在，不是明天 0 点", () => {
    const w = rangeWindow("all", now, "20260101");
    expect(w.to).toBe(now);
  });

  it("自定义：默认给今天一整天", () => {
    const w = rangeWindow("custom", now);
    expect(new Date(w.from).getHours()).toBe(0);
    expect(w.to).toBe(addLocalDays(startOfLocalDay(now), 1));
  });
});

describe("earliestDayToLocalMs", () => {
  it("解析 UTC 日期", () => {
    expect(earliestDayToLocalMs("20260301")).toBe(Date.UTC(2026, 2, 1));
  });
  it("格式不对返回 undefined", () => {
    expect(earliestDayToLocalMs(undefined)).toBeUndefined();
    expect(earliestDayToLocalMs("")).toBeUndefined();
    expect(earliestDayToLocalMs("2026-03-01")).toBeUndefined();
    expect(earliestDayToLocalMs("202603")).toBeUndefined();
  });
});

describe("parseLocalInput / toLocalInput", () => {
  it("往返一致（精确到分钟）", () => {
    const ms = new Date(2026, 10, 16, 0, 0).getTime();
    expect(toLocalInput(ms)).toBe("2026-11-16T00:00");
    expect(parseLocalInput("2026-11-16T00:00")).toBe(ms);
  });

  it("datetime-local 的墙上时间按本地时区解释", () => {
    const ms = parseLocalInput("2026-12-12T20:29");
    const d = new Date(ms!);
    expect(d.getFullYear()).toBe(2026);
    expect(d.getMonth()).toBe(11);
    expect(d.getDate()).toBe(12);
    expect(d.getHours()).toBe(20);
    expect(d.getMinutes()).toBe(29);
  });

  it("空串与非法值返回 undefined", () => {
    expect(parseLocalInput("")).toBeUndefined();
    expect(parseLocalInput("nonsense")).toBeUndefined();
    expect(toLocalInput(Number.NaN)).toBe("");
  });
});

describe("utcHourToMs / localDayKey", () => {
  it("UTC 小时键解析：后端给的是带 T 的 `20060102T15`", () => {
    // 这是后端 `usagestat.BucketKey` 的真实形状。只认纯数字的话整张柱状图会空着
    // （端到端实测踩过），所以这里锁住带 T 的那一支。
    expect(utcHourToMs("20260301T14")).toBe(Date.UTC(2026, 2, 1, 14));
    expect(utcHourToMs("20260301T00")).toBe(Date.UTC(2026, 2, 1, 0));
    // 纯数字的老形状仍然接受（日志 / 手工构造的测试数据）。
    expect(utcHourToMs("2026030114")).toBe(Date.UTC(2026, 2, 1, 14));
    expect(utcHourToMs("2026030")).toBeUndefined();
    expect(utcHourToMs("abcdefghij")).toBeUndefined();
  });

  it("本地日键", () => {
    expect(localDayKey(new Date(2026, 2, 1, 23, 59).getTime())).toBe("2026-03-01");
    expect(localDayKey(new Date(2026, 0, 5, 0, 0).getTime())).toBe("2026-01-05");
  });
});

describe("groupHoursByLocalDay", () => {
  it("按本地日聚合（不是按 UTC 日的字符串前缀）", () => {
    // UTC 2026-03-01 16:00 在东八区是 3 月 2 日 00:00。
    const hours = [
      { hour: "20260301T15", usage: { in: 1, cr: 0, cw: 0, out: 2, req: 1 } },
      { hour: "20260301T17", usage: { in: 3, cr: 0, cw: 0, out: 4, req: 1 } },
    ];
    const days = groupHoursByLocalDay(hours);
    expect(days.length).toBeGreaterThanOrEqual(1);
    // 总量守恒：无论切到几天，输入侧都是 4、输出是 6。
    const input = days.reduce((s, d) => s + d.input, 0);
    const output = days.reduce((s, d) => s + d.output, 0);
    expect(input).toBe(4);
    expect(output).toBe(6);
    // 升序。
    const keys = days.map((d) => d.day);
    expect([...keys].sort()).toEqual(keys);
  });

  it("缓存读与缓存写都算进输入侧", () => {
    const days = groupHoursByLocalDay([
      { hour: "20260301T10", usage: { in: 10, cr: 100, cw: 1000, out: 5, req: 1 } },
    ]);
    expect(days[0].input).toBe(1110);
    expect(days[0].output).toBe(5);
    expect(days[0].total).toBe(1115);
  });

  it("坏键被跳过，不会把整份数据判成 0", () => {
    const days = groupHoursByLocalDay([
      { hour: "bad", usage: { in: 1, cr: 0, cw: 0, out: 0, req: 0 } },
      { hour: "20260301T10", usage: { in: 2, cr: 0, cw: 0, out: 0, req: 0 } },
    ]);
    expect(days.reduce((s, d) => s + d.input, 0)).toBe(2);
  });
});

describe("formatScale", () => {
  it("刻度保留一位小数（不像 formatTokens 那样抹掉）", () => {
    // 4.37M 写成「4M」会让读者以为刻度错了。
    expect(formatScale(4_368_738)).toBe("4.4M");
    expect(formatScale(1_234)).toBe("1.2K");
  });

  it("恰好整除时不写小数位", () => {
    expect(formatScale(2_000_000)).toBe("2M");
    expect(formatScale(5_000_000)).toBe("5M");
    expect(formatScale(500)).toBe("500");
  });

  it("0 与非法值给出确定的 0", () => {
    expect(formatScale(0)).toBe("0");
    expect(formatScale(Number.NaN)).toBe("0");
    expect(formatScale(-5)).toBe("0");
  });
});

describe("usageCacheHit", () => {
  it("命中率是 cache_read / 输入侧", () => {
    expect(usageCacheHit({ in: 0, cr: 900, cw: 100 })).toBeCloseTo(0.9);
  });
  it("输入侧为 0 时没有意义", () => {
    expect(usageCacheHit({ in: 0, cr: 0, cw: 0 })).toBeUndefined();
  });
});
