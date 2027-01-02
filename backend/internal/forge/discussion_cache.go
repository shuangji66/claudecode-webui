package forge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type discussionListCacheEntry struct {
	items    []DiscussionListItem
	disabled bool
	errStr   string
	expires  time.Time
}

type discussionDetailCacheEntry struct {
	detail  *DiscussionDetail
	errStr  string
	expires time.Time
}

type discussionCommentsCacheEntry struct {
	comments []DiscussionComment
	total    int
	errStr   string
	expires  time.Time
}

// Discussions 的缓存与 PR/Issue 同一口径；列表缓存额外记住「仓库未开启 Discussions」，
// 避免每次轮询都重新 spawn gh 再拿同一条 disabled 报错。

func (s *Service) ListDiscussionsCached(ctx context.Context, repo RepoRemote, state string, limit int, force bool) ([]DiscussionListItem, bool, error) {
	if limit <= 0 || limit > 50 {
		limit = 30
	}
	state = NormalizeIssueState(state)
	key := strings.ToLower(fmt.Sprintf("%s|%s|%s/%s|%s|%d", repo.Forge, repo.Host, repo.Owner, repo.Name, state, limit))
	s.mu.Lock()
	if s.discListCache == nil {
		s.discListCache = make(map[string]discussionListCacheEntry)
	}
	if !force {
		if e, ok := s.discListCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.items, e.disabled, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	items, err := s.ListDiscussions(ctx, repo, state, limit)
	disabled := false
	errStr := ""
	if errors.Is(err, ErrDiscussionsDisabled) {
		disabled = true
		items = []DiscussionListItem{}
		err = nil
	} else if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.discListCache[key] = discussionListCacheEntry{items: items, disabled: disabled, errStr: errStr, expires: time.Now().Add(30 * time.Second)}
	s.mu.Unlock()
	return items, disabled, err
}

func (s *Service) DiscussionCached(ctx context.Context, ref DiscussionRef, force bool) (*DiscussionDetail, error) {
	key := ref.Key()
	s.mu.Lock()
	if s.discCache == nil {
		s.discCache = make(map[string]discussionDetailCacheEntry)
	}
	if !force {
		if e, ok := s.discCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.detail, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	detail, err := s.Discussion(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.discCache[key] = discussionDetailCacheEntry{detail: detail, errStr: errStr, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
	return detail, err
}

func (s *Service) DiscussionCommentsCached(ctx context.Context, ref DiscussionRef, force bool) ([]DiscussionComment, int, error) {
	key := ref.Key()
	s.mu.Lock()
	if s.discCmtCache == nil {
		s.discCmtCache = make(map[string]discussionCommentsCacheEntry)
	}
	if !force {
		if e, ok := s.discCmtCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.comments, e.total, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	comments, total, err := s.DiscussionComments(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.discCmtCache[key] = discussionCommentsCacheEntry{comments: comments, total: total, errStr: errStr, expires: time.Now().Add(20 * time.Second)}
	s.mu.Unlock()
	return comments, total, err
}
