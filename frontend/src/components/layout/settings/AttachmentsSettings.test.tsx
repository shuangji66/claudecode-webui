import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AttachmentsSettings, attachmentPageCount, formatAttachmentTime } from "./AttachmentsSettings";

// `askConfirm` 走全局弹窗宿主，测试里直接桩掉：这一页关心的是「确认之后发了什么请求」，
// 而不是弹窗长什么样（弹窗自己有 `SystemDialogs.test.tsx`）。
const askConfirm = vi.fn();
vi.mock("../../common/SystemDialogs", () => ({
  askConfirm: (opts: unknown) => askConfirm(opts),
}));

interface Meta {
  id: string;
  name: string;
  media_type: string;
  size: number;
  created: number;
  at: number;
}

function meta(over: Partial<Meta> & { id: string }): Meta {
  // **用本地时间构造**（不是 `Date.UTC`）：`formatAttachmentTime` 按本地时区显示，
  // 用 UTC 造时间戳会让断言依赖跑测试那台机器的时区，在 CI 上必挂。
  const at = new Date(2026, 2, 14, 9, 21).getTime();
  return {
    name: "a.txt",
    media_type: "text/plain",
    size: 100,
    created: at,
    at,
    ...over,
  };
}

/** 把 `fetch` 桩成「按 URL 回一页」。返回被调用过的 URL 列表，供断言分页参数。 */
function stubFetch(page: { items: Meta[]; total: number; total_count?: number; total_bytes?: number }) {
  const urls: string[] = [];
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    urls.push(url);
    if (url.includes("/api/attachments/all")) {
      const body = {
        items: page.items,
        total: page.total,
        offset: 0,
        limit: 50,
        total_bytes: page.total_bytes ?? page.items.reduce((s, i) => s + i.size, 0),
        total_count: page.total_count ?? page.total,
      };
      return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
    }
    return new Response("{}", { status: 200, headers: { "content-type": "application/json" } });
  });
  vi.stubGlobal("fetch", fetchMock);
  return urls;
}

beforeEach(() => {
  askConfirm.mockReset();
  askConfirm.mockResolvedValue(true);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("formatAttachmentTime", () => {
  it("按本地时间画成「YYYY-MM-DD HH:MM」", () => {
    const ms = new Date(2026, 2, 14, 9, 21).getTime();
    expect(formatAttachmentTime(ms)).toBe("2026-03-14 09:21");
  });

  it("时间戳缺失 / 非法时画破折号（老索引可能没有这个字段）", () => {
    expect(formatAttachmentTime(0)).toBe("—");
    expect(formatAttachmentTime(-1)).toBe("—");
    expect(formatAttachmentTime(Number.NaN)).toBe("—");
  });
});

describe("attachmentPageCount", () => {
  it("0 条也算 1 页（界面上显示「第 1 / 1 页」而不是「1 / 0」）", () => {
    expect(attachmentPageCount(0, 50)).toBe(1);
    expect(attachmentPageCount(1, 50)).toBe(1);
    expect(attachmentPageCount(50, 50)).toBe(1);
    expect(attachmentPageCount(51, 50)).toBe(2);
    expect(attachmentPageCount(120, 50)).toBe(3);
  });
});

describe("AttachmentsSettings", () => {
  it("列出附件：名字、大小、上传时间", async () => {
    stubFetch({ items: [meta({ id: "sha256:aa", name: "manifest", size: 2048 })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    expect(await screen.findByText("manifest")).toBeInTheDocument();
    expect(screen.getByText("2.0 KB")).toBeInTheDocument();
    expect(screen.getByText("2026-03-14 09:21")).toBeInTheDocument();
  });

  it("显示总占用（不自动清理之后，这是唯一的占用提示）", async () => {
    stubFetch({
      items: [meta({ id: "a", size: 100 }), meta({ id: "b", size: 200 })],
      total: 2,
      total_count: 2,
      total_bytes: 300,
    });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    expect(await screen.findByText(/共 2 份，合计 300 B/)).toBeInTheDocument();
  });

  it("空目录给一句人话，不是空表格", async () => {
    stubFetch({ items: [], total: 0 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    expect(await screen.findByText("这个目录里还没有附件。")).toBeInTheDocument();
  });

  it("搜索按文件名过滤（防抖之后才发请求，带上 q 参数）", async () => {
    const urls = stubFetch({ items: [meta({ id: "a", name: "manifest" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("manifest");
    const input = screen.getByLabelText("搜索附件");
    await act(async () => {
      fireEvent.change(input, { target: { value: "man" } });
    });
    await waitFor(() => expect(urls.some((u) => u.includes("q=man"))).toBe(true));
  });

  it("单个删除：确认之后发 delete 请求", async () => {
    const urls = stubFetch({ items: [meta({ id: "sha256:aa", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByLabelText("删除 a.txt"));
    });
    await waitFor(() =>
      expect(urls.some((u) => u.includes("/api/attachments/delete"))).toBe(true),
    );
    expect(askConfirm).toHaveBeenCalled();
  });

  it("取消确认时不发删除请求", async () => {
    askConfirm.mockResolvedValue(false);
    const urls = stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByLabelText("删除 a.txt"));
    });
    expect(urls.some((u) => u.includes("/api/attachments/delete"))).toBe(false);
  });

  it("多选批量删除：勾两行，按钮上带数量", async () => {
    const urls = stubFetch({
      items: [meta({ id: "a", name: "a.txt" }), meta({ id: "b", name: "b.txt" })],
      total: 2,
    });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByLabelText("选择 a.txt"));
      fireEvent.click(screen.getByLabelText("选择 b.txt"));
    });
    const batch = screen.getByRole("button", { name: /删除 2 份/ });
    await act(async () => {
      fireEvent.click(batch);
    });
    await waitFor(() =>
      expect(urls.some((u) => u.includes("/api/attachments/delete"))).toBe(true),
    );
  });

  it("全选本页只勾当前页的行", async () => {
    stubFetch({
      items: [meta({ id: "a", name: "a.txt" }), meta({ id: "b", name: "b.txt" })],
      total: 2,
    });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByLabelText("全选本页"));
    });
    expect(screen.getByRole("button", { name: /删除 2 份/ })).toBeInTheDocument();
  });

  // 「刷新」摆在「占用」这一块的标题行右端，不是页头：它刷的正是这块的数字与列表。
  it("刷新按钮在「占用」分区里，不在页头", async () => {
    stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    const btn = screen.getByRole("button", { name: /刷新/ });
    // 页头是 `header`；它不该在那里。
    expect(btn.closest("header")).toBeNull();
    // 它属于「占用」这个 section。
    const section = btn.closest("section")!;
    expect(within(section).getByText("占用")).toBeInTheDocument();
  });

  it("多于一页时出现分页，翻页带 offset", async () => {
    const urls = stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 120 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    expect(screen.getByText("第 1 / 3 页")).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    });
    await waitFor(() => expect(urls.some((u) => u.includes("offset=50"))).toBe(true));
  });

  it("只有一页时不显示分页控件", async () => {
    stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    expect(screen.queryByRole("button", { name: "下一页" })).toBeNull();
  });

  it("请求失败时把原因摆出来，不是静默空白", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(JSON.stringify({ error: "附件存储不可用" }), { status: 503 })),
    );
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await waitFor(() => expect(screen.getByText(/附件存储不可用/)).toBeInTheDocument());
  });

  it("刷新按钮重新拉列表", async () => {
    const urls = stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    const before = urls.filter((u) => u.includes("/api/attachments/all")).length;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /刷新/ }));
    });
    await waitFor(() =>
      expect(urls.filter((u) => u.includes("/api/attachments/all")).length).toBeGreaterThan(before),
    );
  });

  it("列表里不出现 data 字段（只画元数据，不带 base64）", async () => {
    stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    const row = (await screen.findByText("a.txt")).closest("li")!;
    // 行里只有图标、名字、大小、时间、删除按钮——没有图片缩略图。
    expect(within(row).queryByRole("img")).toBeNull();
  });
});

describe("清理草稿附件", () => {
  it("按钮在，且说清「只清没有草稿引用的」", async () => {
    stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    const btn = screen.getByRole("button", { name: /清理草稿附件/ });
    expect(btn).toBeInTheDocument();
    // 文案要回答「会不会删掉我还想发的东西」——这是用户唯一的顾虑。
    expect(btn.getAttribute("title")).toContain("还挂在输入框里的附件不会被删");
  });

  it("确认之后发 purge 请求，并报出清理了几份", async () => {
    const urls: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
        urls.push(url);
        if (url.includes("/api/attachments/purge")) {
          return new Response(JSON.stringify({ ok: true, removed: 3, bytes: 2048 }), {
            status: 200,
            headers: { "content-type": "application/json" },
          });
        }
        return new Response(
          JSON.stringify({ items: [meta({ id: "a", name: "a.txt" })], total: 1, offset: 0, limit: 50, total_bytes: 100, total_count: 1 }),
          { status: 200, headers: { "content-type": "application/json" } },
        );
      }),
    );
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /清理草稿附件/ }));
    });
    await waitFor(() => expect(urls.some((u) => u.includes("/api/attachments/purge"))).toBe(true));
    expect(await screen.findByRole("status")).toHaveTextContent("已清理 3 份，释放 2.0 KB。");
  });

  it("没有可清理的时候给一句人话，不是静默", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
        if (url.includes("/api/attachments/purge")) {
          return new Response(JSON.stringify({ ok: true, removed: 0, bytes: 0 }), {
            status: 200,
            headers: { "content-type": "application/json" },
          });
        }
        return new Response(
          JSON.stringify({ items: [meta({ id: "a", name: "a.txt" })], total: 1, offset: 0, limit: 50, total_bytes: 100, total_count: 1 }),
          { status: 200, headers: { "content-type": "application/json" } },
        );
      }),
    );
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /清理草稿附件/ }));
    });
    expect(await screen.findByRole("status")).toHaveTextContent("没有可清理的附件。");
  });

  it("取消确认时不发请求", async () => {
    askConfirm.mockResolvedValue(false);
    const urls = stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: /清理草稿附件/ }));
    });
    expect(urls.some((u) => u.includes("/api/attachments/purge"))).toBe(false);
  });

  it("有勾选时按钮让位给「删除 N 份」（两个动作不同时出现，避免点错）", async () => {
    stubFetch({ items: [meta({ id: "a", name: "a.txt" })], total: 1 });
    await act(async () => {
      render(<AttachmentsSettings />);
    });
    await screen.findByText("a.txt");
    expect(screen.getByRole("button", { name: /清理草稿附件/ })).toBeInTheDocument();
    await act(async () => {
      fireEvent.click(screen.getByLabelText("选择 a.txt"));
    });
    expect(screen.queryByRole("button", { name: /清理草稿附件/ })).toBeNull();
    expect(screen.getByRole("button", { name: /删除 1 份/ })).toBeInTheDocument();
  });
});
