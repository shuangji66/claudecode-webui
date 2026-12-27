package connectorcli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccweb/backend/internal/clitool"
)

func TestSandboxReadonlyAllowRulesGateAndDenyWrites(t *testing.T) {
	larkDir := t.TempDir()
	// 先写好 state.json 与二进制，再 New Manager（自动 loadState），避免给生产代码加测试专用方法
	_ = os.MkdirAll(filepath.Join(larkDir, "versions", "9.9.9", "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(larkDir, "versions", "9.9.9", "bin", "lark-cli"), []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(filepath.Join(larkDir, "state.json"), []byte(`{"version":"9.9.9"}`), 0o600)
	emptyLark := clitool.New(clitool.ToolLark, t.TempDir())
	svc := New(Deps{Lark: emptyLark})
	if got := svc.SandboxReadonlyAllowRules(true); len(got) != 0 {
		t.Fatalf("expected no rules for uninstalled CLI, got %v", got)
	}
	if got := svc.SandboxReadonlyAllowRules(false); len(got) != 0 {
		t.Fatalf("sandbox disabled must return zero rules, got %v", got)
	}

	// 伪造 lark-cli 已安装：规则必须全部形如 Bash(<bin> <prefix>:*)，且不得包含写动词
	svc = New(Deps{Lark: clitool.New(clitool.ToolLark, larkDir)})
	rules := svc.SandboxReadonlyAllowRules(true)
	if len(rules) == 0 {
		t.Fatal("expected rules for installed lark-cli")
	}
	for _, r := range rules {
		if !strings.HasPrefix(r, "Bash(") || !strings.HasSuffix(r, ":*)") {
			t.Fatalf("rule missing colon-star suffix (won't match subcommand args): %s", r)
		}
		lower := strings.ToLower(r)
		for _, w := range []string{"send", "create", "update", "delete", "logout", "remove"} {
			if strings.Contains(lower, w) {
				t.Fatalf("write verb %q found in read-only rule: %s", w, r)
			}
		}
	}
}

func TestConnectWeComBotDoesNotLeakSecret(t *testing.T) {
	dir := t.TempDir()
	secret := "topsecretVALUE987654"
	binDir := filepath.Join(dir, "versions", "1.3.6", "bin")
	_ = os.MkdirAll(binDir, 0o755)
	// 模拟服务端拒绝并回显了 secret 的场景：面板返回给前端的 error 也必须把它替换掉
	script := `#!/bin/sh
if [ "$1" = "auth" ] && [ "$2" = "show" ]; then
  printf 'Status: unauthorized\n'
  exit 0
fi
if [ "$1" = "auth" ] && [ "$2" = "init" ]; then
  echo '{"error":{"message":"invalid secret ` + secret + ` rejected"}}' >&2
  exit 1
fi
`
	_ = os.WriteFile(filepath.Join(binDir, "wecom-cli"), []byte(script), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.3.6"}`), 0o600)
	svc := New(Deps{WeCom: clitool.New(clitool.ToolWeCom, dir), ExecTimeout: 3 * time.Second})
	f, err := svc.ConnectWeComBot(context.Background(), "bot123", secret)
	if err != nil {
		t.Fatal(err)
	}
	if f.Phase != "error" || strings.Contains(f.Error, secret) {
		t.Fatalf("secret leaked or wrong phase: %+v", f)
	}
}

func TestRunWeComDoctorScrubsPaths(t *testing.T) {
	dir := t.TempDir()
	binDir := filepath.Join(dir, "versions", "1.3.6", "bin")
	_ = os.MkdirAll(binDir, 0o755)
	script := `#!/bin/sh
out=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--out" ]; then out="$a"; fi
  prev="$a"
done
cat > "$out" <<'JSON'
{"summary":{"pass":2,"fail":1,"skip":0},"checks":[
 {"id":"c1","group":"env","status":"PASS","detail":"ok"},
 {"id":"fs1","group":"fs","status":"FAIL","detail":"cannot write /home/user/private/dir/file.enc: permission denied"}
]}
JSON
`
	_ = os.WriteFile(filepath.Join(binDir, "wecom-cli"), []byte(script), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.3.6"}`), 0o600)
	svc := New(Deps{WeCom: clitool.New(clitool.ToolWeCom, dir)})
	res, err := svc.RunWeComDoctor(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "/home/user/private") {
		t.Fatalf("doctor detail leaked filesystem paths: %s", string(b))
	}
}
