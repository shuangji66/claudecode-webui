import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { ConnectorCLIAuthRow } from "./ConnectorCLIAuthPanel";
import { apiFetch } from "../../lib/runtime";
import { askConfirm } from "../common/SystemDialogs";
import type { ConnectorCLIStatus } from "../../transport/types";

vi.mock("../../lib/runtime", () => ({ apiFetch: vi.fn() }));
vi.mock("../../lib/openSettings", () => ({ openAppSettings: vi.fn() }));
vi.mock("../common/SystemDialogs", () => ({ askConfirm: vi.fn().mockResolvedValue(true) }));

const mockFetch = vi.mocked(apiFetch);

function cliStatus(patch: Partial<ConnectorCLIStatus> = {}): ConnectorCLIStatus {
  return {
    accounts: [{ tool: "lark-cli", installed: true, version: "1.0.102", state: "unconfigured" }],
    flows: {},
    ...patch,
  };
}

function regStatus(installed: boolean, running = false) {
  return { builtin: [{ id: "lark-cli", installed, job: { running } }, { id: "dws", installed, job: { running } }] };
}

beforeEach(() => {
  mockFetch.mockReset();
  vi.mocked(askConfirm).mockReset().mockResolvedValue(true);
});

describe("ConnectorCLIAuthRow（MCP 官方连接器行）", () => {
  it("未安装时显示「安装」并调用内置运行时安装接口", async () => {
    mockFetch.mockResolvedValueOnce(cliStatus({ accounts: [{ tool: "lark-cli", installed: false, state: "not_installed" }] }));
    mockFetch.mockResolvedValueOnce(regStatus(false));
    mockFetch.mockResolvedValueOnce({ ok: true } as never);
    mockFetch.mockResolvedValueOnce(cliStatus({ accounts: [{ tool: "lark-cli", installed: false, state: "not_installed" }] }));
    mockFetch.mockResolvedValueOnce(regStatus(false, true));

    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    const btn = await screen.findByText("安装");
    fireEvent.click(btn);

    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/runtimes/builtin/install",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ id: "lark-cli" }) }),
      );
    });
  });

  it("lark 已安装但未关联应用：发起 link_app 后展示白名单授权链接", async () => {
    mockFetch.mockResolvedValueOnce(cliStatus());
    mockFetch.mockResolvedValueOnce(regStatus(true));
    mockFetch.mockResolvedValueOnce({} as never);
    mockFetch.mockResolvedValueOnce(
      cliStatus({
        flows: {
          "lark-cli": {
            id: "f1",
            tool: "lark-cli",
            kind: "link_app",
            phase: "running",
            auth_url: "https://open.feishu.cn/page/cli?user_code=XYZ",
            started_at: 1,
          },
        },
      }),
    );
    mockFetch.mockResolvedValueOnce(regStatus(true));

    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    const btn = await screen.findByText("关联应用");
    fireEvent.click(btn);
    await waitFor(() => expect(askConfirm).toHaveBeenCalled());

    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/connector-cli/auth",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ tool: "lark-cli", kind: "link_app" }) }),
      );
    });
    const link = (await screen.findByText("打开授权页面")) as HTMLAnchorElement;
    expect(link.href).toBe("https://open.feishu.cn/page/cli?user_code=XYZ");
    expect(screen.getByText("取消授权")).toBeTruthy();
  });

  it("dws 已登录显示用户名与退出登录，「CLI 管理」跳到设置运行时页", async () => {
    mockFetch.mockResolvedValueOnce(
      cliStatus({
        accounts: [
          { tool: "dws", installed: true, version: "1.0.75", state: "connected", user_name: "李四", corp_name: "示例公司" },
        ],
      }),
    );
    mockFetch.mockResolvedValueOnce(regStatus(true));
    render(<ConnectorCLIAuthRow tool="dws" />);
    await screen.findByText("已登录");
    expect(screen.getByText(/李四/)).toBeTruthy();
    expect(screen.getByText("退出登录")).toBeTruthy();
    expect(screen.getByText("CLI 管理")).toBeTruthy();
  });
});

describe("ConnectorCLIAuthRow 确认与多账号", () => {
  it("退出登录弹出二次确认，取消确认则不调用接口", async () => {
    vi.mocked(askConfirm).mockResolvedValueOnce(false);
    mockFetch.mockResolvedValueOnce(
      cliStatus({ accounts: [{ tool: "lark-cli", installed: true, state: "connected", user_name: "张三" }] }),
    );
    mockFetch.mockResolvedValueOnce(regStatus(true));
    render(<ConnectorCLIAuthRow tool="lark-cli" />);
    const btn = await screen.findByText("退出登录");
    fireEvent.click(btn);
    await waitFor(() => expect(askConfirm).toHaveBeenCalled());
    expect(mockFetch.mock.calls.some((c) => String(c[0]) === "/api/connector-cli/auth")).toBe(false);
  });

  it("钉钉已登录时显示「添加 / 切换账号」，确认后发起 sign_in", async () => {
    mockFetch.mockResolvedValueOnce(
      cliStatus({ accounts: [{ tool: "dws", installed: true, state: "connected", user_name: "李四", corp_name: "A组织" }] }),
    );
    mockFetch.mockResolvedValueOnce(regStatus(true));
    mockFetch.mockResolvedValueOnce({} as never);
    mockFetch.mockResolvedValueOnce(cliStatus({ accounts: [{ tool: "dws", installed: true, state: "connected" }] }));
    mockFetch.mockResolvedValueOnce(regStatus(true));
    render(<ConnectorCLIAuthRow tool="dws" />);
    const btn = await screen.findByText("添加 / 切换账号");
    fireEvent.click(btn);
    await waitFor(() => {
      expect(mockFetch).toHaveBeenCalledWith(
        "/api/connector-cli/auth",
        expect.objectContaining({ method: "POST", body: JSON.stringify({ tool: "dws", kind: "sign_in" }) }),
      );
    });
  });
});
