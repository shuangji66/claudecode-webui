// Package usagestat 统计 token 用量：把 claude 转录里的 `assistant.message.usage`
// 折成「按 UTC 小时 × 模型」的桶，供侧栏「用量」页按区间求和。
//
// # 为什么是「扫转录」而不是「记事件」
//
// 权威数据只有一份，就是 claude 自己落盘的 `<projects>/<proj>/<sid>.jsonl`。
// 实时流里的 `result.usage` 是**整轮累计**口径、且会漏帧（中断 / 进程收尾），
// 拿它记账等于把账本建在一条会丢消息的通道上。转录是幂等的：同一份文件重扫
// 两遍得到同一个数，进程重启、账本删掉都能从零重建。
//
// # 口径（与 lib/usage.ts、history/usage.go 严格一致）
//
//   - 只数 `assistant` 行；`user` / `attachment` / `api-request` / `cost-state` 都不算；
//   - 按 `message.id` 去重——CLI 把同一条消息按内容块写多行，每行都带整条 message
//     的 usage，usage 逐字相同；
//   - 输入侧 = input + cache_creation + cache_read（这就是「消耗」，不是上下文占用）；
//   - 模型取 `message.model`，**不是** `api-request.params.model`：后者带 `cn:` /
//     `global:` 这类路由前缀，而 assistant 行是模型自己报的名字。
//
// # 为什么不用 cost-state
//
// `cost-state.modelUsage` 是 CLI 自己的累计快照，看起来更权威，但实测（510 份转录）：
// 与「主转录 + 子代理」去重求和相比，输入侧 479/510 相等、31 份不等（最大差 2.6%），
// 输出侧只有 389/510 相等。它是滚动累计值而不是逐次记录，**差的那部分对不上账**；
// 且它没有时间戳（我用 `startTime+totalDuration` 反推出的时刻与转录时间戳差 2–3 小时），
// 无法按小时归属。所以这里只认逐条 usage。
//
// # 只统计「新轮次」
//
// 首次启用时把当时每份转录的**字节偏移**记为起点（`TrackingSince` + 每份文件的
// `Offset`）：老对话里已有的行一并跳过，之后追加的新行才计入。所以「启用前就存在
// 的对话」不计入，「老对话继续用出来的新回合」计入。
package usagestat

import "time"

// schemaVersion 是账本格式与统计口径的版本。口径变了就 +1，旧账本直接丢弃重建。
//
// 必须存在：口径（去重键、输入侧三项、模型字段）任何一处改了而账本留着，
// 界面上的数会一直是旧的，而且没有任何东西会纠正它。
const schemaVersion = 1

// maxLineBytes 是单行上限。实测最长的一行是 3.8MB（一条带 base64 图片的
// tool_result），所以给到 8MB：超过的行整条丢弃，但不中断整份扫描。
const maxLineBytes = 8 << 20

// TimeBucket 是账本的时间粒度：**UTC 整点**。
//
// 为什么存小时而不是存天：日界要按**看的人所在时区**算（用户要「今日 = 当前时区
// 的自然日」），而后端并不知道浏览器在哪个时区。存 UTC 小时之后，任意时区的日/周/
// 月区间都只是「取一段小时桶求和」，不需要在扫描时就知道时区，也不需要为时区变了
// 重扫。代价是桶数 ×24，实测（535 份转录、一个月）866 个三元组 ≈ 52KB，可接受。
const TimeBucket = time.Hour

// bucketLayout 是账本里的 UTC 小时键：`20060102T15`（紧凑、可字典序排序）。
const bucketLayout = "20060102T15"

// BucketKey 把时刻折成 UTC 小时键。空串表示无效时刻（调用方跳过）。
func BucketKey(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(bucketLayout)
}

// ParseBucket 把小时键解析回时刻（UTC）。
func ParseBucket(key string) (time.Time, error) {
	return time.ParseInLocation(bucketLayout, key, time.UTC)
}

// Usage 是一组请求的 token 合计。
//
// 三个输入侧分开存而不是只存总数：命中率（cache_read / 输入侧）是界面上要看的一个数，
// 缓存写入（cache_creation）在带长上下文的中转上也不为零，合并掉就再也分不出来了。
type Usage struct {
	In          int64 `json:"in"`
	CacheRead   int64 `json:"cr"`
	CacheCreate int64 `json:"cw"`
	Out         int64 `json:"out"`
	// Think 是输出里用于思考的部分（`output_tokens_details.thinking_tokens`）。
	// 它是 Out 的子集，不是额外消耗——只用来回答「思考占输出多少」，加进总量会重复计。
	Think int64 `json:"think,omitempty"`
	// Requests 是计入的 assistant 消息条数（按 message.id 去重之后）。
	Requests int64 `json:"req"`
}

// Add 累加另一份。
func (u *Usage) Add(v Usage) {
	u.In += v.In
	u.CacheRead += v.CacheRead
	u.CacheCreate += v.CacheCreate
	u.Out += v.Out
	u.Think += v.Think
	u.Requests += v.Requests
}

// Input 是输入侧合计（含缓存读写）——「消耗了多少」的口径。
func (u Usage) Input() int64 { return u.In + u.CacheRead + u.CacheCreate }

// Total 是输入侧 + 输出。
func (u Usage) Total() int64 { return u.Input() + u.Out }

// Empty 表示这条桶没有任何计数。
func (u Usage) Empty() bool {
	return u.In == 0 && u.CacheRead == 0 && u.CacheCreate == 0 && u.Out == 0 && u.Requests == 0
}

// sessionFile 是一份转录的扫描进度。
//
// Offset 与 LastMessageID 必须一起存：同一条 message 的多行是**连续**写在文件里的
// （实测 200 份转录、0 例断裂），所以「上一个读到的 message.id」就够去重——
// 续读时从上次的 offset 接着读，只要记住上一行属于哪个 message，跨批也就不会重复计。
// 不存就退回「每次全扫」，1.46GB 的库要几十秒。
type sessionFile struct {
	// Offset 是已经消费到的字节偏移（一定是行边界）。
	Offset int64 `json:"offset"`
	// Size / ModTime / Inode / Ctime 是读取时的文件身份，用于判断是否需要重扫。
	Size    int64  `json:"size"`
	ModTime int64  `json:"mtime"`
	Inode   uint64 `json:"inode"`
	Ctime   int64  `json:"ctime"`
	// LastMessageID 是偏移处最后一条 assistant 的 message.id（跨批去重）。
	LastMessageID string `json:"last_message_id,omitempty"`
	// Cwd 是这份转录的工作目录（取首个带 cwd 的行）。
	Cwd string `json:"cwd,omitempty"`
	// Kind 区分主转录（`""`）与子代理转录（`"sub"`）。子代理文件的路径是
	// `<sid>/subagents/agent-*.jsonl`，会话 id 仍是父会话的。
	Kind string `json:"kind,omitempty"`
}

// DayFile 是一份落盘的日账本：`usage/day-YYYYMMDD.json`。
//
// **按天分文件，而不是一份大 JSON**：整份账本每次 flush 都要 read-modify-write，
// 而「今天」这个文件每天都在变；合成一份就变成「改一行重写全部历史」，随使用
// 线性变慢。按天分之后，一次 flush 只碰当天那一份（几十 KB）与 meta。
type DayFile struct {
	Schema int `json:"schema"`
	// Day 是 UTC 日期（`20060102`），也是文件名的来源。
	Day string `json:"day"`
	// Buckets 是「UTC 小时键 → 模型 → 用量」。小时键在文件内一定属于 Day；
	// 拆出来的 part 文件同样如此。
	Buckets map[string]map[string]Usage `json:"buckets"`
	// Seq 是这份日账本的序号（part 文件用；主文件为 0）。
	Seq int `json:"seq,omitempty"`
}

// DayKey 返回时刻对应的 UTC 日期键（`20060102`）。
func DayKey(t time.Time) string { return t.UTC().Format("20060102") }

// dayFileMaxBytes 是单份日账本的上限估计：超过就另起一份 `-pN` 分片。
//
// 为什么要有它：模型 × 小时这两个维度的组合没有上界（用户可以一天换十个模型、
// 每个模型散布在二十四个小时里），一个「一天几百个模型」的极端部署会把单份日
// 账本写到几 MB，而每次 flush 都要把它整份序列化+写盘。到上限就分片之后，
// 「今天」常驻内存的只有最新的那一份，历史分片写完就不再读。
//
// 估算用不到真实的 JSON 字节：`bucketEntrySize` 是一个小时桶的保守下界，
// 乘上当前桶数超过上限就分片。宁可早分，也不要在一次 flush 里序列化几 MB。
const dayFileMaxBytes = 256 << 10

// bucketEntrySize 是单个「小时 × 模型」条目在 JSON 里的保守字节数。
// 实测一条形如 `"2026121314":{"deepseek-v4.1-flash":{"in":12345,...}}` 约 110 字节，
// 这里取 160 留出模型名更长的余量。
const bucketEntrySize = 160
