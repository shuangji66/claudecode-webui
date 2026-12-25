package forge

import "testing"

func TestExtractFromBashToolResult_CreateAndView(t *testing.T) {
	cmd := `gh pr create --title "fix gateway" --body "closes #7"`
	out := "https://github.com/shuangji66/claudecode-webui/pull/17\n"
	urls, origins, branches := ExtractFromBashToolResult(cmd, false, out)
	if len(urls) != 1 || urls[0] != "https://github.com/shuangji66/claudecode-webui/pull/17" {
		t.Fatalf("urls = %#v", urls)
	}
	if origins[0] != OriginCreated {
		t.Fatalf("origin = %v", origins[0])
	}
	if len(branches) != 0 {
		t.Fatalf("branches = %#v", branches)
	}

	// 正文里提到别的 PR URL 不算：必须命令里真有 gh pr / glab mr 动作
	u2, _, _ := ExtractFromBashToolResult(`echo "see https://github.com/o/r/pull/99"`, false, "see https://github.com/o/r/pull/99")
	if len(u2) != 0 {
		t.Fatalf("non-pr command should not bind, got %v", u2)
	}
}

func TestExtractFromBashToolResult_GitPushBranches(t *testing.T) {
	out := "To https://github.com/shuangji66/claudecode-webui.git\n   abc1234..def5678  pr/06-gateway-fnos -> pr/06-gateway-fnos\n ! [remote rejected] bad -> bad (protected branch)\n"
	_, _, branches := ExtractFromBashToolResult("git push -u origin pr/06-gateway-fnos", false, out)
	if len(branches) != 1 || branches[0] != "pr/06-gateway-fnos" {
		t.Fatalf("branches = %#v", branches)
	}
}
