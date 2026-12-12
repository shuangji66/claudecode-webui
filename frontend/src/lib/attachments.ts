// 对话框附件：类型判定、大小限制与 base64 读取。
//
// 后端只接受图片 / PDF / 文本；总解码大小 10MB，与 ws 帧上限 16MB 匹配。
import type { WireAttachment } from "../transport/types";
import type { UserImage } from "./model";
import { tr, type Locale } from "./i18n";

export type AttachmentKind = "image" | "pdf" | "text";

export interface PendingAttachment {
  id: string;
  name: string;
  mediaType: string;
  /** 纯 base64（不含 data URL 前缀）。 */
  data: string;
  size: number;
  kind: AttachmentKind;
}

export const MAX_TOTAL_BYTES = 10 << 20;

// ── 为什么选择器不设 `accept` ────────────────────────────────────────────────
//
// 附件选择器曾经是一份扩展名白名单（`image/*` + 24 个扩展名）。代价是**无扩展名的
// 文本文件选不到**：`manifest`、`Dockerfile`、`Makefile`、`LICENSE`、`.gitignore`
// 这类文件在桌面选择器里直接不出现；用户手动切到「所有文件」选中之后，又被
// `classifyAttachment` 的扩展名判定拒成「不支持的文件类型」。
//
// 不能靠「再补几个扩展名」修：无扩展名文件在 `<input accept>` 里没有可写的匹配项
// （Chrome 在 Windows 上按扩展名匹配，`application/octet-stream` 也不覆盖「没有
// 扩展名」），只能整体放开。
//
// 放开的代价由下游兜住：
// - 用户能选中视频 / 压缩包 / 安装包，选完看到一条红字——文案必须说清支持范围；
// - 类型判定因此**不能只认扩展名**：`readAttachment` 在「名字与 MIME 都认不出」时
//   按文件头再判一次（`sniffAttachmentType`），认图片魔数与 UTF-8 文本，
//   二进制（ZIP 的 `PK\x03\x04`、ELF 的 `\x7fELF` 之类）仍然拒收。
//
// **Android 那条旧结论仍然成立但已无关**：Android 把 `accept` 里的纯扩展名整段丢弃、
// 只剩 MIME，于是老白名单在 Android 上只剩 `image/*`、选择器里没有「文件」入口
// （用户报过）。不设 `accept` 等于「全部文件」，文件入口天然就在。
// **不要再给这个 input 加 `capture`**：相机入口在各家 WebView 里行为不一致，加了
// 还可能把文件入口挤掉（详见 `lib/platform` 的文件头）。

const IMAGE_EXT = new Set(["png", "jpg", "jpeg", "gif", "webp"]);
const IMAGE_TYPES = new Set(["image/png", "image/jpeg", "image/gif", "image/webp"]);
const TEXT_EXT = new Set([
  "txt", "md", "markdown", "json", "yaml", "yml", "toml", "go", "ts", "tsx", "js", "jsx",
  "css", "html", "htm", "xml", "csv", "log", "sh", "zsh", "py", "rs", "java", "c", "h",
  "cpp", "sql", "ini", "conf", "env", "mod", "sum", "lock",
]);

/** 嗅探读多少字节：图片魔数都在前 16 字节内、PDF 是 5 字节；文本样本大一点更稳。 */
const SNIFF_BYTES = 4096;

function extOf(name: string): string {
  const i = name.lastIndexOf(".");
  return i >= 0 ? name.slice(i + 1).toLowerCase() : "";
}

/**
 * 只按「文件名 + 浏览器给的 MIME」判类型；认不出返回 null。
 *
 * **认不出不等于不支持**：调用方（`readAttachment`）会接着按文件头嗅探。
 * 无扩展名文件与 `application/octet-stream` 都走这条路——它们的名字里没有任何线索。
 */
export function classifyAttachment(name: string, mediaType: string): AttachmentKind | null {
  const type = (mediaType || "").toLowerCase();
  const ext = extOf(name);
  if (IMAGE_TYPES.has(type) || ((!type || type === "application/octet-stream") && IMAGE_EXT.has(ext))) return "image";
  if (type === "application/pdf" || ext === "pdf") return "pdf";
  if (type.startsWith("text/") || TEXT_EXT.has(ext)) return "text";
  return null;
}

export interface SniffedAttachment {
  kind: AttachmentKind;
  mediaType: string;
}

/** 文件头是不是合法 UTF-8（头部截断可能切在多字节字符中间，最多回退 3 字节再试）。 */
function looksLikeText(head: Uint8Array): boolean {
  if (head.length === 0) return false;
  // 控制字符（制表 / 换行 / 回车 / 换页除外）与 NUL 是二进制最可靠的信号：
  // 文本文件里不会有它们，而 ELF 的 `e_ident`、ZIP 的头部长度字段全是这种字节。
  for (const b of head) {
    if (b < 0x20 && b !== 0x09 && b !== 0x0a && b !== 0x0c && b !== 0x0d) return false;
    if (b === 0x7f) return false;
  }
  const decoder = new TextDecoder("utf-8", { fatal: true });
  for (let cut = 0; cut <= 3 && cut < head.length; cut++) {
    try {
      decoder.decode(head.subarray(0, head.length - cut));
      return true;
    } catch {
      // 截断在多字节字符里：少读几个字节再试。
    }
  }
  return false;
}

/**
 * 按文件头判类型：图片魔数 / PDF 头 / UTF-8 文本，其余（含各类二进制）返回 null。
 *
 * 这是「名字与 MIME 都认不出」时的最后一道判定，**不替代** `classifyAttachment`：
 * 正常的 `.md` / `.png` 不必读字节。纯函数，单测直接喂字节。
 */
export function sniffAttachmentType(head: Uint8Array): SniffedAttachment | null {
  const at = (i: number) => head[i] ?? -1;
  if (at(0) === 0x89 && at(1) === 0x50 && at(2) === 0x4e && at(3) === 0x47) {
    return { kind: "image", mediaType: "image/png" };
  }
  if (at(0) === 0xff && at(1) === 0xd8 && at(2) === 0xff) {
    return { kind: "image", mediaType: "image/jpeg" };
  }
  const ascii = (start: number, len: number) =>
    head.length >= start + len ? String.fromCharCode(...head.subarray(start, start + len)) : "";
  if (ascii(0, 4) === "GIF8") return { kind: "image", mediaType: "image/gif" };
  // RIFF 容器：`RIFF` + 4 字节长度 + `WEBP`。
  if (ascii(0, 4) === "RIFF" && ascii(8, 4) === "WEBP") return { kind: "image", mediaType: "image/webp" };
  // PDF 规范允许 `%PDF-` 出现在文件开头 1KB 内的任意位置（部分导出工具会先写 BOM 或空行）。
  if (ascii(0, Math.min(head.length, 1024)).includes("%PDF-")) {
    return { kind: "pdf", mediaType: "application/pdf" };
  }
  if (looksLikeText(head)) return { kind: "text", mediaType: "text/plain" };
  return null;
}

/** 读文件头用于嗅探；读失败按「认不出」处理（真正的错误会在读全文时报）。 */
function readHead(file: File): Promise<Uint8Array> {
  return new Promise((resolve) => {
    let blob: Blob;
    try {
      blob = file.slice(0, SNIFF_BYTES);
    } catch {
      resolve(new Uint8Array());
      return;
    }
    const reader = new FileReader();
    reader.onerror = () => resolve(new Uint8Array());
    reader.onload = () => resolve(new Uint8Array((reader.result as ArrayBuffer) ?? new ArrayBuffer(0)));
    reader.readAsArrayBuffer(blob);
  });
}

export function attachmentLimit(kind: AttachmentKind): number {
  switch (kind) {
    case "image":
      return 5 << 20;
    case "pdf":
      return 8 << 20;
    default:
      return 1 << 20;
  }
}

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function mediaTypeOf(file: File, kind: AttachmentKind): string {
  if (kind === "pdf") return "application/pdf";
  if (kind === "image") {
    if (IMAGE_TYPES.has(file.type)) return file.type;
    const ext = extOf(file.name);
    return ext === "jpg" || ext === "jpeg" ? "image/jpeg" : ext === "gif" ? "image/gif" : ext === "webp" ? "image/webp" : "image/png";
  }
  return file.type.startsWith("text/") ? file.type : "text/plain";
}

function newID(): string {
  try {
    return crypto.randomUUID();
  } catch {
    return `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  }
}

function readBase64(file: File, locale: Locale): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(new Error(tr(locale, "读取文件失败", "Failed to read the file")));
    reader.onload = () => {
      const raw = typeof reader.result === "string" ? reader.result : "";
      const comma = raw.indexOf(",");
      if (comma < 0) {
        reject(new Error(tr(locale, "文件编码失败", "Failed to encode the file")));
        return;
      }
      resolve(raw.slice(comma + 1));
    };
    reader.readAsDataURL(file);
  });
}

/**
 * 读取一个文件；类型不支持或超过单文件上限时抛错。
 *
 * 类型判定分两步：先按名字与 MIME（`classifyAttachment`），认不出再读前 4KB 按内容
 * 嗅探（`sniffAttachmentType`）。**第二步是无扩展名文件（`manifest`、`Dockerfile`、
 * `Makefile`、`.gitignore`…）唯一的路**——它们的名字里没有任何类型线索，浏览器给的
 * MIME 也常是空串或 `application/octet-stream`。
 *
 * 嗅探只判「是不是 UTF-8 文本 / 图片 / PDF」，判不出的（压缩包、可执行文件、视频）
 * 仍然拒收：后端 `decodeAttachments` 也只接受这三类，放进来只会换来一条更难懂的
 * 报错。
 *
 * **报错要说「支持什么」，不是「拒绝了什么」**（照 dsh 的文案）：「不支持的文件类型：
 * a.zip」只告诉用户失败了，用户还得自己猜哪些能传。选择器已经不设 `accept`，用户随时
 * 会选中不收的文件，这条文案就是唯一的解释。
 */
export async function readAttachment(file: File, locale: Locale = "zh"): Promise<PendingAttachment> {
  if (file.size === 0) throw new Error(tr(locale, `${file.name} 是空文件`, `${file.name} is empty`));
  let kind = classifyAttachment(file.name, file.type);
  let mediaType = kind ? mediaTypeOf(file, kind) : "";
  if (!kind) {
    const sniffed = sniffAttachmentType(await readHead(file));
    if (!sniffed) {
      throw new Error(
        tr(
          locale,
          `不支持的文件类型：${file.name}（只支持图片、PDF 与文本文件）`,
          `Unsupported file type: ${file.name} (images, PDFs, and text files only)`,
        ),
      );
    }
    kind = sniffed.kind;
    mediaType = sniffed.mediaType;
  }
  const limit = attachmentLimit(kind);
  if (file.size > limit) {
    throw new Error(tr(locale, `${file.name} 超过 ${formatBytes(limit)}`, `${file.name} exceeds ${formatBytes(limit)}`));
  }
  const data = await readBase64(file, locale);
  return {
    id: newID(),
    name: file.name,
    mediaType,
    data,
    size: file.size,
    kind,
  };
}

/**
 * 用后端读回来的字节构造附件（飞牛目录里挑中的图片/PDF）。
 *
 * 校验规则与本地文件一致：类型不认识或超过单文件上限就抛错，别把 8MB 的 PDF
 * 塞进 WS 帧。
 */
export function attachmentFromBase64(
  input: { name: string; media_type: string; size: number; data: string },
  locale: Locale = "zh",
): PendingAttachment {
  const kind = classifyAttachment(input.name, input.media_type);
  if (!kind) throw new Error(tr(locale, `不支持的文件类型：${input.name}`, `Unsupported file type: ${input.name}`));
  const limit = attachmentLimit(kind);
  if (input.size > limit) {
    throw new Error(tr(locale, `${input.name} 超过 ${formatBytes(limit)}`, `${input.name} exceeds ${formatBytes(limit)}`));
  }
  return {
    id: newID(),
    name: input.name,
    mediaType: input.media_type,
    data: input.data,
    size: input.size,
    kind,
  };
}

/**
 * 从剪贴板事件里取出文件（桌面截图直接 Ctrl+V）。
 *
 * 优先用 `items` 的 `getAsFile()`：Safari 与部分 Linux 桌面环境里 `files` 是空的，
 * 只有 items 里带图。返回空数组表示「这是一次普通文本粘贴」，调用方不要拦截默认行为。
 */
export function clipboardFiles(data: DataTransfer | null | undefined): File[] {
  if (!data) return [];
  const fromItems: File[] = [];
  for (const item of Array.from(data.items ?? [])) {
    if (item.kind !== "file") continue;
    const file = item.getAsFile();
    if (file) fromItems.push(file);
  }
  if (fromItems.length > 0) return fromItems;
  return Array.from(data.files ?? []);
}

/** 图片 MIME → 扩展名（与 `mediaTypeOf` 的白名单同一组）。 */
function extForType(mediaType: string): string {
  switch (mediaType.toLowerCase()) {
    case "image/jpeg":
      return "jpg";
    case "image/gif":
      return "gif";
    case "image/webp":
      return "webp";
    default:
      return "png";
  }
}

/**
 * 给剪贴板里的文件补一个名字。
 *
 * 截图工具只给字节、`File.name` 常常是空串；不补的话附件芯片是一块空白，
 * 发出去后模型看到的附件名也只是后端的 `attachment` 兜底。
 */
export function withPastedName(file: File, at: Date = new Date()): File {
  if (file.name.trim() !== "") return file;
  const pad = (n: number) => String(n).padStart(2, "0");
  const stamp =
    `${at.getFullYear()}${pad(at.getMonth() + 1)}${pad(at.getDate())}` +
    `-${pad(at.getHours())}${pad(at.getMinutes())}${pad(at.getSeconds())}`;
  return new File([file], `clipboard-${stamp}.${extForType(file.type)}`, { type: file.type });
}

/** 本地气泡要显示的内容：正文 + 正文里的附件名 + 气泡里的图片。 */
export interface UserBubblePayload {
  text: string;
  images: UserImage[];
}

/**
 * 把「随消息发出的附件」拆成用户气泡的两部分。
 *
 * 图片进气泡本体（可点开预览），PDF / 文本文件仍写成「附件：名字」的正文——
 * 与 `normalize` 回放转录时的口径必须一致，否则重开对话会换一副样子。
 */
export function userBubblePayload(
  text: string,
  attachments: WireAttachment[],
  attachmentLabel: string,
): UserBubblePayload {
  const isImage = (a: WireAttachment) => a.media_type.toLowerCase().startsWith("image/");
  const images = attachments
    .filter(isImage)
    .map((a) => ({ name: a.name, mediaType: a.media_type.toLowerCase(), data: a.data }));
  const display = [
    text.trim(),
    ...attachments.filter((a) => !isImage(a)).map((a) => `${attachmentLabel}${a.name}`),
  ]
    .filter(Boolean)
    .join("\n");
  return { text: display, images };
}

/** base64 字节的 data URL：输入框缩略图、气泡里的图片与放大预览共用同一份拼法。 */
export function imageDataUrl(mediaType: string, data: string): string {
  return `data:${mediaType};base64,${data}`;
}

/** 附件字节的 data URL。 */
export function attachmentDataUrl(a: PendingAttachment): string {
  return imageDataUrl(a.mediaType, a.data);
}

export function toWireAttachment(a: PendingAttachment): WireAttachment {
  return { name: a.name, media_type: a.mediaType, data: a.data };
}
