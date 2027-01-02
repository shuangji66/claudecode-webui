package webhook

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ccweb/backend/internal/atomicfile"
	"ccweb/backend/internal/settings"
)

// 与界面/接口共用的字段上限。
const (
	MaxNameLen     = 120
	MaxURLLen      = 2048
	MaxSecretLen   = 256
	MaxWebhooks    = 50
	MinRetries     = 0
	MaxRetries     = 10
	DefaultRetries = 3
	// TestInboxURL 是本机测试接收器的虚拟地址：不发起网络请求，事件直接写进
	// 进程内的测试收件箱。用虚拟地址而不是再开一个 HTTP 监听端口，守住
	// 「入口只有 unix socket 与一个 TCP 端口」的约定。
	TestInboxURL = "ccweb://inbox"
)

// ErrNotFound 表示 Webhook 不存在。
var ErrNotFound = errors.New("webhook: 不存在")

// Webhook 是一条订阅配置。
type Webhook struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
	// Events 是订阅的事件类型集合。
	Events          []string `json:"events"`
	Retries         int      `json:"retries"`
	IncludeContent  bool     `json:"include_content"`
	IncludeUserText bool     `json:"include_user_text"`
	// AllowPrivate 打开后允许投递到私网 / 本机地址（默认只允许公网）。
	AllowPrivate bool      `json:"allow_private"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Input 是新增 / 修改时提交的字段。
type Input struct {
	Name            string
	URL             string
	Secret          string
	ClearSecret     bool
	Events          []string
	Retries         int
	IncludeContent  bool
	IncludeUserText bool
	AllowPrivate    bool
	Enabled         bool
}

// PublicStatus 是运行时状态（不落盘，进程重启归零）。
type PublicStatus struct {
	State          string     `json:"state,omitempty"` // idle / ok / failing
	Pending        int        `json:"pending"`
	Delivered      int        `json:"delivered"`
	Failed         int        `json:"failed"`
	Dropped        int        `json:"dropped"`
	LastAttemptAt  *time.Time `json:"last_attempt_at,omitempty"`
	LastStatusCode int        `json:"last_status_code,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
}

// PublicWebhook 是对外视图：密钥只给「有没有」与脱敏串，绝不回传明文。
type PublicWebhook struct {
	ID              string       `json:"id"`
	Name            string       `json:"name"`
	URL             string       `json:"url"`
	Events          []string     `json:"events"`
	Retries         int          `json:"retries"`
	IncludeContent  bool         `json:"include_content"`
	IncludeUserText bool         `json:"include_user_text"`
	AllowPrivate    bool         `json:"allow_private"`
	Enabled         bool         `json:"enabled"`
	SecretSet       bool         `json:"secret_set"`
	SecretMask      string       `json:"secret_mask,omitempty"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       time.Time    `json:"updated_at"`
	Status          PublicStatus `json:"status"`
}

// config 是 webhooks.json 的文件形状。
type config struct {
	Webhooks []Webhook `json:"webhooks"`
}

// Store 是 Webhook 配置的持久化存储：内存态 + 整份原子落盘（与 bot/schedule 同形）。
type Store struct {
	mu      sync.RWMutex
	writeMu sync.Mutex
	path    string
	cfg     config
}

// openStore 读取配置文件；文件不存在时返回空配置（不是错误）。
func openStore(path string) (*Store, error) {
	s := &Store{path: path}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &s.cfg); err != nil {
			return nil, fmt.Errorf("webhook: 解析 %s: %w", path, err)
		}
		s.sanitizeLoaded()
	case errors.Is(err, os.ErrNotExist):
		// 首次启动：没有 Webhook。
	default:
		return nil, fmt.Errorf("webhook: 读取 %s: %w", path, err)
	}
	return s, nil
}

// Path 返回配置文件路径。
func (s *Store) Path() string { return s.path }

// sanitizeLoaded 清理从磁盘读回来的脏数据：重复 id、未知事件、越界重试次数等。
// 不因为一条坏记录让整个应用起不来。
func (s *Store) sanitizeLoaded() {
	out := make([]Webhook, 0, len(s.cfg.Webhooks))
	seen := make(map[string]bool, len(s.cfg.Webhooks))
	for _, w := range s.cfg.Webhooks {
		w.ID = strings.TrimSpace(w.ID)
		w.Name = strings.TrimSpace(w.Name)
		w.URL = strings.TrimSpace(w.URL)
		if w.ID == "" || seen[w.ID] || w.Name == "" || w.URL == "" {
			continue
		}
		seen[w.ID] = true
		if w.Retries < MinRetries || w.Retries > MaxRetries {
			w.Retries = DefaultRetries
		}
		w.Events = canonicalEvents(w.Events)
		if w.Events == nil {
			w.Events = []string{}
		}
		out = append(out, w)
	}
	s.cfg.Webhooks = out
}

// canonicalEvents 去重并按 EventTypes 的固定顺序输出；未知事件被忽略。
func canonicalEvents(in []string) []string {
	set := make(map[string]bool, len(in))
	for _, e := range in {
		e = strings.TrimSpace(e)
		if eventKnown(e) {
			set[e] = true
		}
	}
	out := make([]string, 0, len(set))
	for _, e := range EventTypes {
		if set[e] {
			out = append(out, e)
		}
	}
	return out
}

// ValidateInput 校验并规范化输入（供 Store 与测试共用）。
func normalizeInput(in Input) (Input, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return in, errors.New("名称不能为空")
	}
	if utf8.RuneCountInString(name) > MaxNameLen {
		return in, fmt.Errorf("名称最多 %d 个字符", MaxNameLen)
	}
	rawURL := strings.TrimSpace(in.URL)
	if rawURL == "" {
		return in, errors.New("接收地址不能为空")
	}
	if len(rawURL) > MaxURLLen {
		return in, fmt.Errorf("接收地址最多 %d 个字节", MaxURLLen)
	}
	if rawURL != TestInboxURL {
		u, err := neturl.Parse(rawURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return in, errors.New("接收地址必须是 http:// 或 https:// 地址（或使用本机测试接收器）")
		}
		if u.User != nil {
			return in, errors.New("接收地址里不要带用户名密码，请改用签名密钥")
		}
	}
	secret := strings.TrimSpace(in.Secret)
	if len(secret) > MaxSecretLen {
		return in, fmt.Errorf("签名密钥最多 %d 个字节", MaxSecretLen)
	}
	events := canonicalEvents(in.Events)
	if len(events) == 0 {
		return in, errors.New("至少选择一个事件")
	}
	if in.Retries < MinRetries || in.Retries > MaxRetries {
		return in, fmt.Errorf("重试次数必须在 %d–%d 之间", MinRetries, MaxRetries)
	}
	in.Name = name
	in.URL = rawURL
	in.Secret = secret
	in.Events = events
	return in, nil
}

// List 返回全部 Webhook 的副本。
func (s *Store) List() []Webhook {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Webhook, 0, len(s.cfg.Webhooks))
	for _, w := range s.cfg.Webhooks {
		out = append(out, cloneWebhook(w))
	}
	return out
}

// Get 按 id 取一条（副本）。
func (s *Store) Get(id string) (Webhook, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, w := range s.cfg.Webhooks {
		if w.ID == id {
			return cloneWebhook(w), true
		}
	}
	return Webhook{}, false
}

func cloneWebhook(w Webhook) Webhook {
	w.Events = append([]string{}, w.Events...)
	return w
}

// Add 新增一条 Webhook。
func (s *Store) Add(in Input) (Webhook, error) {
	norm, err := normalizeInput(in)
	if err != nil {
		return Webhook{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.RLock()
	next := config{Webhooks: make([]Webhook, 0, len(s.cfg.Webhooks)+1)}
	for _, w := range s.cfg.Webhooks {
		next.Webhooks = append(next.Webhooks, cloneWebhook(w))
	}
	s.mu.RUnlock()

	if len(next.Webhooks) >= MaxWebhooks {
		return Webhook{}, fmt.Errorf("Webhook 数量已达上限 %d 条", MaxWebhooks)
	}
	now := time.Now().UTC()
	w := Webhook{
		ID:              newID(),
		Name:            norm.Name,
		URL:             norm.URL,
		Secret:          norm.Secret,
		Events:          norm.Events,
		Retries:         norm.Retries,
		IncludeContent:  norm.IncludeContent,
		IncludeUserText: norm.IncludeUserText,
		AllowPrivate:    norm.AllowPrivate,
		Enabled:         norm.Enabled,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	next.Webhooks = append(next.Webhooks, w)
	if err := atomicfile.WriteJSON(s.path, next, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o700, Prefix: ".webhooks-"}); err != nil {
		return Webhook{}, fmt.Errorf("webhook: 保存配置: %w", err)
	}
	s.mu.Lock()
	s.cfg = next
	s.mu.Unlock()
	return cloneWebhook(w), nil
}

// Update 修改一条 Webhook。
//
// Secret 的语义与 IM 机器人一致：空串 = 不修改（前端编辑时不会回填明文）；
// ClearSecret = 显式清空已保存的密钥。
func (s *Store) Update(id string, in Input) (Webhook, error) {
	norm, err := normalizeInput(in)
	if err != nil {
		return Webhook{}, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.RLock()
	next := config{Webhooks: make([]Webhook, 0, len(s.cfg.Webhooks))}
	for _, w := range s.cfg.Webhooks {
		next.Webhooks = append(next.Webhooks, cloneWebhook(w))
	}
	s.mu.RUnlock()

	idx := -1
	for i := range next.Webhooks {
		if next.Webhooks[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Webhook{}, ErrNotFound
	}
	cur := &next.Webhooks[idx]
	cur.Name = norm.Name
	cur.URL = norm.URL
	cur.Events = norm.Events
	cur.Retries = norm.Retries
	cur.IncludeContent = norm.IncludeContent
	cur.IncludeUserText = norm.IncludeUserText
	cur.AllowPrivate = norm.AllowPrivate
	cur.Enabled = norm.Enabled
	cur.UpdatedAt = time.Now().UTC()
	if in.ClearSecret {
		cur.Secret = ""
	} else if norm.Secret != "" {
		cur.Secret = norm.Secret
	}
	updated := cloneWebhook(*cur)
	if err := atomicfile.WriteJSON(s.path, next, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o700, Prefix: ".webhooks-"}); err != nil {
		return Webhook{}, fmt.Errorf("webhook: 保存配置: %w", err)
	}
	s.mu.Lock()
	s.cfg = next
	s.mu.Unlock()
	return updated, nil
}

// Delete 删除一条 Webhook。
func (s *Store) Delete(id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.mu.RLock()
	next := config{Webhooks: make([]Webhook, 0, len(s.cfg.Webhooks))}
	found := false
	for _, w := range s.cfg.Webhooks {
		if w.ID == id {
			found = true
			continue
		}
		next.Webhooks = append(next.Webhooks, cloneWebhook(w))
	}
	s.mu.RUnlock()
	if !found {
		return ErrNotFound
	}
	if err := atomicfile.WriteJSON(s.path, next, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o700, Prefix: ".webhooks-"}); err != nil {
		return fmt.Errorf("webhook: 保存配置: %w", err)
	}
	s.mu.Lock()
	s.cfg = next
	s.mu.Unlock()
	return nil
}

// Public 构造对外视图（不含明文密钥）。
func (w Webhook) Public() PublicWebhook {
	return PublicWebhook{
		ID:              w.ID,
		Name:            w.Name,
		URL:             w.URL,
		Events:          append([]string{}, w.Events...),
		Retries:         w.Retries,
		IncludeContent:  w.IncludeContent,
		IncludeUserText: w.IncludeUserText,
		AllowPrivate:    w.AllowPrivate,
		Enabled:         w.Enabled,
		SecretSet:       w.Secret != "",
		SecretMask:      settings.Mask(w.Secret),
		CreatedAt:       w.CreatedAt,
		UpdatedAt:       w.UpdatedAt,
	}
}

// newID 生成一个 Webhook id（不参与安全判定，随机唯一即可）。
func newID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("wh_%x", time.Now().UnixNano())
	}
	return "wh_" + hex.EncodeToString(b[:])
}
