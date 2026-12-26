import { useCallback, useEffect, useRef, useState } from "react";
import { useT } from "../../lib/i18n";
import { useBotsStore } from "../../store/useBotsStore";
import { qrSvg } from "../../lib/qr";
import { Button } from "../common/Button";
import { Switch } from "../common/Switch";
import { askConfirm } from "../common/SystemDialogs";

/**
 * 飞书用户身份授权（智能体代发）：设备流扫码 → 轮询 → 把 token 留在后端。
 *
 * 开启后回答用授权用户的 user_access_token 发送，飞书按「智能体代发」在消息
 * 下方展示应用头像与名称。应用要在开放平台开通用户身份权限
 * （im:message / im:message.send_as_user / im:resource / offline_access），
 * 租户管理员还要把「应用代发消息」设为「随消息展示」——缺前者的症状是授权页
 * 报 20027，缺后者的症状是只有消息详情里看得到标识。
 */
export function LarkUserAuthDialog({ botID, onClose }: { botID: string; onClose: () => void }) {
  const t = useT();
  const bot = useBotsStore((s) => s.data.bots.find((b) => b.id === botID));
  const busy = useBotsStore((s) => s.busy);
  const authorized = !!bot?.lark_user?.authorized;
  const enabled = !!bot?.lark_user?.enabled;

  const [flowActive, setFlowActive] = useState(!authorized);
  const [starting, setStarting] = useState(false);
  const [sessionID, setSessionID] = useState("");
  const [qrURL, setQRURL] = useState("");
  const [userCode, setUserCode] = useState("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");
  const startReq = useRef(0);

  const beginAuth = useCallback(() => {
    const token = ++startReq.current;
    setFlowActive(true);
    setStarting(true);
    setError("");
    setSessionID("");
    setQRURL("");
    setUserCode("");
    setMessage(t("正在发起授权…", "Starting authorization…"));
    void (async () => {
      const res = await useBotsStore.getState().larkUserAuthStart(botID);
      if (startReq.current !== token) return;
      setStarting(false);
      if (!res) {
        setError(t("发起授权失败，请检查 App ID / App Secret", "Could not start authorization; check App ID / App Secret"));
        return;
      }
      setSessionID(res.session_id);
      setQRURL(res.qrcode_url);
      setUserCode(res.user_code ?? "");
      setMessage(t("请用飞书 / Lark 扫码或打开链接完成授权", "Scan or open the link with Feishu / Lark to authorize"));
    })();
  }, [botID, t]);

  useEffect(() => {
    if (!authorized) beginAuth();
    return () => {
      startReq.current++;
    };
    // 只在打开弹窗 / 换机器人时自动发起一次；授权状态变化不再重置二维码。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [botID]);

  useEffect(() => {
    if (!sessionID) return;
    let cancelled = false;
    void (async () => {
      let intervalSec = 5;
      while (!cancelled) {
        const st = await useBotsStore.getState().larkUserAuthPoll(botID, sessionID);
        if (cancelled) return;
        if (!st) {
          setError(t("轮询授权状态失败", "Failed to poll authorization status"));
          setSessionID("");
          return;
        }
        if (st.interval && st.interval > 0) intervalSec = st.interval;
        if (st.message) setMessage(st.message);
        if (st.authorized) {
          setFlowActive(false);
          setSessionID("");
          setQRURL("");
          setMessage(t("授权成功", "Authorized"));
          return;
        }
        if (st.done) {
          setError(st.message || t("授权已失效，请重新发起", "Authorization expired; please start again"));
          setSessionID("");
          return;
        }
        await new Promise((r) => setTimeout(r, intervalSec * 1000));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [sessionID, botID, t]);

  const toggle = async (next: boolean) => {
    setError("");
    const ok = await useBotsStore.getState().setLarkUserEnabled(botID, next);
    if (!ok) setError(t("切换失败", "Failed to update"));
  };

  const clearAuth = async () => {
    const confirmed = await askConfirm({
      title: t("取消用户身份授权", "Clear user identity authorization"),
      message: t(
        "会删掉已保存的用户令牌，回答改回机器人身份发送（不再显示智能体代发标识）。",
        "This deletes the saved user tokens and answers go back to bot identity (no agent attribution).",
      ),
      confirmText: t("取消授权", "Clear"),
      danger: true,
    });
    if (!confirmed) return;
    setError("");
    const ok = await useBotsStore.getState().clearLarkUserAuth(botID);
    if (ok) {
      setFlowActive(false);
      setSessionID("");
      setQRURL("");
    } else {
      setError(t("取消授权失败", "Failed to clear authorization"));
    }
  };

  const requirements = (
    <p className="text-[10.5px] leading-relaxed text-faint">
      {t(
        "开启后回答以你的飞书身份发出，消息下方显示应用头像与名称（智能体代发）。应用需在飞书开放平台开通用户身份权限 im:message、im:message.send_as_user、im:resource、offline_access 并发布版本；租户管理员还需在管理后台 → 产品设置 → 即时消息 → 消息权限管控 → 应用代发消息里选「随消息展示」。",
        "Answers are sent as your Feishu identity and Feishu shows the app avatar and name under the message. The app needs the user-identity permissions im:message, im:message.send_as_user, im:resource and offline_access and a published version; a tenant admin must also choose “Show with message” under Admin → Product Settings → Messenger → Message permission controls → App-sent messages.",
      )}
    </p>
  );

  if (flowActive) {
    return (
      <div className="space-y-3">
        {error ? (
          <div className="space-y-2">
            <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-[11px] leading-relaxed text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
              {error}
            </div>
            <div className="flex justify-end">
              <Button variant="secondary" size="sm" onClick={beginAuth}>
                {t("重新获取", "Get a new link")}
              </Button>
            </div>
          </div>
        ) : (
          <>
            <div className="flex items-center justify-center rounded-lg border border-line bg-white p-3">
              {qrURL ? (
                <div
                  className="h-44 w-44 [&>svg]:h-full [&>svg]:w-full"
                  dangerouslySetInnerHTML={{ __html: qrSvg(qrURL) }}
                />
              ) : (
                <div className="flex h-44 w-44 items-center justify-center text-[11px] text-muted">
                  {starting ? t("正在获取授权二维码…", "Fetching authorization QR code…") : "…"}
                </div>
              )}
            </div>
            <p className="text-center text-[11px] leading-relaxed text-muted">{message}</p>
            {userCode && (
              <p className="text-center font-mono text-[11px] text-ink-2" data-user-code={userCode}>
                {userCode}
              </p>
            )}
            <div className="flex justify-center pt-0.5">
              <Button variant="secondary" size="sm" onClick={beginAuth} disabled={starting}>
                {t("刷新二维码", "Refresh QR code")}
              </Button>
            </div>
          </>
        )}
        {requirements}
        <div className="flex justify-end">
          <Button variant="ghost" size="sm" onClick={onClose}>
            {t("关闭", "Close")}
          </Button>
        </div>
      </div>
    );
  }

  if (!authorized) {
    return (
      <div className="space-y-3">
        <p className="text-[11px] leading-relaxed text-muted">
          {bot?.lark_user?.needs_reauth
            ? t("授权已过期，需要重新授权。", "Authorization expired; authorize again.")
            : t("还没授权用户身份。授权后回答可以以你的身份发出，并在飞书显示智能体代发标识。", "No user identity yet. Authorize to send answers as yourself with the agent attribution in Feishu.")}
        </p>
        {requirements}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={onClose}>
            {t("关闭", "Close")}
          </Button>
          <Button variant="primary" size="sm" onClick={beginAuth} disabled={busy}>
            {t("开始授权", "Authorize")}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-3">
      <div className="rounded-lg border border-line bg-panel/50 px-3 py-2">
        <div className="text-[12px] text-ink">
          {t("已授权用户", "Authorized user")}：{bot?.lark_user?.name || t("已授权", "Authorized")}
        </div>
        <div className="mt-0.5 text-[10.5px] text-muted">
          {enabled
            ? t("智能体代发已开启：回答会以你的身份发出。", "Agent attribution is on: answers are sent as you.")
            : t("智能体代发已关闭：回答仍以机器人身份发出。", "Agent attribution is off: answers are sent as the bot.")}
        </div>
      </div>
      <div className="flex items-center justify-between rounded-lg border border-line px-3 py-2">
        <div className="min-w-0">
          <div className="text-[12px] text-ink">{t("以我的身份发送回答", "Send answers as me")}</div>
          <div className="text-[10.5px] text-muted">
            {t("关闭只停用代发，授权保留。", "Turning it off keeps the authorization.")}
          </div>
        </div>
        <Switch checked={enabled} onChange={(v) => void toggle(v)} label={t("以我的身份发送回答", "Send answers as me")} />
      </div>
      {error && (
        <div className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-[11px] leading-relaxed text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
          {error}
        </div>
      )}
      {requirements}
      <div className="flex justify-end gap-2">
        <Button variant="ghost" size="sm" onClick={onClose}>
          {t("关闭", "Close")}
        </Button>
        <Button variant="secondary" size="sm" onClick={clearAuth} disabled={busy}>
          {t("取消授权", "Clear authorization")}
        </Button>
        <Button
          variant="secondary"
          size="sm"
          onClick={() => {
            setError("");
            beginAuth();
          }}
          disabled={busy}
        >
          {t("重新授权", "Re-authorize")}
        </Button>
      </div>
    </div>
  );
}
