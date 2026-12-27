package connectorcli

import (
	"strings"
	"testing"
)

func TestExtractFlowFailureFromDwsOrgNotEnabledStderr(t *testing.T) {
	// 按 dws 源码 internal/auth/device_flow.go Step 4 的打印格式还原
	lines := []string{
		"● Step 1: 请求设备授权码...",
		"https://login.dingtalk.com/oauth2/device/verify.htm?caller=dws&user_code=XXXX",
		"● Step 2: 等待用户授权...",
		"  ● [1] 轮询中... (5s) 等待用户授权...",
		"● Step 3: 使用授权码换取 Access Token...",
		"● Step 4: 检查组织 CLI 授权状态...",
		"",
		"⚠️  您暂无 CLI 数据访问权限",
		"   当前组织未授权您通过 CLI 访问个人数据。",
		"",
		"   组织主管理员：王管理员",
		"   请联系组织主管理员开启后重新登录。",
		"",
		"   管理员操作入口：https://open-dev.dingtalk.com/fe/climanagement",
		"",
		"{",
		`  "error": {`,
		`    "category": "auth",`,
		`    "code": 4,`,
		`    "message": "device authorization failed: 您暂无 CLI 数据访问权限，请联系管理员开启"`,
		`  }`,
		"}",
	}
	tail := strings.Join(lines[len(lines)-7:], "\n")
	msg := extractFlowFailure(ToolDWS, tail, lines)
	if !strings.Contains(msg, "您暂无 CLI 数据访问权限") || !strings.Contains(msg, "管理员") {
		t.Fatalf("expected human-readable denial reason, got: %q", msg)
	}
	if strings.Contains(msg, "轮询中") || strings.Contains(msg, "Step 1") {
		t.Fatalf("noise lines should not leak: %q", msg)
	}
	if u := extractAdminURL(lines); u != "https://open-dev.dingtalk.com/fe/climanagement" {
		t.Fatalf("expected admin URL extracted, got %q", u)
	}
}

func TestExtractFlowFailureChannelRequired(t *testing.T) {
	lines := []string{
		"⚠️  当前组织已开启渠道管控",
		"   请升级到最新版本的 CLI 后重试。",
		`{"error":{"category":"auth","message":"device authorization failed: 当前组织已开启渠道管控，请升级到最新版本的 CLI 后重试"}}`,
	}
	msg := extractFlowFailure(ToolDWS, strings.Join(lines, "\n"), lines)
	if !strings.Contains(msg, "渠道管控") {
		t.Fatalf("expected channel control message, got %q", msg)
	}
}

func TestScrubSecretsInError(t *testing.T) {
	lines := []string{`{"error":{"message":"login failed, access_token=abcdefghijklmnop12345 expired"}}`}
	msg := extractFlowFailure(ToolDWS, strings.Join(lines, "\n"), lines)
	if strings.Contains(msg, "abcdefghijklmnop12345") {
		t.Fatalf("token leaked in diagnostic message: %q", msg)
	}
}

func TestExtractFlowFailureParsesStdoutPermissionErrorJSON(t *testing.T) {
	raw := `{
  "error": {
    "type": "PermissionError",
    "code": 893006,
    "message": "目标路径被安全策略保护（命中路径 deny 清单项），禁止访问: /some/dir/qr.png"
  }
}`
	msg := extractFlowFailure(ToolWeCom, raw, strings.Split(raw, "\n"))
	if !strings.Contains(msg, "目标路径被安全策略保护") {
		t.Fatalf("expected permission error surfaced, got %q", msg)
	}
}
