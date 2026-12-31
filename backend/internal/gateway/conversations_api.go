package gateway

import (
	"ccweb/backend/internal/agent/manager"
	"ccweb/backend/internal/agent/session"
	"ccweb/backend/internal/conversation"
	"ccweb/backend/internal/history"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// conversationEntry 是侧栏对话列表的一行：history（转录） + 应用元数据 + 实时会话。
type conversationEntry struct {
	ID        string                       `json:"id"`
	Cwd       string                       `json:"cwd"`
	Worktree  *conversation.WorktreeRecord `json:"worktree,omitempty"`
	Title     string                       `json:"title"`
	CreatedAt time.Time                    `json:"created_at"`
	// LastActive 是最后一次**打开**这条对话的时间。
	//
	// 它**不该拿来渲染那一行、也不该拿来排序**：打开一条历史对话只是看一眼，
	// 对话内容一个字都没变，按它排序会让每点开一条就把它顶到最前、时间显示成
	// 「刚刚」，再也看不出这条对话真正结束在什么时候。
	LastActive time.Time `json:"last_active"`
	// LastMessageAt 是**用户自己说的最后一句话**的时间：侧栏那一行显示、
	// 并且据此排序的时间（与 `CreatedAt` 取 max，见 `conversationListTime`）。
	//
	// 两个来源取较大者：应用元数据记的用户消息时间（`Record.LastMessageAt`，发消息
	// 那一刻就更新，不必等转录落盘）、转录里最后一条用户消息（`history.Session.
	// LastUserMessageAt`，老对话没有元数据字段时兜底）。
	//
	// **它不含模型输出、也不含打开时间**：助手正文、思考、工具回包、子代理、CLI
	// 注入的提醒都不推进它。对齐 DSH 的 `sessionListMetadata.lastPromptAt`——那里
	// 也只在 `user/message && source.kind === 'user'` 时推进，否则一轮跑 10 分钟
	// 的对话每吐一个工具就重新排一次序。
	//
	// 零值表示「这条对话里还没有人说过话」（新建的空对话 / 只有助手行的老转录），
	// 排序时用 `CreatedAt` 兜底。**不要回落到 `LastActive`**。
	LastMessageAt time.Time `json:"last_message_at,omitzero"`
	// FileModTime 是这条对话**转录文件的 mtime**：保留期倒计时的起点。
	//
	// claude 的清理 sweep 按文件 mtime 判定（不看内容里的 timestamp），所以只有它
	// 能算「还剩几天过期」。三个时间轴都替代不了它：
	//   - `CreatedAt` 是创建时刻，与「最后一次写盘」不是一回事；
	//   - `LastMessageAt` 只认用户说的话，助手行追加会 touch 文件却不动它；
	//   - `LastActive` 是打开时间，我们打开对话**不写转录**（不续命）。
	//
	// 没有转录的条目（空对话 / 转录已被清理掉的空壳）这里是零值 → 前端不显示倒计时。
	FileModTime time.Time `json:"file_mod_time,omitzero"`
	Messages    int       `json:"messages"`
	Archived    bool      `json:"archived"`
	// Pinned 只是侧栏排序偏好：前端把置顶的排在同组最前，后端不替它排序。
	Pinned bool `json:"pinned"`
	// ForkedFrom 是这条对话分叉自哪一条（原对话 id）；空表示不是分叉。
	//
	// 转录里查不到这层关系（CLI 复制出来的 jsonl 与普通转录同构），所以必须由
	// `conversations.json` 带出来。前端只用它做展示，不去解析原对话还在不在。
	ForkedFrom string `json:"forked_from,omitempty"`
	// Bot 是这条对话的**来源聊天**：从哪个 IM 机器人 / 聊天投递出来（空 = 不是）。
	//
	// **现算，不存 `conversations.json`**：`bots.json` 的绑定已经记着「哪条聊天用
	// 哪条对话」，反查一次即可，而两处都存就得在「机器人改名 / 删机器人 / 换绑
	// 工作区 / `/clear` 换 id」四条写路径上同步清，漏一条就是一个对不上的标记。
	//
	// 反查得到的是**现在**的绑定：机器人被删之后这条历史对话就不再标了——那正是
	// 「这个来源还成不成立」的正确答案（照 `conversation.Record` 里 `ForkedFrom` 的
	// 同一条尺子：标记是给界面看的，不承担「这条对话是什么」的永久身份）。
	Bot string `json:"bot,omitempty"`
	// Schedule 是**此刻有自动化任务往这条对话投递**（空 = 没有）。
	//
	// 与 `Bot` 独立、可同时有：一条 `new-reuse` 任务的对话同时绑在某个群里，那一轮
	// 既是任务投递、答复也会推回聊天（见 `DeliverScheduledTask` 的 `botSince`）。
	//
	// 两种来源都算，**只看 `Target` 会漏掉一整类对话**（见 `scheduleOrigins`）：
	// `conversation` / `new-reuse` 钉在一条固定对话上看 `Target`；`new-each` 每次
	// 新建、`Target` 永远是空的，只能靠 `Deliveries` 认出来。
	Schedule string `json:"schedule,omitempty"`
	Live     bool   `json:"live"`
	State    string `json:"state,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
	// Mode 是这条对话的会话模式（standard / minimal）。以 conversations.json 里记的为准：
	// 那才是用户的选择，进程被回收之后重开要按它起来。
	Mode string `json:"mode,omitempty"`
	// PermissionMode 是这条对话的权限档位（default / acceptEdits / plan / dontAsk /
	// bypassPermissions，以及本项目新增的 workspaceEdit / readOnly）。
	//
	// 列表要带上它：前端「当前选中哪一档」以**这条对话自己的**记录为准，不是以
	// 设置里的全局默认为准——两者本来就可以不同（默认只决定新建时用哪一档）。
	PermissionMode string `json:"permission_mode,omitempty"`
	// Pending 是这条对话**此刻有多少条审批/提问在等用户决定**（只对存活会话有意义）。
	//
	// 会话通道上的 `permission` 事件只发给订阅了这条对话的连接，而「另一条对话卡在
	// 审批上」恰恰要告诉没打开它的标签页（定时任务新建的、别的设备上的）。所以列表
	// 带上这个数：前端刷新列表时就能把「哪几条在等」对齐一次，不必为此重扫转录。
	// 实时变化由系统通道的 `session.attention` 补，见 BroadcastSessionAttention。
	Pending int `json:"pending,omitempty"`
	// Agents / Jobs 是这条对话**此刻还在跑的后台活**（子代理 / 后台命令与 MCP 调用）。
	//
	// **侧栏那一行的转圈要用它，不能只看 `state`**：主任务把活交给后台子代理之后
	// CLI 会把主会话标回 `ready`，`state` 于是一路都是 ready——界面上写着「空闲」，
	// 而子代理还在干活（用户报的「主对话已停止，子代理还在跑，左边的转圈没出现」）。
	// `live` 也回答不了：子代理跑在主会话的**同一个进程**里。
	//
	// 口径与 `session.ArchiveBlockers` 的两档完全一致（`local_agent` 是子代理，
	// 其余是后台活，`ambient` 不算），前端 `conversationStatus` 与
	// `localArchiveBlockers` 读的也是同一个判断。
	//
	// 实时变化由 `session.agents` → 系统通道的 `conversation.agents` 单行推送补，
	// 见 BroadcastConversationAgents。
	Agents int `json:"agents,omitempty"`
	Jobs   int `json:"jobs,omitempty"`
	// Usage 是 host 结算并落盘的用量投影（上下文 / 会话累计 / 缓存 / decode），
	// 重开对话时用来还原底部统计；与 session_stats 合成后下发。
	Usage json.RawMessage `json:"usage,omitempty"`
	// SessionStats 是 host 侧累积的整会话 decode 统计（对齐 DSH 的 sessionStats）。
	// 与 Usage 分开存：Usage 是结算后的完整投影（整体覆盖），这份是按请求增量累加
	// 的 decode 原料；下发时由 usageJSONOfRecord 合成一份。
	SessionStats *conversation.SessionStats `json:"session_stats,omitempty"`
	// SupersededBy 非空表示这条是「被 `/clear` 取代的旧历史」（指向清空后的新 id）。
	//
	// 只有带 `include_superseded=1` 的请求（历史记录页）才会拿到这些条目：它们
	// 不进侧栏，但**必须能在历史记录里找到并点回去**——用户的 `/clear` 常常是误触，
	// 而旧转录完完整整躺在磁盘上，藏起来等于告诉他「对话没了」。
	// 打开一次就恢复：`Store.Touch` 会清掉那个标记（见 handleCreateSession）。
	SupersededBy string `json:"superseded_by,omitempty"`
}

// handleListConversations 合并 claude 转录、应用元数据和当前存活会话。
//
// 这是左侧栏的唯一数据源：即使后端重启、所有进程都没了，转录与元数据仍然
// 能列出历史对话；live/state 只是附加信息。
func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	byID := make(map[string]*conversationEntry)
	deleted := make(map[string]bool)
	// superseded 是「被 /clear 取代的旧历史」：记录还在，但**侧栏不列**——旧转录
	// 仍在磁盘上，不挡的话会与清空后的那条并列出现。
	//
	// 历史记录页要能看见它们（`include_superseded=1`）：用户的 `/clear` 常常是误触，
	// 那份转录完完整整躺在磁盘上，藏起来等于告诉他「对话没了」。同一个接口的两种
	// 视图，不是第二个接口——两边要用同一套转录摘要、归档状态与 pending 合并逻辑。
	includeSuperseded := false
	if raw := r.URL.Query().Get("include_superseded"); raw != "" {
		includeSuperseded, _ = strconv.ParseBool(raw)
	}
	superseded := make(map[string]bool)
	// withTranscript 记住哪些 id 是 claude 真的写过转录的（第 1 步扫出来的）。
	withTranscript := make(map[string]bool)
	ensure := func(id string) *conversationEntry {
		if e, ok := byID[id]; ok {
			return e
		}
		e := &conversationEntry{ID: id}
		byID[id] = e
		return e
	}

	// 1) claude 转录：标题、消息数、创建时间、最后一句用户消息时间。
	if hist, err := history.List(s.d.HistoryDir); err == nil {
		for _, h := range hist {
			e := ensure(h.ID)
			e.Cwd = h.Cwd
			e.Title = h.Title
			e.Messages = h.Messages
			// 创建时间取转录第一行，**不是** `h.UpdatedAt`：后者是整份 jsonl 的
			// 最后活动时间，拿它当创建时间会让「创建」永远等于「最后活动」，
			// 前端 `max(created_at, last_message_at)` 那个公式直接退化成一个值。
			e.CreatedAt = h.CreatedAt
			// 侧栏那一行的时间只认用户自己说的话（`h.LastUserMessageAt`）：
			// 助手正文、工具回包、子代理都不推进它。老对话（元数据里还没这个字段）
			// 靠它兜底。**不写 last_active**——那不是打开时间。
			e.LastMessageAt = h.LastUserMessageAt
			// 保留期倒计时的起点：转录文件的 mtime（见 `FileModTime` 的注释）。
			e.FileModTime = h.FileModTime
			withTranscript[h.ID] = true
		}
	}

	// 2) 应用元数据：自定义标题、归档/删除、最近打开时间、模型信息。
	if s.d.Conversations != nil {
		for _, rec := range s.d.Conversations.List() {
			e := ensure(rec.ID)
			if e.Cwd == "" {
				e.Cwd = rec.Cwd
			}
			if rec.Worktree != nil {
				e.Worktree = rec.Worktree
			}
			if rec.Title != "" {
				e.Title = rec.Title
			}
			// 创建时间**取较早的那个非零值**，不是较晚的。
			//
			// 转录里的 `CreatedAt` 是真实创建时刻；元数据里的 `rec.CreatedAt`
			// 在「收养一条老转录」时是**收养那一刻**（`Ensure` 只在字段为空时
			// 写 `time.Now()`），比真实创建晚得多。取较晚的话，一条 1 月的对话
			// 被 11 月收养后会带着 11 月的创建时间参与排序，比它真实的最后一句
			// 用户消息还新——它就被顶到最前面，而内容一个字都没变。
			if e.CreatedAt.IsZero() || (!rec.CreatedAt.IsZero() && rec.CreatedAt.Before(e.CreatedAt)) {
				e.CreatedAt = rec.CreatedAt
			}
			if rec.LastActive.After(e.LastActive) {
				e.LastActive = rec.LastActive
			}
			// 用户消息时间以元数据为准（发消息那一刻就写过，比转录落盘更早、
			// 也不受转录截断影响）。两个来源取较大者。
			if rec.LastMessageAt.After(e.LastMessageAt) {
				e.LastMessageAt = rec.LastMessageAt
			}
			e.Archived = rec.Archived
			e.Pinned = rec.Pinned
			e.ForkedFrom = rec.ForkedFrom
			e.Provider = rec.Provider
			e.Model = rec.Model
			e.Effort = rec.Effort
			e.Mode = rec.Mode
			e.PermissionMode = rec.PermissionMode
			// 用量投影与 session_stats 合成一份下发：前端只消费这一份，不再自己拼。
			e.Usage = s.usageJSONOfRecord(rec.ID, rec.Usage, rec.SessionStats)
			if rec.SessionStats != nil {
				stats := *rec.SessionStats
				e.SessionStats = &stats
			}
			if rec.Deleted {
				deleted[rec.ID] = true
				delete(byID, rec.ID)
			}
			// 被 `/clear` 取代的旧历史：记录留着（`include_superseded=1` 时历史记录
			// 里能翻到），但不再出现在侧栏。不留这一步的话，旧转录仍在磁盘上、
			// 标题也还在，第 1 步扫转录会把「清空前」那条重新列出来，侧栏同时出现两条。
			if rec.SupersededBy != "" {
				superseded[rec.ID] = true
				if includeSuperseded {
					e.SupersededBy = rec.SupersededBy
					// 这里**不再补 `LastMessageAt`**：墓碑记录只存最小信息
					// （见 `conversation.Rekey`），它带着原始 `created_at`，
					// 而排序/显示走 `conversationListTime` 的
					// `max(created_at, last_message_at)`——补一份等于把同一个值
					// 写两遍，还让「这条对话没人说过话」这件事看不出来。
				} else {
					delete(byID, rec.ID)
				}
			}
		}
	}

	// 3) 当前存活会话：空对话（还没有转录）也要出现在列表里。
	for _, info := range s.d.Manager.List() {
		if deleted[info.ID] || superseded[info.ID] {
			continue
		}
		e := ensure(info.ID)
		if e.Cwd == "" {
			e.Cwd = info.Cwd
		}
		e.Live = true
		e.State = info.State
		if info.Provider != "" {
			e.Provider = info.Provider
		}
		if info.Model != "" {
			e.Model = info.Model
		}
		if info.Effort != "" {
			e.Effort = info.Effort
		}
		// 只有元数据里还没有模式时才用进程上的那份：老对话（加入模式之前建的）没有
		// `mode` 字段，此时进程报的 standard 就是事实；而已经有记录的那条，用户的选择
		// 才是权威，别被「这一次恰好用标准模式重开了」盖掉。
		if e.Mode == "" {
			e.Mode = info.Mode
		}
		// 权限档位同理：记录是用户的选择，进程报的是「这一次按哪一档起的」。
		// 记录为空（老对话）时才回落——否则一次重开就会把用户选的档位盖掉。
		if e.PermissionMode == "" {
			e.PermissionMode = info.PermissionMode
		}
		if info.LastActive.After(e.LastActive) {
			e.LastActive = info.LastActive
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = info.CreatedAt
		}
		// 挂起等用户决定的审批/提问条数。只查存活会话的挂起表，代价是 O(存活数)，
		// 与上面这一圈同一次加锁（`PendingPermissions` 拷一份切片）。
		if sess, ok := s.d.Manager.Get(info.ID); ok {
			e.Pending = len(sess.PendingPermissions())
			// 还在跑的后台活：侧栏那一行判「要不要转圈」用它（见 Agents 的注释）。
			counts := sess.ActivityCounts()
			e.Agents, e.Jobs = counts.Agents, counts.Jobs
		}
	}

	out := make([]conversationEntry, 0, len(byID))
	for _, e := range byID {
		// 4) 不展示「幽灵条目」：既没有转录、也没有标题、还没有活进程的空对话，
		// 又没有任何用户状态（置顶/归档都算用户动过它）。
		// 这类条目是历史上 resume 时 touch 出来的（空对话没有 jsonl），永远
		// --resume 不起来——留在侧栏里就是点一次报一次「No conversation found」。
		// 只是不展示：记录本身还在，真写了转录或改了名就会自己回来。
		//
		// `SupersededBy` 非空的额外放行：墓碑记录只存最小信息（见 `Rekey`），
		// 它的转录可能已被手工清掉，但它就是这条视图存在的理由。
		//
		// **`Archived` 与它属于同一条判断的两面，别把它当成「用户动过所以放行」**：
		// 归档只写在 `conversations.json` 里，它**不会**让一条没有转录的对话重新
		// 变得可以 --resume。以前这里把 `Archived` 与 `Pinned` 并列放行，结果是
		// 「取消归档」把一条幽灵条目放回侧栏、显示成「新对话」，点进去才报错
		// （claude 的保留期清理掉转录之后，这类条目会成批出现：实测一次清理留下
		// 247 条「无标题 + 已归档」的记录）。`Pinned` 不同——置顶是「我要它排在最前」，
		// 摆一条点不开的项违背的正是这个意图。
		if !e.Live && !withTranscript[e.ID] && e.Messages == 0 &&
			strings.TrimSpace(e.Title) == "" && !e.Pinned && e.SupersededBy == "" {
			continue
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = e.LastActive
		}
		if e.LastActive.IsZero() {
			e.LastActive = e.CreatedAt
		}
		// **不再把 `LastMessageAt` 回落到 `LastActive`**：一条从来没说过话的对话
		// （新建的空对话）就该按创建时间排（`conversationListTime` 会补上），
		// 回落到打开时间等于把「点开看一眼」又算回排序里，正是这次要拆掉的东西。
		out = append(out, *e)
	}
	// 5) 来源标记：这条对话是从哪个 IM 聊天投递出来的、现在有没有自动化任务往它里面
	// 投。两者都是**现算**的（见 `conversationEntry.Bot` / `Schedule` 的注释），
	// 不在 `conversations.json` 里存第二份。
	//
	// 口径一起盖到全部条目上（包括 `include_superseded` 的历史页视图）：历史里那份
	// 「被 /clear 清空前」的转录同样是从那个群 / 那条任务来的，标出来才对得上用户
	// 记忆里的「这条是我在群里问的」。
	s.markConversationOrigins(out)
	// 列表按「最后一次对话活动」排，**不是按打开时间**：点开一条旧对话不该把它
	// 顶到最前（它就是 `LastMessageAt` 存在的理由）。
	sort.Slice(out, func(i, j int) bool {
		a, b := conversationListTime(&out[i]), conversationListTime(&out[j])
		if !a.Equal(b) {
			return a.After(b)
		}
		return out[i].ID < out[j].ID
	})
	writeJSON(w, map[string]any{"conversations": out})
}

// conversationListTime 是列表排序用的那一列时间：`max(created_at, last_message_at)`。
//
// 与前端 `lib/conversations.conversationTime` 是同一个公式（对齐 DSH 的
// `updatedAt = max(header.createdAt, sessionListMetadata.lastPromptAt)`）。
// 两个分量都**不含打开时间、也不含模型输出**：
//   - `CreatedAt`：转录第一行 / 元数据 / 进程启动三者取到的最早创建时刻，
//     保证「一条还没说过话的新对话」排在最前，而不是退到 1970 年；
//   - `LastMessageAt`：用户自己说的最后一句话（`history.userRowText` 口径）。
func conversationListTime(e *conversationEntry) time.Time {
	if e.LastMessageAt.After(e.CreatedAt) {
		return e.LastMessageAt
	}
	return e.CreatedAt
}

// maxTitleRunes 是对话标题的长度上限（按字符算，不是字节）。
const maxTitleRunes = 120

// normalizeTitle 折叠空白并校验长度；超长由调用方转成 400。
//
// 重命名（PATCH）与分叉（fork）共用：分叉的标题是前端拼的「原名（1）」（规则在
// `frontend/src/lib/forkTitle.ts`），不校验的话它就成了一条绕过 120 字上限的后门。
func normalizeTitle(raw string) (string, error) {
	title := strings.Join(strings.Fields(raw), " ")
	if len([]rune(title)) > maxTitleRunes {
		return "", fmt.Errorf("标题过长（最多 %d 字）", maxTitleRunes)
	}
	return title, nil
}

type patchConversationReq struct {
	ID       string  `json:"id"`
	Title    *string `json:"title,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
	Pinned   *bool   `json:"pinned,omitempty"`
	Touch    bool    `json:"touch,omitempty"`
	// Extend 给这条对话**续保留期**：把转录文件的 mtime 推到现在。
	//
	// **判据是 mtime，不是内容时间戳**：claude 的清理 sweep 按文件 mtime 判定
	// （实测 2.1.346，见坑库 persistence-replay 4.4.2），所以续期的唯一正确做法就是
	// `os.Chtimes`。**不要往转录里写东西**——那会造出一条假消息，而且打开对话本来就
	// 不该往用户的转录里写任何东西。
	//
	// **是个开关，不是天数**：效果是「倒计时按当前保留期从头再走一遍」（180 天就再
	// 有 180 天），不是「在原有基础上加 N 天」。做成 `bool` 而不是 `extend_days`
	// 正是为了不让调用方以为能传天数——传了也不参与计算，那种字段是谎话。
	Extend bool `json:"extend,omitempty"`
	// Force 允许「归档一条还有活在跑的对话」时直接结束进程。不带它时后端回 409 +
	// 一份 activity 清单，由前端弹确认框；用户确认之后带着它重发（见 ArchiveBlockers）。
	Force bool `json:"force,omitempty"`
	// PermissionMode 改这条对话的权限档位（nil = 不改）。
	//
	// 存在的理由：**没有存活进程时**前端只能写局部状态，而档位是下一次拉起进程的
	// 启动参数（沙箱配置由它推导）。只写 `settings.permission_mode`（那是"新建时
	// 用哪一档"的全局默认）等于把这一页的选择改成全局，且这条对话的记录仍是旧档位。
	PermissionMode *string `json:"permission_mode,omitempty"`
	// Provider / Model / Effort 改**这条对话**用的模型（三者一起写）。
	//
	// 模型是进程启动参数：全局 Selected 只决定新建会话用哪个模型，在一条已有对话里
	// 换模型必须落到它自己的记录上，否则下次重开会退回全局默认——而全局默认可能
	// 已经被用户在别处换过了。Effort 的空串是「默认档」，是有效值。
	Provider *string `json:"provider,omitempty"`
	Model    *string `json:"model,omitempty"`
	Effort   *string `json:"effort,omitempty"`
}

// handlePatchConversation 处理重命名 / 归档 / 打开时刷新最近活跃。
func (s *Server) handlePatchConversation(w http.ResponseWriter, r *http.Request) {
	if s.d.Conversations == nil {
		writeErr(w, "对话存储未启用", http.StatusServiceUnavailable)
		return
	}
	var req patchConversationReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" {
		writeErr(w, "missing id", http.StatusBadRequest)
		return
	}
	rec, ok := s.ensureConversation(req.ID)
	if !ok {
		writeErr(w, "对话不存在", http.StatusNotFound)
		return
	}
	// 归档一条还有活在跑的对话 = 杀进程、这一轮作废且不会自动继续。没带 force 时
	// 先挡下来回 409 + 活动清单，让前端把「会打断什么」摆给用户确认（对齐 DSH 的
	// `workspace/session-active`）。**先于任何写盘**：注定要被拦的请求不该留下
	// 半截修改（标题改了、归档没成）。
	if req.Archived != nil && *req.Archived && !req.Force {
		if blockers := s.archiveBlockers(req.ID); len(blockers) > 0 {
			writeArchiveBlocked(w, req.ID, blockers)
			return
		}
	}
	// 标题、权限档位、模型选择的校验都放在写盘之前：写盘不回滚，任何一处失败都
	// 不该留下「标题改了、权限没改」这样的半截修改。
	title := ""
	if req.Title != nil {
		var err error
		if title, err = normalizeTitle(*req.Title); err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	// 权限档位同样先校验：认不出的值落盘之后，下一次拉起进程要么被静默折成
	// default（用户以为自己选了「仅查看」），要么让会话起不来。
	if req.PermissionMode != nil {
		mode := strings.TrimSpace(*req.PermissionMode)
		if !manager.IsValidPermissionMode(mode) {
			writeErr(w, "未知的权限档位: "+mode, http.StatusBadRequest)
			return
		}
	}
	// 模型选择：provider 与 model 必须同时给（只给一个等于把记录写成半截），
	// provider 必须是设置里还存在的；effort 只能是该模型声明的档位或空串。
	// 全部挡在写盘之前——注定失败的请求不该留下「模型换了、档位没换」的半截记录。
	modelChanged := req.Provider != nil || req.Model != nil
	var selProvider, selModel, selEffort string
	if modelChanged {
		if req.Provider == nil || req.Model == nil {
			writeErr(w, "provider 与 model 必须一起提供", http.StatusBadRequest)
			return
		}
		selProvider = strings.TrimSpace(*req.Provider)
		selModel = strings.TrimSpace(*req.Model)
		if selProvider == "" || selModel == "" {
			writeErr(w, "provider 与 model 不能为空", http.StatusBadRequest)
			return
		}
		// Effort 没给按「默认」处理：模型都换了，沿用旧模型的档位没有意义。
		// 显式给空串同样是「默认」。
		if req.Effort != nil {
			selEffort = strings.TrimSpace(*req.Effort)
		}
		// 没有设置存储（单测装配）时无从校验提供商与档位，只要求字段齐全。
		if s.d.Settings != nil {
			cur := s.d.Settings.Get()
			p, ok := cur.Provider(selProvider)
			if !ok {
				writeErr(w, "未知的提供商: "+selProvider, http.StatusBadRequest)
				return
			}
			if selEffort != "" && !slices.Contains(p.ModelMeta[selModel].ReasoningEfforts, selEffort) {
				writeErr(w, "模型没有这个推理档位: "+selEffort, http.StatusBadRequest)
				return
			}
		}
	}
	if req.Title != nil {
		if err := s.d.Conversations.Rename(req.ID, title); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	// 权限档位：也不影响列表那一行的样子，**不推** conversations.changed
	// ——每次切换对话都会改它，为它让所有连接重扫一遍全部转录不划算。
	if req.PermissionMode != nil {
		if err := s.d.Conversations.SetPermissionMode(req.ID, strings.TrimSpace(*req.PermissionMode)); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	// 模型选择：改的是这条对话自己的记录。**要推** conversations.changed（见下面
	// listVisible 那段）：别的设备打开同一条时要显示它自己那份。
	if modelChanged {
		if err := s.d.Conversations.SetModel(req.ID, selProvider, selModel, selEffort); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if req.Archived != nil {
		if err := s.d.Conversations.SetArchived(req.ID, *req.Archived); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
		// 归档等价于「从当前视图收起」：顺手结束进程，避免它在后台继续占内存。
		// 对话拥有的终端同样一起结束，与进程生命周期保持一致。
		if *req.Archived {
			s.dropQueueForSession(req.ID)
			_ = s.d.Manager.Close(req.ID)
			s.terminals.CloseConversation(req.ID)
			s.cleanupWorktreeOnArchive(req.ID, rec)
		}
	}
	// 置顶：纯列表偏好，不结束进程、不动归档状态。
	if req.Pinned != nil {
		if err := s.d.Conversations.SetPinned(req.ID, *req.Pinned); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if req.Touch {
		if err := s.d.Conversations.Touch(req.ID, rec.Cwd); err != nil {
			writeErr(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	// 续期：把转录文件的 mtime 推到现在，保留期倒计时就从头再走一遍。
	//
	// **改 mtime 而不是追加一行**：claude 的 sweep 只看 mtime（见坑库 4.4.2），
	// 往转录里写内容会造出假消息——打开一次对话不该在用户的历史里留下任何东西。
	//
	// 没有转录的条目（空对话 / 转录已被清理掉的空壳）回 404：它们没有可续期的文件，
	// 报成功就是在撒谎（界面上那条倒计时也不会变）。
	if req.Extend {
		if err := history.ExtendTranscript(s.d.HistoryDir, req.ID, time.Now()); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, history.ErrTranscriptNotFound) {
				status = http.StatusNotFound
			}
			writeErr(w, err.Error(), status)
			return
		}
	}
	// 标题 / 置顶 / 归档都会改变别人侧栏里那一行的样子（甚至它属于哪个分组），
	// 别的设备要跟着刷新一次。
	//
	// **touch 不推**：它只改 last_active（每次切换对话都会发生），不改列表里那一行的内容，
	// 而每次推送都让所有连接重扫一遍全部转录。排序偏差由各自的本地刷新兜着。
	// 用量投影的变更走系统通道的单行 `conversation.usage`，同样不推整份列表。
	//
	// **模型选择要推**：它是逐对话的，别的设备打开同一条时要显示它自己那份；
	// 不推的话那边输入框会停在旧模型，直到下一次自己刷新列表。换模型是低频的用户
	// 动作，这一次重扫的代价可以接受。
	//
	// **续期要推**：倒计时（从 mtime 算）变了，别的设备上那一行的「还剩 N 天」也是错的。
	listVisible := req.Title != nil || req.Archived != nil || req.Pinned != nil || modelChanged ||
		req.Extend
	writeJSON(w, map[string]any{"ok": true})
	if listVisible {
		s.BroadcastConversationsChanged()
	}
}

// archiveBlockers 返回归档这条对话会打断的工作；空表示可以静默归档。
//
// 判定全部落在会话对象上（它才知道这一轮、审批与后台任务），网关不另存一份状态。
// 会话已经不在跑（空闲回收 / 从来没起过）时自然为空。
func (s *Server) archiveBlockers(id string) []session.ArchiveBlocker {
	if s.d.Manager == nil {
		return nil
	}
	sess, ok := s.d.Manager.Get(id)
	if !ok || sess == nil {
		return nil
	}
	return sess.ArchiveBlockers()
}

// writeArchiveBlocked 回 409 + 活动清单。
//
// 形状照抄 DSH 的 `workspace/session-active`：`error` 给人话，`code` 给前端做分支，
// `activity` 逐条说明会打断什么。前端据 `code` 认出「这是要确认不是真失败」——
// 按通用错误处理会把它报成一条红字，而其实只差一个确认。
func writeArchiveBlocked(w http.ResponseWriter, id string, blockers []session.ArchiveBlocker) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":    "这条对话还有正在进行的工作，归档会先停掉它们",
		"code":     "conversation/active",
		"id":       id,
		"activity": blockers,
	})
}

// ensureConversation 把历史转录或存活会话收养进应用元数据。
func (s *Server) ensureConversation(id string) (conversation.Record, bool) {
	if s.d.Conversations == nil {
		return conversation.Record{}, false
	}
	if rec, ok := s.d.Conversations.Get(id); ok {
		return rec, true
	}
	if hist, err := history.List(s.d.HistoryDir); err == nil {
		for _, h := range hist {
			if h.ID != id {
				continue
			}
			rec := conversation.Record{
				ID:    id,
				Cwd:   h.Cwd,
				Title: h.Title,
				// 收养一条历史转录：**创建时间取转录第一行**（不是最后一行——
				// 那会让一条老对话带着「今天」的创建时间参与排序）。
				// `LastMessageAt` 取用户自己说的最后一句话；一条只有助手行 /
				// 注入行的转录这里是零值，由列表那边用 `CreatedAt` 兜底。
				// `LastActive`（打开时间）取转录的最后活动：刚被收养的对话就是
				// 用户此刻在看的这条，它当然是最新被打开的。
				CreatedAt:     h.CreatedAt,
				LastActive:    h.UpdatedAt,
				LastMessageAt: h.LastUserMessageAt,
			}
			if err := s.d.Conversations.Ensure(rec); err != nil {
				return conversation.Record{}, false
			}
			return rec, true
		}
	}
	for _, info := range s.d.Manager.List() {
		if info.ID != id {
			continue
		}
		rec := conversation.Record{
			ID:         id,
			Cwd:        info.Cwd,
			CreatedAt:  info.CreatedAt,
			LastActive: info.LastActive,
			Provider:   info.Provider,
			Model:      info.Model,
			Effort:     info.Effort,
		}
		if err := s.d.Conversations.Ensure(rec); err != nil {
			return conversation.Record{}, false
		}
		return rec, true
	}
	return conversation.Record{}, false
}

// touchConversation 记一次「打开」：创建元数据（如果还没有）并刷新打开时间。
//
// **不推进列表时间**（`LastMessageAt`）：打开一条历史对话不该把它顶到最前、
// 也不该把时间显示成「刚刚」。用户真说了话由 `noteConversationMessage` 推进。
//
// 返回值报告「这次调用新建了元数据」，也就是这条对话第一次进入列表：调用方据此
// 决定要不要通知其它设备（见 ws.go 的 prompt 分支）。已有记录的对话每次发消息
// 都只改时间——为它广播等于让每个连接的每个回合都去重扫一遍全部转录。
func (s *Server) touchConversation(info manager.Info) (created bool) {
	if s.d.Conversations == nil || info.ID == "" {
		return false
	}
	_, existed := s.d.Conversations.Get(info.ID)
	if err := s.d.Conversations.Touch(info.ID, info.Cwd); err != nil {
		return false
	}
	_ = s.d.Conversations.UpdateMetaMode(info.ID, info.Provider, info.Model, info.Effort, info.Mode)
	s.worktreeMu.Lock()
	wt := s.pendingWorktrees[info.ID]
	delete(s.pendingWorktrees, info.ID)
	s.worktreeMu.Unlock()
	if wt != nil {
		_ = s.d.Conversations.SetWorktree(info.ID, wt)
	}
	return !existed
}

// noteConversationMessage 记一次「用户发了消息」：推进侧栏显示与排序用的时间。
//
// 对齐 DSH 的 `api-session/activity`（只在 `user/message` 且来源是用户时发射）：
// 侧栏行上的「刚刚 / 5 分钟前」必须指**最后一句用户消息**，否则打开一条半年前的
// 对话、翻完就关，它在列表里永远显示成「刚刚」。
//
// 记录不存在时**什么都不做**（`NoteMessage` 回 `ErrNotFound`，这里吞掉）：空对话
// 还没落元数据，凭一条消息造记录会留下 `--resume` 不起来的幽灵条目（见 AGENTS 4.4）。
// 调用方（prompt 分支）已经先走过 `touchConversation`，正常路径上记录一定在。
//
// 推进成功后推一条单行 `conversation.activity`：别的设备 / IM 机器人 / 定时任务
// 往已有对话里发消息时，侧栏那一行要立刻按新时间重排（折叠在「展开其余 N 个会话」
// 里的那条也该当场跳到顶部），不能等本轮结束的整份列表刷新。
func (s *Server) noteConversationMessage(id string, at time.Time) {
	if s.d.Conversations == nil || id == "" {
		return
	}
	if err := s.d.Conversations.NoteMessage(id, at); err != nil {
		return
	}
	// 推记录里的值而不是入参：`NoteMessage` 只前进不后退，入参偏旧时推出去会把
	// 别的设备那一行往回拨。
	if rec, ok := s.d.Conversations.Get(id); ok && !rec.LastMessageAt.IsZero() {
		s.BroadcastConversationActivity(id, rec.LastMessageAt)
	}
}

// conversationInfo 从 manager 的列表里取一个会话（touch 用）。
func (s *Server) conversationInfo(id string) (manager.Info, bool) {
	for _, info := range s.d.Manager.List() {
		if info.ID == id {
			return info, true
		}
	}
	return manager.Info{}, false
}

// conversationMode 回答「这条对话该用什么模式重开」。
//
// 以 conversations.json 里记的那份为准（那是用户在新对话页的选择），没有记录
// （老对话、元数据还没落盘的空对话）才回落到进程报的 `fallback`。
// 所有「按同一个 id 重新拉起进程」的路径都要走它，否则一次重启就把模式换掉了。
func (s *Server) conversationMode(id, fallback string) string {
	if s.d.Conversations != nil && id != "" {
		if rec, ok := s.d.Conversations.Get(id); ok && rec.Mode != "" {
			return manager.NormalizeMode(rec.Mode)
		}
	}
	return manager.NormalizeMode(fallback)
}

// conversationPermissionMode 回答「这条对话该用什么权限档位重开」。
//
// 与 conversationMode 同一条规则：以 conversations.json 里记的那份为准，没有记录
// （老对话、还没落元数据的空对话）才用 fallback。
//
// **每一条「按同一个 id 重新拉起进程」的路径都要走它**：沙箱配置（denyWrite /
// allowUnsandboxed）是进程启动参数，按哪个档位起决定了「仅查看」到底写不写得动。
// 漏一处，那条路径就会把用户选的档位悄悄换回全局默认，而界面上什么都没变。
func (s *Server) conversationPermissionMode(id, fallback string) string {
	if s.d.Conversations != nil && id != "" {
		if rec, ok := s.d.Conversations.Get(id); ok && rec.PermissionMode != "" {
			return rec.PermissionMode
		}
	}
	return fallback
}

// conversationModelRef 回答「这条对话该按哪一套模型设置重开」。
//
// 与 conversationMode / conversationPermissionMode 同一条规则：以
// conversations.json 里记的那份为准；没有记录（老对话、还没落元数据的空对话）
// 才用 fallback（通常是进程自己报的那份）。
//
// **不要读 settings.selected**：那是「新建对话用哪个模型」的默认值。按它重开已有
// 对话，用户在 A 里换一次模型就会把列表里每一条的模型一起换掉（踩过）。
func (s *Server) conversationModelRef(id string, fallback manager.ModelRef) manager.ModelRef {
	if s.d.Conversations != nil && id != "" {
		if rec, ok := s.d.Conversations.Get(id); ok && rec.Model != "" {
			return manager.ModelRef{Provider: rec.Provider, Model: rec.Model, Effort: rec.Effort, Set: true}
		}
	}
	return fallback
}
