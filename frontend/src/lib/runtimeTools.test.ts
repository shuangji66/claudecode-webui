import { describe, expect, it } from "vitest";
import { parseRuntimeListResult, parseRuntimeRegisterResult, runtimeBinsOf } from "./runtimeTools";
import { describeToolInput } from "./toolInput";

const t = (zh: string, _en?: string) => zh;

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

describe("runtimeTools 解析", () => {
  it("解析 bins 忽略坏项、非对象返回空数组", () => {
    expect(runtimeBinsOf(REGISTER_ARGS)).toEqual([
      { name: "go", path: "bin/go" },
      { name: "gofmt", path: "bin/gofmt" },
    ]);
    expect(runtimeBinsOf({ bins: "bad" })).toEqual([]);
  });

  it("parseRuntimeRegisterResult 能识别后端回包并抽出命令路径；陌生文本不硬猜", () => {
    const ok = parseRuntimeRegisterResult(
      "已注册自定义运行时 ruff@0.17.8（Ruff Python 静态检查）。\n可直接执行的命令绝对路径（本轮请用这些路径调用）：\n  - /data/runtime/custom/bin/ruff\n  - /data/runtime/custom/bin/ruff-format\n说明：命令软链也已放进 /data/runtime/custom/bin（custom/bin 已加入新会话 PATH 末尾）；旧版本已清理。",
    );
    expect(ok.parsed).toBe(true);
    expect(ok.name).toBe("ruff");
    expect(ok.version).toBe("0.17.8");
    expect(ok.commands).toEqual(["/data/runtime/custom/bin/ruff", "/data/runtime/custom/bin/ruff-format"]);
    expect(ok.binDir).toBe("/data/runtime/custom/bin");

    expect(parseRuntimeRegisterResult("别的一段说明文字").parsed).toBe(false);
  });

  it("parseRuntimeListResult 解析自定义与内置清单", () => {
    const text = JSON.stringify({
      bin_dir: "/data/runtime/custom/bin",
      builtin: [
        { id: "node", version: "26.15.1", installed: true, update_available: false },
        { id: "browser", version: "playwright 1.66.1", installed: false, update_available: false },
      ],
      custom: [
        {
          name: "go",
          version: "1.27.5",
          description: "Go 工具链",
          source_type: "url",
          source_ref: "https://go.dev/dl/go.tar.gz",
          installed: true,
          size_bytes: 200000000,
          bins: [{ name: "go", path: "bin/go" }],
          commands: ["/data/runtime/custom/bin/go"],
        },
      ],
      toolchain: {},
    });
    const info = parseRuntimeListResult(text);
    expect(info.parsed).toBe(true);
    expect(info.custom).toHaveLength(1);
    expect(info.custom[0]?.binNames).toEqual(["go"]);
    expect(info.builtin[1]?.installed).toBe(false);
    expect(parseRuntimeListResult("not json").parsed).toBe(false);
  });
});


describe("runtime_register 入参专属形状", () => {
  it("describeToolInput 传 toolName 后把 bins 渲染成中文胶囊，不再产生 json 块", () => {
    const parts = describeToolInput(REGISTER_ARGS, t, "zh", { toolName: "mcp__ccweb__runtime_register" });
    expect(parts.some((p) => p.kind === "json")).toBe(false);
    const pills = parts.filter((p) => p.kind === "pills");
    expect(JSON.stringify(pills)).toContain("go（bin/go）");
    expect(JSON.stringify(pills)).toContain("URL 直链");
    expect(JSON.stringify(parts)).toContain("https://go.dev/dl/go1.27.5.linux-amd64.tar.gz");
  });

  it("未传 toolName 时保持原通用形状（不误伤其它有 name/version 的工具）", () => {
    const parts = describeToolInput(REGISTER_ARGS, t, "zh");
    expect(parts.some((p) => p.kind === "json" && p.key === "bins")).toBe(true);
  });
});
