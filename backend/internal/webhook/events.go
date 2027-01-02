// Package webhook 把 ccweb 的会话生命周期事件推送到外部 HTTP 接收地址。
//
// 边界：
//   - 只做**出站**事件推送，不提供入站 webhook 触发器；
//   - 存储是独立文件（webhooks.json + webhooks-state.json），不塞进 settings.json：
//     里面有签名密钥，而且增删改是列表粒度，和全局设置「整份替换」的语义不同；
//   - 投递在独立的 worker goroutine 里做，Emit 只做内存入队：会话事件回调跑在
//     读循环上，HTTP 请求或磁盘 fsync 绝不能挡在那里；
//   - 本机测试接收器是进程内虚拟 sink（ccweb://inbox），不新开监听端口。
package webhook

import (
	"encoding/json"
	"unicode/utf8"
)

// 事件类型。基础版只订阅会话生命周期里最核心的六件事；工具 / 任务 / 群聊事件
// 等确认需要后再往 EventTypes 里加（前端 lib/webhookEvents.ts 同步加标签）。
const (
	EventUserMessageCreated = "user.message.created"
	EventRunStarted         = "run.started"
	EventRunCompleted       = "run.completed"
	EventRunFailed          = "run.failed"
	EventApprovalRequested  = "approval.requested"
	EventApprovalResolved   = "approval.resolved"
	// EventTest 只用于页面上的「测试发送」，不进入可订阅事件目录。
	EventTest = "webhook.test"
)

// EventTypes 是可订阅事件（顺序即接口返回与界面展示顺序）。
var EventTypes = []string{
	EventUserMessageCreated,
	EventRunStarted,
	EventRunCompleted,
	EventRunFailed,
	EventApprovalRequested,
	EventApprovalResolved,
}

func eventKnown(typ string) bool {
	for _, t := range EventTypes {
		if t == typ {
			return true
		}
	}
	return false
}

// 载荷截断上限。事件内容默认不发；用户显式打开隐私开关后也不能让一份巨大的
// 工具参数 / 模型回答把内存队列与落盘状态撑爆。
const (
	MaxUserTextBytes = 16 << 10
	MaxReplyBytes    = 32 << 10
	MaxInputBytes    = 16 << 10
	MaxAttachments   = 32
)

// Event 是一条待投递事件。
//
// Data 是始终发送的元数据；UserText / Content 是敏感内容，只有对应 Webhook 的
// 隐私开关打开时才由 PayloadFor 拼进请求体。三者分开存也让同一事件在持久化
// 队列里能按每条 Webhook 的开关重新裁剪（重启后不丢原始内容）。
type Event struct {
	ID             string         `json:"id"`
	Type           string         `json:"type"`
	CreatedAt      int64          `json:"created_at"` // unix 毫秒
	ConversationID string         `json:"conversation_id,omitempty"`
	Data           map[string]any `json:"data,omitempty"`
	// UserText 受 include_user_text 控制（用户消息正文）。
	UserText string `json:"user_text,omitempty"`
	// Content 受 include_content 控制（回答正文、工具入参、错误信息等）。
	Content map[string]any `json:"content,omitempty"`
}

// PayloadFor 按目标 Webhook 的隐私开关裁剪事件并拼出最终请求体。
func (e Event) PayloadFor(includeContent, includeUserText bool) map[string]any {
	body := map[string]any{
		"id":         e.ID,
		"type":       e.Type,
		"created_at": e.CreatedAt,
	}
	if e.ConversationID != "" {
		body["conversation_id"] = e.ConversationID
	}
	data := make(map[string]any, len(e.Data)+2)
	for k, v := range e.Data {
		data[k] = v
	}
	if includeUserText && e.UserText != "" {
		data["text"] = e.UserText
	}
	if includeContent {
		for k, v := range e.Content {
			data[k] = v
		}
	}
	if len(data) > 0 {
		body["data"] = data
	}
	return body
}

// PruneForWebhook 按目标 Webhook 的隐私开关裁掉敏感字段。
//
// 入队时就裁剪（每条 Webhook 有独立队列）：队列与 webhooks-state.json 只保留
// 这条 Webhook 被允许发送的内容——开关关闭时，用户原文 / 模型回复 / 工具入参
// 不会因为投递失败重试而多出一份落盘副本。
func (e Event) PruneForWebhook(includeContent, includeUserText bool) Event {
	out := e
	if !includeUserText {
		out.UserText = ""
	}
	if !includeContent {
		out.Content = nil
	}
	return out
}

// TruncateText 按字节上限截断字符串，并保证不切在 UTF-8 字符中间。
func TruncateText(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…（已截断）"
}

// TruncateJSON 截断过大的 JSON 入参。截断后保留合法 JSON（只记原长度），
// 接收方不会因为 payload 不是合法 JSON 而解析失败。
func TruncateJSON(raw json.RawMessage, maxBytes int) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	if maxBytes <= 0 || len(raw) <= maxBytes {
		return append(json.RawMessage(nil), raw...)
	}
	b, _ := json.Marshal(map[string]any{"truncated": true, "bytes": len(raw)})
	return b
}
