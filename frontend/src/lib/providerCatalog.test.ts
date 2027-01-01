import { describe, expect, it } from "vitest";
import { PROVIDER_PRESETS, findProviderPreset, presetFormFields, presetModels, uniqueProviderId } from "./providerCatalog";

describe("provider catalog", () => {
  it("预置 ID 唯一", () => {
    const ids = PROVIDER_PRESETS.map((p) => p.id);
    expect(new Set(ids).size).toBe(ids.length);
  });

  // 目录只收 Anthropic Messages 端点：claude CLI 不会改说别的协议，
  // 所以原生 API 是 OpenAI / Gemini / Bedrock 的服务在这里注定用不了。
  it("只收录 Anthropic 兼容端点，且地址已填或明确要求补全", () => {
    for (const preset of PROVIDER_PRESETS) {
      expect(preset.models.length, `${preset.id} 应带模型`).toBeGreaterThan(0);
      if (preset.baseUrl === "") {
        expect(preset.needsBaseUrl, `${preset.id} 地址为空时必须要求补全`).toBe(true);
      } else {
        expect(preset.baseUrl, `${preset.id} 地址应是 http(s)`).toMatch(/^https?:\/\//);
      }
    }
  });

  // 需要用户补地址的预置（目前只有 Cloudflare AI Gateway 的账号/网关占位符）
  // 只说明要补什么事，不再暗示不支持对话。
  it("需要补地址的预置只说明要补地址，不再暗示不支持对话", () => {
    for (const preset of PROVIDER_PRESETS.filter((p) => p.needsBaseUrl)) {
      expect(preset.note, `${preset.id} 缺少说明`).toBeTruthy();
      expect(preset.note).not.toContain("需要 Anthropic 兼容端点");
    }
  });

  it("预置都带 Base URL，OpenCode 两家的地址对齐 DSH", () => {
    for (const preset of PROVIDER_PRESETS) {
      expect(preset.baseUrl, `${preset.id} 应有 Base URL`).not.toBe("");
    }
    expect(findProviderPreset("opencode")?.baseUrl).toBe("https://opencode.ai/inference/anthropic");
    expect(findProviderPreset("opencode-go")?.baseUrl).toBe("https://opencode.ai/inference/go/anthropic");
    expect(findProviderPreset("cloudflare-ai-gateway")?.baseUrl).toContain("{CLOUDFLARE_ACCOUNT_ID}");
  });

  it("模型清单按 DSH 1.12 更新，不含部署变体与日期快照", () => {
    const anthropic = findProviderPreset("anthropic")!;
    const ids = anthropic.models.map((m) => m.id);
    expect(ids).toEqual(expect.arrayContaining(["claude-opus-5-6", "claude-sonnet-5-6"]));
    expect(ids).not.toContain("claude-sonnet-4-5");
    for (const preset of PROVIDER_PRESETS) {
      for (const model of preset.models) {
        expect(model.id, `${preset.id}/${model.id}`).not.toMatch(
          /(?:-(?:batch|fast|spot|ultrafast|flex|us)|:(?:batch|free)|-\d{8})$/,
        );
      }
    }
    expect(findProviderPreset("opencode-go")!.models.at(-1)?.id).toBe("gemini-4-argon");
  });

  // 预置只填身份与端点。模型留到「获取可用模型」时在弹窗里逐条挑（对齐 DSH）：
  // 一选中就灌进去的几十条里，有这家端点未必开通的，也有用户根本不用的。
  it("DeepSeek 预置只填 Anthropic 端点，不预填模型", () => {
    const preset = findProviderPreset("deepseek");
    expect(preset).toBeTruthy();
    const fields = presetFormFields(preset!, []);
    expect(fields.id).toBe("deepseek");
    expect(fields.baseUrl).toBe("https://api.deepseek.com/anthropic");
    expect(Object.keys(fields).sort()).toEqual(["auth", "baseUrl", "id", "name"]);
    // 预置带出这家端点的认证方式：DeepSeek 的 /anthropic 认 Bearer。
    expect(fields.auth).toBe("bearer");
  });

  // 预置目录仍是「没填密钥 / 地址时」的模型来源，清单本身不能空。
  it("预置目录保留可挑选的模型清单与能力字段", () => {
    const preset = findProviderPreset("deepseek")!;
    const { models, modelMeta } = presetModels(preset);
    expect(models).toContain("deepseek-flash");
    expect(modelMeta["deepseek-flash"].context_window).toBe(1_000_000);
    expect(modelMeta["deepseek-flash"].supports_image).toBe(true);
  });

  it("预置 ID 冲突时追加序号", () => {
    expect(uniqueProviderId("deepseek", [])).toBe("deepseek");
    expect(uniqueProviderId("deepseek", ["deepseek"])).toBe("deepseek-2");
    expect(uniqueProviderId("deepseek", ["deepseek", "deepseek-2"])).toBe("deepseek-3");
    expect(uniqueProviderId("", ["x"])).toBe("");
  });

  it("模型列表去重", () => {
    const preset = { ...PROVIDER_PRESETS[0], models: [{ id: "a" }, { id: "a" }, { id: "b" }] };
    const { models, modelMeta } = presetModels(preset);
    expect(models).toEqual(["a", "b"]);
    expect(modelMeta.a.reasoning_efforts).toEqual([]);
  });
});
