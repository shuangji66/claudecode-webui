import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { DateTimeInput, daysInMonth, firstWeekday, joinLocalValue, monthGrid, splitLocalValue } from "./DateTimeInput";

describe("splitLocalValue / joinLocalValue", () => {
  it("往返一致", () => {
    const v = "2026-11-16T00:00";
    expect(joinLocalValue(splitLocalValue(v)!)).toBe(v);
  });

  it("拆出各字段", () => {
    expect(splitLocalValue("2026-12-12T20:29")).toEqual({ y: 2026, m: 12, d: 12, hh: 20, mm: 29 });
  });

  it("非法值返回 undefined（不抛）", () => {
    expect(splitLocalValue("")).toBeUndefined();
    expect(splitLocalValue("2026-11-16")).toBeUndefined();
    expect(splitLocalValue("2026-13-01T00:00")).toBeUndefined();
    expect(splitLocalValue("2026-11-16T24:00")).toBeUndefined();
    expect(splitLocalValue("2026-11-16T00:60")).toBeUndefined();
  });

  it("补零", () => {
    expect(joinLocalValue({ y: 2026, m: 1, d: 5, hh: 9, mm: 3 })).toBe("2026-01-05T09:03");
  });
});

describe("daysInMonth / firstWeekday", () => {
  it("各月天数", () => {
    expect(daysInMonth(2026, 1)).toBe(31);
    expect(daysInMonth(2026, 2)).toBe(28);
    expect(daysInMonth(2024, 2)).toBe(29); // 闰年
    expect(daysInMonth(2026, 4)).toBe(30);
    expect(daysInMonth(2026, 12)).toBe(31);
  });

  it("1 号是周几（0 = 周一）", () => {
    // 2026-03-01 是周日 → 列下标 6。
    expect(firstWeekday(2026, 3)).toBe(6);
    // 2026-11-01 是周日 → 6。
    expect(firstWeekday(2026, 11)).toBe(6);
    // 2026-12-01 是周二 → 1（不是 2：JS 的 getDay 里 0 是周日）。
    expect(firstWeekday(2026, 12)).toBe(1);
  });
});

describe("monthGrid", () => {
  it("补齐到整周，行数按实际需要（不固定 6 行）", () => {
    // 2026-02：2026-02-01 是周日 → lead 6，28 天 → 34 格 → 5 行。
    const feb = monthGrid(2026, 2);
    expect(feb.length).toBe(35);
    expect(feb.filter((x) => x !== null).length).toBe(28);
    expect(feb[6]).toBe(1);
    // 2026-03：3-01 周日 → lead 6，31 天 → 37 格 → 6 行。
    expect(monthGrid(2026, 3).length).toBe(42);
    // 2021-02：2021-02-01 是周一 → lead 0，28 天 → 恰好 4 行。
    const feb21 = monthGrid(2021, 2);
    expect(feb21.length).toBe(28);
    expect(feb21[0]).toBe(1);
  });

  it("每个数字 1..N 恰好出现一次", () => {
    const g = monthGrid(2026, 12);
    const nums = g.filter((x): x is number => x !== null);
    expect(nums).toEqual(Array.from({ length: 31 }, (_, i) => i + 1));
  });
});

describe("DateTimeInput", () => {
  it("触发器显示 24 小时制、定长的日期时间", () => {
    render(<DateTimeInput value="2026-11-16T00:00" onChange={() => {}} ariaLabel="开始时间" />);
    const btn = screen.getByLabelText("开始时间");
    expect(btn.textContent).toContain("2026-11-16 00:00");
    expect(btn.textContent).not.toMatch(/AM|PM/);
  });

  it("没有值时显示占位文案", () => {
    render(<DateTimeInput value="" onChange={() => {}} ariaLabel="开始时间" />);
    expect(screen.getByLabelText("开始时间").textContent).toContain("选择时间");
  });

  it("点开面板、选一天，保留原有的时分", () => {
    const onChange = vi.fn();
    render(<DateTimeInput value="2026-11-16T00:00" onChange={onChange} ariaLabel="开始时间" />);
    fireEvent.click(screen.getByLabelText("开始时间"));
    // 面板里 20 号那颗按钮（当月视图就是 11 月）。
    const day = screen.getAllByRole("button").find((b) => b.textContent === "20" && b.getAttribute("aria-selected") === null);
    expect(day).toBeTruthy();
    fireEvent.click(day!);
    expect(onChange).toHaveBeenCalledWith("2026-11-20T00:00");
  });

  it("选小时/分钟会保留日期", () => {
    const onChange = vi.fn();
    render(<DateTimeInput value="2026-11-16T00:00" onChange={onChange} ariaLabel="开始时间" />);
    fireEvent.click(screen.getByLabelText("开始时间"));
    // 小时列里「23」那颗（唯一 textContent 恰为 23 的按钮）。
    const hour = screen.getAllByRole("button").find((b) => b.textContent === "23" && b.getAttribute("aria-selected") !== null);
    expect(hour).toBeTruthy();
    fireEvent.click(hour!);
    expect(onChange).toHaveBeenCalledWith("2026-11-16T23:00");
  });

  it("翻月到 12 月后 1 号落在正确的列（不是错开一格）", () => {
    render(<DateTimeInput value="2026-11-16T00:00" onChange={() => {}} ariaLabel="开始时间" />);
    fireEvent.click(screen.getByLabelText("开始时间"));
    fireEvent.click(screen.getByRole("button", { name: "下个月" }));
    // 2026-12-01 是周二 → 列下标 1（0 = 周一），所以它前面有且只有一格空位。
    const grid = screen.getAllByRole("button").filter((b) => /^\d{1,2}$/.test(b.textContent ?? ""));
    // 网格里第一颗日期按钮就是 1 号（空位不是 button）。
    expect(grid[0].textContent).toBe("1");
  });

  it("「现在」填当前时刻", () => {
    const onChange = vi.fn();
    render(<DateTimeInput value="" onChange={onChange} ariaLabel="开始时间" />);
    fireEvent.click(screen.getByLabelText("开始时间"));
    fireEvent.click(screen.getByRole("button", { name: "现在" }));
    expect(onChange).toHaveBeenCalled();
    const v = onChange.mock.calls[0][0] as string;
    expect(splitLocalValue(v)).toBeDefined();
  });

  it("禁用时点不开", () => {
    render(<DateTimeInput value="2026-11-16T00:00" onChange={() => {}} ariaLabel="开始时间" disabled />);
    const btn = screen.getByLabelText("开始时间") as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
  });
});
