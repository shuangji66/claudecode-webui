// 浏览器自带免费朗读（Web Speech API `speechSynthesis`）的播放器。
//
// 设计要点（含 Android WebView / 飞牛 App 适配）：
// - **首次点击在同步手势栈里立刻 `speak()`**：不等待 `getVoices()` / `voiceschanged`、
//   不做无条件的 setTimeout 延迟、首次也不先调 `cancel()`。Android WebView 一旦把
//   `speak()` 推迟到异步回调，音频输出就没有用户手势授权，第一遍会被静默吞掉
//   （停在「朗读中」既不出声也不回调），用户手动停掉再点一遍才响——这里直接根治。
// - **`getVoices()` 只用来顺手挑音色 + 预热引擎**：拿不到列表就不指定 `utter.voice`、
//   只给 `utter.lang`，交给系统默认音色念；模块加载后闲置预取几次音色列表。
// - **同一时间只读一条**：只有确实有旧朗读在跑时才先 `cancel()`（并错开 ~150ms
//   再播新的，避免 Chromium 把紧跟着 cancel 的 speak 卡进 pending）。
// - **静音卡死看门狗（onstart 未触发）**：部分 WebView 上第一条 utterance 会静默
//   卡死（无 onstart/onend/onerror），超时未出声时自动 `cancel()` 后重念本段一次，
//   仍不出声再报错复位。
// - **忽略主动停止引发的 error**：`cancel()` 触发的 `interrupted` / `canceled` 不算失败。
import { useSyncExternalStore } from "react";
import { segmentSpeech, speechText } from "./readAloudText";

export type ReadAloudErrorKind = "no-voice" | "synthesis";

export interface ReadAloudSnapshot {
  /** 当前正在朗读的目标标识（一条回复的唯一 key）；空闲为 null。 */
  readonly targetKey: string | null;
  /** 正在朗读的那条当前播到第几段（从 1 开始）；空闲为 0。 */
  readonly segmentIndex: number;
  readonly segmentCount: number;
}

type SynthLike = Pick<SpeechSynthesis, "speak" | "cancel" | "getVoices" | "addEventListener" | "removeEventListener"> &
  Partial<Pick<SpeechSynthesis, "resume">>;
type UtteranceLike = Pick<SpeechSynthesisUtterance, "text" | "lang" | "rate" | "onend" | "onerror"> &
  Partial<Pick<SpeechSynthesisUtterance, "voice" | "onstart">>;

/** 每次 utterance 进入 pending 后最长等多久没 onstart 就判定为卡死。 */
const START_TIMEOUT_MIN_MS = 7000;
const START_TIMEOUT_PER_CHAR_MS = 200;
/** cancel() 之后隔多久再 speak（防止旧队列未清完吞掉新 utterance）。 */
const POST_CANCEL_DELAY_MS = 150;

let synthOverride: SynthLike | undefined;
let utteranceFactory: ((text: string) => UtteranceLike) | undefined;

export function setReadAloudBackendForTest(backend?: {
  synth: SynthLike;
  createUtterance: (text: string) => UtteranceLike;
}): void {
  synthOverride = backend?.synth;
  utteranceFactory = backend?.createUtterance;
}

function synth(): SynthLike | null {
  if (synthOverride) return synthOverride;
  if (typeof window === "undefined" || !("speechSynthesis" in window)) return null;
  return window.speechSynthesis;
}

/** 当前环境是否具备浏览器朗读能力（决定按钮显不显）。 */
export function speechSynthesisSupported(): boolean {
  if (synthOverride) return true;
  if (typeof window === "undefined") return false;
  return "speechSynthesis" in window && typeof window.SpeechSynthesisUtterance !== "undefined";
}

/** 按 BCP-47 前缀挑系统音色：优先本地音色，精确匹配（zh-CN / en-US）其次语言前缀（zh / en）。 */
export function pickVoice(voices: readonly SpeechSynthesisVoice[], lang: string): SpeechSynthesisVoice | undefined {
  const norm = (s: string) => s.toLowerCase().replace("_", "-");
  const want = norm(lang);
  const short = want.split("-")[0];
  return (
    voices.find((v) => v.localService && norm(v.lang) === want) ??
    voices.find((v) => norm(v.lang) === want) ??
    voices.find((v) => v.localService && norm(v.lang).startsWith(`${short}-`)) ??
    voices.find((v) => norm(v.lang).startsWith(`${short}-`))
  );
}

/** 目标文本的中英倾向：含汉字就选中文音色，否则按英文。 */
function preferredLang(text: string): string {
  return /[\u4e00-\u9fff]/.test(text) ? "zh-CN" : "en-US";
}

function makeUtterance(text: string): UtteranceLike {
  if (utteranceFactory) return utteranceFactory(text);
  return new SpeechSynthesisUtterance(text);
}

// ---- 模块级单例状态（跨组件共享：开始读 B 时 A 的按钮要立刻恢复空闲） ----
const IDLE: ReadAloudSnapshot = { targetKey: null, segmentIndex: 0, segmentCount: 0 };
let snapshot: ReadAloudSnapshot = IDLE;
const listeners = new Set<() => void>();

interface ActiveRun {
  token: symbol;
  index: number;
  segments: readonly string[];
  targetKey: string;
  lang: string;
  voice: SpeechSynthesisVoice | undefined;
  /** 当前段已经自动重试过几次（最多 1 次）。 */
  retries: number;
  onError?: (kind: ReadAloudErrorKind) => void;
}

let activeRun: ActiveRun | null = null;
let keepAlive: number | null = null;
let pendingTimer: number | null = null;
let watchdogTimer: number | null = null;
let lastCancelAt = -Infinity;
let voicesPreloadBound = false;

function clearTimer(id: number | null): null {
  if (id !== null && typeof window !== "undefined") window.clearTimeout(id);
  return null;
}

function clearIntervals(): void {
  if (keepAlive !== null && typeof window !== "undefined") window.clearInterval(keepAlive);
  keepAlive = null;
}

function clearAllTimers(): void {
  pendingTimer = clearTimer(pendingTimer);
  watchdogTimer = clearTimer(watchdogTimer);
  clearIntervals();
}

/** 预先拉取并缓存音色列表：触发系统 TTS 服务连接，后续点击能同步拿到音色。 */
export function preloadReadAloudVoices(): void {
  const s = synth();
  if (!s) return;
  try {
    s.getVoices();
  } catch {
    // 部分 WebView getVoices 未实现完整时可能抛错，忽略
  }
  if (voicesPreloadBound || typeof window === "undefined") return;
  voicesPreloadBound = true;
  try {
    s.addEventListener("voiceschanged", () => {
      try {
        s.getVoices();
      } catch {
        // 忽略
      }
    });
  } catch {
    // 忽略
  }
}

function setSnapshot(next: ReadAloudSnapshot): void {
  snapshot = next;
  for (const fn of [...listeners]) fn();
}

export function currentReadAloudTargetKey(): string | null {
  return snapshot.targetKey;
}

function subscribeReadAloud(fn: () => void): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

/** React hook：订阅当前朗读状态。 */
export function useReadAloudState(): ReadAloudSnapshot {
  return useSyncExternalStore(subscribeReadAloud, () => snapshot, () => snapshot);
}

/** 停止当前朗读并恢复空闲。 */
export function stopReadAloud(): void {
  const wasBusy = activeRun !== null || snapshot.targetKey !== null;
  activeRun = null;
  clearAllTimers();
  const s = synth();
  if (s && wasBusy) {
    lastCancelAt = Date.now();
    try {
      s.cancel();
    } catch {
      // 某些 WebView cancel 可能抛错：状态照样清掉
    }
  }
  if (snapshot.targetKey !== null) setSnapshot(IDLE);
}

/** 仅测试用：把模块状态归零（不触发合成器）。 */
export function resetReadAloudForTest(): void {
  activeRun = null;
  if (typeof window !== "undefined") clearAllTimers();
  lastCancelAt = -Infinity;
  snapshot = IDLE;
}

/**
 * 朗读一段 Markdown 回复（内部先清洗再切段）。
 *
 * 返回 `false` 表示这次没能开始（环境不支持、或没有可朗读正文），调用方据返回值提示。
 * 引擎无声/异常通过异步 `opts.onError` 上报。
 */
export function startReadAloud(
  markdown: string,
  targetKey: string,
  opts?: { onError?: (kind: ReadAloudErrorKind) => void },
): boolean {
  const s = synth();
  if (!s || !speechSynthesisSupported()) return false;
  const segments = segmentSpeech(speechText(markdown));
  if (segments.length === 0) return false;

  // 只有真的有旧朗读在播才 cancel（并短暂错开重发），首次点击绝不先 cancel。
  const hadActive = activeRun !== null || snapshot.targetKey !== null;
  if (hadActive) stopReadAloud();

  // 同步再取一次 voices（预热引擎），但**绝不因为 voices 为空而推迟 speak**。
  let voices: readonly SpeechSynthesisVoice[] = [];
  try {
    voices = s.getVoices();
  } catch {
    voices = [];
  }
  const lang = preferredLang(segments.join(" "));
  const voice = pickVoice(voices, lang);
  if (voices.length > 0 && !voice) {
    opts?.onError?.("no-voice");
    return false;
  }

  const run: ActiveRun = { token: Symbol("read-aloud"), index: 0, segments, targetKey, lang, voice, retries: 0, onError: opts?.onError };
  activeRun = run;
  setSnapshot({ targetKey, segmentIndex: 1, segmentCount: segments.length });

  const sinceCancel = Date.now() - lastCancelAt;
  if (sinceCancel < POST_CANCEL_DELAY_MS) {
    pendingTimer = window.setTimeout(() => {
      pendingTimer = null;
      speakSegment(run);
    }, POST_CANCEL_DELAY_MS - sinceCancel);
  } else {
    // 在点击同步栈里直接 speak：保住 WebView 的用户手势授权。
    speakSegment(run);
  }
  return true;
}

function speakSegment(run: ActiveRun): void {
  const s = synth();
  if (!s || activeRun?.token !== run.token) return;
  const index = run.index;
  if (index >= run.segments.length) {
    activeRun = null;
    clearAllTimers();
    setSnapshot(IDLE);
    return;
  }
  if (keepAlive === null && typeof window !== "undefined") {
    // Chrome 对连续念超过 ~15s 的单段会静默暂停；resume() 在未暂停时是空操作。
    keepAlive = window.setInterval(() => {
      if (activeRun?.token === run.token) {
        try {
          s.resume?.();
        } catch {
          // 忽略保活异常
        }
      }
    }, 10_000);
  }

  const utter = makeUtterance(run.segments[index]);
  utter.lang = run.voice?.lang || run.lang;
  if (run.voice) utter.voice = run.voice;
  utter.rate = 1;

  let started = false;
  let settled = false;

  // 看门狗：长时间没收到 onstart（引擎静默吞掉了 utterance）→ 自动模拟「停掉再点一遍」。
  const timeoutMs = Math.min(15_000, Math.max(START_TIMEOUT_MIN_MS, utter.text.length * START_TIMEOUT_PER_CHAR_MS));
  watchdogTimer = window.setTimeout(() => {
    watchdogTimer = null;
    if (activeRun?.token !== run.token || settled || started) return;
    if (run.retries < 1) {
      run.retries += 1;
      run.index = index; // 保持在当前段
      try {
        s.cancel();
      } catch {
        // 忽略
      }
      lastCancelAt = Date.now();
      pendingTimer = window.setTimeout(() => {
        pendingTimer = null;
        speakSegment(run);
      }, POST_CANCEL_DELAY_MS);
      return;
    }
    // 重试后仍然一声未出：引擎不可用，复位并提示。
    settled = true;
    activeRun = null;
    clearAllTimers();
    setSnapshot(IDLE);
    run.onError?.("no-voice");
  }, timeoutMs);

  utter.onstart = () => {
    started = true;
    watchdogTimer = clearTimer(watchdogTimer);
  };
  utter.onend = () => {
    settled = true;
    watchdogTimer = clearTimer(watchdogTimer);
    if (activeRun?.token !== run.token) return;
    run.index = index + 1;
    run.retries = 0;
    if (run.index >= run.segments.length) {
      activeRun = null;
      clearAllTimers();
      setSnapshot(IDLE);
      return;
    }
    setSnapshot({ targetKey: run.targetKey, segmentIndex: run.index + 1, segmentCount: run.segments.length });
    speakSegment(run);
  };
  utter.onerror = (event) => {
    settled = true;
    watchdogTimer = clearTimer(watchdogTimer);
    if (activeRun?.token !== run.token) return;
    const err = (event as SpeechSynthesisErrorEvent).error;
    if (err === "interrupted" || err === "canceled") {
      // 非本模块当前 token 发起的 cancel（例如系统中断）：收尾回空闲，不报错。
      activeRun = null;
      clearAllTimers();
      setSnapshot(IDLE);
      return;
    }
    // 首段还没出声就被 WebView 报错（如 service-not-allowed / synthesis-failed）：同样给一次重试机会。
    if (!started && run.retries < 1) {
      run.retries += 1;
      run.index = index;
      lastCancelAt = Date.now();
      pendingTimer = window.setTimeout(() => {
        pendingTimer = null;
        speakSegment(run);
      }, POST_CANCEL_DELAY_MS);
      return;
    }
    activeRun = null;
    clearAllTimers();
    setSnapshot(IDLE);
    run.onError?.("synthesis");
  };
  try {
    s.speak(utter as SpeechSynthesisUtterance);
  } catch {
    settled = true;
    watchdogTimer = clearTimer(watchdogTimer);
    if (activeRun?.token !== run.token) return;
    activeRun = null;
    clearAllTimers();
    setSnapshot(IDLE);
    run.onError?.("synthesis");
  }
}
