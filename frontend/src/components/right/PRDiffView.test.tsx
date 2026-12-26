import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PRDiffView } from "./PRDiffView";

const DIFF = [
  "diff --git a/src/auth.go b/src/auth.go",
  "index 111..222 100644",
  "--- a/src/auth.go",
  "+++ b/src/auth.go",
  "@@ -1,2 +1,3 @@",
  " package auth",
  "-oldLine()",
  "+newLine()",
  "+extraLine()",
  "diff --git a/src/auth_test.go b/src/auth_test.go",
  "index 333..444 100644",
  "--- a/src/auth_test.go",
  "+++ b/src/auth_test.go",
  "@@ -1 +1,2 @@",
  " pkg",
  "+TestNew()",
].join("\n");

describe("PRDiffView", () => {
  it("按文件分组显示路径、增删行数与 hunk 头", () => {
    render(<PRDiffView diff={DIFF} wrap />);
    expect(screen.getByText("src/auth.go")).toBeTruthy();
    expect(screen.getByText("src/auth_test.go")).toBeTruthy();
    expect(screen.getByText("2 个文件")).toBeTruthy();
    // 源码文件默认展开：包含 hunk 头和新增行内容
    expect(screen.getByText("@@ -1,2 +1,3 @@")).toBeTruthy();
    expect(screen.getByText("newLine()")).toBeTruthy();
  });

  it("隐藏测试与文档开关过滤测试文件；可折叠单文件", () => {
    render(<PRDiffView diff={DIFF} wrap />);
    expect(screen.getByText("src/auth_test.go")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("隐藏测试与文档"));
    expect(screen.queryByText("src/auth_test.go")).toBeNull();

    // 折叠 auth.go：newLine() 消失
    fireEvent.click(screen.getByText("src/auth.go"));
    expect(screen.queryByText("newLine()")).toBeNull();
  });
});

  it("跨 LEFT/RIGHT 侧 Shift 点击重置为当前点击单行，不混算区间", () => {
    const calls: unknown[] = [];
    render(<PRDiffView diff={DIFF} wrap onCommentLine={(info) => calls.push(info)} />);
    const buttons = screen.getAllByRole("button", { name: /^Comment on src\/auth\.go:/ });
    // buttons 按行渲染顺序排列：oldLine (LEFT 1), newLine (RIGHT 1), extraLine (RIGHT 2)
    fireEvent.click(buttons[1]!.parentElement as HTMLElement);
    fireEvent.click(buttons[2]!.parentElement as HTMLElement, { shiftKey: true });
    fireEvent.click(buttons[2]!);
    expect(calls).toHaveLength(1);
    expect(calls[0]).toMatchObject({ side: "RIGHT", line: 2, endLine: 2 });
  });
