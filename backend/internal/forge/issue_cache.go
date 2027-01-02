package forge

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type issueListCacheEntry struct {
	items   []IssueListItem
	errStr  string
	expires time.Time
}

type issueDetailCacheEntry struct {
	detail  *IssueDetail
	errStr  string
	expires time.Time
}

type issueCommentsCacheEntry struct {
	comments []IssueComment
	errStr   string
	expires  time.Time
}

// 议题列表 / 详情 / 评论与 PR 一样都是外部子进程，按短 TTL 缓存；
// 页签切走再切回不重复 spawn，手动刷新传 force=true 绕过。

func (s *Service) ListIssuesCached(ctx context.Context, repo RepoRemote, state string, limit int, force bool) ([]IssueListItem, error) {
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	state = NormalizeIssueState(state)
	key := strings.ToLower(fmt.Sprintf("%s|%s|%s/%s|%s|%d", repo.Forge, repo.Host, repo.Owner, repo.Name, state, limit))
	s.mu.Lock()
	if s.issueListCache == nil {
		s.issueListCache = make(map[string]issueListCacheEntry)
	}
	if !force {
		if e, ok := s.issueListCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.items, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	items, err := s.ListIssues(ctx, repo, state, limit)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.issueListCache[key] = issueListCacheEntry{items: items, errStr: errStr, expires: time.Now().Add(30 * time.Second)}
	s.mu.Unlock()
	return items, err
}

func (s *Service) IssueCached(ctx context.Context, ref IssueRef, force bool) (*IssueDetail, error) {
	key := ref.Key()
	s.mu.Lock()
	if s.issueCache == nil {
		s.issueCache = make(map[string]issueDetailCacheEntry)
	}
	if !force {
		if e, ok := s.issueCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.detail, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	detail, err := s.Issue(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.issueCache[key] = issueDetailCacheEntry{detail: detail, errStr: errStr, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
	return detail, err
}

func (s *Service) IssueCommentsCached(ctx context.Context, ref IssueRef, force bool) ([]IssueComment, error) {
	key := ref.Key()
	s.mu.Lock()
	if s.issueCmtCache == nil {
		s.issueCmtCache = make(map[string]issueCommentsCacheEntry)
	}
	if !force {
		if e, ok := s.issueCmtCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.comments, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	comments, err := s.IssueComments(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.issueCmtCache[key] = issueCommentsCacheEntry{comments: comments, errStr: errStr, expires: time.Now().Add(20 * time.Second)}
	s.mu.Unlock()
	return comments, err
}
