import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ConnectorCLIAuthRow } from "./ConnectorCLIAuthPanel";
import { apiFetch } from "../../lib/runtime";
import { askConfirm } from "../common/SystemDialogs";
import { useConnectorCLIStore } from "../../store/useConnectorCLIStore";
import type { ConnectorCLIStatus } from "../../transport/types";

vi.mock("../../lib/runtime", () => ({ apiFetch: vi.fn() }));
vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

const mockFetch = vi.mocked(apiFetch);

function cliStatus(patch: Partial<ConnectorCLIStatus> = {}): ConnectorCLIStatus {
  return { accounts: [], flows: {}, ...patch };
}

let currentCLI: ConnectorCLIStatus;
let installedMap: Record<string, boolean>;

beforeEach(() => {
  mockFetch.mockReset();
  vi.mocked(askConfirm).mockReset().mockResolvedValue(true);
  useConnectorCLIStore.setState({ status: null, loadedAt: 0 });
  currentCLI = cliStatus();
  installedMap = { "lark-cli": true, dws: true, "wecom-cli": true };

  mockFetch.mockImplementation(async (input) => {
    const url = typeof input === "string" ? input : String(input);
    if (url.startsWith("/api/connector-cli/auth")) {
      return {} as never;
    }
    if (url.startsWith("/api/connector-cli/wecom/manual")) {
      return { ok: true } as never;
    }
    if (url.startsWith("/api/connector-cli")) {
      return currentCLI as never;
    }
    if (url.includes("/api/runtimes/registry")) {
      return {
        builtin: Object.entries(installedMap).map(([id, installed]) => ({ id, installed, job: { running: false } })),
      } as never;
    }
    return {} as never;
  });
});

function setCLI(accounts: ConnectorCLIStatus["accounts"], flows: ConnectorCLIStatus["flows"] = {}) {
  currentCLI = { accounts, flows };
}

describe("ConnectorCLIAuthRow（MCP 官方连接器行）", () => {
  it("未安装时保留基本卡片（标题 + CLI 未安装徽标 + 一句提示），无安装与 CLI 管理按钮", async () => {
    installedMap["lark-cli"] = false;
    setCLI([{ tool: "lark-cli", installed: false, state: "not_installed" }]);
    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    await screen.findByText("CLI 未安装");
    expect(screen.getByText("飞书 CLI（lark-cli）")).toBeTruthy();
    expect(screen.getByText(/尚未安装该 CLI，到「设置 → 运行时」安装后即可在此连接账号/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByText("CLI 管理")).toBeNull();
  });

  it("企业微信未安装时基本卡片提示走 GitHub 技能包并建议配置代理", async () => {
    installedMap["wecom-cli"] = false;
    setCLI([{ tool: "wecom-cli", installed: false, state: "not_installed" }]);
    render(<ConnectorCLIAuthRow tool="wecom-cli" />);
    await screen.findByText("CLI 未安装");
    expect(screen.getByText(/GitHub 下载.*HTTP 代理/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("lark 已安装但未关联应用：确认后发起 link_app 并展示白名单授权链接", async () => {
    setCLI([{ tool: "lark-cli", installed: true, state: "unconfigured" }]);
    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    fireEvent.click(await screen.findByText("关联应用"));
    await waitFor(() => expect(askConfirm).toHaveBeenCalled());
    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/connector-cli/auth",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ tool: "lark-cli", kind: "link_app" }) }),
      );
    });
  });

  it("授权进行中展示链接与取消按钮", async () => {
    setCLI([{ tool: "lark-cli", installed: true, state: "unconfigured" }], {
      "lark-cli": {
        id: "f1",
        tool: "lark-cli",
        kind: "link_app",
        phase: "running",
        auth_url: "https://open.feishu.cn/page/cli?user_code=XYZ",
        started_at: 1,
      },
    });
    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    const link = (await screen.findByText("打开授权页面")) as HTMLAnchorElement;
    expect(link.href).toBe("https://open.feishu.cn/page/cli?user_code=XYZ");
    expect(screen.getByText("取消授权")).toBeTruthy();
  });

  it("dws 已登录显示用户名与多账号切换，退出登录取消确认不调接口", async () => {
    vi.mocked(askConfirm).mockReset().mockResolvedValue(false);
    setCLI([{ tool: "dws", installed: true, state: "connected", user_name: "李四", corp_name: "示例公司" }]);
    render(<ConnectorCLIAuthRow tool="dws" />);
    await screen.findByText("已登录");
    expect(screen.getByText(/李四/)).toBeTruthy();
    expect(screen.getByText("添加 / 切换账号")).toBeTruthy();
    fireEvent.click(screen.getByText("退出登录"));
    await waitFor(() => expect(askConfirm).toHaveBeenCalled());
    expect(mockFetch.mock.calls.some((c) => String(c[0]) === "/api/connector-cli/auth")).toBe(false);
  });

  it("钉钉已登录时确认「添加 / 切换账号」后发起 sign_in", async () => {
    setCLI([{ tool: "dws", installed: true, state: "connected", user_name: "李四" }]);
    render(<ConnectorCLIAuthRow tool="dws" />);
    fireEvent.click(await screen.findByText("添加 / 切换账号"));
    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/connector-cli/auth",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ tool: "dws", kind: "sign_in" }) }),
      );
    });
  });

  it("企业微信授权中展示二维码图片与授权链接", async () => {
    setCLI([{ tool: "wecom-cli", installed: true, state: "signed_out" }], {
      "wecom-cli": {
        id: "wf1",
        tool: "wecom-cli",
        kind: "sign_in",
        phase: "running",
        auth_url: "https://work.weixin.qq.com/ai/qc/gen?scode=ABC",
        started_at: 1,
      },
    });
    render(<ConnectorCLIAuthRow tool="wecom-cli" />);
    const link = (await screen.findByText("打开授权页面")) as HTMLAnchorElement;
    expect(link.href).toBe("https://work.weixin.qq.com/ai/qc/gen?scode=ABC");
    const container = link.closest("[data-testid]") as HTMLElement;
    expect(container.querySelector("svg")).not.toBeNull();
  });
});


describe("ConnectorCLIAuthRow 企业微信增强项", () => {
  it("展开手动填 Bot ID / Secret 后提交到 wecom/manual 接口并清空 Secret", async () => {
    setCLI([{ tool: "wecom-cli", installed: true, state: "signed_out" }]);
    render(<ConnectorCLIAuthRow tool="wecom-cli" />);
    fireEvent.click(await screen.findByText("填 Bot ID / Secret"));
    fireEvent.change(screen.getByPlaceholderText("Bot ID"), { target: { value: "bot123" } });
    fireEvent.change(screen.getByPlaceholderText("Secret"), { target: { value: "sec456" } });
    fireEvent.click(screen.getByText("验证并连接"));

    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/connector-cli/wecom/manual",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ bot_id: "bot123", secret: "sec456" }) }),
      );
    });
    await waitFor(() => expect((screen.queryByPlaceholderText("Secret") as HTMLInputElement | null)?.value ?? "").toBe(""));
  });

  it("点击自检展示通过的结论", async () => {
    setCLI([{ tool: "wecom-cli", installed: true, state: "connected", user_name: "bot-1" }]);
    mockFetch.mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/api/connector-cli/wecom/doctor")) {
        return { ok: true, summary: { pass: 5, fail: 0, skip: 0 }, checks: [{ id: "c1", group: "env", status: "PASS", detail: "正常" }] } as never;
      }
      if (url.startsWith("/api/connector-cli/auth")) return {} as never;
      if (url.startsWith("/api/connector-cli")) return currentCLI as never;
      return { builtin: Object.entries(installedMap).map(([id, installed]) => ({ id, installed, job: { running: false } })) } as never;
    });
    render(<ConnectorCLIAuthRow tool="wecom-cli" />);
    fireEvent.click(await screen.findByText("自检"));
    await screen.findByText(/自检通过/);
  });
});
