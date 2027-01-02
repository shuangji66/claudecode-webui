package webhook

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPayloadForPrivacyToggles(t *testing.T) {
	ev := Event{
		ID:             "e1",
		Type:           EventUserMessageCreated,
		CreatedAt:      1700000000000,
		ConversationID: "c1",
		Data:           map[string]any{"message_id": "m1", "source": "web"},
		UserText:       "用户输入",
		Content:        map[string]any{"result": "模型回答"},
	}

	payload, _ := json.Marshal(ev.PayloadFor(false, false))
	var base map[string]any
	if err := json.Unmarshal(payload, &base); err != nil {
		t.Fatal(err)
	}
	data := base["data"].(map[string]any)
	if _, ok := data["text"]; ok {
		t.Fatalf("默认不应包含用户文本: %s", payload)
	}
	if _, ok := data["result"]; ok {
		t.Fatalf("默认不应包含回复内容: %s", payload)
	}
	if data["message_id"] != "m1" || base["conversation_id"] != "c1" {
		t.Fatalf("元数据缺失: %s", payload)
	}

	withUser, _ := json.Marshal(ev.PayloadFor(false, true))
	if !strings.Contains(string(withUser), "用户输入") || strings.Contains(string(withUser), "模型回答") {
		t.Fatalf("include_user_text 只应包含用户文本: %s", withUser)
	}
	withContent, _ := json.Marshal(ev.PayloadFor(true, false))
	if !strings.Contains(string(withContent), "模型回答") || strings.Contains(string(withContent), "用户输入") {
		t.Fatalf("include_content 只应包含回复内容: %s", withContent)
	}
	both, _ := json.Marshal(ev.PayloadFor(true, true))
	if !strings.Contains(string(both), "用户输入") || !strings.Contains(string(both), "模型回答") {
		t.Fatalf("两个开关都开应包含全部内容: %s", both)
	}
}

func TestTruncateTextDoesNotSplitUTF8(t *testing.T) {
	s := strings.Repeat("中", 20) // 每个字 3 字节
	got := TruncateText(s, 7)
	if !strings.HasSuffix(got, "…（已截断）") {
		t.Fatalf("缺少截断标记: %q", got)
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("截断切出了非法 UTF-8: %q", got)
	}
	if len(strings.TrimSuffix(got, "…（已截断）")) > 7 {
		t.Fatalf("截断后超过上限: %d 字节", len(got))
	}
	if TruncateText("短", 100) != "短" {
		t.Fatal("未超上限不应截断")
	}
}

func TestTruncateJSONKeepsValidJSON(t *testing.T) {
	small := json.RawMessage(`{"a":1}`)
	if got := TruncateJSON(small, 100); string(got) != string(small) {
		t.Fatalf("小 JSON 应原样保留: %s", got)
	}
	big := json.RawMessage(`{"a":"` + strings.Repeat("x", 100) + `"}`)
	got := TruncateJSON(big, 20)
	var obj map[string]any
	if err := json.Unmarshal(got, &obj); err != nil {
		t.Fatalf("截断后必须是合法 JSON: %v / %s", err, got)
	}
	if obj["truncated"] != true {
		t.Fatalf("截断标记缺失: %s", got)
	}
	if TruncateJSON(nil, 20) != nil {
		t.Fatal("空 JSON 应返回 nil")
	}
}

func TestSignBodyKnownVector(t *testing.T) {
	got := signBody("secret", 1700000000, []byte(`{"hello":"world"}`))
	want := "654f06c856baf080af3fa272934823257a542d35cf1f88099338f850a60601a4"
	if got != want {
		t.Fatalf("signBody = %q, want %q", got, want)
	}
}
