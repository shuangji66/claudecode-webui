// 上下文窗口解析：底栏「上下文占用圆环 + 百分比」的分母。
//
// 为什么需要这一层（用户截图：中转模型第一轮进行中看不到占用环，第一轮结束才出来）：
// 分子 `contextTokens` 在每次请求 `message_stop` 结算后就推送，而旧实现的分母
// `contextWindow` 只从 `result.modelUsage.contextWindow` 补——`result` 是**整轮结束**
// 才发的帧。带工具循环的长回合第一轮能跑十几分钟，期间上下文占用明明有数、却画不出
// 圆环；等第一轮结束 `result` 到了窗口才出现，此后快照里一直带着窗口，后续轮次就正常了。
// 设置里声明了 `context_window` 的模型则由前端 `windowFromSettings` 一开始就覆盖，
// 所以其他提供商「开始对话就能显示」。
//
// 这里的解析优先级（对齐 DSH：modelInfo 的 `contextWindow ?? defaultContextWindow`，
// DSH 的 DEFAULT_CONTEXT_WINDOW 同为 1_000_000；contextPressure.contextWindow 独立携带，
// 不等轮末 result）：
//   1. 该会话模型的设置声明 `context_window`（按对话的 provider/model 查，**不是全局
//      Selected**——重开旧对话或热切换过模型时全局选中可能已经不是这条对话的模型）；
//   2. 提供商 `/v1/models` 里的 `context_length`（异步查、按 provider+model 缓存，
//      查到后回填当前投影并推送 `conversation.usage`）；
//   3. 已知的窗口（快照 / `result.modelUsage` 报过的）；
//   4. 默认 1M（`defaultContextWindow`）——拉不到模型列表也有分母，不会等轮末 result。

package gateway

import (
	"context"
	"sort"
	"time"

	"ccweb/backend/internal/settings"
)

const (
	// defaultContextWindow 是设置与网关列表都没给出窗口时的兜底分母（对齐 DSH DEFAULT_CONTEXT_WINDOW）。
	defaultContextWindow int64 = 1_000_000
	// windowFetchTimeout 是单次拉 `/v1/models` 的总预算。
	windowFetchTimeout = 12 * time.Second
	// windowCacheTTL 是「查到了」的缓存时间（负缓存短一些，网关临时 401 / 404 后改好能自愈）。
	windowCacheTTL = 10 * time.Minute
	windowNegTTL   = time.Minute
)

type windowCacheEntry struct {
	window int64
	expiry time.Time
}

// sessionModelRef 取这条对话当前使用的 (provider, model)：
// 存活会话的实时 meta 优先（含 WS 热切换模型后的 NoteModelSwitch），再退回对话记录。
func (s *Server) sessionModelRef(id string) (string, string) {
	if s.d.Manager != nil {
		for _, info := range s.d.Manager.List() {
			if info.ID == id {
				if info.Provider != "" || info.Model != "" {
					return info.Provider, info.Model
				}
				break
			}
		}
	}
	if s.d.Conversations != nil {
		if rec, ok := s.d.Conversations.Get(id); ok {
			return rec.Provider, rec.Model
		}
	}
	return "", ""
}

// declaredWindowFor 查该对话模型在设置里声明的窗口（没有返回 0）。
func (s *Server) declaredWindowFor(id string) (int64, string, string) {
	provID, model := s.sessionModelRef(id)
	if s.d.Settings == nil || provID == "" || model == "" {
		return 0, provID, model
	}
	cur := s.d.Settings.Get()
	if p, ok := cur.Provider(provID); ok {
		if spec, exists := p.ModelMeta[model]; exists && spec.ContextWindow > 0 {
			return int64(spec.ContextWindow), provID, model
		}
	}
	return 0, provID, model
}

// knownWindowFor 同步查这条对话已知的上下文窗口：设置声明 > 网关列表缓存。
// 不在此函数里发网络请求（供 transcript / 列表 / 快照组装同步调用）。
func (s *Server) knownWindowFor(id string) int64 {
	win, provID, model := s.declaredWindowFor(id)
	if win > 0 {
		return win
	}
	if provID == "" || model == "" {
		return 0
	}
	s.winCacheMu.Lock()
	entry, ok := s.winCache[provID+"\x00"+model]
	s.winCacheMu.Unlock()
	if ok && entry.window > 0 && time.Now().Before(entry.expiry) {
		return entry.window
	}
	return 0
}

// fillUsageWindow 给组装快照 / 转录 / 列表 / 推送用：保证分母非空（设置声明 > 网关列表缓存 >
// 已有窗口 > 默认 1M），缺窗口时顺便触发一次后台拉取网关列表。
func (s *Server) fillUsageWindow(id string, win *int64) {
	if w := s.knownWindowFor(id); w > 0 {
		*win = w
	} else if *win <= 0 {
		*win = defaultContextWindow
	}
	s.maybeFetchWindowAsync(id)
}

// maybeFetchWindowAsync 若缓存里没有这条会话模型的窗口，后台拉一次 `/v1/models`。
func (s *Server) maybeFetchWindowAsync(sid string) {
	if s.d.Settings == nil {
		return
	}
	win, provID, model := s.declaredWindowFor(sid)
	if win > 0 || provID == "" || model == "" {
		return
	}
	key := provID + "\x00" + model
	now := time.Now()
	s.winCacheMu.Lock()
	if s.winCache == nil {
		s.winCache = make(map[string]windowCacheEntry)
	}
	if e, ok := s.winCache[key]; ok && now.Before(e.expiry) {
		s.winCacheMu.Unlock()
		return
	}
	if s.winFetching == nil {
		s.winFetching = make(map[string]bool)
	}
	if s.winFetching[key] {
		s.winCacheMu.Unlock()
		return
	}
	s.winFetching[key] = true
	s.winCacheMu.Unlock()

	p, ok := s.d.Settings.Get().Provider(provID)
	if !ok {
		s.winCacheMu.Lock()
		delete(s.winFetching, key)
		s.winCacheMu.Unlock()
		return
	}

	go func() {
		defer func() {
			s.winCacheMu.Lock()
			delete(s.winFetching, key)
			s.winCacheMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), windowFetchTimeout)
		n, err := settings.LookupModelContextWindow(ctx, p, model)
		cancel()
		if err != nil && ctx.Err() != nil {
			// 超时/取消不记负缓存，下一轮请求可立即重试。
			return
		}
		ttl := windowNegTTL
		if n > 0 {
			ttl = windowCacheTTL
		} else {
			n = 0
		}
		s.winCacheMu.Lock()
		s.winCache[key] = windowCacheEntry{window: int64(n), expiry: time.Now().Add(ttl)}
		s.winCacheMu.Unlock()
		if n > 0 {
			s.backfillWindowFromCache(provID, model, int64(n))
		}
	}()
}

// backfillWindowFromCache 把刚查到的窗口回填给所有正在使用这个 provider/model 的会话投影。
func (s *Server) backfillWindowFromCache(provID, model string, win int64) {
	ids := map[string]struct{}{}
	if s.d.Manager != nil {
		for _, info := range s.d.Manager.List() {
			if info.Model == model && (info.Provider == provID) {
				ids[info.ID] = struct{}{}
			}
		}
	}
	if s.d.Conversations != nil {
		for _, rec := range s.d.Conversations.List() {
			if rec.Model == model && rec.Provider == provID {
				ids[rec.ID] = struct{}{}
			}
		}
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	for _, id := range sorted {
		// 设置里手填了窗口时不覆盖（它优先于网关列表）。
		if w, _, _ := s.declaredWindowFor(id); w > 0 {
			s.applyResolvedWindow(id, w)
			continue
		}
		s.applyResolvedWindow(id, win)
	}
}

// applyResolvedWindow 把解析出的窗口写进内存 tracker（并落盘 / 推送 `conversation.usage`）。
func (s *Server) applyResolvedWindow(sid string, win int64) {
	if sid == "" || win <= 0 {
		return
	}
	tr := s.usageTrackerEnsure(sid)
	s.usageStateMu.Lock()
	if tr.state.ContextWindow == win {
		s.usageStateMu.Unlock()
		return
	}
	tr.state.ContextWindow = win
	state := tr.state
	s.usageStateMu.Unlock()
	s.publishUsageState(sid, tr, state)
}
