package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ViewerFilter 是登录用户视角的三个列表：请我评审 / 我创建的 / 我参与的。
type ViewerFilter string

const (
	FilterReviewRequested ViewerFilter = "review-requested"
	FilterAuthored        ViewerFilter = "authored"
	FilterInvolved        ViewerFilter = "involved"
)

// ListForViewer 按登录用户列出某平台的开放变更请求（按最近更新倒序，最多 30 条）。
// GitHub 走 `gh search prs`（一次搜索拿列表摘要，不逐个 gh pr view）；
// GitLab 走 `glab mr list --all`（跨仓库必须显式加 --all 才会跨项目列出）+ 过滤参数。
func (s *Service) ListForViewer(ctx context.Context, forgeKind, host string, filter ViewerFilter, force bool) ([]ViewerPR, error) {
	if host == "" {
		host = map[string]string{"github": "github.com", "gitlab": "gitlab.com"}[forgeKind]
	}
	key := forgeKind + "|" + host + "|" + string(filter)
	if !force {
		s.mu.Lock()
		if e, ok := s.viewerCache[key]; ok && time.Now().Before(e.expires) {
			s.mu.Unlock()
			return e.items, nil
		}
		s.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch forgeKind {
	case "github":
		m := s.GH
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
		}
		if host == "" {
			host = "github.com"
		}
		args := []string{"search", "prs", "--state", "open", "--sort", "updated", "--limit", "30",
			"--json", "number,title,url,state,isDraft,author,updatedAt"}
		switch filter {
		case FilterReviewRequested:
			args = append(args, "--review-requested", "@me")
		case FilterAuthored:
			args = append(args, "--author", "@me")
		case FilterInvolved:
			args = append(args, "--involves", "@me")
		default:
			return nil, errors.New("forge: 未知的列表类型 " + string(filter))
		}
		out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, host), args...)
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var raw []struct {
			Number    int    `json:"number"`
			Title     string `json:"title"`
			URL       string `json:"url"`
			State     string `json:"state"`
			IsDraft   bool   `json:"isDraft"`
			UpdatedAt string `json:"updatedAt"`
			Author    struct {
				Login string `json:"login"`
			} `json:"author"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]ViewerPR, 0, len(raw))
		for _, it := range raw {
			ref, err := ParsePRURL(it.URL)
			if err != nil {
				continue
			}
			items = append(items, ViewerPR{
				Ref: ref, Title: it.Title, State: strings.ToUpper(it.State),
				Draft: it.IsDraft, Author: it.Author.Login, UpdatedAt: it.UpdatedAt,
			})
		}
		s.cacheViewerList(key, items)
		return items, nil

	case "gitlab":
		m := s.Glab
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitLab CLI（glab）", ErrNotInstalled)
		}
		if host == "" {
			host = "gitlab.com"
		}
		// 走 REST API（state=opened 只拿开放 MR，scope=reviews_for_me/created_by_me/all 跨仓库查询）；
		// 注意不能用 `glab mr list --all`——它的 --all 是「包含已关闭与已合并」而非跨仓库。
		// GitLab 的 scope 只支持 created_by_me / assigned_to_me / reviews_for_me / all，没有「我参与」直接值，
		// involved 用 reviewer_username=@me 拼参数不支持（@me 仅限 scope/reviewer_id），因此 involved 用搜索+作者合并去重不可靠，
		// 这里统一用 scope 对应值，involved 退回 scope=all 但由前端按当前登录用户过滤 out 掉作者本人的？——保持简单：scope=all 最近更新开放 MR。
		scope := "all"
		switch filter {
		case FilterReviewRequested:
			scope = "reviews_for_me"
		case FilterAuthored:
			scope = "created_by_me"
		case FilterInvolved:
			scope = "all"
		default:
			return nil, errors.New("forge: 未知的列表类型 " + string(filter))
		}
		args := []string{"api", "--method", "GET",
			fmt.Sprintf("merge_requests?state=opened&scope=%s&order_by=updated_at&sort=desc&per_page=30", scope)}
		out, se, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, host), args...)
		if err != nil {
			return nil, errors.New(cliErrMsg(err, se))
		}
		var raw []struct {
			IID       int    `json:"iid"`
			Title     string `json:"title"`
			WebURL    string `json:"web_url"`
			State     string `json:"state"`
			Draft     bool   `json:"draft"`
			UpdatedAt string `json:"updated_at"`
			Author    struct {
				Username string `json:"username"`
			} `json:"author"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]ViewerPR, 0, len(raw))
		for _, it := range raw {
			ref, err := ParsePRURL(it.WebURL)
			if err != nil {
				continue
			}
			items = append(items, ViewerPR{
				Ref: ref, Title: it.Title, State: strings.ToUpper(it.State),
				Draft: it.Draft, Author: it.Author.Username, UpdatedAt: it.UpdatedAt,
			})
		}
		s.cacheViewerList(key, items)
		return items, nil
	default:
		return nil, errors.New("forge: 不支持的平台 " + forgeKind)
	}
}

// cacheViewerList 写入短 TTL 的视角列表缓存，避免切回页面或切筛选时反复 spawn gh/glab。
func (s *Service) cacheViewerList(key string, items []ViewerPR) {
	s.mu.Lock()
	s.viewerCache[key] = viewerCacheEntry{items: items, expires: time.Now().Add(45 * time.Second)}
	s.mu.Unlock()
}

// ChangeState 执行状态变更：draft / close / reopen。
// GitHub 直接走 gh pr ready --undo / close / reopen；
// GitLab 走 mr update --draft=true / mr close / mr reopen（均只动状态，不推送代码）。
func (s *Service) ChangeState(ctx context.Context, ref PRRef, action string) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		var args []string
		switch action {
		case "draft":
			args = []string{"pr", "ready", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--undo"}
		case "close":
			args = []string{"pr", "close", fmt.Sprint(ref.Number), "--repo", ref.repoSlug()}
		case "reopen":
			args = []string{"pr", "reopen", fmt.Sprint(ref.Number), "--repo", ref.repoSlug()}
		default:
			return errors.New("forge: 不支持的状态操作 " + action)
		}
		_, se, err := s.runPR(cctx, ref, args...)
		if err != nil {
			return errors.New(cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return nil
	case "gitlab":
		var args []string
		switch action {
		case "draft":
			args = []string{"mr", "update", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--draft=true"}
		case "close":
			args = []string{"mr", "close", fmt.Sprint(ref.Number), "--repo", ref.repoSlug()}
		case "reopen":
			args = []string{"mr", "reopen", fmt.Sprint(ref.Number), "--repo", ref.repoSlug()}
		default:
			return errors.New("forge: 不支持的状态操作 " + action)
		}
		_, se, err := s.runPR(cctx, ref, args...)
		if err != nil {
			return errors.New(cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return nil
	default:
		return errors.New("forge: 不支持的平台")
	}
}

// SetAutoMerge 开启或关闭平台自动合并。
// 开启时必须带用户确认的 headSHA 并使用 --match-head-commit；关闭用 --disable-auto。
func (s *Service) SetAutoMerge(ctx context.Context, ref PRRef, enable bool, method, headSHA string) error {
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		if enable {
			if strings.TrimSpace(headSHA) == "" {
				return errors.New("forge: 开启自动合并必须指定 head SHA")
			}
			args := []string{"pr", "merge", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(),
				"--auto", "--match-head-commit", headSHA}
			switch method {
			case "merge":
				args = append(args, "--merge")
			case "rebase":
				args = append(args, "--rebase")
			default:
				args = append(args, "--squash")
			}
			_, se, err := s.runPR(cctx, ref, args...)
			if err != nil {
				return errors.New(cliErrMsg(err, se))
			}
		} else {
			_, se, err := s.runPR(cctx, ref, "pr", "merge", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--disable-auto")
			if err != nil {
				return errors.New(cliErrMsg(err, se))
			}
		}
		s.invalidatePR(ref)
		return nil
	case "gitlab":
		if enable {
			if strings.TrimSpace(headSHA) == "" {
				return errors.New("forge: 开启自动合并必须指定 head SHA")
			}
			return s.Merge(cctx, ref, method, headSHA, true, false)
		}
		// 取消 GitLab 的 merge-when-pipeline-succeeds / auto-merge 必须用专用 API——
		// 绝不能调 `glab mr merge --auto-merge=false`，那会立即执行一次合并！
		// GitLab 19.5+ 用 DELETE .../merge，更早版本用 POST .../cancel_merge_when_pipeline_succeeds。
		pid := urlQueryEscape(ref.repoSlug())
		iid := fmt.Sprint(ref.Number)
		_, se, err := s.runPR(cctx, ref, "api", "--method", "DELETE",
			fmt.Sprintf("projects/%s/merge_requests/%s/merge", pid, iid))
		if err != nil {
			_, se2, err2 := s.runPR(cctx, ref, "api", "--method", "POST",
				fmt.Sprintf("projects/%s/merge_requests/%s/cancel_merge_when_pipeline_succeeds", pid, iid))
			if err2 != nil {
				return errors.New(cliErrMsg(err, se+"; "+se2))
			}
		}
		s.invalidatePR(ref)
		return nil
	default:
		return errors.New("forge: 不支持的平台")
	}
}

// UpdateBranch 把目标分支的最新提交更新到 head 分支（GitHub 原生 update-branch API 支持原子 head 校验）。
func (s *Service) UpdateBranch(ctx context.Context, ref PRRef, headSHA, method string) error {
	if strings.TrimSpace(headSHA) == "" {
		return errors.New("forge: 更新分支必须指定用户确认的 head SHA")
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		// PUT /repos/{owner}/{repo}/pulls/{number}/update-branch 带 expected_head_sha 原子校验
		_ = method
		args := []string{"api", "--method", "PUT", fmt.Sprintf("repos/%s/pulls/%d/update-branch", ref.repoSlug(), ref.Number),
			"-f", "expected_head_sha=" + headSHA}
		_, se, err := s.runPR(cctx, ref, args...)
		if err != nil {
			return errors.New(cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return nil
	case "gitlab":
		return errors.New("forge: GitLab 暂不支持在面板内更新分支（请在远端页面操作）")
	default:
		return errors.New("forge: 不支持的平台")
	}
}

// Commits 列出 PR 的提交（从旧到新，最多 100 个）。
func (s *Service) Commits(ctx context.Context, ref PRRef) ([]PRCommit, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		out, se, err := s.runPR(cctx, ref, "pr", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(),
			"--json", "commits")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, se))
		}
		var raw struct {
			Commits []struct {
				OID             string `json:"oid"`
				MessageHeadline string `json:"messageHeadline"`
				AuthoredDate    string `json:"authoredDate"`
				Authors         []struct {
					Name  string `json:"name"`
					Login string `json:"login"`
				} `json:"authors"`
			} `json:"commits"`
		}
		if err := json.Unmarshal([]byte(out), &raw); err != nil {
			return nil, err
		}
		items := make([]PRCommit, 0, len(raw.Commits))
		for _, c := range raw.Commits {
			author := ""
			if len(c.Authors) > 0 {
				author = c.Authors[0].Login
				if author == "" {
					author = c.Authors[0].Name
				}
			}
			items = append(items, PRCommit{OID: c.OID, MessageHeadline: c.MessageHeadline, AuthorName: author, AuthoredDate: c.AuthoredDate})
		}
		if len(items) > 100 {
			items = items[len(items)-100:]
		}
		return items, nil
	case "gitlab":
		return nil, errors.New("forge: GitLab 提交列表暂未开放")
	default:
		return nil, errors.New("forge: 不支持的平台")
	}
}

// CommitDiff 读取 PR 上单个提交的 unified diff。
func (s *Service) CommitDiff(ctx context.Context, ref PRRef, sha string) (string, error) {
	if !isHexSHA(sha) {
		return "", errors.New("forge: 无效的提交 SHA")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		out, se, err := s.runPR(cctx, ref, "api", fmt.Sprintf("repos/%s/commits/%s", ref.repoSlug(), sha),
			"-H", "Accept: application/vnd.github.diff")
		if err != nil {
			return "", errors.New(cliErrMsg(err, se))
		}
		if len(out) > 4<<20 {
			out = out[:4<<20] + "\n\n…（提交差异过大，已截断）\n"
		}
		return out, nil
	default:
		return "", errors.New("forge: 暂不支持读取单提交差异")
	}
}

func isHexSHA(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}
