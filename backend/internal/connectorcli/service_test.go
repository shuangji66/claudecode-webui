package connectorcli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/skills"
)

func TestLarkAccountParsingAndFlowURLFiltering(t *testing.T) {
	dir := t.TempDir()
	stateFlag := filepath.Join(t.TempDir(), "logged.flag")
	script := `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  if [ -f "` + stateFlag + `" ]; then
    echo '{"appId":"cli_abc","identities":{"user":{"status":"valid","available":true,"verified":true,"userName":"张三"}}}'
  else
    echo '{"appId":"cli_abc","identities":{"user":{"status":"missing","available":false,"verified":false}}}'
  fi
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  echo '{"event":"device_authorization","verification_uri_complete":"https://evil.example.com/phish"}'
  echo '{"event":"device_authorization","verification_uri_complete":"https://open.feishu.cn/page/auth?user_code=ABCD-1234"}'
  touch "` + stateFlag + `"
  exit 0
fi
`
	binDir := filepath.Join(dir, "versions", "9.9.9", "bin")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.WriteFile(filepath.Join(binDir, "lark-cli"), []byte(script), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"9.9.9"}`), 0o600)

	lark := clitool.New(clitool.ToolLark, dir)
	svc := New(Deps{Lark: lark, Skills: skills.New(t.TempDir()), ExecTimeout: 3 * time.Second})
	acc := svc.Account(context.Background(), ToolLark, true)
	if acc.State != "signed_out" || acc.AppID != "cli_abc" {
		t.Fatalf("initial account = %+v", acc)
	}

	if _, err := svc.StartFlow(ToolLark, "sign_in"); err != nil {
		t.Fatal(err)
	}
	// 并发再发起应报 ErrFlowRunning（若第一个已秒完则跳过）
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur := svc.FlowStatus(ToolLark)
		if cur != nil && cur.AuthURL != "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	cur := svc.FlowStatus(ToolLark)
	if cur == nil || cur.AuthURL != "https://open.feishu.cn/page/auth?user_code=ABCD-1234" {
		t.Fatalf("flow link should be whitelisted: %+v", cur)
	}
	if cur.UserCode != "ABCD-1234" {
		t.Fatalf("expected user code parsed, got %q", cur.UserCode)
	}

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur = svc.FlowStatus(ToolLark)
		if cur != nil && cur.Phase != "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cur == nil || cur.Phase != "done" {
		t.Fatalf("expected flow done, got %+v", cur)
	}
	// 完成后会自动写入 lark-cli 技能
	svc.SyncSkills()
	if _, err := os.Stat(filepath.Join(svc.deps.Skills.PersonalRoot(), "lark-cli", "SKILL.md")); err != nil {
		t.Fatalf("expected lark skill synced: %v", err)
	}
}

func TestDWSSignedOutAndSyncSkillsLifecycle(t *testing.T) {
	dir := t.TempDir()
	verDir := filepath.Join(dir, "versions", "1.2.3")
	binDir := filepath.Join(verDir, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	binPath := filepath.Join(binDir, "dws")
	script := `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "status" ]; then
  echo '{"authenticated":false,"reason":"not_logged_in"}'
  exit 0
fi
exit 1
`
	_ = os.WriteFile(binPath, []byte(script), 0o755)
	skSub := filepath.Join(verDir, "skills", "dingtalk-doc")
	_ = os.MkdirAll(skSub, 0o755)
	_ = os.WriteFile(filepath.Join(skSub, "SKILL.md"), []byte("---\ndescription: 钉钉文档读写\n---\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.2.3"}`), 0o600)

	dws := clitool.New(clitool.ToolDWS, dir)
	skillRoot := t.TempDir()
	skillMgr := skills.New(skillRoot)
	svc := New(Deps{DWS: dws, Skills: skillMgr})

	svc.SyncSkills()
	doc, err := skillMgr.Read(skills.ScopePersonal, "", "dws")
	if err != nil {
		t.Fatalf("expected dws skill written: %v", err)
	}
	if !strings.Contains(doc.Content, filepath.Join(dir, "current", "bin", "dws")) || !strings.Contains(doc.Content, "dingtalk-doc") || !strings.Contains(doc.Content, "--readonly") {
		t.Fatalf("skill content missing path/index/readonly: %s", doc.Content)
	}
	adds := svc.AddDirs()
	// 同时放行软链路径（<root>/current/skills）与解析后的真实版本目录，兼容 claude 内部 realpath 比对
	foundLink, foundReal := false, false
	for _, a := range adds {
		if a == filepath.Join(dir, "current", "skills") {
			foundLink = true
		}
		if r, _ := filepath.EvalSymlinks(a); r == filepath.Join(verDir, "skills") {
			foundReal = true
		}
	}
	if !foundLink || !foundReal {
		t.Fatalf("expected both link and real skills dir in AddDirs, got %v", adds)
	}
	acc := svc.Account(context.Background(), ToolDWS, true)
	if acc.State != "signed_out" {
		t.Fatalf("expected signed_out, got %+v", acc)
	}

	// 模拟用户手动删掉托管目录、自己又手建了同名目录：不带 marker 时卸载绝不误删
	_ = os.RemoveAll(filepath.Join(skillRoot, "dws"))
	_ = os.MkdirAll(filepath.Join(skillRoot, "dws"), 0o755)
	_ = os.WriteFile(filepath.Join(skillRoot, "dws", "SKILL.md"), []byte("user own skill"), 0o644)
	if err := dws.Remove(); err != nil {
		t.Fatal(err)
	}
	svc.SyncSkills()
	b, _ := os.ReadFile(filepath.Join(skillRoot, "dws", "SKILL.md"))
	if string(b) != "user own skill" {
		t.Fatalf("uninstall deleted a non-managed skill: %q", string(b))
	}
}

func TestAccountStatusCommandEnvDoesNotLeakSecrets(t *testing.T) {
	t.Setenv("LARKSUITE_CLI_USER_ACCESS_TOKEN", "super-secret-token")
	m := clitool.New(clitool.ToolLark, t.TempDir())
	joined := strings.Join(m.Env(), "\n")
	if strings.Contains(joined, "super-secret-token") {
		t.Fatal("user token env leaked into CLI env")
	}
}

func TestReadSkillDescriptionYAMLFoldedBlock(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "SKILL.md")
	body := "---\nname: dingtalk-aicard\ndescription: >\n  Create, edit, and validate DingTalk AI Card JSON files with native\n  DWS commands. Use for cards.\nmetadata:\n  version: 1\n---\nbody\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got := readSkillDescription(p)
	if !strings.HasPrefix(got, "Create, edit, and validate DingTalk AI Card") || strings.Contains(got, "metadata") {
		t.Fatalf("unexpected description: %q", got)
	}
}

func TestWeComLinkFlowProducesAuthURLWithoutOutputFile(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(t.TempDir(), "bound.flag")
	// 与 wecom-cli 1.3.6 不传 --output-qrcode 的真实行为一致：stdout 输出链接并轮询等待
	script := `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "show" ]; then
  if [ -f "` + flag + `" ]; then printf 'Status: authorized\nBot ID: b1\n'; else printf 'Status: unauthorized\n'; fi
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "init" ]; then
  echo "正在获取二维码..."
  echo "请打开二维码链接扫码: "
  echo "https://work.weixin.qq.com/ai/qc/gen?source=wecom_cli_external&scode=TEST123"
  echo "https://evil.example.com/phish"
  sleep 0.3
  touch "` + flag + `"
  exit 0
fi
exit 1
`
	binDir := filepath.Join(dir, "versions", "1.3.6", "bin")
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.WriteFile(filepath.Join(binDir, "wecom-cli"), []byte(script), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.3.6"}`), 0o600)

	skillRoot := t.TempDir()
	svc := New(Deps{WeCom: clitool.New(clitool.ToolWeCom, dir), Skills: skills.New(skillRoot), ExecTimeout: 3 * time.Second})
	acc := svc.Account(context.Background(), ToolWeCom, true)
	if acc.State != "signed_out" {
		t.Fatalf("expected signed_out, got %+v", acc)
	}

	if _, err := svc.StartFlow(ToolWeCom, "sign_in"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var cur *Flow
	for time.Now().Before(deadline) {
		cur = svc.FlowStatus(ToolWeCom)
		if cur != nil && cur.AuthURL != "" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cur == nil || cur.AuthURL != "https://work.weixin.qq.com/ai/qc/gen?source=wecom_cli_external&scode=TEST123" {
		t.Fatalf("expected whitelisted wecom auth url, got %+v", cur)
	}

	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur = svc.FlowStatus(ToolWeCom)
		if cur != nil && cur.Phase != "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cur == nil || cur.Phase != "done" {
		t.Fatalf("expected flow done, got %+v", cur)
	}
	svc.SyncSkills()
	doc, err := svc.deps.Skills.Read(skills.ScopePersonal, "", "wecom-cli")
	if err != nil || !strings.Contains(doc.Content, "853004") {
		t.Fatalf("wecom skill missing or incomplete: %v", err)
	}

	// sign_out 清除本地凭据
	if _, err := svc.StartFlow(ToolWeCom, "sign_out"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		cur = svc.FlowStatus(ToolWeCom)
		if cur != nil && cur.Phase != "running" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cur == nil || cur.Phase != "done" {
		t.Fatalf("expected sign_out done, got %+v", cur)
	}
}
