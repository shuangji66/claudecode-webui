package forge

import "testing"

func TestParsePRURL(t *testing.T) {
	cases := []struct {
		in    string
		forge string
		owner string
		repo  string
		num   int
		ok    bool
	}{
		{"https://github.com/deepseek-ai/deepseek-harness/pull/10732", "github", "deepseek-ai", "deepseek-harness", 10732, true},
		{"https://github.com/o/r/pull/12/files?diff=split#discussion", "github", "o", "r", 12, true},
		{"https://gitlab.example.com/group/sub/app/-/merge_requests/42", "gitlab", "group/sub", "app", 42, true},
		{"https://gitlab.com/g/p/-/merge_requests/7/", "gitlab", "g", "p", 7, true},
		{"https://example.com/not/pr/url", "", "", "", 0, false},
		{"javascript:alert(1)", "", "", "", 0, false},
	}
	for _, c := range cases {
		ref, err := ParsePRURL(c.in)
		if c.ok && err != nil {
			t.Fatalf("ParsePRURL(%q) 意外失败: %v", c.in, err)
		}
		if !c.ok {
			if err == nil {
				t.Fatalf("ParsePRURL(%q) 应失败", c.in)
			}
			continue
		}
		if ref.Forge != c.forge || ref.Owner != c.owner || ref.Repo != c.repo || ref.Number != c.num {
			t.Fatalf("ParsePRURL(%q) = %+v", c.in, ref)
		}
	}
}

func TestParseRepoRemote(t *testing.T) {
	cases := []struct {
		in    string
		forge string
		owner string
		name  string
	}{
		{"git@github.com:cli/cli.git", "github", "cli", "cli"},
		{"https://github.com/cli/cli.git", "github", "cli", "cli"},
		{"ssh://git@gitlab.example.com/group/sub/proj.git", "gitlab", "group/sub", "proj"},
	}
	for _, c := range cases {
		r, err := ParseRepoRemote(c.in)
		if err != nil || r.Forge != c.forge || r.Owner != c.owner || r.Name != c.name {
			t.Fatalf("ParseRepoRemote(%q) = %+v err=%v", c.in, r, err)
		}
	}
	// 非 GitHub/GitLab 远端返回 forge=""（不报错，供面板判断不显示 PR 页）
	r, err := ParseRepoRemote("https://gitee.com/o/r.git")
	if err != nil || r.Forge != "" {
		t.Fatalf("gitee 应为未识别 forge，got %+v err=%v", r, err)
	}
}

func TestMergeRejectsMissingHeadSHA(t *testing.T) {
	s := NewService(nil, nil)
	if err := s.Merge(t.Context(), PRRef{Forge: "github"}, "squash", "", false, false); err == nil {
		t.Fatal("缺少 head SHA 时必须拒绝合并")
	}
}

func TestExtractGHUserFormats(t *testing.T) {
	// gh 2.108 实际输出格式（stdout）
	modern := "github.com\n  ✓ Logged in to github.com account shuangji66 (/data/hosts.yml)\n  - Active account: true\n  - Git operations protocol: https\n"
	if got := extractGHUser(modern); got != "shuangji66" {
		t.Fatalf("modern extractGHUser = %q", got)
	}
	if got := extractGHProtocol(modern); got != "https" {
		t.Fatalf("extractGHProtocol = %q", got)
	}
	old := "Logged in to github.com as octocat (keyring)"
	if got := extractGHUser(old); got != "octocat" {
		t.Fatalf("old extractGHUser = %q", got)
	}
}
