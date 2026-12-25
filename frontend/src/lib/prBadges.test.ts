import { afterEach, describe, expect, it, vi } from "vitest";
import { getPRBadgesSnapshot, refreshPRBadges, resetPRBadgesForTest, setPRBadgeEnabled } from "./prBadges";
import * as forge from "./forge";

vi.mock("./forge", () => ({
  fetchSessionPRBindings: vi.fn(),
  fetchForgeBriefs: vi.fn(),
}));

afterEach(() => {
  resetPRBadgesForTest();
  vi.clearAllMocks();
});

describe("prBadges", () => {
  it("多绑定会话优先挑出最需关注的 PR（失败/检查中优先于普通开放）", async () => {
    setPRBadgeEnabled(true);
    vi.mocked(forge.fetchSessionPRBindings).mockResolvedValue({
      sessions: {
        s1: ["https://github.com/o/r/pull/1", "https://github.com/o/r/pull/2"],
      },
    });
    vi.mocked(forge.fetchForgeBriefs).mockResolvedValue({
      briefs: [
        { url: "https://github.com/o/r/pull/1", number: 1, title: "ok", state: "OPEN", draft: false, checks_state: "success" },
        { url: "https://github.com/o/r/pull/2", number: 2, title: "bad", state: "OPEN", draft: false, checks_state: "failure" },
      ],
    });
    await refreshPRBadges(true);
    const snap = getPRBadgesSnapshot();
    expect(snap.s1?.number).toBe(2);
    expect(snap.s1?.tone).toBe("danger");
  });
});
