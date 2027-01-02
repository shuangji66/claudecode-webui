package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// IssueRef 是一个议题（GitHub Issue / GitLab Issue）引用。
type IssueRef struct {
	Forge  string `json:"forge"` // github / gitlab
	Host   string `json:"host"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

func (r IssueRef) Key() string {
	return strings.ToLower(fmt.Sprintf("issue|%s|%s|%s/%s|%d", r.Forge, r.Host, r.Owner, r.Repo, r.Number))
}

func (r IssueRef) repoSlug() string { return r.Owner + "/" + r.Repo }

// IssueListItem 是议题列表里的轻量条目。
type IssueListItem struct {
	Ref       IssueRef `json:"ref"`
	Title     string   `json:"title"`
	State     string   `json:"state"` // OPEN / CLOSED
	Author    string   `json:"author,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// IssueDetail 是议题详情（正文与元数据；评论单独按需读取）。
type IssueDetail struct {
	Ref       IssueRef  `json:"ref"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	State     string    `json:"state"` // OPEN / CLOSED
	Author    string    `json:"author,omitempty"`
	Labels    []string  `json:"labels,omitempty"`
	Assignees []string  `json:"assignees,omitempty"`
	CreatedAt string    `json:"created_at,omitempty"`
	UpdatedAt string    `json:"updated_at,omitempty"`
	ClosedAt  string    `json:"closed_at,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// IssueComment 是议题下的一条普通评论（GitLab 的系统备注会被过滤掉）。
type IssueComment struct {
	Author    string `json:"author"`
	Body      string `json:"body"`
	URL       string `json:"url,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// NormalizeIssueState 归一化列表筛选项。只接受 open / closed / all，其余按 open 处理。
func NormalizeIssueState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "closed":
		return "closed"
	case "all":
		return "all"
	default:
		return "open"
	}
}

// ParseIssueURL 把 Issue 网页 URL 解析为 IssueRef。
//
// GitLab 新式 URL 带 `/-/issues/<iid>`；GitHub / GHES 是 `<owner>/<repo>/issues/<num>`。
// 两种形态靠 `-` 段区分，不依赖域名（自建 host 同样可用）。
func ParseIssueURL(u string) (IssueRef, error) {
	s := strings.TrimSpace(u)
	for _, prefix := range []string{"https://", "http://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 4 {
		return IssueRef{}, fmt.Errorf("forge: 不是有效的议题 URL: %q", u)
	}
	host := strings.ToLower(parts[0])
	rest := parts[1:]
	// GitLab: <group>/.../<proj>/-/issues/<iid>
	for i, seg := range rest {
		if seg == "-" && i+2 < len(rest) && rest[i+1] == "issues" {
			n, ok := parsePosInt(rest[i+2])
			if !ok || i < 2 {
				return IssueRef{}, fmt.Errorf("forge: 议题编号无效: %s", u)
			}
			owner := strings.Join(rest[:i-1], "/")
			repo := rest[i-1]
			if owner == "" || repo == "" {
				return IssueRef{}, fmt.Errorf("forge: 议题仓库路径不完整: %s", u)
			}
			return IssueRef{
				Forge: "gitlab", Host: host, Owner: owner, Repo: repo, Number: n,
				URL: fmt.Sprintf("https://%s/%s/%s/-/issues/%d", host, owner, repo, n),
			}, nil
		}
	}
	// GitHub: <owner>/<repo>/issues/<num>
	for i, seg := range rest {
		if seg != "issues" || i < 2 || i+1 >= len(rest) {
			continue
		}
		n, ok := parsePosInt(rest[i+1])
		if !ok {
			return IssueRef{}, fmt.Errorf("forge: 议题编号无效: %s", u)
		}
		owner := strings.Join(rest[:i-1], "/")
		repo := rest[i-1]
		if owner == "" || repo == "" {
			return IssueRef{}, fmt.Errorf("forge: 议题仓库路径不完整: %s", u)
		}
		return IssueRef{
			Forge: "github", Host: host, Owner: owner, Repo: repo, Number: n,
			URL: fmt.Sprintf("https://%s/%s/%s/issues/%d", host, owner, repo, n),
		}, nil
	}
	return IssueRef{}, fmt.Errorf("forge: 无法识别的议题 URL: %q", u)
}

func (s *Service) runIssue(ctx context.Context, ref IssueRef, args ...string) (string, string, error) {
	m, err := s.providerManager(ref.Forge)
	if err != nil {
		return "", "", err
	}
	return m.ExecDirEnv(ctx, "", s.EnvForHost(m, ref.Host), args...)
}

// ListIssues 列出仓库议题（按平台默认顺序，最多 limit 条）。
func (s *Service) ListIssues(ctx context.Context, repo RepoRemote, state string, limit int) ([]IssueListItem, error) {
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	state = NormalizeIssueState(state)
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch repo.Forge {
	case "github":
		m, err := s.providerManager("github")
		if err != nil {
			return nil, err
		}
		// 不取 comments 字段：gh issue list --json comments 返回的是完整评论对象数组，
		// 30 条议题会把整棵评论树都拖回来；列表页不需要评论正文。
		out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
			"issue", "list", "--repo", repo.Owner+"/"+repo.Name,
			"--state", state, "--limit", fmt.Sprint(limit),
			"--json", "number,title,state,author,labels,updatedAt,url")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var raw []struct {
			Number int    `json:"number"`
			Title  string `json:"title"`
			State  string `json:"state"`
			URL    string `json:"url"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
			Labels []struct {
				Name string `json:"name"`
			} `json:"labels"`
			UpdatedAt string `json:"updatedAt"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]IssueListItem, 0, len(raw))
		for _, it := range raw {
			author := ""
			if it.Author != nil {
				author = it.Author.Login
			}
			url := it.URL
			if url == "" {
				url = fmt.Sprintf("https://%s/%s/%s/issues/%d", repo.Host, repo.Owner, repo.Name, it.Number)
			}
			labels := make([]string, 0, len(it.Labels))
			for _, l := range it.Labels {
				if l.Name != "" {
					labels = append(labels, l.Name)
				}
			}
			items = append(items, IssueListItem{
				Ref:   IssueRef{Forge: "github", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name, Number: it.Number, URL: url},
				Title: it.Title, State: strings.ToUpper(it.State), Author: author,
				Labels: labels, UpdatedAt: it.UpdatedAt,
			})
		}
		return items, nil
	case "gitlab":
		m, err := s.providerManager("gitlab")
		if err != nil {
			return nil, err
		}
		args := []string{
			"issue", "list", "--repo", repo.Owner + "/" + repo.Name,
			"--output", "json", "--per-page", fmt.Sprint(limit),
		}
		switch state {
		case "all":
			args = append(args, "--all")
		case "closed":
			args = append(args, "--closed")
		}
		out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host), args...)
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var raw []glabIssueRaw
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]IssueListItem, 0, len(raw))
		for _, it := range raw {
			url := it.WebURL
			if url == "" {
				url = fmt.Sprintf("https://%s/%s/%s/-/issues/%d", repo.Host, repo.Owner, repo.Name, it.IID)
			}
			items = append(items, IssueListItem{
				Ref:   IssueRef{Forge: "gitlab", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name, Number: it.IID, URL: url},
				Title: it.Title, State: glabIssueState(it.State), Author: glabAuthor(it.Author),
				Labels: it.Labels, UpdatedAt: it.UpdatedAt,
			})
		}
		return items, nil
	default:
		return nil, errors.New("forge: 未知的托管平台: " + repo.Forge)
	}
}

type glabIssueRaw struct {
	IID         int      `json:"iid"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	State       string   `json:"state"`
	WebURL      string   `json:"web_url"`
	Labels      []string `json:"labels"`
	Author      *struct {
		Username string `json:"username"`
	} `json:"author"`
	Assignees []struct {
		Username string `json:"username"`
	} `json:"assignees"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	ClosedAt  string `json:"closed_at"`
}

func glabIssueState(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "closed":
		return "CLOSED"
	default:
		return "OPEN"
	}
}

func glabAuthor(a *struct {
	Username string `json:"username"`
}) string {
	if a == nil {
		return ""
	}
	return a.Username
}

// Issue 读取单个议题的详情。
func (s *Service) Issue(ctx context.Context, ref IssueRef) (*IssueDetail, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		return s.ghIssue(cctx, ref)
	case "gitlab":
		return s.glabIssue(cctx, ref)
	default:
		return nil, errors.New("forge: 未知的平台 " + ref.Forge)
	}
}

func (s *Service) ghIssue(ctx context.Context, ref IssueRef) (*IssueDetail, error) {
	fields := strings.Join([]string{
		"number", "title", "body", "state", "author", "labels", "assignees",
		"createdAt", "updatedAt", "closedAt", "url",
	}, ",")
	out, stderr, err := s.runIssue(ctx, ref,
		"issue", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--json", fields)
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var raw struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Body   string `json:"body"`
		State  string `json:"state"`
		URL    string `json:"url"`
		Author *struct {
			Login string `json:"login"`
		} `json:"author"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		Assignees []struct {
			Login string `json:"login"`
		} `json:"assignees"`
		CreatedAt string `json:"createdAt"`
		UpdatedAt string `json:"updatedAt"`
		ClosedAt  string `json:"closedAt"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	author := ""
	if raw.Author != nil {
		author = raw.Author.Login
	}
	detail := &IssueDetail{
		Ref: ref, Title: raw.Title, Body: raw.Body, State: strings.ToUpper(raw.State),
		Author: author, CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt, ClosedAt: raw.ClosedAt,
		FetchedAt: time.Now(),
	}
	if raw.URL != "" {
		detail.Ref.URL = raw.URL
	}
	for _, l := range raw.Labels {
		if l.Name != "" {
			detail.Labels = append(detail.Labels, l.Name)
		}
	}
	for _, a := range raw.Assignees {
		if a.Login != "" {
			detail.Assignees = append(detail.Assignees, a.Login)
		}
	}
	return detail, nil
}

func (s *Service) glabIssue(ctx context.Context, ref IssueRef) (*IssueDetail, error) {
	out, stderr, err := s.runIssue(ctx, ref,
		"issue", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--output", "json")
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var raw glabIssueRaw
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	detail := &IssueDetail{
		Ref: ref, Title: raw.Title, Body: raw.Description, State: glabIssueState(raw.State),
		Author: glabAuthor(raw.Author), Labels: raw.Labels,
		CreatedAt: raw.CreatedAt, UpdatedAt: raw.UpdatedAt, ClosedAt: raw.ClosedAt,
		FetchedAt: time.Now(),
	}
	if raw.WebURL != "" {
		detail.Ref.URL = raw.WebURL
	}
	for _, a := range raw.Assignees {
		if a.Username != "" {
			detail.Assignees = append(detail.Assignees, a.Username)
		}
	}
	return detail, nil
}

// IssueComments 读取议题的评论（按时间正序）。
func (s *Service) IssueComments(ctx context.Context, ref IssueRef) ([]IssueComment, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		out, stderr, err := s.runIssue(cctx, ref, "api",
			fmt.Sprintf("repos/%s/%s/issues/%d/comments?per_page=100", ref.Owner, ref.Repo, ref.Number))
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			Body      string `json:"body"`
			HTMLURL   string `json:"html_url"`
			CreatedAt string `json:"created_at"`
			User      *struct {
				Login string `json:"login"`
			} `json:"user"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		comments := make([]IssueComment, 0, len(items))
		for _, it := range items {
			if strings.TrimSpace(it.Body) == "" {
				continue
			}
			author := ""
			if it.User != nil {
				author = it.User.Login
			}
			comments = append(comments, IssueComment{
				Author: author, Body: it.Body, URL: it.HTMLURL, CreatedAt: it.CreatedAt,
			})
		}
		sort.SliceStable(comments, func(i, j int) bool { return comments[i].CreatedAt < comments[j].CreatedAt })
		return comments, nil
	case "gitlab":
		out, stderr, err := s.runIssue(cctx, ref, "api", "--method", "GET",
			fmt.Sprintf("projects/%s/issues/%d/notes?per_page=100&sort=asc", urlQueryEscape(ref.repoSlug()), ref.Number))
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			Body      string `json:"body"`
			System    bool   `json:"system"`
			CreatedAt string `json:"created_at"`
			Author    *struct {
				Username string `json:"username"`
			} `json:"author"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		comments := make([]IssueComment, 0, len(items))
		for _, it := range items {
			// GitLab 会把改标签、指派、状态变化都记成 system note，不应当作评论展示。
			if it.System || strings.TrimSpace(it.Body) == "" {
				continue
			}
			author := ""
			if it.Author != nil {
				author = it.Author.Username
			}
			comments = append(comments, IssueComment{Author: author, Body: it.Body, CreatedAt: it.CreatedAt})
		}
		sort.SliceStable(comments, func(i, j int) bool { return comments[i].CreatedAt < comments[j].CreatedAt })
		return comments, nil
	default:
		return nil, errors.New("forge: 未知的平台 " + ref.Forge)
	}
}
