package settings

import (
	"ccweb/backend/internal/authz"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
)

// Apply 合并补丁、写盘并更新内存态。
func (s *Store) Apply(p Patch) (Public, error) {
	// 密码摘要在锁外算：PBKDF2 要几十毫秒，不能占着设置锁把读路径（含鉴权）
	// 一起堵住。补丁本身是不可变入参，先算好再进锁合并。
	var newHash string
	if p.TCPPassword != nil && *p.TCPPassword != "" {
		hash, err := authz.HashPassword(*p.TCPPassword)
		if err != nil {
			return Public{}, fmt.Errorf("settings: %w", err)
		}
		newHash = hash
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.Lock()
	next := cloneSettings(s.cur)

	if p.Providers != nil {
		merged, err := mergeProviders(s.cur.Providers, *p.Providers)
		if err != nil {
			s.mu.Unlock()
			return Public{}, err
		}
		next.Providers = merged
	}
	if p.Selected != nil {
		next.Selected = *p.Selected
	}
	if p.ImageGen != nil {
		sel := ImageGen{
			Provider: strings.TrimSpace(p.ImageGen.Provider),
			Model:    strings.TrimSpace(p.ImageGen.Model),
		}
		if sel.Provider == "" || sel.Model == "" {
			next.ImageGen = ImageGen{}
		} else {
			prov, ok := next.Provider(sel.Provider)
			if !ok {
				s.mu.Unlock()
				return Public{}, fmt.Errorf("settings: 生图模型所属提供商 %q 不存在", sel.Provider)
			}
			if !containsString(prov.Models, sel.Model) {
				s.mu.Unlock()
				return Public{}, fmt.Errorf("settings: 生图模型 %q 不在提供商 %q 的已添加模型列表里", sel.Model, sel.Provider)
			}
			next.ImageGen = sel
		}
	}
	if p.ThinkingTranslation != nil {
		rawMode := strings.TrimSpace(p.ThinkingTranslation.Mode)
		if !ValidThinkingTranslationMode(rawMode) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 未知的思考翻译模式 %q", rawMode)
		}
		tt := NormalizeThinkingTranslation(*p.ThinkingTranslation)
		// 切到非自定义档位时不丢上次选的模型，方便用户来回切回。
		if tt.Mode != ThinkingTranslationModeCustom && tt.Provider == "" && tt.Model == "" {
			tt.Provider = next.ThinkingTranslation.Provider
			tt.Model = next.ThinkingTranslation.Model
		}
		// 自定义模型可以暂时未选（用户刚切到这一档，还在下拉里挑）；一旦选了其中
		// 一半就必须完整且指向已添加模型，避免保存一个必然失败的引用。
		if tt.Mode == ThinkingTranslationModeCustom && (tt.Provider != "" || tt.Model != "") {
			if tt.Provider == "" || tt.Model == "" {
				s.mu.Unlock()
				return Public{}, errors.New("settings: 自定义翻译模型需要同时指定提供商与模型")
			}
			prov, ok := next.Provider(tt.Provider)
			if !ok {
				s.mu.Unlock()
				return Public{}, fmt.Errorf("settings: 翻译模型所属提供商 %q 不存在", tt.Provider)
			}
			if !containsString(prov.Models, tt.Model) {
				s.mu.Unlock()
				return Public{}, fmt.Errorf("settings: 翻译模型 %q 不在提供商 %q 的已添加模型列表里", tt.Model, tt.Provider)
			}
		}
		next.ThinkingTranslation = tt
	}
	if p.PermissionMode != nil {
		mode := strings.TrimSpace(*p.PermissionMode)
		if mode != "" && !IsValidPermissionMode(mode) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 未知的权限档位 %q", mode)
		}
		if !IsValidDefaultPermissionMode(mode) {
			s.mu.Unlock()
			return Public{}, errors.New("settings: 自动审查不能设为默认权限")
		}
		next.PermissionMode = mode
	}
	if p.PermissionModeNoSandbox != nil {
		mode := strings.TrimSpace(*p.PermissionModeNoSandbox)
		if mode != "" && !IsValidPermissionMode(mode) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 未知的权限档位 %q", mode)
		}
		if !IsValidDefaultPermissionMode(mode) {
			s.mu.Unlock()
			return Public{}, errors.New("settings: 自动审查不能设为默认权限")
		}
		next.PermissionModeNoSandbox = mode
	}
	if p.AutoCompactWindow != nil {
		next.AutoCompactWindow = strings.TrimSpace(*p.AutoCompactWindow)
	}
	if p.DisableUnknownModelWindow != nil {
		next.DisableUnknownModelWindow = *p.DisableUnknownModelWindow
	}
	if p.TitleCadence != nil {
		cadence := strings.TrimSpace(*p.TitleCadence)
		if !ValidTitleCadence(cadence) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 标题生成节奏 %q 不合法", cadence)
		}
		next.TitleCadence = cadence
	}
	if p.SandboxEnabled != nil {
		v := *p.SandboxEnabled
		next.SandboxEnabled = &v
	}
	if p.AutoModeEnabled != nil {
		next.AutoModeEnabled = *p.AutoModeEnabled
	}
	if p.BashPrefixes != nil {
		prefixes, err := NormalizeBashPrefixes(*p.BashPrefixes)
		if err != nil {
			s.mu.Unlock()
			return Public{}, err
		}
		// 指针形态存：显式提交的空切片也必须落成「已设置、值为空」，
		// 否则下次 Open 会把它当成「老配置没这个字段」重新预填默认值。
		v := prefixes
		next.BashPrefixes = &v
	}
	if p.Locale != nil {
		locale := strings.TrimSpace(*p.Locale)
		if !containsString(SupportedLocales, locale) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 不支持的语言 %q", locale)
		}
		next.Locale = locale
	}
	if p.FontSize != nil {
		if *p.FontSize < MinFontSize || *p.FontSize > MaxFontSize {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 字号必须在 %d–%d px 之间", MinFontSize, MaxFontSize)
		}
		next.FontSize = *p.FontSize
	}
	if p.ProxyURL != nil {
		proxy, err := NormalizeProxyURL(*p.ProxyURL)
		if err != nil {
			s.mu.Unlock()
			return Public{}, err
		}
		next.ProxyURL = proxy
	}
	if p.NpmMirror != nil {
		mirror, err := NormalizeNpmMirror(*p.NpmMirror)
		if err != nil {
			s.mu.Unlock()
			return Public{}, err
		}
		// 单独存一份指针：空串是**合法取值**（不注入），不能被 nil 的语义吃掉。
		next.NpmMirror = &mirror
	}
	if p.UsageStatsEnabled != nil {
		next.UsageStatsEnabled = *p.UsageStatsEnabled
	}
	if p.TimelineEnabled != nil {
		next.TimelineEnabled = *p.TimelineEnabled
	}
	if p.TerminalEnabled != nil {
		next.TerminalEnabled = *p.TerminalEnabled
	}
	if p.GitHubEnabled != nil {
		next.GitHubEnabled = *p.GitHubEnabled
	}
	if p.GitLabEnabled != nil {
		next.GitLabEnabled = *p.GitLabEnabled
	}
	if p.WorktreeRetainOnArchive != nil {
		next.WorktreeRetainOnArchive = *p.WorktreeRetainOnArchive
	}
	if p.IdleMinutes != nil {
		if !ValidIdleMinutes(*p.IdleMinutes) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 空闲回收时间必须在 %d–%d 分钟之间", MinIdleMinutes, MaxIdleMinutes)
		}
		next.IdleMinutes = *p.IdleMinutes
	}
	if p.MaxSessions != nil {
		if !ValidMaxSessions(*p.MaxSessions) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 常驻会话数必须在 %d–%d 之间", MinMaxSessions, MaxMaxSessions)
		}
		next.MaxSessions = *p.MaxSessions
	}
	if p.SubagentMaxConcurrent != nil {
		if !ValidSubagentMaxConcurrent(*p.SubagentMaxConcurrent) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 并发子代理上限必须在 %d–%d 之间", MinSubagentMaxConcurrent, MaxSubagentMaxConcurrent)
		}
		next.SubagentMaxConcurrent = *p.SubagentMaxConcurrent
	}
	if p.SubagentSpawnDepth != nil {
		if !ValidSubagentSpawnDepth(*p.SubagentSpawnDepth) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 子代理递归深度必须在 %d–%d 之间", MinSubagentSpawnDepth, MaxSubagentSpawnDepth)
		}
		next.SubagentSpawnDepth = *p.SubagentSpawnDepth
	}
	if p.CleanupPeriodDays != nil {
		// 0 不在这里当「老配置没这个字段」：它是用户明确提交的值，而 CLI 会拒绝它
		// 并让会话起不来（Number must be greater than 0），所以按越界挡掉。
		if !ValidCleanupPeriodDays(*p.CleanupPeriodDays) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 转录保留期必须在 %d–%d 天之间", MinCleanupPeriodDays, MaxCleanupPeriodDays)
		}
		next.CleanupPeriodDays = *p.CleanupPeriodDays
	}
	if p.CommitAttribution != nil {
		v := *p.CommitAttribution
		next.CommitAttribution = &v
	}
	if p.NonessentialTrafficAllowed != nil {
		next.NonessentialTrafficAllowed = *p.NonessentialTrafficAllowed
	}
	if p.TCPEnabled != nil {
		next.TCPEnabled = *p.TCPEnabled
	}
	if p.TCPPort != nil {
		if !ValidTCPPort(*p.TCPPort) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: TCP 端口必须在 %d–%d 之间", MinTCPPort, MaxTCPPort)
		}
		next.TCPPort = *p.TCPPort
	}
	if newHash != "" {
		// 空串=沿用旧密码（与其它密钥一致），已在锁外跳过哈希。
		next.TCPPasswordHash = newHash
	}
	if p.LoginTTLHours != nil {
		if !ValidLoginTTLHours(*p.LoginTTLHours) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 登录有效期必须在 %d–%d 小时之间", MinLoginTTLHours, MaxLoginTTLHours)
		}
		next.LoginTTLHours = *p.LoginTTLHours
	}
	if next.TCPEnabled && next.TCPPasswordHash == "" {
		s.mu.Unlock()
		return Public{}, fmt.Errorf("settings: 开启端口访问前请先设置访问密码")
	}
	if p.SearchBaseURL != nil {
		base := strings.TrimSpace(*p.SearchBaseURL)
		if base == "" {
			base = DefaultSearchBaseURL
		}
		u, err := neturl.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 搜索基地址必须是 http(s)")
		}
		next.SearchBaseURL = strings.TrimRight(base, "/")
	}
	if p.SearchAPIKey != nil {
		// 空串=沿用旧值（与提供商密钥一致），清空要用 search_clear_key。
		if key := strings.TrimSpace(*p.SearchAPIKey); key != "" {
			next.SearchAPIKey = key
		}
	}
	if p.SearchClearKey != nil && *p.SearchClearKey {
		next.SearchAPIKey = ""
	}
	if p.SearchCount != nil {
		n := *p.SearchCount
		if n < SearchMinCount || n > SearchMaxCount {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 搜索结果数必须在 %d–%d 之间", SearchMinCount, SearchMaxCount)
		}
		next.SearchCount = n
	}
	if p.SearchBingMarket != nil {
		market := strings.TrimSpace(*p.SearchBingMarket)
		if !containsString(SupportedSearchMarkets, market) {
			s.mu.Unlock()
			return Public{}, fmt.Errorf("settings: 不支持的搜索地区 %q", market)
		}
		next.SearchBingMarket = market
	}

	// 提供商 / 模型列表改动后，生图模型也可能悬空：清掉（服务随之停用）。
	next.ImageGen = normalizeImageGen(next, next.ImageGen)
	next.ThinkingTranslation = NormalizeThinkingTranslation(next.ThinkingTranslation)

	// 选中的提供商被删掉时清空选择，避免悬空引用。
	if next.Selected.Provider != "" {
		p, ok := next.Provider(next.Selected.Provider)
		if !ok {
			next.Selected = Selection{}
		} else if next.Selected.Model != "" {
			spec := p.ModelMeta[next.Selected.Model]
			// 空串（默认）对任何声明了档位的模型都合法；其它值必须是该模型声明的档位，
			// 否则回落到默认（不声明推理等级）。
			if len(spec.ReasoningEfforts) == 0 {
				next.Selected.Effort = ""
			} else if next.Selected.Effort != "" && !containsString(spec.ReasoningEfforts, next.Selected.Effort) {
				next.Selected.Effort = ""
			}
		}
	}

	// 校验与合并做完就放锁，写盘不在锁内。
	s.mu.Unlock()
	if err := writeFile(s.path, next); err != nil {
		return Public{}, err
	}
	s.mu.Lock()
	s.cur = next
	s.mu.Unlock()
	return s.Public(), nil
}

// mergeProviders 合并提交的提供商数组：密钥留空则沿用旧的。
func mergeProviders(old []Provider, in []ProviderPatch) ([]Provider, error) {
	oldByID := make(map[string]Provider, len(old))
	for _, p := range old {
		oldByID[p.ID] = p
	}

	out := make([]Provider, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, patch := range in {
		id := strings.TrimSpace(patch.ID)
		if id == "" {
			return nil, errors.New("settings: 提供商 ID 不能为空")
		}
		if seen[id] {
			return nil, fmt.Errorf("settings: 提供商 ID %q 重复", id)
		}
		seen[id] = true

		prev, existed := oldByID[id]

		models := dedupe(patch.Models)
		// 认证方式与密钥同一条语义：空串=沿用旧值。旧前端（浏览器缓存里的
		// 旧包）不会带这个字段，按「没改」处理才不会把 bearer 悄悄改回
		// x-api-key——那等于让一次「只改模型列表」把对话打成 401。
		auth := NormalizeAuth(prev.Auth)
		if strings.TrimSpace(patch.Auth) != "" {
			auth = NormalizeAuth(patch.Auth)
		}
		// 子代理模型与 Auth 同一语义：没带字段 = 沿用旧值（旧前端包），
		// 带了才生效，空串就是清空——不做成「空串=沿用」的话用户无法取消选择。
		subagentModel := prev.SubagentModel
		if patch.SubagentModel != nil {
			subagentModel = strings.TrimSpace(*patch.SubagentModel)
		}
		p := Provider{
			ID:            id,
			Name:          strings.TrimSpace(patch.Name),
			BaseURL:       strings.TrimRight(strings.TrimSpace(patch.BaseURL), "/"),
			Auth:          auth,
			ModelsPath:    strings.TrimSpace(patch.ModelsPath),
			Models:        models,
			ModelMeta:     normalizeModelMeta(models, patch.ModelMeta),
			SubagentModel: subagentModel,
		}
		// 子代理模型必须还在这份列表里：用户删掉那个模型之后，留下一个派不出
		// 子代理的悬空 ID 只会让 CLI 报错，而界面上看不出来该改哪一项。
		if !containsString(models, p.SubagentModel) {
			p.SubagentModel = ""
		}
		if p.Name == "" {
			p.Name = id
		}

		// 密钥语义：空串=沿用旧值；ClearKey 才清空。
		// 同时提交了新密钥与 clear_key 时以新密钥为准：界面上先点「清除」再输入新值
		// 是很自然的操作，按 clear_key 优先会把刚输入的密钥和已存的密钥一起抹掉。
		switch {
		case patch.ClearKey && strings.TrimSpace(patch.APIKey) == "":
			p.APIKey = ""
		default:
			p.APIKey = prev.APIKey
			if strings.TrimSpace(patch.APIKey) != "" {
				p.APIKey = strings.TrimSpace(patch.APIKey)
			}
		}
		_ = existed
		out = append(out, p)
	}
	return out, nil
}

// normalizeModelMeta 只保留仍存在的模型 ID，并修正强度列表/默认值。
func normalizeModelMeta(models []string, in map[string]ModelSpec) map[string]ModelSpec {
	out := make(map[string]ModelSpec, len(models))
	for _, id := range models {
		spec, ok := in[id]
		if !ok {
			continue
		}
		spec.Name = strings.TrimSpace(spec.Name)
		// 容量字段只接受正数；负数/脏值按未声明处理，避免把非法环境变量交给 CLI。
		if spec.ContextWindow < 0 {
			spec.ContextWindow = 0
		}
		if spec.MaxOutputTokens < 0 {
			spec.MaxOutputTokens = 0
		}
		efforts := make([]string, 0, len(spec.ReasoningEfforts))
		seen := make(map[string]bool)
		for _, e := range spec.ReasoningEfforts {
			e = strings.TrimSpace(e)
			if e == "" || seen[e] || !containsString(SupportedEfforts, e) {
				continue
			}
			seen[e] = true
			efforts = append(efforts, e)
		}
		spec.ReasoningEfforts = efforts
		out[id] = spec
	}
	return out
}
