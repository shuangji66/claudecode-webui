import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { WorktreeBranchDialog } from "./WorktreeBranchDialog";
import { getWorktreePrefixChoice } from "../../lib/branchName";

describe("WorktreeBranchDialog", () => {
  beforeEach(() => localStorage.clear());

  it("实时校验非法分支名并禁用提交", () => {
    const onSubmit = vi.fn().mockResolvedValue(true);
    render(<WorktreeBranchDialog open onSubmit={onSubmit} onClose={() => {}} />);
    const input = screen.getByLabelText("新分支名称");
    fireEvent.change(input, { target: { value: "bad name" } });
    expect(screen.getByText("分支名不能包含空格")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.change(input, { target: { value: "-bad" } });
    expect(screen.getByText("分支名必须以字母或数字开头")).toBeTruthy();
  });

  it("默认拼上 ccweb/ 前缀，取消勾选后提交裸名并记住选择", async () => {
    const onSubmit = vi.fn().mockResolvedValue(true);
    render(<WorktreeBranchDialog open onSubmit={onSubmit} onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("新分支名称"), { target: { value: "fix-login" } });
    fireEvent.click(screen.getByRole("checkbox"));
    expect(getWorktreePrefixChoice()).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("fix-login"));
  });

  it("勾选前缀时提交 ccweb/<输入>，点「自动命名」提交空串", async () => {
    const onSubmit = vi.fn().mockResolvedValue(true);
    render(<WorktreeBranchDialog open onSubmit={onSubmit} onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("新分支名称"), { target: { value: "feat-x" } });
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("ccweb/feat-x"));

    fireEvent.click(screen.getByRole("button", { name: "自动命名" }));
    await waitFor(() => expect(onSubmit).toHaveBeenLastCalledWith(""));
  });

  it("服务端返回冲突时保留弹窗并显示原因", async () => {
    const onSubmit = vi.fn().mockResolvedValue("git: 分支已存在: ccweb/feat-x");
    const onClose = vi.fn();
    render(<WorktreeBranchDialog open initial="ccweb/feat-x" onSubmit={onSubmit} onClose={onClose} />);
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    await screen.findByText("git: 分支已存在: ccweb/feat-x");
    expect(onClose).not.toHaveBeenCalled();
  });

  it("内容区有横向内边距、底部按钮横排不贴边", () => {
    render(<WorktreeBranchDialog open onSubmit={async () => true} onClose={() => {}} />);
    const input = screen.getByLabelText("新分支名称");
    const body = input.parentElement?.parentElement;
    expect(body?.className).toContain("px-4");

    const autoBtn = screen.getByRole("button", { name: "自动命名" });
    const cancelBtn = screen.getByRole("button", { name: "取消" });
    const okBtn = screen.getByRole("button", { name: "确定" });
    const footerRow = cancelBtn.parentElement?.parentElement;
    expect(okBtn.parentElement).toBe(cancelBtn.parentElement);
    expect(autoBtn.parentElement).toBe(footerRow);
    expect(footerRow?.className).toContain("justify-between");
  });

  it("粘贴已带 ccweb/ 前缀的名字不会拼出双重前缀", async () => {
    const onSubmit = vi.fn().mockResolvedValue(true);
    render(<WorktreeBranchDialog open onSubmit={onSubmit} onClose={() => {}} />);
    fireEvent.change(screen.getByLabelText("新分支名称"), { target: { value: "ccweb/fix-x" } });
    fireEvent.click(screen.getByRole("button", { name: "确定" }));
    await waitFor(() => expect(onSubmit).toHaveBeenCalledWith("ccweb/fix-x"));
  });
});
