// 托管运行时「缺 / 需更新」横幅状态合成与容量变化重开判断。

import { tr } from "../lib/i18n";
import { capacityRestartNeeded } from "../lib/providerForm";
import type { RuntimesStatus, SessionInfo } from "../transport/types";

import type { AppState } from "./appTypes";

/** 把 `AppState` 折成 `lib/providerForm.capacityRestartNeeded` 的入参。
 *
 *  判定逻辑本身在 lib 里（与 `ChatPane` 共用同一份，两边答案必须一致）；这里只负责
 *  从 store 里取出「这条会话此刻的状态与进程报的模型」。**旧值取 `sess`（进程报的）
 *  而不是 `conversations.json` 的记录**：记录可能已经被这次操作写过，拿它当旧值等于
 * 新旧相同、永远判不出要重启。 */
export function capacityRestartNeededFor(
  s: AppState,
  id: string,
  sess: SessionInfo,
  provider: string,
  model: string,
): boolean {
  return capacityRestartNeeded({
    settings: s.settings,
    state: s.states[id],
    sessionState: sess.state,
    fromProvider: sess.provider ?? "",
    fromModel: sess.model ?? "",
    toProvider: provider,
    toModel: model,
  });
}

/**
 * 合成三类托管运行时的「缺 / 需要更新」状态，更新横幅与首次提示。
 *
 * 三个来源（语言运行时 `/api/runtimes`、内置浏览器 `/api/browser`、内置 Office
 * `/api/office`）各自更新自己那一位，判定与「只提示一次」的语义只有这一份。
 * 设置页 / 首屏都拿同一套状态回写，否则装完之后横幅还挂着、要刷新才消失。
 */
export function applyRuntimeNotice(
  patch: Partial<
    Pick<AppState, "runtimeCoreMissing" | "runtimeCoreOutdated" | "runtimeBrowserOutdated" | "runtimeOfficeOutdated">
  >,
  set: (p: Partial<AppState>) => void,
  get: () => AppState,
): void {
  const coreMissing = patch.runtimeCoreMissing ?? get().runtimeCoreMissing;
  const coreOutdated = patch.runtimeCoreOutdated ?? get().runtimeCoreOutdated;
  const browserOutdated = patch.runtimeBrowserOutdated ?? get().runtimeBrowserOutdated;
  const officeOutdated = patch.runtimeOfficeOutdated ?? get().runtimeOfficeOutdated;
  const missing = coreMissing || browserOutdated || officeOutdated;
  const outdated = coreOutdated || browserOutdated || officeOutdated;
  const prev = get().runtimesMissing;
  set({
    ...patch,
    runtimesMissing: missing,
    runtimesOutdated: missing && outdated,
  });
  // 与沙箱同一条策略：**只在本次页面生命周期里第一次发现时弹一次**。
  // 设置页会反复轮询这个状态，每次都弹就是噪音；常驻的那份提示
  // 交给对话页顶部的横幅（ChatPane 的 runtimesMissing）。
  if (missing && !prev) {
    get().showToast(
      outdated
        ? tr(
            get().settings?.locale,
            "本应用升级后，部分托管运行时需要更新，相关功能暂不可用（设置 → 运行时 可更新）",
            "The app was upgraded, so some hosted runtimes need an update and their features are unavailable (update under Settings → Runtimes)",
          )
        : tr(
            get().settings?.locale,
            "托管运行时未安装：内置浏览器与 Office 暂不可用（设置 → 运行时 可安装）",
            "Hosted runtimes are not installed, so the built-in browser and Office are unavailable (install under Settings → Runtimes)",
          ),
    );
  }
}

/** 用一份语言运行时状态更新「缺不缺 / 需要更新」的判定位。 */
export function setRuntimesMissing(
  st: RuntimesStatus,
  set: (p: Partial<AppState>) => void,
  get: () => AppState,
): void {
  // 平台不支持时不提示「去装」——那按钮点了必然失败，只说事实（这一句
  // 由设置页负责），对话页不必挂横幅。
  const missing = st.supported && st.needed;
  // 磁盘上有旧托管版本（升级 ccweb 之后钉的版本变了）不算「未安装」：
  // 能力虽然同样不可用，但用户装过、只是要更新，文案说错会让人以为东西丢了。
  const outdated = missing && Boolean(st.node.outdated_version || st.python.outdated_version);
  applyRuntimeNotice({ runtimeCoreMissing: missing, runtimeCoreOutdated: outdated }, set, get);
}

/** 升级后旧版本的目录还在、当前版本没装：算「需要更新」而不是「未安装」。 */
export function staleUpgrade(st: { installed: boolean; stale_versions?: string[] }): boolean {
  return !st.installed && (st.stale_versions ?? []).length > 0;
}
