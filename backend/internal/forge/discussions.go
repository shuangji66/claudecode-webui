package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrDiscussionsDisabled 表示仓库没有开启 GitHub Discussions（CLI 报错原文被归一到这句）。
var ErrDiscussionsDisabled = errors.New("该仓库未开启 GitHub Discussions")

// DiscussionRef 是一个 GitHub Discussion 引用（GitLab 没有对等产品，不支持）。
type DiscussionRef struct {
	Forge  string `json:"forge"` // github
	Host   string `json:"host"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

func (r DiscussionRef) Key() string {
	return strings.ToLower(fmt.Sprintf("discussion|%s|%s|%s/%s|%d", r.Forge, r.Host, r.Owner, r.Repo, r.Number))
}

func (r DiscussionRef) repoSlug() string { return r.Owner + "/" + r.Repo }

// DiscussionListItem 是讨论列表里的轻量条目。
type DiscussionListItem struct {
	Ref       DiscussionRef `json:"ref"`
	Title     string        `json:"title"`
	State     string        `json:"state"` // OPEN / CLOSED
	Category  string        `json:"category,omitempty"`
	Author    string        `json:"author,omitempty"`
	Answered  bool          `json:"answered,omitempty"`
	Labels    []string      `json:"labels,omitempty"`
	UpdatedAt string        `json:"updated_at,omitempty"`
}

// DiscussionDetail 是讨论详情（正文与元数据；评论单独按需读取）。
type DiscussionDetail struct {
	Ref            DiscussionRef `json:"ref"`
	Title          string        `json:"title"`
	Body           string        `json:"body,omitempty"`
	State          string        `json:"state"` // OPEN / CLOSED
	Category       string        `json:"category,omitempty"`
	Author         string        `json:"author,omitempty"`
	Labels         []string      `json:"labels,omitempty"`
	Answered       bool          `json:"answered"`
	AnswerChosenAt string        `json:"answer_chosen_at,omitempty"`
	AnswerChosenBy string        `json:"answer_chosen_by,omitempty"`
	CreatedAt      string        `json:"created_at,omitempty"`
	UpdatedAt      string        `json:"updated_at,omitempty"`
	ClosedAt       string        `json:"closed_at,omitempty"`
	FetchedAt      time.Time     `json:"fetched_at"`
}

// DiscussionComment 是一条讨论评论；Replies 是它下面的一层回复（gh discussion view 的嵌套结构）。
type DiscussionComment struct {
	ID                string              `json:"id,omitempty"`
	Author            string              `json:"author"`
	Body              string              `json:"body"`
	URL               string              `json:"url,omitempty"`
	CreatedAt         string              `json:"created_at,omitempty"`
	IsAnswer          bool                `json:"is_answer,omitempty"`
	Replies           []DiscussionComment `json:"replies,omitempty"`
	RepliesTotalCount int                 `json:"replies_total_count,omitempty"`
}

// ParseDiscussionURL 把 GitHub Discussion 网页 URL 解析为 DiscussionRef。
// 形态：<host>/<owner>/<repo>/discussions/<number>（GitHub / GHES）。
func ParseDiscussionURL(u string) (DiscussionRef, error) {
	s := strings.TrimSpace(u)
	for _, prefix := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 5 {
		return DiscussionRef{}, fmt.Errorf("forge: 不是有效的 Discussion URL: %q", u)
	}
	host := strings.ToLower(parts[0])
	rest := parts[1:]
	for i, seg := range rest {
		if seg != "discussions" || i < 2 || i+1 >= len(rest) {
			continue
		}
		// GitLab 路径里会有 `-` 段；Discussions 只支持 GitHub，直接拒绝。
		for _, prev := range rest[:i] {
			if prev == "-" {
				return DiscussionRef{}, fmt.Errorf("forge: Discussions 只支持 GitHub: %q", u)
			}
		}
		n, ok := parsePosInt(rest[i+1])
		if !ok {
			return DiscussionRef{}, fmt.Errorf("forge: 讨论编号无效: %s", u)
		}
		owner := strings.Join(rest[:i-1], "/")
		repo := rest[i-1]
		if owner == "" || repo == "" {
			return DiscussionRef{}, fmt.Errorf("forge: 讨论仓库路径不完整: %s", u)
		}
		return DiscussionRef{
			Forge: "github", Host: host, Owner: owner, Repo: repo, Number: n,
			URL: fmt.Sprintf("https://%s/%s/%s/discussions/%d", host, owner, repo, n),
		}, nil
	}
	return DiscussionRef{}, fmt.Errorf("forge: 无法识别的 Discussion URL: %q", u)
}

func (s *Service) runDiscussion(ctx context.Context, ref DiscussionRef, args ...string) (string, string, error) {
	if ref.Forge != "github" {
		return "", "", errors.New("forge: Discussions 只支持 GitHub")
	}
	m, err := s.providerManager("github")
	if err != nil {
		return "", "", err
	}
	return m.ExecDirEnv(ctx, "", s.EnvForHost(m, ref.Host), args...)
}

type ghDiscussionCategory struct {
	Name string `json:"name"`
}

type ghUserRef struct {
	Login string `json:"login"`
}

// ghLabelNames 兼容 GitHub CLI 的 labels 形态（对象 {name} 或纯字符串）。
func ghLabelNames(raw []json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		var obj struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(r, &obj) == nil && obj.Name != "" {
			out = append(out, obj.Name)
			continue
		}
		var str string
		if json.Unmarshal(r, &str) == nil && str != "" {
			out = append(out, str)
		}
	}
	return out
}

type ghDiscussionRaw struct {
	Number         int                   `json:"number"`
	Title          string                `json:"title"`
	Body           string                `json:"body"`
	State          string                `json:"state"`
	Closed         bool                  `json:"closed"`
	ClosedAt       string                `json:"closedAt"`
	CreatedAt      string                `json:"createdAt"`
	UpdatedAt      string                `json:"updatedAt"`
	URL            string                `json:"url"`
	Author         *ghUserRef            `json:"author"`
	Category       *ghDiscussionCategory `json:"category"`
	Labels         []json.RawMessage     `json:"labels"`
	Answered       bool                  `json:"answered"`
	AnswerChosenAt string                `json:"answerChosenAt"`
	AnswerChosenBy *ghUserRef            `json:"answerChosenBy"`
}

func ghDiscussionState(raw ghDiscussionRaw) string {
	if s := strings.ToUpper(strings.TrimSpace(raw.State)); s != "" {
		return s
	}
	if raw.Closed {
		return "CLOSED"
	}
	return "OPEN"
}

func ghDiscussionAuthor(u *ghUserRef) string {
	if u == nil {
		return ""
	}
	return u.Login
}

func ghDiscussionCategoryName(c *ghDiscussionCategory) string {
	if c == nil {
		return ""
	}
	return c.Name
}

func parseGHDiscussionList(out string) ([]ghDiscussionRaw, error) {
	t := strings.TrimSpace(out)
	if strings.HasPrefix(t, "[") {
		var arr []ghDiscussionRaw
		if err := json.Unmarshal([]byte(t), &arr); err != nil {
			return nil, err
		}
		return arr, nil
	}
	// gh discussion list --json 返回对象 {"discussions":[...],"next":cursor,"totalCount":N}，
	// 与 gh issue list 的裸数组不同（见坑库 sidebar-terminal）。
	var wrap struct {
		Discussions []ghDiscussionRaw `json:"discussions"`
	}
	if err := json.Unmarshal([]byte(t), &wrap); err != nil {
		return nil, err
	}
	return wrap.Discussions, nil
}

// ListDiscussions 列出仓库的 GitHub Discussions。
func (s *Service) ListDiscussions(ctx context.Context, repo RepoRemote, state string, limit int) ([]DiscussionListItem, error) {
	if repo.Forge != "github" {
		return nil, errors.New("forge: Discussions 只支持 GitHub")
	}
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	state = NormalizeIssueState(state)
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	m, err := s.providerManager("github")
	if err != nil {
		return nil, err
	}
	out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
		"discussion", "list", "--repo", repo.Owner+"/"+repo.Name,
		"--state", state, "--limit", fmt.Sprint(limit),
		"--json", "number,title,closed,updatedAt,url,author,category,labels,answered")
	if err != nil {
		msg := cliErrMsg(err, stderr)
		if strings.Contains(strings.ToLower(msg), "discussions disabled") {
			return nil, ErrDiscussionsDisabled
		}
		return nil, errors.New(msg)
	}
	raw, err := parseGHDiscussionList(out)
	if err != nil {
		return nil, err
	}
	items := make([]DiscussionListItem, 0, len(raw))
	for _, it := range raw {
		url := it.URL
		if url == "" {
			url = fmt.Sprintf("https://%s/%s/%s/discussions/%d", repo.Host, repo.Owner, repo.Name, it.Number)
		}
		items = append(items, DiscussionListItem{
			Ref:   DiscussionRef{Forge: "github", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name, Number: it.Number, URL: url},
			Title: it.Title, State: ghDiscussionState(it), Category: ghDiscussionCategoryName(it.Category),
			Author: ghDiscussionAuthor(it.Author), Answered: it.Answered,
			Labels: ghLabelNames(it.Labels), UpdatedAt: it.UpdatedAt,
		})
	}
	return items, nil
}

// Discussion 读取单个 GitHub Discussion 的详情。
func (s *Service) Discussion(ctx context.Context, ref DiscussionRef) (*DiscussionDetail, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fields := strings.Join([]string{
		"number", "title", "body", "state", "closed", "closedAt", "createdAt", "updatedAt", "url",
		"author", "category", "labels", "answered", "answerChosenAt", "answerChosenBy",
	}, ",")
	out, stderr, err := s.runDiscussion(cctx, ref,
		"discussion", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--json", fields)
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var raw ghDiscussionRaw
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	detail := &DiscussionDetail{
		Ref: ref, Title: raw.Title, Body: raw.Body, State: ghDiscussionState(raw),
		Category: ghDiscussionCategoryName(raw.Category), Author: ghDiscussionAuthor(raw.Author),
		Labels: ghLabelNames(raw.Labels), Answered: raw.Answered,
		AnswerChosenAt: raw.AnswerChosenAt, AnswerChosenBy: ghDiscussionAuthor(raw.AnswerChosenBy),
		CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt, ClosedAt: raw.ClosedAt,
		FetchedAt: time.Now(),
	}
	if raw.URL != "" {
		detail.Ref.URL = raw.URL
	}
	return detail, nil
}

type ghDiscussionCommentRaw struct {
	ID        string     `json:"id"`
	Author    *ghUserRef `json:"author"`
	Body      string     `json:"body"`
	URL       string     `json:"url"`
	CreatedAt string     `json:"createdAt"`
	IsAnswer  bool       `json:"isAnswer"`
	Replies   struct {
		Nodes      []ghDiscussionCommentRaw `json:"nodes"`
		TotalCount int                      `json:"totalCount"`
	} `json:"replies"`
}

func convertDiscussionComments(nodes []ghDiscussionCommentRaw) []DiscussionComment {
	out := make([]DiscussionComment, 0, len(nodes))
	for _, n := range nodes {
		if strings.TrimSpace(n.Body) == "" {
			continue
		}
		c := DiscussionComment{
			ID: n.ID, Author: ghDiscussionAuthor(n.Author), Body: n.Body, URL: n.URL,
			CreatedAt: n.CreatedAt, IsAnswer: n.IsAnswer,
			// gh 对每条评论只取最近几条回复（replies(last: 4)），总数留着给前端提示还有未显示的回复。
			RepliesTotalCount: n.Replies.TotalCount,
		}
		c.Replies = convertDiscussionComments(n.Replies.Nodes)
		out = append(out, c)
	}
	return out
}

// DiscussionComments 读取讨论评论（含一层回复）与评论总数。gh discussion view --json comments
// 返回 {"comments":{"nodes":[...],"totalCount":N}}，回复嵌在每条的 replies.nodes 里；
// gh 对回复有数量上限（只取最近几条），TotalCount 用来提示还有未显示的内容。
func (s *Service) DiscussionComments(ctx context.Context, ref DiscussionRef) ([]DiscussionComment, int, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, stderr, err := s.runDiscussion(cctx, ref,
		"discussion", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(),
		"--json", "comments", "--limit", "100", "--order", "oldest")
	if err != nil {
		return nil, 0, errors.New(cliErrMsg(err, stderr))
	}
	var wrap struct {
		Comments struct {
			Nodes      []ghDiscussionCommentRaw `json:"nodes"`
			TotalCount int                      `json:"totalCount"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(out), &wrap); err != nil {
		return nil, 0, err
	}
	return convertDiscussionComments(wrap.Comments.Nodes), wrap.Comments.TotalCount, nil
}
