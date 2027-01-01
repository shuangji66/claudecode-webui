import { describe, expect, it } from "vitest";
import { newPromptUUID } from "./promptId";

describe("newPromptUUID", () => {
  it("生成标准 8-4-4-4-12 十六进制 uuid，且每次不同", () => {
    const a = newPromptUUID();
    const b = newPromptUUID();
    expect(a).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);
    expect(b).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/);
    expect(a).not.toBe(b);
  });
});
