// 左侧栏功能区的入口清单与「固定 / 取消固定」偏好（对齐 DSH：模型 / 插件 / MCP /
// 技能中心 / 自动化任务 / 历史记录都在「新对话」与工作区之间的功能区里）。
//
// 偏好只缓存**本机**（localStorage），不进 settings.json：和主题、侧栏视图偏好
// 一样，换设备各自决定。
//
// 存的是**隐藏名单**而不是固定名单：以后新增入口默认出现在侧栏上，
// 而不是让老用户的侧栏永远少几项。
import { useSyncExternalStore } from "react";

export type FeatureKey = "models" | "plugins" | "mcp" | "bots" | "webhooks" | "skills" | "schedules" | "usage" | "history" | "review";

/** 功能区与「更多」菜单的顺序。 */
export const FEATURE_KEYS: readonly FeatureKey[] = ["models", "plugins", "mcp", "bots", "webhooks", "skills", "schedules", "usage", "history", "review"];

/**
 * 默认收起进「更多」的入口。
 *
 * 侧栏功能区已经有 8 项，桌面上还算克制，手机上 8 行入口加工作区列表会把对话
 * 列表挤到视口之外。这四项使用频率低、又都能从「更多」点开（且能一颗图钉固定
 * 回来），所以**首次安装**就收起来。
 *
 * **只对新用户生效**：用户一旦动过固定偏好（localStorage 里有这份名单），就以
 * 他存的为准——升级时不能把用户显式固定回来的入口又收回去。判据是「键不存在」，
 * 见 loadHiddenFeatures。
 */
export const DEFAULT_HIDDEN: readonly FeatureKey[] = ["plugins", "webhooks", "skills", "schedules", "usage", "review"];

/** 取消固定的偏好键（值是被隐藏的入口 id 数组）。 */
const HIDDEN_KEY = "ccweb-sidebar-feature-hidden";

/**
 * Webhook 入口默认收进「更多」的一次性迁移标记。
 *
 * DEFAULT_HIDDEN 只对盘上还没有偏好键的新用户生效；老用户的键已经存在，名单里
 * 不会有后来新增的 webhooks，升级后它会直接出现在主列表上。首次读到旧名单时
 * 把 webhooks 补进隐藏名单并写下标记；之后用户手动把它固定回来（从名单里删掉
 * webhooks），下一次加载就完全按用户存的来，不会再被收回。
 */
const WEBHOOK_HIDDEN_MIGRATION_KEY = "ccweb-sidebar-feature-webhook-hidden-v1";

function webhookHiddenMigrated(): boolean {
  try {
    return localStorage.getItem(WEBHOOK_HIDDEN_MIGRATION_KEY) === "1";
  } catch {
    return true;
  }
}

function markWebhookHiddenMigrated(): void {
  try {
    localStorage.setItem(WEBHOOK_HIDDEN_MIGRATION_KEY, "1");
  } catch {
    // 存不下时保持默认收起的效果即可；下一次还会再做一次加法，不会把 webhook 露出来。
  }
}

export function isFeatureKey(value: unknown): value is FeatureKey {
  return typeof value === "string" && (FEATURE_KEYS as readonly string[]).includes(value);
}

/** localStorage 里的东西不可信：只收认识的 id，其余一律忽略。 */
export function parseHiddenFeatures(raw: unknown): FeatureKey[] {
  if (!Array.isArray(raw)) return [];
  return raw.filter(isFeatureKey);
}

export function loadHiddenFeatures(): Set<FeatureKey> {
  try {
    const raw = localStorage.getItem(HIDDEN_KEY);
    // 键不存在 = 这个用户还没动过偏好 → 用默认收起名单；
    // 键存在（哪怕是 `[]`）= 用户已经调过 → 按他存的来（新入口只做一次默认收起的迁移）。
    if (raw === null) {
      // 默认名单本身已经收起 webhook，同时记下迁移完成：新用户随后把它固定回来
      // 时名单里没有 webhook 了，下一次加载不能因为「还没迁移」又给塞回去。
      markWebhookHiddenMigrated();
      return new Set(DEFAULT_HIDDEN);
    }
    const hidden = new Set(parseHiddenFeatures(JSON.parse(raw)));
    if (!webhookHiddenMigrated()) {
      hidden.add("webhooks");
      saveHiddenFeatures(hidden);
      markWebhookHiddenMigrated();
    }
    return hidden;
  } catch {
    return new Set(DEFAULT_HIDDEN);
  }
}

export function saveHiddenFeatures(hidden: Iterable<FeatureKey>): void {
  try {
    // 按固定顺序写，同一个集合不会因为插入顺序不同写出不同的字符串。
    const list = FEATURE_KEYS.filter((key) => new Set(hidden).has(key));
    localStorage.setItem(HIDDEN_KEY, JSON.stringify(list));
    // 用户显式改过偏好（例如把 webhook 从隐藏名单里删掉）之后，迁移不能再动它。
    markWebhookHiddenMigrated();
  } catch {
    /* 隐私模式：偏好存不下，按默认（全固定）显示 */
  }
}

export function toggleFeature(hidden: Iterable<FeatureKey>, key: FeatureKey): Set<FeatureKey> {
  const next = new Set(hidden);
  if (next.has(key)) next.delete(key);
  else next.add(key);
  return next;
}

// ── 模块级共享快照 ────────────────────────────────────────────────────────────
//
// 偏好必须放在**组件之外**：侧栏同时存在两个实例（桌面常驻的 + 移动端抽屉里的），
// 各自 `useState` 一份的话，在抽屉里取消固定「插件」之后，桌面实例手上还是挂载时
// 那份旧集合，下一次改动会用自己的旧集合整体回写，把抽屉里的选择抹掉。
//
// 与 lib/viewMode.ts 同一个做法：缓存快照（getSnapshot 每次返回新对象会无限重渲染）
// + 订阅者集合 + 跨标签页同步。

let cached: Set<FeatureKey> | null = null;
const listeners = new Set<() => void>();

function emit(): void {
  for (const listener of listeners) listener();
}

/** 当前被取消固定的入口（只读快照，调用方不要就地修改）。 */
export function hiddenFeaturesSnapshot(): Set<FeatureKey> {
  if (!cached) cached = loadHiddenFeatures();
  return cached;
}

/** 整体替换隐藏名单并落盘。 */
export function setHiddenFeatures(hidden: Iterable<FeatureKey>): void {
  cached = new Set(hidden);
  saveHiddenFeatures(cached);
  emit();
}

/** 切换某一项的固定状态。 */
export function toggleHiddenFeature(key: FeatureKey): void {
  setHiddenFeatures(toggleFeature(hiddenFeaturesSnapshot(), key));
}

function subscribeHiddenFeatures(listener: () => void): () => void {
  listeners.add(listener);
  // 别的标签页改了偏好：storage 事件只在**其它**标签页触发，正好用来刷新本地缓存。
  if (typeof window !== "undefined" && listeners.size === 1) {
    window.addEventListener("storage", onStorage);
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && typeof window !== "undefined") {
      window.removeEventListener("storage", onStorage);
    }
  };
}

function onStorage(event: StorageEvent): void {
  if (event.key !== null && event.key !== HIDDEN_KEY) return;
  cached = loadHiddenFeatures();
  emit();
}

/** 组件里读隐藏名单（跨实例、跨标签页一致）。 */
export function useHiddenFeatures(): Set<FeatureKey> {
  return useSyncExternalStore(subscribeHiddenFeatures, hiddenFeaturesSnapshot);
}

/**
 * 丢掉模块级缓存，下一次读取重新从 localStorage 解析。
 *
 * 只给测试用：`localStorage.clear()` 清的是磁盘，清不掉这个模块里的快照，
 * 上一个用例留下的隐藏名单会带进下一个用例。
 */
export function resetHiddenFeaturesCache(): void {
  cached = null;
  emit();
}
