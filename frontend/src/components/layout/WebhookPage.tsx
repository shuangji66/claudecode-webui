// 「Webhook」页（侧栏功能区一整页视图）：配置列表 + 添加/编辑弹窗 + 投递记录 + 本机测试收件箱。
//
// 事件只做基础会话生命周期（见 lib/webhookEvents）；没有 Profile / 工作区过滤，
// 订阅的是全局事件。测试接收器是后端进程内的虚拟地址 ccweb://inbox，不新开端口。
import { useEffect, useState } from "react";
import { useLocale, useT } from "../../lib/i18n";
import { validateWebhookDraft, webhookDraftErrorText, webhookEventLabel } from "../../lib/webhookEvents";
import { useAppStore } from "../../store/useAppStore";
import { useWebhooksStore } from "../../store/useWebhooksStore";
import type { WebhookDelivery, WebhookInfo, WebhookInboxItem } from "../../transport/types";
import { Button } from "../common/Button";
import { Dialog } from "../common/Dialog";
import { askConfirm } from "../common/SystemDialogs";
import { IconAlert, IconPlus, IconRefresh, IconTrash } from "../common/Icons";
import { FEATURE_PAGE_MAX_W, PageShell } from "./FeaturePage";
import { SETTINGS_PANE_FLEX } from "./settings/SettingsSurface";
import {
  EMPTY_WEBHOOK_DRAFT,
  WebhookForm,
  draftOfWebhook,
  inputOfWebhookDraft,
  type WebhookDraft,
} from "./WebhookForm";

type WebhookTab = "webhooks" | "deliveries" | "inbox";

interface Editing {
  id: string | null;
  draft: WebhookDraft;
  secretSet: boolean;
}

export function formatWebhookTime(iso: string | undefined, locale: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  try {
    return d.toLocaleString(locale === "en" ? "en-US" : "zh-CN", { hour12: false });
  } catch {
    return iso;
  }
}

function statusLabel(w: WebhookInfo, t: (zh: string, en?: string) => string): string {
  if (!w.enabled) return t("已停用", "Disabled");
  switch (w.status?.state) {
    case "ok":
      return t("正常", "OK");
    case "failing":
      return t("失败", "Failing");
    default:
      return t("空闲", "Idle");
  }
}

function statusTone(w: WebhookInfo): string {
  if (!w.enabled) return "bg-panel-strong text-muted";
  switch (w.status?.state) {
    case "ok":
      return "bg-emerald-50 text-emerald-700 dark:bg-emerald-950/30 dark:text-emerald-300";
    case "failing":
      return "bg-amber-50 text-warn dark:bg-amber-950/30";
    default:
      return "bg-panel-strong text-muted";
  }
}

export function WebhookPage({ onClose, onOpenSidebar }: { onClose: () => void; onOpenSidebar?: () => void }) {
  const t = useT();
  const locale = useLocale();
  const showToast = useAppStore((s) => s.showToast);
  const data = useWebhooksStore((s) => s.data);
  const deliveries = useWebhooksStore((s) => s.deliveries);
  const inbox = useWebhooksStore((s) => s.inbox);
  const error = useWebhooksStore((s) => s.error);
  const busy = useWebhooksStore((s) => s.busy);
  const load = useWebhooksStore((s) => s.load);
  const refresh = useWebhooksStore((s) => s.refresh);
  const loadDeliveries = useWebhooksStore((s) => s.loadDeliveries);
  const loadInbox = useWebhooksStore((s) => s.loadInbox);
  const clearInbox = useWebhooksStore((s) => s.clearInbox);
  const remove = useWebhooksStore((s) => s.remove);
  const sendTest = useWebhooksStore((s) => s.sendTest);
  const setError = useWebhooksStore((s) => s.setError);

  const [tab, setTab] = useState<WebhookTab>("webhooks");
  const [editing, setEditing] = useState<Editing | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  useEffect(() => {
    void load();
  }, [load]);

  // 状态与 pending 数是后端实时算的：页面开着时每 5 秒拉一次（与 BOT 页同一条做法）。
  // 走 refresh 而不是 load——load 成功会清空 error，轮询会把刚冒出来的操作错误吞掉。
  useEffect(() => {
    const timer = window.setInterval(() => void refresh(), 5000);
    return () => window.clearInterval(timer);
  }, [refresh]);

  useEffect(() => {
    if (tab === "deliveries") void loadDeliveries();
    if (tab === "inbox") void loadInbox();
  }, [tab, loadDeliveries, loadInbox]);

  const openNew = (testReceiver: boolean) => {
    setError(null);
    setFormError(null);
    setEditing({
      id: null,
      secretSet: false,
      draft: testReceiver
        ? {
            ...EMPTY_WEBHOOK_DRAFT,
            name: t("本机测试接收器", "Local test receiver"),
            url: data.test_inbox_url || "ccweb://inbox",
          }
        : { ...EMPTY_WEBHOOK_DRAFT },
    });
  };

  const openEdit = (w: WebhookInfo) => {
    setError(null);
    setFormError(null);
    setEditing({ id: w.id, draft: draftOfWebhook(w), secretSet: w.secret_set });
  };

  const closeDialog = () => {
    setEditing(null);
    setFormError(null);
  };

  const submit = async () => {
    if (!editing) return;
    const invalid = validateWebhookDraft(editing.draft);
    if (invalid) {
      setFormError(webhookDraftErrorText(invalid, t));
      return;
    }
    const input = inputOfWebhookDraft(editing.draft);
    const ok = editing.id
      ? await useWebhooksStore.getState().update(editing.id, input)
      : await useWebhooksStore.getState().create(input);
    if (ok) {
      closeDialog();
      return;
    }
    setFormError(useWebhooksStore.getState().error || t("保存失败", "Save failed"));
  };

  const askRemove = async (w: WebhookInfo) => {
    const confirmed = await askConfirm({
      title: t("删除 Webhook", "Delete webhook"),
      message: t(
        `会停止「${w.name}」的事件推送，并清空它还没投出去的事件；已落盘的投递记录会保留。`,
        `This stops event delivery for "${w.name}" and clears its pending events; recorded delivery history is kept.`,
      ),
      confirmText: t("删除", "Delete"),
      danger: true,
    });
    if (confirmed) await remove(w.id);
  };

  const onTest = async (w: WebhookInfo) => {
    const ok = await sendTest(w.id);
    if (ok) showToast(t("已加入投递队列", "Queued for delivery"));
  };

  const onClearInbox = async () => {
    const ok = await clearInbox();
    if (ok) showToast(t("已清空测试收件箱", "Test inbox cleared"));
  };

  return (
    <PageShell
      title={t("Webhook", "Webhook")}
      onClose={onClose}
      onOpenSidebar={onOpenSidebar}
      actions={
        <>
          <Button variant="secondary" size="sm" onClick={() => openNew(true)} disabled={busy}>
            {t("使用本机测试接收器", "Use local test receiver")}
          </Button>
          <Button variant="primary" size="sm" icon={<IconPlus size={14} />} onClick={() => openNew(false)} disabled={busy}>
            {t("添加 Webhook", "Add webhook")}
          </Button>
        </>
      }
      bodyClassName={`${SETTINGS_PANE_FLEX} dsh-scroll overflow-y-auto pr-4 md:pr-8`}
    >
      <div className={`mx-auto w-full ${FEATURE_PAGE_MAX_W}`}>
        <div role="tablist" aria-label={t("Webhook", "Webhook")} className="flex items-end gap-5 border-b border-line">
          {(
            [
              ["webhooks", t("Webhooks", "Webhooks"), data.webhooks.length],
              ["deliveries", t("投递记录", "Deliveries"), deliveries.length],
              ["inbox", t("本机测试收件箱", "Test inbox"), inbox.length],
            ] as const
          ).map(([key, label, count]) => {
            const active = tab === key;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={`relative -mb-px shrink-0 border-b-2 pb-2 pt-1.5 text-[13px] transition ${
                  active ? "border-ink font-medium text-ink" : "border-transparent text-muted hover:text-ink"
                }`}
              >
                {label}
                {count > 0 && <span className="ml-1.5 text-[11px] font-normal text-faint">{count}</span>}
              </button>
            );
          })}
        </div>

        <div className="pt-4">
          {error && (
            <div className="mb-4 flex items-start gap-1.5 rounded-lg border border-rose-200 bg-rose-50 px-2.5 py-1.5 text-[11px] text-danger dark:border-rose-900/60 dark:bg-rose-950/30">
              <IconAlert size={12} className="mt-0.5 shrink-0" />
              <span className="min-w-0 break-words">{error}</span>
            </div>
          )}

          {tab === "webhooks" && (
            <>
              <p className="mb-3 text-[11.5px] leading-relaxed text-muted">
                {t(
                  "把会话生命周期事件发送到外部系统，不阻塞聊天执行。不同 Webhook 并行投递，同一 Webhook 按事件顺序投递；待投递队列与投递记录落盘，重启后继续。",
                  "Sends session lifecycle events to external systems without blocking chat execution. Different webhooks deliver in parallel; each webhook keeps event order. Pending deliveries and history are persisted across restarts.",
                )}
              </p>
              {data.webhooks.length === 0 ? (
                <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-[12px] text-muted">
                  {t("还没有 Webhook。点击「添加 Webhook」开始订阅事件。", "No webhooks yet. Click “Add webhook” to start subscribing.")}
                </div>
              ) : (
                <ul className="space-y-2">
                  {data.webhooks.map((w) => {
                    const st = w.status;
                    return (
                      <li key={w.id} data-webhook={w.id} className="rounded-xl border border-line bg-panel px-3 py-2.5">
                        <div className="flex items-start gap-2">
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="truncate text-[13px] font-medium text-ink">{w.name}</span>
                              <span className={`rounded-full px-2 py-0.5 text-[10.5px] ${statusTone(w)}`}>
                                {statusLabel(w, t)}
                              </span>
                              {w.url === "ccweb://inbox" && (
                                <span className="rounded-full bg-panel-strong px-2 py-0.5 text-[10.5px] text-muted">
                                  {t("本机测试接收器", "Local test receiver")}
                                </span>
                              )}
                            </div>
                            <div className="mt-0.5 truncate text-[11px] text-muted" title={w.url}>
                              {w.url}
                            </div>
                            <div className="mt-1.5 flex flex-wrap gap-1">
                              {w.events.map((id) => (
                                <span key={id} className="rounded-full bg-panel-strong px-2 py-0.5 text-[10.5px] text-ink-2" title={id}>
                                  {webhookEventLabel(id, locale === "zh")}
                                </span>
                              ))}
                            </div>
                            <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[10.5px] text-muted">
                              <span>
                                {t("待投递", "Pending")} {st?.pending ?? 0}
                              </span>
                              <span>
                                {t("成功", "Delivered")} {st?.delivered ?? 0}
                              </span>
                              <span>
                                {t("失败", "Failed")} {st?.failed ?? 0}
                              </span>
                              {(st?.dropped ?? 0) > 0 && (
                                <span className="text-warn">
                                  {t("丢弃", "Dropped")} {st?.dropped}
                                </span>
                              )}
                              <span>
                                {t("重试", "Retries")} {w.retries}
                              </span>
                              {w.secret_set && <span>{t("已配置签名", "Signed")}</span>}
                              {st?.last_error && (
                                <span className="min-w-0 truncate text-danger" title={st.last_error}>
                                  {st.last_error}
                                </span>
                              )}
                            </div>
                          </div>
                          <div className="flex shrink-0 items-center gap-1">
                            <Button
                              variant="secondary"
                              size="sm"
                              disabled={busy || !w.enabled}
                              onClick={() => void onTest(w)}
                            >
                              {t("测试", "Test")}
                            </Button>
                            <Button variant="secondary" size="sm" disabled={busy} onClick={() => openEdit(w)}>
                              {t("编辑", "Edit")}
                            </Button>
                            <Button
                              variant="ghost"
                              size="sm"
                              icon={<IconTrash size={13} />}
                              disabled={busy}
                              onClick={() => void askRemove(w)}
                              aria-label={t(`删除 ${w.name}`, `Delete ${w.name}`)}
                            />
                          </div>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              )}
            </>
          )}

          {tab === "deliveries" && (
            <>
              <div className="mb-3 flex items-center justify-between gap-2">
                <p className="text-[11.5px] leading-relaxed text-muted">
                  {t("最近 50 条投递结果，落盘在数据目录（重启后仍在）。", "Latest 50 delivery results, persisted in the data directory across restarts.")}
                </p>
                <Button variant="secondary" size="sm" icon={<IconRefresh size={13} />} onClick={() => void loadDeliveries()}>
                  {t("刷新", "Refresh")}
                </Button>
              </div>
              {deliveries.length === 0 ? (
                <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-[12px] text-muted">
                  {t("还没有投递记录。", "No deliveries yet.")}
                </div>
              ) : (
                <ul className="space-y-1.5">
                  {deliveries.map((d) => (
                    <DeliveryRow key={d.id} d={d} locale={locale} t={t} />
                  ))}
                </ul>
              )}
            </>
          )}

          {tab === "inbox" && (
            <>
              <div className="mb-3 flex items-center justify-between gap-2">
                <p className="text-[11.5px] leading-relaxed text-muted">
                  {t(
                    `内置测试接收器最近收到的 ${inbox.length} 条事件。记录落盘在数据目录，重启后仍在。`,
                    `The built-in test receiver has captured ${inbox.length} events. They are persisted in the data directory across restarts.`,
                  )}
                </p>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button variant="secondary" size="sm" icon={<IconRefresh size={13} />} onClick={() => void loadInbox()}>
                    {t("刷新", "Refresh")}
                  </Button>
                  <Button variant="secondary" size="sm" onClick={() => void onClearInbox()} disabled={inbox.length === 0}>
                    {t("清空", "Clear")}
                  </Button>
                </div>
              </div>
              {inbox.length === 0 ? (
                <div className="rounded-xl border border-dashed border-line-strong px-4 py-8 text-center text-[12px] text-muted">
                  {t(
                    "还没有收到事件。添加一个地址为 ccweb://inbox 的 Webhook，或点「使用本机测试接收器」快速创建。",
                    "No events captured yet. Add a webhook with URL ccweb://inbox, or click “Use local test receiver” to create one quickly.",
                  )}
                </div>
              ) : (
                <ul className="space-y-2">
                  {inbox.map((item) => (
                    <InboxRow key={item.id} item={item} locale={locale} />
                  ))}
                </ul>
              )}
            </>
          )}
        </div>
      </div>

      <Dialog
        open={editing !== null}
        onClose={closeDialog}
        title={editing?.id ? t("编辑 Webhook", "Edit webhook") : t("添加 Webhook", "Add webhook")}
        label={editing?.id ? t("编辑 Webhook", "Edit webhook") : t("添加 Webhook", "Add webhook")}
        size="md"
        // Dialog 的 body 默认没有 padding，不给的话输入框会贴到面板边沿。
        bodyClassName="px-4 py-3.5"
        footer={
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={closeDialog}>
              {t("取消", "Cancel")}
            </Button>
            <Button variant="primary" size="sm" onClick={() => void submit()} disabled={busy}>
              {t("保存", "Save")}
            </Button>
          </div>
        }
      >
        {editing && (
          <WebhookForm
            draft={editing.draft}
            onChange={(draft) => setEditing({ ...editing, draft })}
            editing={editing.id !== null}
            editingSecretSet={editing.secretSet}
            error={formError ?? undefined}
          />
        )}
      </Dialog>
    </PageShell>
  );
}

function DeliveryRow({
  d,
  locale,
  t,
}: {
  d: WebhookDelivery;
  locale: string;
  t: (zh: string, en?: string) => string;
}) {
  const ok = d.status === "delivered";
  return (
    <li data-delivery={d.id} className="rounded-xl border border-line bg-panel px-3 py-2">
      <div className="flex flex-wrap items-center gap-2">
        <span className={`rounded-full px-2 py-0.5 text-[10.5px] ${ok ? "bg-emerald-50 text-emerald-700 dark:bg-emerald-950/30 dark:text-emerald-300" : "bg-amber-50 text-warn dark:bg-amber-950/30"}`}>
          {ok ? t("成功", "Delivered") : t("失败", "Failed")}
        </span>
        <span className="text-[12px] font-medium text-ink">{webhookEventLabel(d.event_type, locale === "zh")}</span>
        <span className="text-[11px] text-muted">{d.webhook_name || d.webhook_id}</span>
        <span className="ml-auto text-[10.5px] text-faint">{formatWebhookTime(d.at, locale)}</span>
      </div>
      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[10.5px] text-muted">
        <span className="font-mono">{d.event_id}</span>
        <span>
          {t("尝试", "Attempts")} {d.attempts}
        </span>
        {d.http_status ? <span>HTTP {d.http_status}</span> : null}
        {typeof d.duration_ms === "number" && d.duration_ms > 0 && <span>{d.duration_ms}ms</span>}
        {d.error && (
          <span className="min-w-0 break-words text-danger" title={d.error}>
            {d.error}
          </span>
        )}
      </div>
    </li>
  );
}

function InboxRow({ item, locale }: { item: WebhookInboxItem; locale: string }) {
  let pretty = "";
  try {
    pretty = JSON.stringify(item.payload, null, 2);
  } catch {
    pretty = String(item.payload);
  }
  return (
    <li data-inbox={item.id} className="rounded-xl border border-line bg-panel px-3 py-2">
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-[12px] font-medium text-ink">{webhookEventLabel(item.event_type, locale === "zh")}</span>
        <span className="font-mono text-[10.5px] text-muted">{item.event_type}</span>
        <span className="ml-auto text-[10.5px] text-faint">{formatWebhookTime(item.received_at, locale)}</span>
      </div>
      <pre className="dsh-scroll mt-1.5 max-h-64 overflow-auto rounded-lg bg-canvas p-2 text-[10.5px] leading-relaxed text-ink-2">
        {pretty}
      </pre>
    </li>
  );
}
