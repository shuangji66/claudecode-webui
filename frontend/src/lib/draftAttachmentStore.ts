// 草稿附件字节的服务端存取（`/api/attachments`）。
//
// 分工：清单在 localStorage（见 lib/draftAttachments.ts），字节在服务端。
// 本模块只做三件事——上传、按内容地址取回、释放引用——并且**所有失败都降级**：
// 附件存储不可用时草稿依然能用，只是刷新之后图会丢（退回改造前的行为），
// 绝不能因为「存不下来」就拦住用户粘贴或发送。

import { apiFetch, apiUrl, getToken } from "./runtime";
import type { PendingAttachment } from "./attachments";

/**
 * 上传一份附件的字节，返回内容地址；失败返回空串（调用方静默降级）。
 *
 * ## 为什么有进度时走 XHR 而不是 `apiFetch`
 *
 * 上传要给输入框里的附件芯片画**进度条**（对齐 dsh 的 `FileCard`）。`fetch` 没有
 * 上传进度事件（`ReadableStream` 请求体在浏览器里还不通用），只有 `XMLHttpRequest`
 * 的 `upload.onprogress` 能给。所以**只有传了 `onProgress` 才走 XHR**——不需要进度的
 * 调用方（测试、以后的批量导入）仍走 `apiFetch`，鉴权与错误处理只有一份。
 *
 * 两条路的对外语义必须完全一致：走 `apiUrl()`（运行期 base）、带
 * `Authorization: Bearer`（与 `apiFetch` 同一个头）、非 2xx 一律返回空串。
 * **改鉴权口径时两条都要改。**
 *
 * 分母用 `attachment.size` 而不是 `event.total`：`total` 在部分浏览器里是 0
 * （长度不可计算），而文件大小我们本来就知道。
 */
export function uploadDraftAttachment(
  key: string,
  attachment: PendingAttachment,
  onProgress?: (loaded: number, total: number) => void,
): Promise<string> {
  if (!key) return Promise.resolve("");
  // 没有进度回调、或环境里没有 XHR（SSR / 极简桩）：走原来那条 fetch 路。
  if (!onProgress || typeof XMLHttpRequest === "undefined") {
    return uploadViaFetch(key, attachment);
  }
  return new Promise((resolve) => {
    const total = attachment.size;
    const xhr = new XMLHttpRequest();
    xhr.open("POST", apiUrl("/api/attachments"));
    xhr.setRequestHeader("Content-Type", "application/json");
    const token = getToken();
    if (token) xhr.setRequestHeader("Authorization", `Bearer ${token}`);
    xhr.upload.onprogress = (e) => {
      onProgress(e.loaded, e.lengthComputable && e.total > 0 ? e.total : total);
    };
    xhr.onload = () => {
      if (xhr.status < 200 || xhr.status >= 300) {
        resolve("");
        return;
      }
      try {
        const body = JSON.parse(xhr.responseText) as { id?: unknown };
        resolve(typeof body?.id === "string" ? body.id : "");
      } catch {
        resolve("");
      }
    };
    xhr.onerror = () => resolve("");
    xhr.onabort = () => resolve("");
    xhr.send(
      JSON.stringify({
        key,
        name: attachment.name,
        media_type: attachment.mediaType,
        data: attachment.data,
      }),
    );
  });
}

/** 没有 XHR 时的退路：与 `uploadDraftAttachment` 同样的请求，只是没有进度。 */
async function uploadViaFetch(key: string, attachment: PendingAttachment): Promise<string> {
  try {
    const res = await apiFetch<{ id?: string }>("/api/attachments", {
      method: "POST",
      body: JSON.stringify({
        key,
        name: attachment.name,
        media_type: attachment.mediaType,
        data: attachment.data,
      }),
    });
    return typeof res?.id === "string" ? res.id : "";
  } catch {
    // 存储没启用（503）、配额满、断线：都只让「刷新后还在」这个便利功能失效。
    return "";
  }
}

/**
 * 按内容地址取回一份附件的完整内容。
 *
 * 返回的 `PendingAttachment` 与本地读文件得到的形状完全一样：这样恢复出来的附件
 * 能直接进 `files` state，发送路径（`toWireAttachment`）一个字都不用改。
 * 取不回来（过期被清、换了设备、存储没启用）时返回 null，调用方把它从清单里剔掉。
 */
export async function fetchDraftAttachment(
  ref: { id: string; name: string; mediaType: string; size: number },
): Promise<PendingAttachment | null> {
  try {
    const res = await apiFetch<{ data?: string }>(
      `/api/attachments?id=${encodeURIComponent(ref.id)}`,
    );
    const data = typeof res?.data === "string" ? res.data : "";
    if (!data) return null;
    return {
      id: ref.id,
      name: ref.name,
      mediaType: ref.mediaType,
      data,
      size: ref.size,
      // 类型判定只看媒体类型：字节已经从服务端回来了，不必再按扩展名猜一遍。
      kind: ref.mediaType.toLowerCase().startsWith("image/")
        ? "image"
        : ref.mediaType.toLowerCase() === "application/pdf"
          ? "pdf"
          : "text",
    };
  } catch {
    return null;
  }
}

/** 释放一份附件对某个草稿键的引用（没有别的草稿引用时后端会删掉字节）。 */
export async function releaseDraftAttachment(key: string, id: string): Promise<void> {
  if (!key || !id) return;
  try {
    await apiFetch("/api/attachments", {
      method: "DELETE",
      body: JSON.stringify({ key, id }),
    });
  } catch {
    // 释放失败只会让字节多留到 TTL 过期（后端有 Sweep 兜底），不值得打扰用户。
  }
}

/** 把草稿键从一个搬到另一个（新建会话时 `ws:<目录>` → 会话 id）。 */
export async function rebindDraftAttachments(from: string, to: string): Promise<void> {
  if (!from || !to || from === to) return;
  try {
    await apiFetch("/api/attachments/rebind", {
      method: "POST",
      body: JSON.stringify({ from, to }),
    });
  } catch {
    // 搬不过去的后果是「新会话里那张图取不回来」；旧键还在，但不会自动清理
    // （见 attachstore 的包注释），只能去「设置 → 附件」里删。
  }
}

/** 丢掉一个草稿键的全部附件引用（删对话时用）。 */
export async function dropDraftAttachmentsOnServer(key: string): Promise<void> {
  if (!key) return;
  try {
    await apiFetch(`/api/attachments/drop?key=${encodeURIComponent(key)}`, { method: "POST" });
  } catch {
    // 同上：删不掉引用只是让字节多躺到过期。
  }
}
