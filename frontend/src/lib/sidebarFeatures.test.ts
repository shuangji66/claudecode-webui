import { beforeEach, describe, expect, it } from "vitest";
import {
  DEFAULT_HIDDEN,
  FEATURE_KEYS,
  hiddenFeaturesSnapshot,
  isFeatureKey,
  loadHiddenFeatures,
  parseHiddenFeatures,
  resetHiddenFeaturesCache,
  saveHiddenFeatures,
  setHiddenFeatures,
  toggleFeature,
  toggleHiddenFeature,
} from "./sidebarFeatures";

const KEY = "ccweb-sidebar-feature-hidden";
const MIGRATION_KEY = "ccweb-sidebar-feature-webhook-hidden-v1";

describe("侧栏功能区偏好", () => {
  beforeEach(() => {
    localStorage.clear();
    resetHiddenFeaturesCache();
    // 默认认为 webhook 迁移已经做过；迁移用例自己删掉这个标记。
    localStorage.setItem(MIGRATION_KEY, "1");
  });

  // 首次安装只收起低频的四项；用户一改偏好（盘上有键，哪怕是 []）就完全按他的来。
  it("默认收起插件 / 技能中心 / 自动化任务 / 用量", () => {
    expect(new Set(loadHiddenFeatures())).toEqual(new Set(DEFAULT_HIDDEN));
    saveHiddenFeatures([]);
    expect([...loadHiddenFeatures()]).toEqual([]);
  });

  it("不认识的 id 一律忽略，坏 JSON 当作默认名单", () => {
    expect(parseHiddenFeatures(["plugins", "nope", 3, null])).toEqual(["plugins"]);
    expect(parseHiddenFeatures({ plugins: true })).toEqual([]);
    localStorage.setItem(KEY, "{oops");
    expect(new Set(loadHiddenFeatures())).toEqual(new Set(DEFAULT_HIDDEN));
  });

  it("取消固定 / 重新固定都会落盘，且按固定顺序写出", () => {
    let hidden = toggleFeature([], "history");
    hidden = toggleFeature(hidden, "plugins");
    saveHiddenFeatures(hidden);

    // 写的是隐藏名单，顺序跟 FEATURE_KEYS 走，不跟点击顺序走。
    expect(JSON.parse(localStorage.getItem(KEY) ?? "[]")).toEqual(["plugins", "history"]);
    expect([...loadHiddenFeatures()]).toEqual(["plugins", "history"]);
  });

  it("切换两次回到原状", () => {
    const hidden = toggleFeature(toggleFeature([], "mcp"), "mcp");
    expect([...hidden]).toEqual([]);
  });

  it("isFeatureKey 只认清单里的入口", () => {
    for (const key of FEATURE_KEYS) expect(isFeatureKey(key)).toBe(true);
    expect(isFeatureKey("general")).toBe(false);
  });

  // BOT 是新增的入口，且**不在默认收起名单里**：收起的四项都是低频维护页，
  // 而 BOT 是新功能，第一次进来就得看得见（用户否则永远找不到它）。
  it("BOT 是功能区入口，且默认露在外面", () => {
    expect(FEATURE_KEYS).toContain("bots");
    expect(DEFAULT_HIDDEN).not.toContain("bots");
    expect([...loadHiddenFeatures()]).not.toContain("bots");
  });

  // Webhook 是新增入口，按用户要求初始收在「更多」里（不固定到主列表）。
  it("webhooks 是功能区入口，默认收进更多", () => {
    expect(FEATURE_KEYS).toContain("webhooks");
    expect(DEFAULT_HIDDEN).toContain("webhooks");
    expect([...loadHiddenFeatures()]).toContain("webhooks");
  });

  // 默认名单只对「盘上没有键」生效。升级之后老用户盘上有键（可能不含 bots），
  // 不能被新默认名单盖掉——那会把他手动固定的入口又收起来；只会迁移性地补收
  // 一次 webhook。
  it("盘上已有名单时不再套默认收起，只一次性补收 webhook", () => {
    localStorage.removeItem(MIGRATION_KEY);
    localStorage.setItem(KEY, JSON.stringify(["usage"]));
    const hidden = [...loadHiddenFeatures()];
    expect(hidden).toContain("usage");
    expect(hidden).toContain("webhooks");
    expect(hidden).not.toContain("bots");
    expect(localStorage.getItem(MIGRATION_KEY)).toBe("1");
  });

  it("老用户把 webhook 固定回来后不会被再次收回", () => {
    localStorage.removeItem(MIGRATION_KEY);
    localStorage.setItem(KEY, JSON.stringify(["usage"]));
    resetHiddenFeaturesCache();
    expect([...loadHiddenFeatures()]).toContain("webhooks");

    // 用户取消固定：从隐藏名单里删掉 webhooks 并落盘。
    saveHiddenFeatures(["usage"]);
    resetHiddenFeaturesCache();
    const after = [...loadHiddenFeatures()];
    expect(after).toEqual(["usage"]);
    expect(after).not.toContain("webhooks");
  });

  it("新用户把 webhook 固定回来后刷新不会被再次收回", () => {
    localStorage.removeItem(MIGRATION_KEY);
    resetHiddenFeaturesCache();
    expect(hiddenFeaturesSnapshot().has("webhooks")).toBe(true);

    toggleHiddenFeature("webhooks");
    resetHiddenFeaturesCache();
    expect(hiddenFeaturesSnapshot().has("webhooks")).toBe(false);
  });

  // 侧栏同时存在两个实例（桌面常驻 + 移动端抽屉）：偏好必须共享，
  // 否则一边取消固定、另一边用自己的旧快照整体回写，选择会被抹掉。
  it("共享快照：改动对所有实例可见，且引用稳定", () => {
    // 先落一份空名单，把「首次安装的默认收起」清掉，剩下的是纯固定偏好逻辑。
    saveHiddenFeatures([]);
    toggleHiddenFeature("plugins");
    expect([...hiddenFeaturesSnapshot()]).toEqual(["plugins"]);
    expect(JSON.parse(localStorage.getItem(KEY) ?? "[]")).toEqual(["plugins"]);

    // getSnapshot 必须返回同一个引用：每次返回新 Set 会让 useSyncExternalStore 无限重渲染。
    expect(hiddenFeaturesSnapshot()).toBe(hiddenFeaturesSnapshot());

    setHiddenFeatures([]);
    expect([...hiddenFeaturesSnapshot()]).toEqual([]);
    expect(JSON.parse(localStorage.getItem(KEY) ?? "[]")).toEqual([]);
  });
});
