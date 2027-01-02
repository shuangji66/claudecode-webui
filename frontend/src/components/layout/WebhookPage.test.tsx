import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { WebhookPage } from "./WebhookPage";
import { useWebhooksStore } from "../../store/useWebhooksStore";
import type { WebhooksPayload, WebhookInfo } from "../../transport/types";

vi.mock("../../lib/runtime", () => ({
  apiFetch: vi.fn(),
  apiUrl: (p: string) => p,
  runtimeBase: () => "",
}));

import { apiFetch } from "../../lib/runtime";

const EVENTS = [
  "user.message.created",
  "run.started",
  "run.completed",
  "run.failed",
  "approval.requested",
  "approval.resolved",
];

const EMPTY: WebhooksPayload = { webhooks: [], events: EVENTS, test_inbox_url: "ccweb://inbox" };

const sampleWebhook: WebhookInfo = {
  id: "w1",
  name: "运营通知",
  url: "https://example.com/hook",
  events: ["run.completed", "run.failed"],
  retries: 3,
  include_content: false,
  include_user_text: false,
  allow_private: false,
  enabled: true,
  secret_set: true,
  secret_mask: "sec••••••et",
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-01T00:00:00Z",
  status: { state: "ok", pending: 1, delivered: 2, failed: 0, dropped: 0 },
};

beforeEach(() => {
  vi.mocked(apiFetch).mockReset();
  useWebhooksStore.setState({ data: EMPTY, deliveries: [], inbox: [], error: null, busy: false });
});

describe("Webhook 页", () => {
  it("没有 Webhook 时给出空态；「使用本机测试接收器」预填虚拟地址并可保存", async () => {
    let created = false;
    vi.mocked(apiFetch).mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/webhooks" && init?.method === "POST") {
        created = true;
        return { ...sampleWebhook, id: "new", name: "本机测试接收器", url: "ccweb://inbox", secret_set: false };
      }
      if (path === "/api/webhooks") {
        return created ? { ...EMPTY, webhooks: [{ ...sampleWebhook, id: "new", name: "本机测试接收器", url: "ccweb://inbox", secret_set: false }] } : EMPTY;
      }
      return {};
    });
    render(<WebhookPage onClose={() => {}} />);
    expect(await screen.findByText(/还没有 Webhook/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "使用本机测试接收器" }));
    const dialog = await screen.findByRole("dialog", { name: "添加 Webhook" });
    expect(within(dialog).getByLabelText("名称")).toHaveValue("本机测试接收器");
    expect(within(dialog).getByLabelText("接收地址")).toHaveValue("ccweb://inbox");
    // 默认勾选全部基础事件。
    expect(within(dialog).getByRole("button", { name: "运行完成" })).toHaveAttribute("aria-pressed", "true");

    fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() =>
      expect(apiFetch).toHaveBeenCalledWith(
        "/api/webhooks",
        expect.objectContaining({ method: "POST", body: expect.stringContaining("ccweb://inbox") }),
      ),
    );
    const body = String(
      vi.mocked(apiFetch).mock.calls.find(([p, i]) => p === "/api/webhooks" && i?.method === "POST")?.[1]?.body,
    );
    const parsed = JSON.parse(body);
    expect(parsed).toMatchObject({ name: "本机测试接收器", url: "ccweb://inbox", retries: 3, enabled: true });
    expect(parsed.events).toEqual(EVENTS);
  });

  it("列出 Webhook：状态与计数可见，密钥只显示脱敏信息；编辑时密钥留空不变", async () => {
    vi.mocked(apiFetch).mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/webhooks" && init?.method === "PATCH") {
        return { ...sampleWebhook, name: "改名" };
      }
      if (path === "/api/webhooks") return { ...EMPTY, webhooks: [sampleWebhook] };
      return {};
    });
    render(<WebhookPage onClose={() => {}} />);
    expect(await screen.findByText("运营通知")).toBeInTheDocument();
    expect(screen.getByText("https://example.com/hook")).toBeInTheDocument();
    expect(screen.getByText("正常")).toBeInTheDocument();
    expect(screen.getByText(/待投递 1/)).toBeInTheDocument();
    expect(screen.getByText(/成功 2/)).toBeInTheDocument();
    expect(screen.queryByText("sec••••••et")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "编辑" }));
    const dialog = await screen.findByRole("dialog", { name: "编辑 Webhook" });
    // 密钥框不回填明文 / 脱敏串，留空表示保持原密钥。
    expect(within(dialog).getByLabelText("签名密钥")).toHaveValue("");
    fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() =>
      expect(apiFetch).toHaveBeenCalledWith(
        "/api/webhooks?id=w1",
        expect.objectContaining({ method: "PATCH" }),
      ),
    );
    const body = String(
      vi.mocked(apiFetch).mock.calls.find(([p, i]) => p === "/api/webhooks?id=w1" && i?.method === "PATCH")?.[1]?.body,
    );
    const parsed = JSON.parse(body);
    expect(parsed.secret).toBe("");
    expect(parsed).not.toHaveProperty("clear_secret");
  });

  it("测试发送调用测试接口；投递记录与测试收件箱分页签显示", async () => {
    vi.mocked(apiFetch).mockImplementation(async (path: string, init?: RequestInit) => {
      if (path === "/api/webhooks/test?id=w1") return { ok: true };
      if (path === "/api/webhooks/deliveries?limit=50") {
        return {
          deliveries: [
            {
              id: "d1",
              webhook_id: "w1",
              webhook_name: "运营通知",
              event_id: "e1",
              event_type: "run.completed",
              status: "delivered",
              attempts: 1,
              http_status: 200,
              at: "2026-01-01T00:00:00Z",
              duration_ms: 12,
            },
          ],
        };
      }
      if (path === "/api/webhooks/inbox" && init?.method === "DELETE") return { ok: true };
      if (path === "/api/webhooks/inbox") {
        return {
          items: [
            {
              id: "i1",
              webhook_id: "w1",
              event_id: "e1",
              event_type: "run.completed",
              received_at: "2026-01-01T00:00:00Z",
              payload: { id: "e1", type: "run.completed", data: { run_id: "r1" } },
            },
          ],
        };
      }
      if (path === "/api/webhooks") return { ...EMPTY, webhooks: [sampleWebhook] };
      return {};
    });
    render(<WebhookPage onClose={() => {}} />);
    await screen.findByText("运营通知");

    fireEvent.click(screen.getByRole("button", { name: "测试" }));
    await waitFor(() => expect(apiFetch).toHaveBeenCalledWith("/api/webhooks/test?id=w1", { method: "POST" }));

    fireEvent.click(screen.getByRole("tab", { name: /投递记录/ }));
    expect(await screen.findByText(/尝试 1/)).toBeInTheDocument();
    expect(screen.getByText("e1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: /本机测试收件箱/ }));
    expect(await screen.findByText(/"run_id": "r1"/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "清空" }));
    await waitFor(() => expect(apiFetch).toHaveBeenCalledWith("/api/webhooks/inbox", { method: "DELETE" }));
    await waitFor(() => expect(screen.queryByText(/"run_id": "r1"/)).toBeNull());
  });

  it("表单校验：名称为空 / 没选事件时不提交", async () => {
    vi.mocked(apiFetch).mockResolvedValue(EMPTY);
    render(<WebhookPage onClose={() => {}} />);
    await screen.findByText(/还没有 Webhook/);
    fireEvent.click(screen.getByRole("button", { name: "添加 Webhook" }));
    const dialog = await screen.findByRole("dialog", { name: "添加 Webhook" });
    fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/名称不能为空/);
    expect(vi.mocked(apiFetch).mock.calls.some(([p, i]) => p === "/api/webhooks" && i?.method === "POST")).toBe(false);
  });
});
