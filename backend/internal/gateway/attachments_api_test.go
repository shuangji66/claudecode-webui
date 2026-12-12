package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ccweb/backend/internal/attachstore"
)

// serverWithAttachments 造一个带草稿附件存储的测试服务器。
func serverWithAttachments(t *testing.T) *Server {
	t.Helper()
	srv, _ := newTestServer(t, "secret")
	srv.d.Attachments = attachstore.New(t.TempDir(), 0)
	return srv
}

// doAuthed 发一个带 Bearer token 的请求。
func doAuthed(t *testing.T, srv *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("序列化请求体: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer secret")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestPutDraftAttachment保存并取回(t *testing.T) {
	srv := serverWithAttachments(t)
	data := base64.StdEncoding.EncodeToString([]byte("图片字节"))
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "a.png", "media_type": "image/png", "data": data,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	var put struct {
		ID   string `json:"id"`
		Size int    `json:"size"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &put); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if put.ID == "" || !strings.HasPrefix(put.ID, "sha256:") {
		t.Fatalf("id = %q，应当是以 sha256: 开头的内容地址", put.ID)
	}

	rec = doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+put.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if got.Data != data {
		t.Fatalf("取回的字节与存入的不一致")
	}
}

func TestPutDraftAttachment需要鉴权(t *testing.T) {
	srv := serverWithAttachments(t)
	// 不带 token：必须 401。这条路由和别的 /api 一样挂在 s.authed 后面。
	req := httptest.NewRequest(http.MethodPost, "/api/attachments", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无 token = %d, want 401", rec.Code)
	}
}

func TestPutDraftAttachment拒绝不支持的媒体类型(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "x.zip", "media_type": "application/zip",
		"data": base64.StdEncoding.EncodeToString([]byte("zz")),
	})
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("zip = %d, want 415", rec.Code)
	}
}

func TestPutDraftAttachment拒绝超过单份上限(t *testing.T) {
	srv := serverWithAttachments(t)
	// 文本上限 1MB；给 1MB+1
	big := make([]byte, maxDraftTextBytes+1)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "big.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString(big),
	})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限 = %d, want 413", rec.Code)
	}
}

func TestPutDraftAttachment拒绝非UTF8文本(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "bin.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte{0xff, 0xfe, 0x00}),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非 UTF-8 = %d, want 400", rec.Code)
	}
}

func TestPutDraftAttachment缺少草稿键(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "  ", "name": "a.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte("hi")),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 key = %d, want 400", rec.Code)
	}
}

func TestGetDraftAttachment不存在(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+attachstore.Hash([]byte("nope")), nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("不存在的 id = %d, want 404", rec.Code)
	}
}

func TestDeleteDraftAttachment去掉引用(t *testing.T) {
	srv := serverWithAttachments(t)
	payload := map[string]any{
		"key": "s1", "name": "a.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte("hi")),
	}
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", payload)
	var put struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &put)

	rec = doAuthed(t, srv, http.MethodDelete, "/api/attachments", map[string]any{"key": "s1", "id": put.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d: %s", rec.Code, rec.Body.String())
	}
	// 最后一个引用没了，字节应当已经删掉
	rec = doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+put.ID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("删掉引用后 GET = %d, want 404", rec.Code)
	}
}

func TestRebindDraftAttachments搬迁引用(t *testing.T) {
	srv := serverWithAttachments(t)
	payload := map[string]any{
		"key": "ws:/w", "name": "a.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte("hi")),
	}
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", payload)
	var put struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &put)

	rec = doAuthed(t, srv, http.MethodPost, "/api/attachments/rebind", map[string]any{
		"from": "ws:/w", "to": "new-1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("rebind = %d: %s", rec.Code, rec.Body.String())
	}
	// 字节还在（目标键引着）
	if rec = doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+put.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("rebind 之后 GET = %d, want 200", rec.Code)
	}
	// 源键已经没有引用了：删掉它不会带走字节
	if rec = doAuthed(t, srv, http.MethodPost, "/api/attachments/drop?key=ws:/w", nil); rec.Code != http.StatusOK {
		t.Fatalf("drop = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+put.ID, nil); rec.Code != http.StatusOK {
		t.Fatalf("drop 源键之后 GET = %d, want 200", rec.Code)
	}
}

func TestDropDraftAttachments删掉一个键的全部引用(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "a.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte("hi")),
	})
	var put struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &put)

	rec = doAuthed(t, srv, http.MethodPost, "/api/attachments/drop?key=s1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("drop = %d: %s", rec.Code, rec.Body.String())
	}
	if rec = doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+put.ID, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("drop 之后 GET = %d, want 404", rec.Code)
	}
}

func TestDraftAttachment未装配时返回503(t *testing.T) {
	srv, _ := newTestServer(t, "secret")
	// 不设 d.Attachments：功能没启用
	rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+attachstore.Hash([]byte("x")), nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未装配 = %d, want 503", rec.Code)
	}
}

func TestDraftAttachment索引落在数据目录下(t *testing.T) {
	// 存储目录由装配层决定（<CCWEB_DATA_DIR>/attachments）；这条测试钉住的是
	// 「HTTP 层不自己算路径」——换目录只改 main.go 一处。
	dir := t.TempDir()
	store := attachstore.New(dir, 30*24*time.Hour)
	srv, _ := newTestServer(t, "secret")
	srv.d.Attachments = store
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": "s1", "name": "a.txt", "media_type": "text/plain",
		"data": base64.StdEncoding.EncodeToString([]byte("hi")),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d: %s", rec.Code, rec.Body.String())
	}
	if count, _, err := store.Stats(); err != nil || count != 1 {
		t.Fatalf("Stats = %d, %v；want 1 份", count, err)
	}
}

// putAttachment 传一份附件并返回它的内容地址。
func putAttachment(t *testing.T, srv *Server, key, name, mediaType, body string) string {
	t.Helper()
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments", map[string]any{
		"key": key, "name": name, "media_type": mediaType,
		"data": base64.StdEncoding.EncodeToString([]byte(body)),
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("Put = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	return out.ID
}

func TestListAttachments列出全部并分页(t *testing.T) {
	srv := serverWithAttachments(t)
	putAttachment(t, srv, "s1", "a.txt", "text/plain", "aaa")
	putAttachment(t, srv, "s1", "b.txt", "text/plain", "bb")
	putAttachment(t, srv, "s2", "c.txt", "text/plain", "c")

	rec := doAuthed(t, srv, http.MethodGet, "/api/attachments/all", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d: %s", rec.Code, rec.Body.String())
	}
	var page struct {
		Items      []attachstore.Meta `json:"items"`
		Total      int                `json:"total"`
		TotalCount int                `json:"total_count"`
		TotalBytes int64              `json:"total_bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	// 列的是全部字节，不分草稿键（设置页要看到这个目录里的一切）。
	if page.Total != 3 || len(page.Items) != 3 || page.TotalCount != 3 {
		t.Fatalf("total = %d / items = %d / total_count = %d，want 3", page.Total, len(page.Items), page.TotalCount)
	}
	if page.TotalBytes != 6 {
		t.Fatalf("total_bytes = %d，want 6", page.TotalBytes)
	}
	// **不回 data**：这个列表只画名字与大小，带 base64 会让一页变成几十 MB。
	for _, it := range page.Items {
		if it.ID == "" || it.Name == "" {
			t.Fatalf("条目缺字段: %+v", it)
		}
		if it.Created == 0 {
			t.Fatalf("条目缺上传时间: %+v", it)
		}
	}

	// 分页参数生效。
	rec = doAuthed(t, srv, http.MethodGet, "/api/attachments/all?offset=0&limit=2", nil)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if len(page.Items) != 2 || page.Total != 3 {
		t.Fatalf("limit = 2 时 items = %d / total = %d", len(page.Items), page.Total)
	}
}

func TestDeleteAttachments支持批量(t *testing.T) {
	srv := serverWithAttachments(t)
	a := putAttachment(t, srv, "s1", "a.txt", "text/plain", "aaa")
	b := putAttachment(t, srv, "s1", "b.txt", "text/plain", "bb")
	keep := putAttachment(t, srv, "s1", "c.txt", "text/plain", "c")

	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments/delete", map[string]any{
		"ids": []string{a, b},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Removed int `json:"removed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if out.Removed != 2 {
		t.Fatalf("removed = %d，want 2", out.Removed)
	}
	// 没删的还在。
	if rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+keep, nil); rec.Code != http.StatusOK {
		t.Fatalf("保留下来的那份取不到: %d", rec.Code)
	}
	// 删掉的那份取不到。
	if rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+a, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("删掉的那份仍然可取: %d", rec.Code)
	}
}

func TestDeleteAttachments空列表报400(t *testing.T) {
	srv := serverWithAttachments(t)
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments/delete", map[string]any{"ids": []string{"  "}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 ids = %d，want 400", rec.Code)
	}
}

func TestAttachmentsAll需要鉴权(t *testing.T) {
	srv := serverWithAttachments(t)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/attachments/all"},
		{http.MethodPost, "/api/attachments/delete"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(`{"ids":["x"]}`)))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized && rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s 没挂鉴权：%d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestPurgeDraftAttachments只清孤儿(t *testing.T) {
	srv := serverWithAttachments(t)
	// 草稿里还挂着的（有引用）：清理不能动它。
	kept := putAttachment(t, srv, "s1", "draft.txt", "text/plain", "draft")
	// 没有引用的：应当被清掉。`POST /api/attachments` 要求草稿键非空（那是「草稿」接口），
	// 所以这里直接用 store 造一条无引用字节——正是「上传成功但草稿被丢掉」那种。
	orphanData := []byte("orphan")
	orphan, err := srv.d.Attachments.Put("", "orphan.txt", "text/plain", orphanData)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments/purge", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d: %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Removed int   `json:"removed"`
		Bytes   int64 `json:"bytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("解析响应: %v", err)
	}
	if out.Removed != 1 || out.Bytes != 6 {
		t.Fatalf("removed = %d / bytes = %d，want 1 / 6", out.Removed, out.Bytes)
	}
	// 草稿里那份必须还在。
	if rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+kept, nil); rec.Code != http.StatusOK {
		t.Fatalf("有引用的那份被误删: %d", rec.Code)
	}
	if rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+orphan, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("孤儿没被删: %d", rec.Code)
	}
}

func TestPurgeDraftAttachments没有孤儿也返回成功(t *testing.T) {
	srv := serverWithAttachments(t)
	putAttachment(t, srv, "s1", "a.txt", "text/plain", "a")
	rec := doAuthed(t, srv, http.MethodPost, "/api/attachments/purge", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d", rec.Code)
	}
	var out struct {
		Removed int `json:"removed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Removed != 0 {
		t.Fatalf("removed = %d，want 0", out.Removed)
	}
}

// 发出去的文本附件必须活下来：它的路径进了消息正文，与转录同寿。
// 前端发送时会 Unref 掉草稿键，只有后端 Pin 的 `sent:` 引用能保住字节。
func Test发送的文本附件在前端Unref之后仍然存在(t *testing.T) {
	srv := serverWithAttachments(t)
	body := []byte("hello")
	id := attachstore.Hash(body)
	// 模拟前端上传（草稿键 s1）。
	putAttachment(t, srv, "s1", "a.txt", "text/plain", string(body))
	// 模拟发送时后端钉住。
	path, err := srv.d.Attachments.Pin(id, "a.txt", "text/plain", "s1", body)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	if path == "" {
		t.Fatal("Pin 应当返回可读路径")
	}
	// 模拟前端发送后释放草稿引用。
	rec := doAuthed(t, srv, http.MethodDelete, "/api/attachments", map[string]any{"key": "s1", "id": id})
	if rec.Code != http.StatusOK {
		t.Fatalf("unref = %d: %s", rec.Code, rec.Body.String())
	}
	// 字节必须还在（消息里那条路径要用）。
	if rec := doAuthed(t, srv, http.MethodGet, "/api/attachments?id="+id, nil); rec.Code != http.StatusOK {
		t.Fatalf("发出去的附件被删了，历史对话里的路径会 404: %d", rec.Code)
	}
	// 「清理草稿附件」不能碰它。
	rec = doAuthed(t, srv, http.MethodPost, "/api/attachments/purge", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("purge = %d", rec.Code)
	}
	var out struct {
		Removed int `json:"removed"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Removed != 0 {
		t.Fatalf("已发出的附件被清理了: removed = %d", out.Removed)
	}
}
