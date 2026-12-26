package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"ccweb/backend/internal/clitool"
)

// Provider 按 PRRef.Forge（github / gitlab）对应到各自的托管 CLI 运行。
func (s *Service) providerManager(f string) (*clitool.Manager, error) {
	switch f {
	case "github":
		if s.GH == nil || s.GH.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
		}
		return s.GH, nil
	case "gitlab":
		if s.Glab == nil || s.Glab.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitLab CLI（glab）", ErrNotInstalled)
		}
		return s.Glab, nil
	default:
		return nil, errors.New("forge: 未知的托管平台: " + f)
	}
}

func (s *Service) runPR(ctx context.Context, ref PRRef, args ...string) (string, string, error) {
	m, err := s.providerManager(ref.Forge)
	if err != nil {
		return "", "", err
	}
	return m.ExecDirEnv(ctx, "", s.EnvForHost(m, ref.Host), args...)
}

// repoSlug 返回给 `--repo` 用的值（GitHub 接受 owner/repo，GitLab 接受 owner/repo）。
func (ref PRRef) repoSlug() string { return ref.Owner + "/" + ref.Repo }

// FindByBranch 查询指定仓库里源分支为 branch 的开放（含草稿）变更请求列表（最多 10 个）。
func (s *Service) FindByBranch(ctx context.Context, repo RepoRemote, branch string) ([]PRRef, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch repo.Forge {
	case "github":
		m := s.GH
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
		}
		out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, repo.Host),
			"pr", "list", "--repo", repo.Owner+"/"+repo.Name, "--head", branch,
			"--state", "open", "--limit", "10", "--json", "number,url")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		refs := make([]PRRef, 0, len(items))
		for _, it := range items {
			refs = append(refs, PRRef{
				Forge: "github", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name,
				Number: it.Number, URL: it.URL,
			})
		}
		return refs, nil
	case "gitlab":
		m := s.Glab
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitLab CLI（glab）", ErrNotInstalled)
		}
		out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, repo.Host),
			"mr", "list", "--repo", repo.Owner+"/"+repo.Name, "--source-branch", branch,
			"--per-page", "10", "--output", "json")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			IID    int    `json:"iid"`
			WebURL string `json:"web_url"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		refs := make([]PRRef, 0, len(items))
		for _, it := range items {
			u := it.WebURL
			if u == "" {
				u = fmt.Sprintf("https://%s/%s/%s/-/merge_requests/%d", repo.Host, repo.Owner, repo.Name, it.IID)
			}
			refs = append(refs, PRRef{
				Forge: "gitlab", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name,
				Number: it.IID, URL: u,
			})
		}
		return refs, nil
	default:
		return nil, nil
	}
}

// ListOpenByRepo 查询指定远端仓库当前所有开放（含草稿）的 PR / MR（按最近更新，最多 limit 个，默认 10）。
// 用于右侧栏 PR/MR 面板的仓库级自动发现：别人 fork 提来的 PR 源分支不在本地，按本地分支名查永远查不到。
func (s *Service) ListOpenByRepo(ctx context.Context, repo RepoRemote, limit int) ([]PRRef, error) {
	if limit <= 0 || limit > 30 {
		limit = 10
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch repo.Forge {
	case "github":
		m := s.GH
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitHub CLI（gh）", ErrNotInstalled)
		}
		out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, repo.Host),
			"pr", "list", "--repo", repo.Owner+"/"+repo.Name, "--state", "open",
			"--limit", fmt.Sprint(limit), "--json", "number,url")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			Number int    `json:"number"`
			URL    string `json:"url"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		refs := make([]PRRef, 0, len(items))
		for _, it := range items {
			refs = append(refs, PRRef{
				Forge: "github", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name,
				Number: it.Number, URL: it.URL,
			})
		}
		return refs, nil
	case "gitlab":
		m := s.Glab
		if m == nil || m.InstalledPath() == "" {
			return nil, fmt.Errorf("%w：GitLab CLI（glab）", ErrNotInstalled)
		}
		out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, repo.Host),
			"mr", "list", "--repo", repo.Owner+"/"+repo.Name,
			"--per-page", fmt.Sprint(limit), "--output", "json")
		if err != nil {
			return nil, errors.New(cliErrMsg(err, stderr))
		}
		var items []struct {
			IID    int    `json:"iid"`
			WebURL string `json:"web_url"`
		}
		if err := json.Unmarshal([]byte(out), &items); err != nil {
			return nil, err
		}
		refs := make([]PRRef, 0, len(items))
		for _, it := range items {
			u := it.WebURL
			if u == "" {
				u = fmt.Sprintf("https://%s/%s/%s/-/merge_requests/%d", repo.Host, repo.Owner, repo.Name, it.IID)
			}
			refs = append(refs, PRRef{
				Forge: "gitlab", Host: repo.Host, Owner: repo.Owner, Repo: repo.Name,
				Number: it.IID, URL: u,
			})
		}
		return refs, nil
	default:
		return nil, nil
	}
}

// Snapshot 读取一个 PR / MR 的详细状态快照。
func (s *Service) Snapshot(ctx context.Context, ref PRRef) (*PRSnapshot, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		return s.ghSnapshot(cctx, ref)
	case "gitlab":
		return s.glabSnapshot(cctx, ref)
	default:
		return nil, errors.New("forge: 未知的平台 " + ref.Forge)
	}
}

func (s *Service) ghSnapshot(ctx context.Context, ref PRRef) (*PRSnapshot, error) {
	fields := strings.Join([]string{
		"number", "title", "body", "url", "state", "isDraft", "author",
		"headRefName", "baseRefName", "headRefOid", "additions", "deletions",
		"statusCheckRollup", "reviewDecision", "reviews", "reviewRequests",
		"mergeable", "mergeStateStatus", "autoMergeRequest", "labels", "updatedAt",
	}, ",")
	m, err := s.providerManager("github")
	if err != nil {
		return nil, err
	}
	out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, ref.Host),
		"pr", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--json", fields)
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var raw struct {
		Title   string `json:"title"`
		Body    string `json:"body"`
		URL     string `json:"url"`
		State   string `json:"state"`
		IsDraft bool   `json:"isDraft"`
		Author  *struct {
			Login string `json:"login"`
		} `json:"author"`
		HeadRefName       string `json:"headRefName"`
		BaseRefName       string `json:"baseRefName"`
		HeadRefOid        string `json:"headRefOid"`
		Additions         int    `json:"additions"`
		Deletions         int    `json:"deletions"`
		Mergeable         string `json:"mergeable"`
		MergeState        string `json:"mergeStateStatus"`
		ReviewDecision    string `json:"reviewDecision"`
		UpdatedAt         string `json:"updatedAt"`
		StatusCheckRollup []struct {
			Name       string `json:"name"`
			Type       string `json:"__typename"`
			State      string `json:"state"`
			Conclusion string `json:"conclusion"`
			Details    string `json:"detailsUrl"`
			Link       string `json:"link"`
		} `json:"statusCheckRollup"`
		Reviews []struct {
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
			State string `json:"state"`
		} `json:"reviews"`
		ReviewRequests []struct {
			Login string `json:"login"`
			Name  string `json:"name"`
		} `json:"reviewRequests"`
		AutoMergeRequest *struct {
			MergeMethod string `json:"mergeMethod"`
		} `json:"autoMergeRequest"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	snap := &PRSnapshot{
		Ref:   PRRef{Forge: "github", Host: ref.Host, Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number, URL: ref.URL},
		Title: raw.Title, Body: raw.Body, State: strings.ToUpper(raw.State), Draft: raw.IsDraft,
		HeadBranch: raw.HeadRefName, BaseBranch: raw.BaseRefName, HeadSHA: raw.HeadRefOid,
		Additions: raw.Additions, Deletions: raw.Deletions, Mergeable: strings.ToLower(raw.Mergeable),
		MergeState: raw.MergeState, ReviewDecision: strings.ToLower(raw.ReviewDecision),
		AutoMerge: raw.AutoMergeRequest != nil,
		UpdatedAt: raw.UpdatedAt, FetchedAt: time.Now(),
	}
	if snap.Ref.URL == "" {
		snap.Ref.URL = ref.URL
	}
	if raw.Author != nil {
		snap.Author = raw.Author.Login
	}
	for _, l := range raw.Labels {
		snap.Labels = append(snap.Labels, l.Name)
	}

	// 检查汇总
	hasPending, hasFailure := false, false
	for _, c := range raw.StatusCheckRollup {
		st := strings.ToUpper(c.State)
		concl := strings.ToUpper(c.Conclusion)
		state := "pending"
		switch {
		case concl == "SUCCESS":
			state = "success"
		case concl == "FAILURE" || concl == "TIMED_OUT" || concl == "ACTION_REQUIRED" || concl == "STARTUP_FAILURE" || st == "FAILURE" || st == "ERROR":
			state = "failure"
			hasFailure = true
		case concl == "SKIPPED" || st == "SKIPPED":
			state = "skipped"
		case concl == "NEUTRAL" || concl == "CANCELLED" || st == "CANCELLED":
			state = "neutral"
		case st == "COMPLETED" && concl == "":
			state = "neutral"
		default:
			hasPending = true
		}
		link := c.Link
		if link == "" {
			link = c.Details
		}
		name := c.Name
		if name == "" {
			name = c.Type
		}
		snap.Checks = append(snap.Checks, Check{Name: name, State: state, Link: link})
	}
	switch {
	case len(raw.StatusCheckRollup) == 0:
		snap.ChecksState = "none"
	case hasFailure:
		snap.ChecksState = "failure"
	case hasPending:
		snap.ChecksState = "pending"
	default:
		snap.ChecksState = "success"
	}

	// 评审人：先放被请求的，再放已有结论的人（同一人以最新结论覆盖）
	reviewerMap := map[string]string{}
	var order []string
	for _, r := range raw.ReviewRequests {
		login := r.Login
		if login == "" {
			login = r.Name
		}
		if login != "" {
			if _, seen := reviewerMap[login]; !seen {
				order = append(order, login)
			}
			reviewerMap[login] = "PENDING"
		}
	}
	for _, r := range raw.Reviews {
		if r.Author == nil || r.Author.Login == "" {
			continue
		}
		login := r.Author.Login
		if _, seen := reviewerMap[login]; !seen {
			order = append(order, login)
		}
		if r.State != "DISMISSED" {
			reviewerMap[login] = r.State
		}
	}
	for _, login := range order {
		snap.Reviewers = append(snap.Reviewers, Reviewer{Login: login, State: reviewerMap[login]})
	}
	snap.CanReady = snap.State == "OPEN" && snap.Draft
	// GitHub 合并条件：open、非草稿、mergeable != CONFLICTING、mergeStateStatus 非 BLOCKED（ADMIN 也可合）
	snap.CanMerge = snap.State == "OPEN" && !snap.Draft &&
		!strings.EqualFold(raw.Mergeable, "CONFLICTING") &&
		raw.MergeState != "DIRTY"
	snap.MergeMethods = []string{"squash", "merge", "rebase"}
	return snap, nil
}

func (s *Service) glabSnapshot(ctx context.Context, ref PRRef) (*PRSnapshot, error) {
	m, err := s.providerManager("gitlab")
	if err != nil {
		return nil, err
	}
	out, stderr, err := m.ExecDirEnv(ctx, "", s.EnvForHost(m, ref.Host),
		"mr", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--output", "json")
	if err != nil {
		return nil, errors.New(cliErrMsg(err, stderr))
	}
	var raw struct {
		IID            int    `json:"iid"`
		Title          string `json:"title"`
		Description    string `json:"description"`
		WebURL         string `json:"web_url"`
		State          string `json:"state"` // opened / closed / merged / locked
		Draft          bool   `json:"draft"`
		WorkInProgress bool   `json:"work_in_progress"`
		Author         *struct {
			Username string `json:"username"`
		} `json:"author"`
		SourceBranch              string   `json:"source_branch"`
		TargetBranch              string   `json:"target_branch"`
		SHA                       string   `json:"sha"`
		DetailedMergeStatus       string   `json:"detailed_merge_status"`
		HasConflicts              bool     `json:"has_conflicts"`
		MergeStatus               string   `json:"merge_status"`
		AutoMergeEnabled          bool     `json:"auto_merge_enabled"`
		MergeWhenPipelineSucceeds bool     `json:"merge_when_pipeline_succeeds"`
		Labels                    []string `json:"labels"`
		UpdatedAt                 string   `json:"updated_at"`
		ChangesCount              string   `json:"changes_count"`
		Reviewers                 []struct {
			Username string `json:"username"`
		} `json:"reviewers"`
		Pipeline *struct {
			Status string `json:"status"`
			WebURL string `json:"web_url"`
		} `json:"pipeline"`
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, err
	}
	state := "CLOSED"
	switch strings.ToLower(raw.State) {
	case "opened":
		state = "OPEN"
	case "merged":
		state = "MERGED"
	}
	snap := &PRSnapshot{
		Ref:   PRRef{Forge: "gitlab", Host: ref.Host, Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number, URL: ref.URL},
		Title: raw.Title, Body: raw.Description, State: state, Draft: raw.Draft || raw.WorkInProgress,
		HeadBranch: raw.SourceBranch, BaseBranch: raw.TargetBranch, HeadSHA: raw.SHA,
		MergeState: raw.DetailedMergeStatus, AutoMerge: raw.AutoMergeEnabled || raw.MergeWhenPipelineSucceeds,
		Labels: raw.Labels, UpdatedAt: raw.UpdatedAt, FetchedAt: time.Now(),
	}
	if snap.Ref.URL == "" {
		snap.Ref.URL = raw.WebURL
	}
	if raw.Author != nil {
		snap.Author = raw.Author.Username
	}
	if raw.Pipeline != nil {
		cs := "pending"
		switch raw.Pipeline.Status {
		case "success":
			cs = "success"
		case "failed", "canceled":
			cs = "failure"
		case "manual", "skipped":
			cs = "skipped"
		}
		snap.ChecksState = cs
		snap.Checks = append(snap.Checks, Check{Name: "pipeline", State: cs, Link: raw.Pipeline.WebURL})
	} else {
		snap.ChecksState = "none"
	}
	for _, rv := range raw.Reviewers {
		snap.Reviewers = append(snap.Reviewers, Reviewer{Login: rv.Username, State: "PENDING"})
	}
	// GitLab 合并条件：open、非草稿、无冲突、detailed_merge_status 非阻塞态
	snap.CanMerge = snap.State == "OPEN" && !snap.Draft && !raw.HasConflicts && glabMergeableStatus(raw.DetailedMergeStatus)
	snap.CanReady = snap.State == "OPEN" && snap.Draft
	snap.MergeMethods = []string{"merge", "squash", "rebase"}
	return snap, nil
}

func glabMergeableStatus(s string) bool {
	switch strings.ToLower(s) {
	case "mergeable", "":
		return true
	default:
		return false
	}
}

// Diff 读取变更请求的 unified patch（钉在 headSha 上）。
func (s *Service) Diff(ctx context.Context, ref PRRef) (string, error) {
	return s.DiffAt(ctx, ref, "")
}

// DiffAt 拉取指定 headSHA 对应的补丁；headSHA 为空时才按远端当前实时 head 拉取。
// 缓存层必须传钉死的 headSHA，确保缓存键里的 sha 与实际拉取的补丁版本严格一致。
func (s *Service) DiffAt(ctx context.Context, ref PRRef, headSHA string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		m, err := s.providerManager("github")
		if err != nil {
			return "", err
		}
		// 用 compare API 拉 merge-base...head：避免 `gh pr diff` 在 >300 文件或大 PR 上的截断限制。
		// 若拿不到 base sha（快照未读），先读一次 PR 的 baseRefOid。
		baseSha, headSha := "", strings.TrimSpace(headSHA)
		if out, _, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, ref.Host),
			"pr", "view", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--json", "baseRefOid,headRefOid"); err == nil {
			var v struct {
				BaseRefOid string `json:"baseRefOid"`
				HeadRefOid string `json:"headRefOid"`
			}
			if json.Unmarshal([]byte(out), &v) == nil {
				baseSha = v.BaseRefOid
				if headSha == "" {
					headSha = v.HeadRefOid
				}
			}
		}
		if baseSha != "" && headSha != "" {
			patch, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, ref.Host),
				"api", "-H", "Accept: application/vnd.github.diff", "-H", "X-GitHub-Api-Version: 2022-11-28",
				fmt.Sprintf("repos/%s/%s/compare/%s...%s", ref.Owner, ref.Repo, baseSha, headSha))
			if err == nil && strings.TrimSpace(patch) != "" {
				return patch, nil
			}
			_ = se
		}
		out, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, ref.Host),
			"pr", "diff", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--color=never")
		if err != nil {
			return "", errors.New(cliErrMsg(err, se))
		}
		return out, nil
	case "gitlab":
		m, err := s.providerManager("gitlab")
		if err != nil {
			return "", err
		}
		out, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, ref.Host),
			"mr", "diff", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--raw", "--color=never")
		if err != nil {
			return "", errors.New(cliErrMsg(err, se))
		}
		return out, nil
	default:
		return "", errors.New("forge: 未知的平台 " + ref.Forge)
	}
}

// Ready 把草稿标记为可评审（ready for review）。
func (s *Service) Ready(ctx context.Context, ref PRRef) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		_, se, err := s.runPR(cctx, ref, "pr", "ready", fmt.Sprint(ref.Number), "--repo", ref.repoSlug())
		if err != nil {
			return errors.New(cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return nil
	case "gitlab":
		// glab mr update --draft=false 把草稿标记为可评审
		_, se, err := s.runPR(cctx, ref, "mr", "update", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--draft=false")
		if err != nil {
			// 部分旧版本是 --ready
			_, se2, err2 := s.runPR(cctx, ref, "mr", "update", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--ready")
			if err2 != nil {
				return errors.New(cliErrMsg(err, se+"; "+se2))
			}
		}
		s.invalidatePR(ref)
		return nil
	}
	return errors.New("forge: 不支持的平台")
}

// Merge 合并变更请求。
//
//   - headSHA 必填：gh 走 --match-head-commit（GitHub API 原生 expectedHeadOid 原子校验）；
//     glab 走 --sha（API 原生 sha 校验）。head 移动后远端会拒绝，不会出现「合了没看过的新提交」。
//   - method: "merge" / "squash" / "rebase"。
//   - auto: 为真时启用自动合并（GitHub 等要求满足后再合；GitLab 默认即 auto-merge=true）。
//   - deleteBranch: 合并成功后删除源分支（默认 false，保守不删远端分支）。
func (s *Service) Merge(ctx context.Context, ref PRRef, method, headSHA string, auto, deleteBranch bool) error {
	if strings.TrimSpace(headSHA) == "" {
		return errors.New("forge: 合并必须指定用户确认的 head SHA")
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		args := []string{"pr", "merge", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(), "--match-head-commit", headSHA}
		switch method {
		case "merge":
			args = append(args, "--merge")
		case "rebase":
			args = append(args, "--rebase")
		default:
			args = append(args, "--squash")
		}
		if auto {
			args = append(args, "--auto")
		}
		if deleteBranch {
			// 只传 --delete-branch 给 gh：gh 只在 cwd 属于同一仓库时才删本地分支；我们 cwd 为空不会误删本地。
			args = append(args, "--delete-branch")
		}
		_, se, err := s.runPR(cctx, ref, args...)
		if err != nil {
			return errors.New(cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return nil
	case "gitlab":
		// 合并 rebase 时 GitLab 会改写 head，与 --sha 互斥：先走 rebase 命令（如有必要）或直接拒绝。
		if method == "rebase" {
			return errors.New("forge: GitLab 的 rebase 会改写提交 SHA，为保证按确认版本合并请选 merge 或 squash")
		}
		args := []string{"mr", "merge", fmt.Sprint(ref.Number), "--repo", ref.repoSlug(),
			"--yes", "--sha", headSHA, "--auto-merge=false"}
		if method == "squash" {
			args = append(args, "--squash")
		}
		if auto {
			args = append(args, "--auto-merge=true")
		}
		if deleteBranch {
			args = append(args, "--remove-source-branch")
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

// ReviewComments 读取变更请求的评论与评审条目（合并普通评论、行内评论与评审结论，按时间正序）。
func (s *Service) ReviewComments(ctx context.Context, ref PRRef) ([]PRComment, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch ref.Forge {
	case "github":
		var all []PRComment
		// 1. 普通会话评论
		if out, se, err := s.runPR(cctx, ref, "api",
			fmt.Sprintf("repos/%s/%s/issues/%d/comments?per_page=50", ref.Owner, ref.Repo, ref.Number)); err == nil {
			var items []struct {
				Body      string `json:"body"`
				HTMLURL   string `json:"html_url"`
				CreatedAt string `json:"created_at"`
				User      *struct {
					Login string `json:"login"`
				} `json:"user"`
			}
			if json.Unmarshal([]byte(out), &items) == nil {
				for _, it := range items {
					author := ""
					if it.User != nil {
						author = it.User.Login
					}
					all = append(all, PRComment{Author: author, Body: it.Body, URL: it.HTMLURL, Kind: "issue", CreatedAt: it.CreatedAt})
				}
			} else {
				_ = se
			}
		}
		// 2. 行内评审评论（附文件与行号）
		if out, _, err := s.runPR(cctx, ref, "api",
			fmt.Sprintf("repos/%s/%s/pulls/%d/comments?per_page=100", ref.Owner, ref.Repo, ref.Number)); err == nil {
			var items []struct {
				Body      string `json:"body"`
				HTMLURL   string `json:"html_url"`
				Path      string `json:"path"`
				Line      int    `json:"line"`
				OrigLine  int    `json:"original_line"`
				CreatedAt string `json:"created_at"`
				User      *struct {
					Login string `json:"login"`
				} `json:"user"`
			}
			if json.Unmarshal([]byte(out), &items) == nil {
				for _, it := range items {
					author := ""
					if it.User != nil {
						author = it.User.Login
					}
					line := it.Line
					if line == 0 {
						line = it.OrigLine
					}
					all = append(all, PRComment{
						Author: author, Body: it.Body, URL: it.HTMLURL, Kind: "inline",
						Path: it.Path, Line: line, CreatedAt: it.CreatedAt,
					})
				}
			}
		}
		// 3. 评审结论（带正文的 review 或 APPROVED / CHANGES_REQUESTED 决策）
		if out, _, err := s.runPR(cctx, ref, "api",
			fmt.Sprintf("repos/%s/%s/pulls/%d/reviews?per_page=50", ref.Owner, ref.Repo, ref.Number)); err == nil {
			var items []struct {
				Body      string `json:"body"`
				State     string `json:"state"`
				HTMLURL   string `json:"html_url"`
				CreatedAt string `json:"submitted_at"`
				User      *struct {
					Login string `json:"login"`
				} `json:"user"`
			}
			if json.Unmarshal([]byte(out), &items) == nil {
				for _, it := range items {
					st := strings.ToUpper(it.State)
					if st == "PENDING" || st == "DISMISSED" {
						continue
					}
					body := strings.TrimSpace(it.Body)
					if body == "" && st != "APPROVED" && st != "CHANGES_REQUESTED" {
						continue
					}
					author := ""
					if it.User != nil {
						author = it.User.Login
					}
					if body == "" {
						if st == "APPROVED" {
							body = "Approved these changes"
						} else {
							body = "Requested changes"
						}
					}
					all = append(all, PRComment{
						Author: author, Body: body, URL: it.HTMLURL, Kind: "review",
						ReviewState: st, CreatedAt: it.CreatedAt,
					})
				}
			}
		}
		sort.SliceStable(all, func(i, j int) bool { return all[i].CreatedAt < all[j].CreatedAt })
		if all == nil {
			all = []PRComment{}
		}
		return all, nil
	case "gitlab":
		out, se, err := s.runPR(cctx, ref, "api",
			"--method", "GET",
			fmt.Sprintf("projects/%s/merge_requests/%d/notes?per_page=50&sort=asc", urlQueryEscape(ref.repoSlug()), ref.Number))
		if err != nil {
			return nil, errors.New(cliErrMsg(err, se))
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
		var outList []PRComment
		for _, it := range items {
			if it.System || strings.TrimSpace(it.Body) == "" {
				continue
			}
			author := ""
			if it.Author != nil {
				author = it.Author.Username
			}
			outList = append(outList, PRComment{Author: author, Body: it.Body, Kind: "issue", CreatedAt: it.CreatedAt})
		}
		return outList, nil
	}
	return nil, nil
}

func urlQueryEscape(s string) string {
	r := strings.NewReplacer("%", "%25", "/", "%2F", " ", "%20", "?", "%3F")
	return r.Replace(s)
}

func cliErrMsg(err error, stderr string) string {
	msg := strings.TrimSpace(stderr)
	if msg != "" {
		return msg
	}
	return err.Error()
}
