package claudebin

import (
	"reflect"
	"testing"
)

// 版本维护决策的表驱动用例。
//
// 每一条都是「真机上会遇到的一种局面」，而不是为了凑覆盖率。特别注意两类：
//   - **收藏与自动切换的边界**：收藏的版本不清理；它正好是生效版本时，自动切换
//     不许把它换走——这是用户明确要的语义（「手工选了收藏的版本就不被自动切换」）。
//   - **回滚靶子**：PreviousActive 即使超出保留数也必留，否则回滚按钮点了没靶子。

// normalizePlan 把 nil 切片统一成空切片，只比较语义。
func normalizePlan(p Plan) Plan {
	e := func(v []string) []string {
		if v == nil {
			return []string{}
		}
		return v
	}
	p.Delete = e(p.Delete)
	p.Keep = e(p.Keep)
	p.KeptInUse = e(p.KeptInUse)
	return p
}

func TestPlanMaintenance(t *testing.T) {
	cases := []struct {
		name string
		in   PlanInput
		want Plan
	}{
		{
			name: "只升不降：已装最新没有更新时不切",
			in: PlanInput{
				Installed: []string{"2.1.341", "2.1.346"}, Active: "2.1.346",
				Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.346"}},
		},
		{
			name: "旧版生效且最新已装：无回合时切到最新",
			in: PlanInput{
				Installed: []string{"2.1.341", "2.1.346"}, Active: "2.1.341",
				Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{
				SwitchTo: "2.1.346", NewPrevious: "2.1.341",
				Keep:   []string{"2.1.341", "2.1.346"},
				Reason: "发现更新版本，切到 2.1.346",
			},
		},
		{
			name: "开关关闭：一个都不切",
			in: PlanInput{
				Installed: []string{"2.1.341", "2.1.346"}, Active: "2.1.341",
				Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: false,
			},
			want: Plan{Keep: []string{"2.1.341"}},
		},
		{
			name: "最新还没装：不切（自动安装是另一个开关的事）",
			in: PlanInput{
				Installed: []string{"2.1.341"}, Active: "2.1.341",
				Latest: "2.1.346", InstalledLatest: false, Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.341"}},
		},
		{
			name: "收藏的版本正在生效：自动切换不许把它换走",
			in: PlanInput{
				Installed: []string{"2.1.341", "2.1.346"}, Active: "2.1.341",
				Favorites: []string{"2.1.341"},
				Latest:    "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.341"}},
		},
		{
			name: "没有生效版本：切到已装最新（否则新会话起不来）",
			in: PlanInput{
				Installed: []string{"2.1.337", "2.1.341"}, Active: "",
				Latest: "2.1.341", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{SwitchTo: "2.1.341", Keep: []string{"2.1.341"}, Reason: "没有生效版本，切到最新 2.1.341"},
		},
		{
			name: "保留 3 个：最旧的被清、切换后用新版本算保留",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341", "2.1.346"},
				Active:    "2.1.341", Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{
				SwitchTo:    "2.1.346",
				NewPrevious: "2.1.341",
				// 切换前生效的 2.1.341 也在必保留集合里（它是回滚靶子），
				// 所以保留 3 个时只剩一个可删名额：最旧的 2.1.330。
				Keep:   []string{"2.1.341", "2.1.346"},
				Delete: []string{"2.1.330"},
				Reason: "发现更新版本，切到 2.1.346；清理 2.1.330",
			},
		},
		{
			name: "收藏免疫清理：超出保留数也不删",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341", "2.1.346"},
				Active:    "2.1.346", Favorites: []string{"2.1.330"},
				Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.330", "2.1.346"}, Delete: []string{"2.1.337"}, Reason: "清理 2.1.337"},
		},
		{
			name: "回滚靶子必留：PreviousActive 超出保留数也留着",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341", "2.1.346"},
				Active:    "2.1.346", PreviousActive: "2.1.330",
				Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.330", "2.1.346"}, Delete: []string{"2.1.337"}, Reason: "清理 2.1.337"},
		},
		{
			name: "在用不删：本该被清的版本有进程，跳过并记账",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341", "2.1.346"},
				Active:    "2.1.346", PreviousActive: "2.1.341", InUse: []string{"2.1.330"},
				Latest: "2.1.346", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{
				Keep:      []string{"2.1.330", "2.1.341", "2.1.346"},
				KeptInUse: []string{"2.1.330"},
				// 2.1.330 在用被保住；可删的只剩 2.1.337，删掉后目录数 = 3 = Keep，
				// 正好满足。这说明「在用」进 keep 集合是对的——它本来也要占一个名额。
				Delete: []string{"2.1.337"},
				Reason: "清理 2.1.337",
			},
		},
		{
			name: "非法目录名不参与：soul-1.0 / .stage-* 直接忽略",
			in: PlanInput{
				Installed: []string{"soul-1.0", ".stage-abc", "2.1.341", "2.1.346"},
				Active:    "2.1.346", Keep: 3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.346"}},
		},
		{
			name: "保留数为 0：不做清理",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341"},
				Active:    "2.1.341", Keep: 0, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.341"}},
		},
		{
			name: "全部收藏：一个都不删",
			in: PlanInput{
				Installed: []string{"2.1.330", "2.1.337", "2.1.341"},
				Active:    "2.1.341", Favorites: []string{"2.1.330", "2.1.337"},
				Keep: 2, AutoSwitch: true,
			},
			want: Plan{
				Keep:   []string{"2.1.330", "2.1.337", "2.1.341"},
				Reason: "其余版本都有保留理由（生效/回滚靶子/收藏/在用），未再清理",
			},
		},
		{
			name: "Active 指向不存在的目录：按没有生效版本处理",
			in: PlanInput{
				Installed: []string{"2.1.341"}, Active: "9.9.9",
				Latest: "2.1.341", InstalledLatest: true, Keep: 3, AutoSwitch: true,
			},
			want: Plan{SwitchTo: "2.1.341", Keep: []string{"2.1.341"}, Reason: "没有生效版本，切到最新 2.1.341"},
		},
		{
			name: "悬空的收藏名不进保留集合（目录已不在）",
			in: PlanInput{
				Installed: []string{"2.1.341"}, Active: "2.1.341",
				Favorites: []string{"2.1.300"},
				Keep:      3, AutoSwitch: true,
			},
			want: Plan{Keep: []string{"2.1.341"}},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := PlanMaintenance(c.in)
			// nil 与空切片在语义上相同（都是「没有」），统一成空切片再比，
			// 否则测试会因为「有没有 make」这种实现细节变红——那不是判据。
			if g, w := normalizePlan(got), normalizePlan(c.want); !reflect.DeepEqual(g, w) {
				t.Fatalf("PlanMaintenance 不符\n got: %+v\nwant: %+v", g, w)
			}
		})
	}
}
