package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ListIssuesForViewer 按登录用户跨仓库列出开放议题（按最近更新倒序，最多 30 条）。
// GitHub 走 `gh search issues`；GitLab 走 /issues 全局 REST（scope=assigned_to_me/created_by_me）。
// GitLab 的 /issues?scope=all 在 GitLab.com 上返回 400，所以「我参与」筛选不支持，由调用方隐藏。
func (s *Service) ListIssuesForViewer(ctx context.Context, forgeKind, host string, filter ViewerFilter, force bool) ([]IssueListItem, error) {
	if host == "" {
		host = map[string]string{"github": "github.com", "gitlab": "gitlab.com"}[forgeKind]
	}
	key := forgeKind + "|" + host + "|" + string(filter)
	if !force {
		s.mu.Lock()
		if e, ok := s.viewerIssueCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.items, nil
		}
		s.mu.Unlock()
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch forgeKind {
	case "github":
		m := s.GH
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
		}
		args := []string{"search", "issues", "--state", "open", "--sort", "updated", "--order", "desc",
			"--limit", "30", "--json", "number,title,url,state,author,labels,updatedAt"}
		switch filter {
		case FilterReviewRequested:
			args = append(args, "--assignee", "@me")
		case FilterAuthored:
			args = append(args, "--author", "@me")
		case FilterInvolved:
			args = append(args, "--involves", "@me")
		default:
			return nil, errors.New("forge: 未知的列表类型 " + string(filter))
		}
		out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, host), args...)
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var raw []struct {
			Number    int    `json:"number"`
			Title     string `json:"title"`
			URL       string `json:"url"`
			State     string `json:"state"`
			UpdatedAt string `json:"updatedAt"`
			Author    *struct {
				Login string `json:"login"`
			} `json:"author"`
			Labels []json.RawMessage `json:"labels"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]IssueListItem, 0, len(raw))
		for _, it := range raw {
			ref, err := ParseIssueURL(it.URL)
			if err != nil {
				continue
			}
			author := ""
			if it.Author != nil {
				author = it.Author.Login
			}
			items = append(items, IssueListItem{
				Ref: ref, Title: it.Title, State: strings.ToUpper(it.State),
				Author: author, Labels: labelNames(it.Labels), UpdatedAt: it.UpdatedAt,
			})
		}
		s.cacheViewerIssues(key, items)
		return items, nil

	case "gitlab":
		m := s.Glab
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitLab CLI（glab）", ErrNotInstalled)
		}
		scope := ""
		switch filter {
		case FilterReviewRequested:
			scope = "assigned_to_me"
		case FilterAuthored:
			scope = "created_by_me"
		case FilterInvolved:
			return nil, errors.New("GitLab 议题列表暂不支持「我参与」筛选（GitLab API 限制）")
		default:
			return nil, errors.New("forge: 未知的列表类型 " + string(filter))
		}
		out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, host),
			"api", "--method", "GET",
			fmt.Sprintf("issues?state=opened&scope=%s&order_by=updated_at&sort=desc&per_page=30", scope))
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var raw []struct {
			IID       int    `json:"iid"`
			Title     string `json:"title"`
			State     string `json:"state"`
			WebURL    string `json:"web_url"`
			UpdatedAt string `json:"updated_at"`
			Author    *struct {
				Username string `json:"username"`
			} `json:"author"`
			Labels []json.RawMessage `json:"labels"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]IssueListItem, 0, len(raw))
		for _, it := range raw {
			ref, err := ParseIssueURL(it.WebURL)
			if err != nil {
				continue
			}
			state := "CLOSED"
			if strings.EqualFold(it.State, "opened") || strings.EqualFold(it.State, "open") {
				state = "OPEN"
			}
			author := ""
			if it.Author != nil {
				author = it.Author.Username
			}
			items = append(items, IssueListItem{
				Ref: ref, Title: it.Title, State: state,
				Author: author, Labels: labelNames(it.Labels), UpdatedAt: it.UpdatedAt,
			})
		}
		s.cacheViewerIssues(key, items)
		return items, nil

	default:
		return nil, errors.New("forge: 不支持的平台 " + forgeKind)
	}
}

func (s *Service) cacheViewerIssues(key string, items []IssueListItem) {
	s.mu.Lock()
	s.viewerIssueCache[key] = viewerIssueCacheEntry{items: items, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
}

// ListDiscussionsForViewer 按登录用户跨仓库列出开放的 GitHub Discussions。
// GitHub CLI 没有跨仓库的 discussions 搜索命令，这里用 GraphQL search(type: DISCUSSION)。
// 筛选映射：请我评审→involves:@me（涉及我）、我创建→author:@me、我参与→commenter:@me（我评论过）。
func (s *Service) ListDiscussionsForViewer(ctx context.Context, forgeKind, host string, filter ViewerFilter, force bool) ([]DiscussionListItem, error) {
	if forgeKind != "github" {
		return nil, errors.New("forge: Discussions 只支持 GitHub")
	}
	if host == "" {
		host = "github.com"
	}
	key := forgeKind + "|" + host + "|" + string(filter)
	if !force {
		s.mu.Lock()
		if e, ok := s.viewerDiscCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.items, nil
		}
		s.mu.Unlock()
	}
	m := s.GH
	if m == nil || m.InstalledPath() == "" {
		return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
	}
	qualifier := ""
	switch filter {
	case FilterReviewRequested:
		qualifier = "involves:@me"
	case FilterAuthored:
		qualifier = "author:@me"
	case FilterInvolved:
		qualifier = "commenter:@me"
	default:
		return nil, errors.New("forge: 未知的列表类型 " + string(filter))
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	const query = `query($q:String!,$first:Int!){ search(query:$q, type: DISCUSSION, first:$first){ nodes { ... on Discussion { number title url closed updatedAt category{name} author{login} answerChosenAt } } } }`
	out, stderr, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, host),
		"api", "graphql", "-f", "query="+query, "-f", "q="+qualifier+" is:open", "-F", "first=30")
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var resp struct {
		Data struct {
			Search struct {
				Nodes []struct {
					Number         int     `json:"number"`
					Title          string  `json:"title"`
					URL            string  `json:"url"`
					Closed         bool    `json:"closed"`
					UpdatedAt      string  `json:"updatedAt"`
					AnswerChosenAt *string `json:"answerChosenAt"`
					Category       *struct {
						Name string `json:"name"`
					} `json:"category"`
					Author *struct {
						Login string `json:"login"`
					} `json:"author"`
				} `json:"nodes"`
			} `json:"search"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		return nil, err
	}
	items := make([]DiscussionListItem, 0, len(resp.Data.Search.Nodes))
	for _, n := range resp.Data.Search.Nodes {
		ref, err := ParseDiscussionURL(n.URL)
		if err != nil {
			continue
		}
		state := "OPEN"
		if n.Closed {
			state = "CLOSED"
		}
		category := ""
		if n.Category != nil {
			category = n.Category.Name
		}
		author := ""
		if n.Author != nil {
			author = n.Author.Login
		}
		items = append(items, DiscussionListItem{
			Ref: ref, Title: n.Title, State: state, Category: category, Author: author,
			Answered: n.AnswerChosenAt != nil, UpdatedAt: n.UpdatedAt,
		})
	}
	s.cacheViewerDiscussions(key, items)
	return items, nil
}

func (s *Service) cacheViewerDiscussions(key string, items []DiscussionListItem) {
	s.mu.Lock()
	s.viewerDiscCache[key] = viewerDiscCacheEntry{items: items, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
}
