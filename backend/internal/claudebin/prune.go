package claudebin

import (
	"path/filepath"
	"sort"
)

// Plan 是「一轮版本维护」要做的事：切到哪个版本、删哪些目录、哪些因为什么保留。
//
// 拆成纯函数的原因：这里每一条判据（收藏免疫、回滚靶子必留、在用不删、只升不降）
// 都要能用表驱动测试逐条推翻，而真正下手的 SetActive / os.RemoveAll 只负责执行。
// 执行层不再做任何「看起来很合理」的二次判断——判据只写在一处。
type Plan struct {
	// SwitchTo 非空表示应当把生效版本切到它。空 = 不切。
	SwitchTo string
	// NewPrevious 是调用方在切换后应当记下的「上一次生效版本」（回滚靶子）。
	// 只在 SwitchTo 非空时有值：等于切换前的 Active。
	NewPrevious string
	// Delete 是要删掉的版本号（已剔除必保留集合），按从旧到新排列。
	Delete []string
	// Keep 是本轮必保留的版本（生效/上一生效/收藏/在用），按旧→新。
	Keep []string
	// KeptInUse 是「只因为在用才被保住」的版本——界面用它解释「为什么没清干净」。
	KeptInUse []string
	// Reason 说明本轮为什么是这个动作，直接进界面（空表示无事可做）。
	Reason string
}

// PlanInput 是维护决策的全部输入。所有字段都由调用方量好再传进来——
// claudebin 不自己去问会话管理器，这样纯函数没有副作用，测试不需要起进程。
type PlanInput struct {
	// Installed 是版本目录里识别出来的版本，顺序不限（内部排序）。
	Installed []string
	// Active 是当前生效版本（可能为空）。
	Active string
	// PreviousActive 是上一次生效版本，回滚靶子；空表示没有。
	PreviousActive string
	// Favorites 是收藏的版本号：不清理；若它正是 Active，也不自动切走。
	Favorites []string
	// InUse 是「仍有会话在跑这个二进制」的版本集合。
	InUse []string
	// Latest 是已安装版本里的最新（语义版本最大），由调用方算好。
	Latest string
	// Keep 是必须保留的目录总数（含当前生效）。<=0 表示不做清理。
	Keep int
	// AutoSwitch 表示是否允许自动切换生效版本。
	AutoSwitch bool
	// InstalledLatest 表示 registry 的最新版本装没装。false 时 Latest 字段无意义。
	InstalledLatest bool
}

// PlanMaintenance 计算一轮维护动作。纯函数：同样的输入永远给出同样的 Plan。
//
// 判据顺序（**顺序本身是判据**）：
//  1. 先决定「切不切」——清理要基于切换后的生效版本，否则会把马上要用的版本删掉；
//  2. 再算必保留集合——切换前生效 ∪ 切换后生效 ∪ 上一次生效 ∪ 收藏 ∪ 在用；
//  3. 最后补清理——从最旧开始删，直到目录数不超过 Keep。
//
// **切换前的生效版本也进必保留集合**：切换是一个先计划、后执行的两步动作，
// 中途失败时旧版本必须还在；而它天然就是切换后的回滚靶子。
func PlanMaintenance(in PlanInput) Plan {
	installed := normalizeVersions(in.Installed)
	fav := toStringSet(in.Favorites)
	inUse := toStringSet(in.InUse)

	// —— 第一步：切不切 ——
	preActive := in.Active
	if preActive != "" && !containsVersion(installed, preActive) {
		// Active 指向一个不存在的目录（被外部删了）：视为没有生效版本。
		preActive = ""
	}
	postActive := preActive

	plan := Plan{}
	if in.AutoSwitch && in.InstalledLatest && in.Latest != "" {
		newest := in.Latest
		switch {
		case postActive == "":
			// 没有生效版本：只要有装好的就切到最新，否则新会话根本起不来。
			plan.SwitchTo = newest
			plan.Reason = "没有生效版本，切到最新 " + newest
		case fav[postActive]:
			// 收藏 = 用户在说「就停在这」。自动切换不许把收藏版本换走。
			// 这条不打 Reason：它是常态，不该每轮都在界面上出现一句话。
		case Compare(newest, postActive) <= 0:
			// 不升不切（含相等与降级）。自动流程永不降级——降级是用户自己的决定。
		default:
			plan.SwitchTo = newest
			plan.Reason = "发现更新版本，切到 " + newest
		}
		if plan.SwitchTo != "" {
			if preActive != "" {
				plan.NewPrevious = preActive
			}
			postActive = plan.SwitchTo
		}
	} else if postActive == "" && len(installed) > 0 {
		// 没有生效版本但这个动作不属于自动切换：给调用方一个明确信号，
		// 由它决定要不要在 UI 上提示（这里不改 SwitchTo，避免越过开关）。
		plan.Reason = "没有生效版本"
	}

	// —— 第二步：必保留集合 ——
	keep := map[string]bool{}
	add := func(v string) {
		if v != "" && containsVersion(installed, v) {
			keep[v] = true
		}
	}
	add(preActive)
	add(postActive)
	add(in.PreviousActive)
	for v := range fav {
		add(v)
	}
	// 在用版本本轮同样不删：绝不能为了凑够保留数去杀用户的对话。
	// 但**不把它算进「设计上的保留集合」**，单独一份，便于界面解释。
	keptInUse := map[string]bool{}
	for v := range inUse {
		if !keep[v] && containsVersion(installed, v) {
			keptInUse[v] = true
			keep[v] = true
		}
	}
	plan.Keep = sortedVersions(keep)
	plan.KeptInUse = sortedVersions(keptInUse)

	// —— 第三步：清理 ——
	if in.Keep <= 0 || len(installed) <= in.Keep {
		return plan
	}
	// 从最旧的开始删：这样「保留 3 个」永远保住最新的那几个。
	// 只在用、没别的理由保留的版本排在 removable 里，但会被跳过。
	var removable []string
	for _, v := range installed {
		if keep[v] {
			continue
		}
		removable = append(removable, v)
	}
	excess := len(installed) - in.Keep
	for _, v := range removable {
		if excess <= 0 {
			break
		}
		plan.Delete = append(plan.Delete, v)
		excess--
	}
	if excess > 0 {
		// 可删的都删完了还不够：剩下的全有保留理由，如实说明，不硬凑数字。
		if plan.Reason != "" {
			plan.Reason += "；"
		}
		plan.Reason += "其余版本都有保留理由（生效/回滚靶子/收藏/在用），未再清理"
	}
	if len(plan.Delete) > 0 {
		if plan.Reason != "" {
			plan.Reason += "；"
		}
		plan.Reason += "清理 " + joinVersions(plan.Delete)
	}
	return plan
}

// normalizeVersions 过滤掉非法版本号（如 soul-1.0、.stage-*），并按旧→新排序。
func normalizeVersions(vs []string) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		v = trimVersion(v)
		if validVersion(v) {
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return Compare(out[i], out[j]) < 0 })
	return out
}

// sortedVersions 把集合转成旧→新的切片，便于稳定输出给界面与测试。
func sortedVersions(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return Compare(out[i], out[j]) < 0 })
	return out
}

func containsVersion(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func toStringSet(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, v := range list {
		out[trimVersion(v)] = true
	}
	return out
}

func joinVersions(vs []string) string {
	out := ""
	for i, v := range vs {
		if i > 0 {
			out += "、"
		}
		out += v
	}
	return out
}

// versionDir 是版本目录的绝对路径；只有 Plan 执行层需要。
func versionDir(root, version string) string { return filepath.Join(root, version) }
