import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { ToolCardHost } from "./ToolCardHost";
import { PermissionPanel } from "../permission/PermissionPanel";
import type { PermissionPayload } from "../../transport/types";
import type { ToolItem } from "../../lib/model";

const REGISTER_ARGS = {
  name: "go",
  version: "1.27.5",
  description: "Go 编程语言编译器与工具链",
  source_type: "url",
  source_ref: "https://go.dev/dl/go1.27.5.linux-amd64.tar.gz",
  staging_dir: "/tmp/ccweb-rt-go/payload",
  bins: [
    { name: "go", path: "bin/go" },
    { name: "gofmt", path: "bin/gofmt" },
  ],
};

function tool(name: string, patch: Partial<ToolItem> = {}): ToolItem {
  return {
    id: "tu-1",
    toolUseId: "tu-1",
    kind: "tool",
    name,
    input: {},
    ts: 1,
    ...patch,
  } as ToolItem;
}

describe("runtime_register 与 runtime_list 专属卡片", () => {
  it("PermissionPanel 渲染 runtime_register：标题为中文「注册自定义运行时」，正文无 bins 原始 JSON", () => {
    const perm: PermissionPayload = {
      id: "p1",
      tool_use_id: "tu1",
      tool_name: "mcp__ccweb__runtime_register",
      display_name: "Runtime Register",
      input: REGISTER_ARGS,
    } as unknown as PermissionPayload;
    const { container } = render(<PermissionPanel perm={perm} onReply={() => {}} />);
    expect(screen.getByText(/注册自定义运行时/)).toBeTruthy();
    expect(screen.queryByText("Runtime Register")).toBeNull();
    expect(container.textContent).not.toContain('"path": "bin/go"');
    expect(container.textContent).toContain("go（bin/go）");
    expect(container.textContent).toContain("URL 直链");
  });

  it("ToolCardHost 为 runtime_register 渲染注册结果卡：显示命令绝对路径而不摊长段文字", () => {
    render(
      <ToolCardHost
        item={tool("mcp__ccweb__runtime_register", {
          input: REGISTER_ARGS,
          result:
            "已注册自定义运行时 go@1.27.5（Go 工具链）。\n可直接执行的命令绝对路径（本轮请用这些路径调用）：\n  - /data/runtime/custom/bin/go\n说明：命令软链也已放进 /data/runtime/custom/bin（...）；旧版本已清理。",
        })}
      />,
    );
    expect(screen.getByText(/已注册到运行时目录/)).toBeTruthy();
    expect(screen.getByText("/data/runtime/custom/bin/go")).toBeTruthy();
  });

  it("ToolCardHost 为 runtime_list 渲染结构化清单卡：列出自定义条目与内置底座，原始 JSON 收进折叠", () => {
    const listText = JSON.stringify({
      bin_dir: "/data/runtime/custom/bin",
      builtin: [{ id: "node", version: "26.15.1", installed: true, update_available: false }],
      custom: [
        {
          name: "ruff",
          version: "0.17.8",
          description: "Python 静态检查",
          source_type: "pypi",
          source_ref: "ruff==0.17.8",
          installed: true,
          size_bytes: 1,
          bins: [{ name: "ruff", path: "bin/ruff" }],
          commands: ["/data/runtime/custom/bin/ruff"],
        },
      ],
      toolchain: {},
    });
    const { container } = render(<ToolCardHost item={tool("mcp__ccweb__runtime_list", { result: listText })} />);
    expect(screen.getAllByText("ruff").length).toBeGreaterThan(0);
    expect(screen.getByText("Python 静态检查")).toBeTruthy();
    expect(screen.getByText("Node.js")).toBeTruthy();
    expect(container.textContent).not.toContain('"bin_dir"');
  });
});
