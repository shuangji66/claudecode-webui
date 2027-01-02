package webhook

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreCRUDAndSecretMask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "webhooks.json")
	st, err := openStore(path)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	w, err := st.Add(Input{
		Name:            "运营通知",
		URL:             "https://example.com/hook",
		Secret:          "super-secret-value",
		Events:          []string{EventRunCompleted, EventUserMessageCreated, EventRunCompleted},
		Retries:         3,
		IncludeContent:  true,
		IncludeUserText: false,
		AllowPrivate:    false,
		Enabled:         true,
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if w.ID == "" || w.Secret != "super-secret-value" {
		t.Fatalf("Add 结果异常: %+v", w)
	}
	// 事件去重并按固定顺序排列。
	wantEvents := []string{EventUserMessageCreated, EventRunCompleted}
	if strings.Join(w.Events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("Events = %v, want %v", w.Events, wantEvents)
	}
	pub := w.Public()
	if !pub.SecretSet || pub.SecretMask == "" || pub.SecretMask == "super-secret-value" {
		t.Fatalf("Public 密钥脱敏异常: %+v", pub)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取落盘文件: %v", err)
	}
	if !strings.Contains(string(raw), "super-secret-value") {
		t.Fatalf("配置应落盘（0600 文件内保留密钥）")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，得到 %v", info.Mode().Perm())
	}

	// 更新时不带密钥（空串）= 保留旧密钥。
	updated, err := st.Update(w.ID, Input{
		Name:    "改名",
		URL:     w.URL,
		Events:  []string{EventRunFailed},
		Retries: 0,
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Secret != "super-secret-value" {
		t.Fatalf("空密钥更新不应清空已有密钥，得到 %q", updated.Secret)
	}
	if updated.Name != "改名" || len(updated.Events) != 1 || updated.Events[0] != EventRunFailed {
		t.Fatalf("Update 未生效: %+v", updated)
	}

	// 显式清除密钥。
	cleared, err := st.Update(w.ID, Input{
		Name:        "改名",
		URL:         w.URL,
		ClearSecret: true,
		Events:      []string{EventRunFailed},
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("Update clear: %v", err)
	}
	if cleared.Secret != "" {
		t.Fatalf("ClearSecret 后密钥应为空，得到 %q", cleared.Secret)
	}

	// 重开文件仍在。
	st2, err := openStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	list := st2.List()
	if len(list) != 1 || list[0].ID != w.ID || list[0].Name != "改名" {
		t.Fatalf("重开后数据异常: %+v", list)
	}

	if err := st2.Delete(w.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := st2.Delete(w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound，得到 %v", err)
	}
}

func TestNormalizeInputValidation(t *testing.T) {
	ok := Input{Name: "n", URL: "https://example.com/h", Events: []string{EventRunStarted}, Retries: 0}
	if _, err := normalizeInput(ok); err != nil {
		t.Fatalf("合法输入被拒: %v", err)
	}
	// 本机测试接收器的虚拟地址是唯一允许的非 http(s) 地址。
	ok.URL = TestInboxURL
	if _, err := normalizeInput(ok); err != nil {
		t.Fatalf("测试接收器地址被拒: %v", err)
	}
	cases := []struct {
		name string
		mod  func(*Input)
	}{
		{"空名称", func(in *Input) { in.Name = " " }},
		{"非 http 协议", func(in *Input) { in.URL = "ftp://example.com/h" }},
		{"没有主机", func(in *Input) { in.URL = "https:///h" }},
		{"带用户名密码", func(in *Input) { in.URL = "https://u:p@example.com/h" }},
		{"没有事件", func(in *Input) { in.Events = nil }},
		{"未知事件", func(in *Input) { in.Events = []string{"nope"} }},
		{"重试越界", func(in *Input) { in.Retries = MaxRetries + 1 }},
	}
	for _, tc := range cases {
		in := Input{Name: "n", URL: "https://example.com/h", Events: []string{EventRunStarted}}
		tc.mod(&in)
		if _, err := normalizeInput(in); err == nil {
			t.Fatalf("用例 %s 应该报错", tc.name)
		}
	}
}

func TestStoreSanitizeLoaded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "webhooks.json")
	raw := `{"webhooks":[
		{"id":"a","name":"ok","url":"https://example.com/h","events":["run.started","bogus"],"retries":99},
		{"id":"a","name":"dup","url":"https://example.com/h","events":["run.started"]},
		{"id":"","name":"no-id","url":"https://example.com/h","events":["run.started"]},
		{"id":"b","name":"bad-url","url":"","events":["run.started"]}
	]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(path)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	list := st.List()
	if len(list) != 1 || list[0].ID != "a" || list[0].Retries != DefaultRetries {
		t.Fatalf("脏数据清理异常: %+v", list)
	}
	if len(list[0].Events) != 1 || list[0].Events[0] != EventRunStarted {
		t.Fatalf("未知事件应被清掉: %+v", list[0].Events)
	}
}

func TestPublicJSONNeverContainsPlainSecret(t *testing.T) {
	w := Webhook{ID: "w1", Name: "n", URL: "https://example.com/h", Secret: "TOP-SECRET-VALUE", Events: []string{EventRunStarted}, Enabled: true}
	b, err := json.Marshal(w.Public())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "TOP-SECRET-VALUE") {
		t.Fatalf("对外视图泄漏了明文密钥: %s", b)
	}
}
