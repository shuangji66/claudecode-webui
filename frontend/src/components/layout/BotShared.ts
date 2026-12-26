import type { ScanBindKind } from "../../store/useBotsStore";
import type { BotAccess, BotDefaults, BotInfo } from "../../transport/types";

export const PLATFORM_LABEL: Record<string, { zh: string; en: string }> = {
  dingtalk: { zh: "钉钉", en: "DingTalk" },
  lark: { zh: "飞书", en: "Lark" },
  qq: { zh: "QQ", en: "QQ" },
  telegram: { zh: "Telegram", en: "Telegram" },
  weixin: { zh: "微信", en: "WeChat" },
};

/** 飞书两个域名：国内版与国际版是两套 AppID / 密钥，所以逐机器人选。 */
export const LARK_DOMAINS: Record<string, { zh: string; en: string }> = {
  feishu: { zh: "飞书（open.feishu.cn）", en: "Feishu (open.feishu.cn)" },
  lark: { zh: "Lark（open.larksuite.com）", en: "Lark (open.larksuite.com)" },
};

/** 平台的 id / 密钥在后台叫什么：各平台叫法不同，混着写会让人填错框。 */
export function platformFields(platform: string, t: (zh: string, en: string) => string) {
  switch (platform) {
    case "qq":
      return {
        appIdLabel: t("AppID", "AppID"),
        appIdPlaceholder: "102xxxxxx",
        secretLabel: t("AppSecret", "AppSecret"),
        secretPlaceholder: "",
        // Telegram 只有一整串 Bot Token，界面上不拆成「ID + 密钥」两个框。
        singleToken: false,
      };
    case "lark":
      return {
        appIdLabel: t("App ID", "App ID"),
        appIdPlaceholder: "cli_xxxxxxxxxxxx",
        secretLabel: t("App Secret", "App Secret"),
        secretPlaceholder: "",
        singleToken: false,
      };
    case "telegram":
      return {
        appIdLabel: "",
        appIdPlaceholder: "",
        secretLabel: t("Bot Token", "Bot Token"),
        secretPlaceholder: "123456789:ABCdef…",
        singleToken: true,
      };
    case "weixin":
      // 微信没有 AppID / 密钥对：凭据靠扫码登录换 bot_token（见 BOT 页的
      // 「扫码登录」按钮）。表单里两个框都不出现，只留一句说明。
      return {
        appIdLabel: "",
        appIdPlaceholder: "",
        secretLabel: "",
        secretPlaceholder: "",
        singleToken: true,
        scanLogin: true,
      };
    default:
      return {
        appIdLabel: t("clientId / AppKey", "clientId / AppKey"),
        appIdPlaceholder: "dingxxxxxx",
        secretLabel: t("clientSecret / AppSecret", "clientSecret / AppSecret"),
        secretPlaceholder: "",
        singleToken: false,
      };
  }
}

/** 平台卡片上的名字：飞书要按域名分成「飞书」与「Lark」。 */
export function platformName(platform: string, domain: string | undefined, t: (zh: string, en: string) => string) {
  if (platform === "lark" && domain === "lark") return t("Lark", "Lark");
  return t(PLATFORM_LABEL[platform]?.zh ?? platform, PLATFORM_LABEL[platform]?.en ?? platform);
}

/**
 * 「单聊里审批」这个开关要不要显示。
 *
 * **以机器人自己的 `supports_actions` 为准**，不要按平台名写死：那张卡片是后端
 * 按「这个平台的适配器实现了 ActionAdapter 没有」算出来的，写死一份前端镜像
 * 会在加平台时静默不同步（症状是「新平台没有审批开关」，不报错）。
 *
 * 新建时还没有机器人记录，退回「这个平台有没有卡片能力」的静态表。
 */
export function supportsActionsOf(platform: string, bots: BotInfo[], editID: string | null): boolean {
  if (editID) {
    const b = bots.find((x) => x.id === editID);
    if (b && b.platform === platform) return !!b.supports_actions;
  }
  return PLATFORMS_WITH_ACTIONS.has(platform);
}

/** 新建时的静态兜底表（与 backend 的 ActionAdapter 实现保持一致）。 */
export const PLATFORMS_WITH_ACTIONS = new Set(["lark", "qq", "telegram"]);

export const STATE_LABEL: Record<string, { zh: string; en: string }> = {
  online: { zh: "已连接", en: "Connected" },
  connecting: { zh: "连接中", en: "Connecting" },
  offline: { zh: "未连接", en: "Offline" },
  error: { zh: "连接失败", en: "Error" },
};

export interface Draft {
  platform: string;
  label: string;
  app_id: string;
  secret: string;
  domain: string;
  enabled: boolean;
  defaults: BotDefaults;
  access: BotAccess;
}

export const EMPTY: Draft = {
  platform: "dingtalk",
  label: "",
  app_id: "",
  secret: "",
  domain: "feishu",
  enabled: true,
  defaults: {},
  access: { mode: "open", allowed_users: [], allowed_chats: [], group_mode: "mention", deny_commands: false },
};

/** 「给某个聊天换工作区」的表单状态。 */
export interface BindTarget {
  botID: string;
  botLabel: string;
  chatID: string;
  kind: string;
  title: string;
  workspace: string;
}

/** 扫码弹窗的标题（按平台换说法：微信是「登录」，其余是「绑定 / 创建」）。 */
export function scanBindTitle(platform: string, t: (zh: string, en: string) => string): string {
  switch (platform) {
    case "weixin":
      return t("扫码登录微信", "Scan to log in to WeChat");
    case "qq":
      return t("扫码绑定 QQ 机器人", "Scan to bind a QQ bot");
    case "dingtalk":
      return t("扫码创建钉钉机器人", "Scan to create a DingTalk bot");
    case "lark":
      return t("扫码创建飞书应用", "Scan to create a Feishu app");
  }
  return t("扫码绑定", "Scan to bind");
}

/** 平台 → 扫码协议种类（与后端的四个接口一一对应）。 */
export function scanKindOf(platform: string): ScanBindKind | null {
  if (platform === "weixin" || platform === "qq" || platform === "dingtalk" || platform === "lark") {
    return platform;
  }
  return null;
}

/** 扫码弹窗里那句「怎么扫」（按平台换）。 */
export function scanBindHint(platform: string, t: (zh: string, en: string) => string): string {
  switch (platform) {
    case "weixin":
      return t(
        "在手机微信里打开「我 → 设置 → 插件 → 微信 ClawBot」，或用微信扫一扫。",
        "Open WeChat → Settings → Plugins → WeChat ClawBot, or scan with WeChat.",
      );
    case "qq":
      return t(
        "用手机 QQ 扫一扫，或打开链接后在 QQ 里选择要绑定的机器人并确认。",
        "Scan with QQ, or open the link in QQ and pick the bot to bind.",
      );
    case "dingtalk":
      return t(
        "用手机钉钉扫一扫，一键创建机器人（会自动配好发消息与 Stream 权限）。",
        "Scan with DingTalk to create the bot in one tap (send and Stream permissions are preconfigured).",
      );
    case "lark":
      return t(
        "用飞书 / Lark 扫一扫，一键创建应用（会自动配好机器人、长连接与消息事件）。",
        "Scan with Feishu / Lark to create the app in one tap (bot, long connection and message events are preconfigured).",
      );
  }
  return "";
}
