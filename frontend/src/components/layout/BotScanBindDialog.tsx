import { useEffect, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { useBotsStore, scanBindIntervalMs } from "../../store/useBotsStore";
import { qrSvg } from "../../lib/qr";
import type { BotInfo } from "../../transport/types";
import { Button } from "../common/Button";
import { scanKindOf, scanBindHint } from "./BotShared";

/**
 * 扫码绑定 / 登录：取二维码 → 轮询扫码状态 → 完成时后端把凭据写回机器人。
 *
 * 四个平台共用这一份 UI，差别只在协议：
 *   - **微信**（iLink）：长轮询（服务端 hold 35 秒），状态 wait / scaned / confirmed。
 *   - **QQ**（q.qq.com bind-task）：立即回，2 秒间隔轮询，status 1/2/3。
 *   - **钉钉**（oapi.dingtalk.com 设备流）：立即回，2 秒间隔轮询，status WAITING/SUCCESS。
 *   - **飞书**（accounts.feishu.cn RFC 8628）：立即回，5 秒间隔轮询（slow_down 会加长）。
 *
 * 微信那条是长轮询，所以**前一次回来之后再打下一次**；其余按间隔等一等再打。
 * 间隔由后端在响应里给（`interval` 秒），`scanBindIntervalMs` 负责折算。
 * 绑定成功就直接关闭弹窗（卡片上会立刻变成「已连接」）；失败留在弹窗里显示原因。
 * 关闭弹窗 / 组件卸载时用 cancelled 标志收尾。
 */
export function ScanBindDialog({ bot, onDone }: { bot: BotInfo; onDone: () => void }) {
  const t = useT();
  const kind = scanKindOf(bot.platform);
  const [sessionID, setSessionID] = useState("");
  const [qrcodeURL, setQrcodeURL] = useState("");
  const [message, setMessage] = useState(t("正在获取二维码…", "Fetching QR code…"));
  const [error, setError] = useState("");
  // reload 每次 +1 就重新发起一次扫码会话（「刷新二维码」按钮）。
  const [reload, setReload] = useState(0);
  // onDone 是父组件每次渲染都新建的箭头函数：放进 ref，别让它进 effect 依赖
  // （父组件每 5 秒轮询一次列表就重渲染，会把正在跑的轮询循环打断重启）。
  const onDoneRef = useRef(onDone);
  useEffect(() => {
    onDoneRef.current = onDone;
  }, [onDone]);

  useEffect(() => {
    if (!kind) return;
    let cancelled = false;
    (async () => {
      const res = await useBotsStore.getState().scanBindStart(kind, bot.id);
      if (cancelled) return;
      if (!res) {
        setError(t("获取二维码失败", "Failed to fetch the QR code"));
        return;
      }
      setSessionID(res.session_id);
      setQrcodeURL(res.qrcode_url);
      setMessage(
        kind === "weixin"
          ? t("请用手机微信扫描二维码", "Scan the QR code with WeChat")
          : kind === "qq"
            ? t("请用手机 QQ 扫描二维码", "Scan the QR code with QQ")
            : kind === "dingtalk"
              ? t("请用手机钉钉扫描二维码", "Scan the QR code with DingTalk")
              : t("请用飞书 / Lark 扫描二维码", "Scan the QR code with Feishu / Lark"),
      );
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [bot.id, kind, reload]);

  // 轮询：微信是长轮询（回来就接着打），其余按后端给的间隔等。
  useEffect(() => {
    if (!sessionID || !kind) return;
    let cancelled = false;
    (async () => {
      let intervalSec = 0;
      while (!cancelled) {
        const st = await useBotsStore.getState().scanBindPoll(kind, sessionID, bot.id);
        if (cancelled) return;
        if (!st) {
          setError(t("轮询扫码状态失败", "Failed to poll the scan status"));
          return;
        }
        if (st.interval && st.interval > 0) intervalSec = st.interval;
        if (st.qrcode_url) setQrcodeURL(st.qrcode_url);
        if (st.message) setMessage(st.message);
        if (st.connected) {
          // 绑定成功就直接关掉弹窗（卡片上立刻变「已连接」），不用再点「完成」。
          onDoneRef.current();
          return;
        }
        if (st.done) {
          setError(st.message || t("二维码已失效，请重新发起", "QR code expired, please start again"));
          return;
        }
        const wait = scanBindIntervalMs(kind, intervalSec);
        if (wait > 0) {
          await new Promise((r) => setTimeout(r, wait));
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [sessionID, bot.id, t, kind]);

  // 重新要一张二维码（过期了 / 想换一张）：清掉旧会话再触发一次 start。
  const refresh = () => {
    setError("");
    setSessionID("");
    setQrcodeURL("");
    setMessage(t("正在获取二维码…", "Fetching QR code…"));
    setReload((n) => n + 1);
  };

  return (
    <div className="space-y-3">
      {error ? (
        <div className="space-y-2">
          <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-[11px] leading-relaxed text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
            {error}
          </div>
          <div className="flex justify-end">
            <Button variant="secondary" size="sm" onClick={refresh}>
              {t("重新获取", "Get a new code")}
            </Button>
          </div>
        </div>
      ) : (
        <>
          <div className="flex items-center justify-center rounded-lg border border-line bg-white p-3">
            {qrcodeURL ? (
              <div
                className="h-48 w-48 [&>svg]:h-full [&>svg]:w-full"
                // 只喂 qrSvg 的输出（几何图形，坐标由 qrcode-generator 计算）。
                dangerouslySetInnerHTML={{ __html: qrSvg(qrcodeURL) }}
              />
            ) : (
              <div className="flex h-48 w-48 items-center justify-center text-[11px] text-muted">
                {t("正在生成二维码…", "Generating QR code…")}
              </div>
            )}
          </div>
          <p className="text-center text-[11px] leading-relaxed text-muted">{message}</p>
          <p className="text-center text-[10.5px] leading-relaxed text-faint">{scanBindHint(bot.platform, t)}</p>
          <div className="flex justify-center pt-0.5">
            <Button variant="secondary" size="sm" onClick={refresh}>
              {t("刷新二维码", "Refresh QR code")}
            </Button>
          </div>
        </>
      )}
    </div>
  );
}
