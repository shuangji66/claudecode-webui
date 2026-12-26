import { describe, expect, it } from "vitest";
import { inlineSpeechText, segmentSpeech, speechEstimateMs, speechText } from "./readAloudText";

describe("readAloudText", () => {
  it("保留段落/标题/列表/引用/链接文字与行内代码，剔除代码块/表格/图片/分割线", () => {
    const md = [
      "# 本周小结",
      "",
      "三项任务已经完成，见 [周报](https://example.com/doc)。",
      "",
      "- 甲 `npm test` 通过",
      "- 乙 **已完成** ~~已取消~~",
      "",
      "> 引用第一行",
      "> 引用第二行",
      "",
      "![截图](https://example.com/a.png)",
      "",
      "| 列A | 列B |",
      "| --- | --- |",
      "| 1 | 2 |",
      "",
      "---",
      "",
      "```ts",
      "console.log('不要念我');",
      "```",
    ].join("\n");
    const text = speechText(md);
    expect(text).toContain("本周小结");
    expect(text).toContain("三项任务已经完成，见 周报。");
    expect(text).toContain("甲 npm test 通过");
    expect(text).toContain("乙 已完成 已取消");
    expect(text).toContain("引用第一行");
    expect(text).not.toContain("example.com");
    expect(text).not.toContain("console.log");
    expect(text).not.toContain("不要念我");
    expect(text).not.toContain("列A");
    expect(text).not.toContain("截图");
  });

  it("公式处理：短行内公式保留，块公式和长公式剔除，金额不当公式", () => {
    expect(inlineSpeechText("价格是 $5 到 $10 元，公式 $a+b$ 成立")).toBe("价格是 $5 到 $10 元，公式 a+b 成立");
    expect(inlineSpeechText("看 $$\\int_0^1 x dx$$ 这里")).not.toContain("int");
    expect(inlineSpeechText("长公式 $a_1 + a_2 + a_3 + a_4 + a_5 + a_6 = 0$ 略")).toBe("长公式 略");
    // 行内代码里的 $x$ 不解析
    expect(inlineSpeechText("运行 `echo $HOME`")).toBe("运行 echo $HOME");
  });

  it("HTML 标签不念，未闭合围栏按代码块剔除（与 parseBlocks 一致）", () => {
    expect(inlineSpeechText("使用 <span>红色</span> 标注<br/>换行")).toBe("使用 红色 标注 换行");
    const text = speechText("第一段\n\n```bash\n这段围栏没闭合");
    expect(text).toBe("第一段");
  });

  it("时长估算与切分：避开 3.14 小数点，长文按句切段且不含纯标点段", () => {
    expect(speechEstimateMs("3.14")).toBe(3 * 200); // 三个数字各 200，'.' 不触发停顿
    const long = Array.from({ length: 20 }, (_, i) => `第${i + 1}句话有大约二十个汉字左右的正文内容。`).join("");
    const segs = segmentSpeech(long, 15_000, 200);
    expect(segs.length).toBeGreaterThan(1);
    expect(segs.join("")).toBe(long);
    expect(segs.every((s) => /[\p{L}\p{N}]/u.test(s) && s.length <= 200)).toBe(true);
    expect(segmentSpeech("！！！ --- …")).toEqual([]);
  });
});
