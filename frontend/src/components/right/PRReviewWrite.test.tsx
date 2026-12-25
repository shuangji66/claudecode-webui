import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { PRDetailView } from "./PRDetailView";
import * as forge from "../../lib/forge";
import { useAppStore } from "../../store/useAppStore";

const askConfirmMock = vi.fn().mockResolvedValue(true);
vi.mock("../common/SystemDialogs", () => ({
  askConfirm: (...args: unknown[]) => askConfirmMock(...args),
}));

vi.mock("../../lib/forge", async (orig) => ({
  ...(await orig<typeof import("../../lib/forge")>()),
  fetchPRSnapshot: vi.fn(),
  fetchPRDiff: vi.fn(),
  fetchPRComments: vi.fn(),
  fetchPRCommits: vi.fn(),
  forgePRSubmitReview: vi.fn(),
}));

const snap: forge.PRSnapshot = {
  ref: { forge: "github", host: "github.com", owner: "o", repo: "r", number: 7, url: "https://github.com/o/r/pull/7" },
  title: "评审测试",
  state: "OPEN",
  draft: false,
  head_branch: "feat",
  base_branch: "main",
  head_sha: "abcdef1234567890",
  additions: 1,
  deletions: 0,
  checks_state: "success",
  can_merge: true,
  can_ready: false,
  fetched_at: "2026-12-26T00:00:00Z",
};

describe("PRDetailView III 期评论与评审", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    askConfirmMock.mockResolvedValue(true);
    useAppStore.setState({ requestQuote: vi.fn() } as never);
    vi.mocked(forge.fetchPRSnapshot).mockResolvedValue(snap);
    vi.mocked(forge.fetchPRDiff).mockResolvedValue({
      diff: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n",
    });
    vi.mocked(forge.fetchPRComments).mockResolvedValue({
      comments: [{ author: "bob", body: "LGTM", kind: "review", review_state: "APPROVED" }],
    });
    vi.mocked(forge.forgePRSubmitReview).mockResolvedValue({ ok: true });
  });

  it("diff 行内评论加入草稿后作为一次 Review 提交（带 headSha 与确认）", async () => {
    render(<PRDetailView prRef={snap.ref} initial={snap} />);
    fireEvent.click(screen.getByRole("button", { name: "代码差异" }));
    await screen.findByText("new");
    fireEvent.click(screen.getByRole("button", { name: "Comment on a.go:1 new" }));
    fireEvent.change(screen.getByPlaceholderText("写这条行内评论…"), { target: { value: "这里需要判空" } });
    fireEvent.click(screen.getByRole("button", { name: "加入草稿" }));
    fireEvent.click(screen.getByRole("button", { name: "提交到代码托管平台" }));

    await waitFor(() =>
      expect(forge.forgePRSubmitReview).toHaveBeenCalledWith(
        snap.ref,
        expect.objectContaining({
          headSha: "abcdef1234567890",
          event: "COMMENT",
          comments: [expect.objectContaining({ path: "a.go", line: 1, body: "这里需要判空" })],
        }),
      ),
    );
    expect(askConfirmMock).toHaveBeenCalled();
  });

  it("评论页展示评审结论徽标并可提交普通评论", async () => {
    render(<PRDetailView prRef={snap.ref} initial={snap} />);
    fireEvent.click(screen.getByRole("button", { name: "评论" }));
    await screen.findByText("LGTM");
    expect(screen.getByText("批准")).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText("向 PR 添加普通评论…"), { target: { value: "谢谢 review" } });
    fireEvent.click(screen.getByRole("button", { name: "提交评论…" }));
    await waitFor(() =>
      expect(forge.forgePRSubmitReview).toHaveBeenCalledWith(
        snap.ref,
        expect.objectContaining({ event: "COMMENT", body: "谢谢 review", headSha: "abcdef1234567890" }),
      ),
    );
  });
});
