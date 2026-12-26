package forge

import (
	"context"
	"errors"
	"time"
)

// PR / MR 列表、快照与评论是前端最容易「每次切页签都白等一轮」的数据：gh pr view / mr view /
// glab api notes 都是几百毫秒到数秒的外部子进程。这里在 Service 层做短 TTL 缓存：
// 切页签回来（15s 内由前端轮询与缓存共同兜底）直接命中；手动刷新传 refresh=1 绕过缓存。
// PR 合并或标记 ready 后立即失效对应 ref 的快照与评论（diff 与合并状态无关，仍保留）。

func (s *Service) SnapshotCached(ctx context.Context, ref PRRef, force bool) (*PRSnapshot, error) {
	key := ref.Key()
	s.mu.Lock()
	if !force {
		if e, ok := s.snapCache[key]; ok && time.Now().Before(e.expires) {
			snap := e.snap
			errStr := e.errStr
			s.mu.Unlock()
			if errStr != "" {
				return nil, errors.New(errStr)
			}
			return snap, nil
		}
	}
	s.mu.Unlock()

	snap, err := s.Snapshot(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.snapCache[key] = snapCacheEntry{snap: snap, errStr: errStr, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
	return snap, err
}

func (s *Service) DiffCached(ctx context.Context, ref PRRef, force bool) (string, error) {
	// Diff 钉在 ref 当前的 headSha 上：先拿缓存快照拿 headSha 作 key；无快照时用 ref.Key 并短 TTL 处理。
	key := ref.Key()
	sha := ""
	if e, ok := func() (snapCacheEntry, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		e, ok := s.snapCache[key]
		return e, ok
	}(); ok && e.snap != nil {
		sha = e.snap.HeadSHA
	}
	fullKey := key + "|" + sha
	if sha == "" && !force {
		// 没有已知 headSha 时不用长期缓存（避免拿错旧 diff），直接拉。
		return s.Diff(ctx, ref)
	}
	if !force {
		s.mu.Lock()
		if e, ok := s.diffCache[fullKey]; ok {
			s.mu.Unlock()
			if e.errStr != "" {
				return "", errors.New(e.errStr)
			}
			return e.diff, nil
		}
		s.mu.Unlock()
	}
	// 按作缓存键的那个 sha 拉补丁：若传空让 Diff 内部重新查实时 head，
	// head 在两次查询之间推进时会把新 head 的 diff 存进旧 sha 的缓存键。
	diff, err := s.DiffAt(ctx, ref, sha)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	if sha != "" {
		s.mu.Lock()
		s.diffCache[fullKey] = diffCacheEntry{diff: diff, errStr: errStr}
		s.mu.Unlock()
	}
	return diff, err
}

func (s *Service) ReviewCommentsCached(ctx context.Context, ref PRRef, force bool) ([]PRComment, error) {
	key := ref.Key()
	s.mu.Lock()
	if !force {
		if e, ok := s.cmtCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			if e.errStr != "" {
				return nil, errors.New(e.errStr)
			}
			return e.comments, nil
		}
	}
	s.mu.Unlock()

	comments, err := s.ReviewComments(ctx, ref)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.cmtCache[key] = cmtCacheEntry{comments: comments, errStr: errStr, expires: time.Now().Add(20 * time.Second)}
	s.mu.Unlock()
	return comments, err
}

// invalidatePR 在 ready / merge 成功后清掉快照与评论缓存（下次拉取立刻拿到新状态）。
func (s *Service) invalidatePR(ref PRRef) {
	key := ref.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.snapCache, key)
	delete(s.cmtCache, key)
	clear(s.viewerCache)
}
