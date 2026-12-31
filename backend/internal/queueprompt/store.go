// Package queueprompt 持久化「待发送」队列：回合进行中用户排队、等本轮正常结束后自动投递的消息。
//
// 队列与投递都放在服务端（对齐 DSH 的宿主 inbox），理由：浏览器刷新、关标签或切到别的对话
// 都不能把「已经排好队的消息」弄丢或卡住；只有服务端收到本轮正常结束的 result 才负责发队首。
// 文件落在 CCWEB_DATA_DIR/queued_prompts.json，原子替换、权限 0600。
package queueprompt

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
)

const fileVersion = 1

// MaxItems 是单条对话的队列上限（与前端原 MAX_QUEUED 一致，防攒爆内存）。
const MaxItems = 8

// Attachment 是一条排队消息携带的附件引用。
// 正常路径只带内容地址 ID（`sha256:…`）；内联 Data 仅作老客户端兜底，入队时会先转存到附件存储。
type Attachment struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	ID        string `json:"id,omitempty"`
	Data      string `json:"data,omitempty"`
}

// Item 是队列里的一条待发送消息。字段名与前端 QueuedPrompt 一致。
type Item struct {
	ID          string       `json:"id"`
	Cwd         string       `json:"cwd,omitempty"`
	Text        string       `json:"text"`
	Attachments []Attachment `json:"attachments"`
	Label       string       `json:"label,omitempty"`
	TS          int64        `json:"ts"`
}

type storedFile struct {
	Version int               `json:"version"`
	Queues  map[string][]Item `json:"queues"`
}

// ErrFull 表示队列已满，新消息不能被静默丢掉。
var ErrFull = errors.New("queueprompt: 队列已满")

// ErrNotFound 表示目标队列项不存在。
var ErrNotFound = errors.New("queueprompt: 队列项不存在")

// Store 是带锁的内存态 + 原子写盘存储。
type Store struct {
	opMu sync.Mutex
	mu   sync.RWMutex
	path string
	cur  map[string][]Item
}

// Open 打开（或创建）持久化队列。文件不存在时返回空存储。
func Open(path string) (*Store, error) {
	s := &Store{path: path, cur: make(map[string][]Item)}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		var f storedFile
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("queueprompt: 解析 %s: %w", path, err)
		}
		for sid, items := range f.Queues {
			if cleaned := cleanItems(items); len(cleaned) > 0 {
				s.cur[sid] = cleaned
			}
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return nil, fmt.Errorf("queueprompt: 读取 %s: %w", path, err)
	}
	return s, nil
}

func cleanItems(items []Item) []Item {
	out := make([]Item, 0, len(items))
	for _, it := range items {
		if strings.TrimSpace(it.ID) == "" {
			continue
		}
		if strings.TrimSpace(it.Text) == "" && len(it.Attachments) == 0 {
			continue
		}
		if it.Attachments == nil {
			it.Attachments = []Attachment{}
		}
		if it.TS == 0 {
			it.TS = time.Now().UnixMilli()
		}
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func cloneItems(in []Item) []Item {
	out := make([]Item, len(in))
	for i, it := range in {
		c := it
		c.Attachments = append([]Attachment(nil), it.Attachments...)
		if c.Attachments == nil {
			c.Attachments = []Attachment{}
		}
		out[i] = c
	}
	return out
}

// List 返回某会话的全部待发送项（空时返回非 nil 空切片，方便 JSON 输出 `[]`）。
func (s *Store) List(sid string) []Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := cloneItems(s.cur[sid])
	if items == nil {
		items = []Item{}
	}
	return items
}

// Enqueue 追加到队尾。正文 trim 后为空且无附件时报错；超过 MaxItems 返回 ErrFull。
func (s *Store) Enqueue(sid string, item Item) ([]Item, error) {
	sid = strings.TrimSpace(sid)
	item.Text = strings.TrimSpace(item.Text)
	item.ID = strings.TrimSpace(item.ID)
	if sid == "" || item.ID == "" {
		return nil, errors.New("queueprompt: 会话 id 与队列项 id 不能为空")
	}
	if item.Text == "" && len(item.Attachments) == 0 {
		return nil, errors.New("queueprompt: 消息不能为空")
	}
	if item.TS == 0 {
		item.TS = time.Now().UnixMilli()
	}
	if item.Attachments == nil {
		item.Attachments = []Attachment{}
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cur := cloneItems(s.cur[sid])
	if len(cur) >= MaxItems {
		return nil, ErrFull
	}
	cur = append(cur, item)
	next := s.with(sid, cur)
	if err := s.save(next); err != nil {
		return nil, err
	}
	return cloneItems(cur), nil
}

// Update 就地修改某一项（保持位置不变）；正文与附件都清空等价于删除它。
func (s *Store) Update(sid, qid, text string, atts []Attachment) ([]Item, error) {
	text = strings.TrimSpace(text)
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cur := s.cur[sid]
	found := false
	nextList := make([]Item, 0, len(cur))
	for _, it := range cur {
		if it.ID != qid {
			nextList = append(nextList, it)
			continue
		}
		found = true
		if atts == nil {
			atts = it.Attachments
		}
		if text == "" && len(atts) == 0 {
			continue
		}
		if atts == nil {
			atts = []Attachment{}
		}
		it.Text = text
		it.Attachments = append([]Attachment(nil), atts...)
		nextList = append(nextList, it)
	}
	if !found {
		return nil, ErrNotFound
	}
	next := s.with(sid, nextList)
	if err := s.save(next); err != nil {
		return nil, err
	}
	return cloneItems(next[sid]), nil
}

// Remove 删除指定队列项。
func (s *Store) Remove(sid, qid string) ([]Item, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cur := s.cur[sid]
	nextList := make([]Item, 0, len(cur))
	for _, it := range cur {
		if it.ID != qid {
			nextList = append(nextList, it)
		}
	}
	next := s.with(sid, nextList)
	if err := s.save(next); err != nil {
		return nil, err
	}
	return cloneItems(next[sid]), nil
}

// PopHead 弹出队首用于投递；先落盘再写 stdin，进程在写 stdin 前崩掉也只丢这一条、不会把同一条发两遍。
func (s *Store) PopHead(sid string) (Item, bool, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cur := s.cur[sid]
	if len(cur) == 0 {
		return Item{}, false, nil
	}
	head := cur[0]
	next := s.with(sid, cur[1:])
	if err := s.save(next); err != nil {
		return Item{}, false, err
	}
	return head, true, nil
}

// PushHead 投递失败时把消息放回队首（不重复插入同 id）。
func (s *Store) PushHead(sid string, item Item) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	cur := s.cur[sid]
	for _, it := range cur {
		if it.ID == item.ID {
			return nil
		}
	}
	nextList := append([]Item{item}, cur...)
	next := s.with(sid, nextList)
	return s.save(next)
}

// Clear 清空某会话的队列。
func (s *Store) Clear(sid string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if len(s.cur[sid]) == 0 {
		return nil
	}
	return s.save(s.with(sid, nil))
}

// Rekey `/clear` 更换会话 id 时把队列搬到新 id；新 id 已有队列时不覆盖，只追加。
func (s *Store) Rekey(from, to string) error {
	if from == "" || to == "" || from == to {
		return nil
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	src := s.cur[from]
	if len(src) == 0 {
		return nil
	}
	next := s.with(from, nil)
	merged := append(cloneItems(src), next[to]...)
	next[to] = merged
	return s.save(next)
}

func (s *Store) with(sid string, items []Item) map[string][]Item {
	next := make(map[string][]Item, len(s.cur)+1)
	for k, v := range s.cur {
		next[k] = v
	}
	if len(items) == 0 {
		delete(next, sid)
	} else {
		next[sid] = cloneItems(items)
	}
	return next
}

func (s *Store) save(next map[string][]Item) error {
	if err := atomicfile.WriteJSON(s.path, storedFile{Version: fileVersion, Queues: next}, atomicfile.Options{
		MkdirPerm: 0o700,
		Perm:      0o600,
		Prefix:    ".queued-prompts-",
	}); err != nil {
		return fmt.Errorf("queueprompt: 写盘失败: %w", err)
	}
	s.mu.Lock()
	s.cur = next
	s.mu.Unlock()
	return nil
}
