package forge

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/netproxy"
)

// Service 封装 gh / glab 的 PR / MR 读取与简单写操作。
//
// 不包含任何持久状态或轮询循环——轮询订阅由 gateway 按「右栏可见才订阅」
// 的生命周期管理（与 git.watch 同一原则），这里只做无状态调用与短时缓存。
type Service struct {
	GH    *clitool.Manager
	Glab  *clitool.Manager
	Proxy func() string

	mu             sync.Mutex
	snapCache      map[string]snapCacheEntry
	diffCache      map[string]diffCacheEntry
	cmtCache       map[string]cmtCacheEntry
	viewerCache    map[string]viewerCacheEntry
	authCache      map[string]authStatusCacheEntry
	issueListCache map[string]issueListCacheEntry
	issueCache     map[string]issueDetailCacheEntry
	issueCmtCache  map[string]issueCommentsCacheEntry
	discListCache  map[string]discussionListCacheEntry
	discCache      map[string]discussionDetailCacheEntry
	discCmtCache   map[string]discussionCommentsCacheEntry
	/* 跨仓库视角列表的议题/讨论缓存（key 与 viewerCache 同构，值类型不同） */
	viewerIssueCache map[string]viewerIssueCacheEntry
	viewerDiscCache  map[string]viewerDiscCacheEntry
}

type snapCacheEntry struct {
	snap    *PRSnapshot
	errStr  string
	expires time.Time
}

type diffCacheEntry struct {
	diff   string
	errStr string
}

type cmtCacheEntry struct {
	comments []PRComment
	errStr   string
	expires  time.Time
}

type viewerCacheEntry struct {
	items   []ViewerPR
	expires time.Time
}

type viewerIssueCacheEntry struct {
	items   []IssueListItem
	expires time.Time
}

type viewerDiscCacheEntry struct {
	items   []DiscussionListItem
	expires time.Time
}

func NewService(gh, glab *clitool.Manager) *Service {
	return &Service{
		GH: gh, Glab: glab,
		snapCache:        make(map[string]snapCacheEntry),
		diffCache:        make(map[string]diffCacheEntry),
		cmtCache:         make(map[string]cmtCacheEntry),
		authCache:        make(map[string]authStatusCacheEntry),
		viewerCache:      make(map[string]viewerCacheEntry),
		issueListCache:   make(map[string]issueListCacheEntry),
		issueCache:       make(map[string]issueDetailCacheEntry),
		issueCmtCache:    make(map[string]issueCommentsCacheEntry),
		discListCache:    make(map[string]discussionListCacheEntry),
		discCache:        make(map[string]discussionDetailCacheEntry),
		discCmtCache:     make(map[string]discussionCommentsCacheEntry),
		viewerIssueCache: make(map[string]viewerIssueCacheEntry),
		viewerDiscCache:  make(map[string]viewerDiscCacheEntry),
	}
}

func (s *Service) managerFor(tool string) *clitool.Manager {
	switch tool {
	case clitool.ToolGH:
		return s.GH
	case clitool.ToolGlab:
		return s.Glab
	default:
		return nil
	}
}

// RepoRemote 是从 Git remote URL 解析出的代码托管仓库。
type RepoRemote struct {
	Forge string `json:"forge"` // "github" | "gitlab" | "" (未识别)
	Host  string `json:"host"`
	Owner string `json:"owner"` // GitLab 可能是 group/sub
	Name  string `json:"name"`
}

// PRRef 是一个变更请求引用。
type PRRef struct {
	Forge  string `json:"forge"` // github / gitlab
	Host   string `json:"host"`
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

func (r PRRef) Key() string {
	return strings.ToLower(fmt.Sprintf("%s|%s|%s/%s|%d", r.Forge, r.Host, r.Owner, r.Repo, r.Number))
}

// Check 是一条检查 / CI 状态。
type Check struct {
	Name  string `json:"name"`
	State string `json:"state"` // success / failure / pending / skipped / neutral
	Link  string `json:"link,omitempty"`
}

// Reviewer 是评审人及其最近结论。
type Reviewer struct {
	Login string `json:"login"`
	State string `json:"state,omitempty"` // APPROVED / CHANGES_REQUESTED / COMMENTED / PENDING
}

// PRSnapshot 是一个 PR / MR 的状态快照。
type PRSnapshot struct {
	Ref             PRRef      `json:"ref"`
	Title           string     `json:"title"`
	Body            string     `json:"body,omitempty"`
	State           string     `json:"state"` // OPEN / CLOSED / MERGED
	Draft           bool       `json:"draft"`
	Author          string     `json:"author,omitempty"`
	HeadBranch      string     `json:"head_branch"`
	BaseBranch      string     `json:"base_branch"`
	HeadSHA         string     `json:"head_sha"`
	Additions       int        `json:"additions"`
	Deletions       int        `json:"deletions"`
	Checks          []Check    `json:"checks,omitempty"`
	ChecksState     string     `json:"checks_state"` // success / failure / pending / none
	ReviewDecision  string     `json:"review_decision,omitempty"`
	Reviewers       []Reviewer `json:"reviewers,omitempty"`
	Mergeable       string     `json:"mergeable,omitempty"`
	MergeState      string     `json:"merge_state,omitempty"`
	CanMerge        bool       `json:"can_merge"`
	CanReady        bool       `json:"can_ready"`
	MergeMethods    []string   `json:"merge_methods,omitempty"`
	AutoMerge       bool       `json:"auto_merge,omitempty"`
	UnresolvedCount int        `json:"unresolved_count,omitempty"`
	Labels          []string   `json:"labels,omitempty"`
	UpdatedAt       string     `json:"updated_at"`
	Error           string     `json:"error,omitempty"`
	FetchedAt       time.Time  `json:"fetched_at"`
}

// PRComment 是 PR 时间线上的评论或评审正文摘要（用于「引用到对话」）。
type PRComment struct {
	Author      string `json:"author"`
	Body        string `json:"body"`
	URL         string `json:"url,omitempty"`
	Kind        string `json:"kind,omitempty"`         // issue（普通评论）/ inline（行内评论）/ review（评审结论）
	ReviewState string `json:"review_state,omitempty"` // APPROVED / CHANGES_REQUESTED / COMMENTED
	Path        string `json:"path,omitempty"`         // 行内评论所在文件
	Line        int    `json:"line,omitempty"`         // 行内评论行号
	CreatedAt   string `json:"created_at,omitempty"`   // 用于按时间排序合并三类条目
}

// ParseRepoRemote 把 `git remote get-url` 输出解析为 RepoRemote。
// 支持 scp 形式（git@host:owner/repo.git）与 http(s)/ssh/git URL。
func ParseRepoRemote(rawURL string) (RepoRemote, error) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return RepoRemote{}, errors.New("forge: 远端地址为空")
	}
	if strings.Contains(s, "://") {
		rest := s[strings.Index(s, "://")+3:]
		slash := strings.IndexByte(rest, '/')
		hostPart, pathPart := rest, ""
		if slash >= 0 {
			hostPart, pathPart = rest[:slash], rest[slash+1:]
		}
		if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
			hostPart = hostPart[at+1:]
		}
		return repoFromHostPath(hostPart, pathPart)
	}
	// scp-like: user@host:owner/repo.git（注意 IPv6 [::1]:... 暂按常规主机处理）
	if at := strings.IndexByte(s, '@'); at >= 0 {
		s = s[at+1:]
	}
	colon := strings.IndexByte(s, ':')
	if colon >= 0 {
		return repoFromHostPath(s[:colon], s[colon+1:])
	}
	return RepoRemote{}, fmt.Errorf("forge: 无法识别的远端地址 %q", rawURL)
}

func repoFromHostPath(host, p string) (RepoRemote, error) {
	host = strings.ToLower(strings.TrimSpace(host))
	p = strings.Trim(strings.TrimSuffix(p, ".git"), "/")
	parts := strings.Split(p, "/")
	if len(parts) < 2 || host == "" {
		return RepoRemote{}, fmt.Errorf("forge: 仓库路径不完整 %q", p)
	}
	owner := strings.Join(parts[:len(parts)-1], "/")
	name := parts[len(parts)-1]
	out := RepoRemote{Host: host, Owner: owner, Name: name}
	switch {
	case host == "github.com" || strings.Contains(host, "github"):
		out.Forge = "github"
	case host == "gitlab.com" || strings.Contains(host, "gitlab"):
		out.Forge = "gitlab"
	}
	return out, nil
}

// ParsePRURL 把 PR / MR 网页 URL 解析为 PRRef。
func ParsePRURL(u string) (PRRef, error) {
	s := strings.TrimSpace(u)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	// 去掉 fragment 与 query
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) < 3 {
		return PRRef{}, fmt.Errorf("forge: 不是有效的变更请求 URL: %q", u)
	}
	host := strings.ToLower(parts[0])
	rest := parts[1:]
	// GitHub: <owner>/<repo>/pull/<num>
	// GitLab: <group>/.../<proj>/-/merge_requests/<num>
	if idx := indexSlice(rest, "pull"); idx >= 2 && idx+1 < len(rest) {
		n, ok := parsePosInt(rest[idx+1])
		if !ok {
			return PRRef{}, fmt.Errorf("forge: PR 编号无效: %s", u)
		}
		owner := strings.Join(rest[:idx-1], "/")
		repo := rest[idx-1]
		return PRRef{
			Forge: "github", Host: host, Owner: owner, Repo: repo, Number: n,
			URL: fmt.Sprintf("https://%s/%s/%s/pull/%d", host, owner, repo, n),
		}, nil
	}
	for i, seg := range rest {
		if seg == "-" && i+2 < len(rest) && rest[i+1] == "merge_requests" {
			n, ok := parsePosInt(rest[i+2])
			if !ok || i < 2 {
				return PRRef{}, fmt.Errorf("forge: MR 编号无效: %s", u)
			}
			owner := strings.Join(rest[:i-1], "/")
			repo := rest[i-1]
			return PRRef{
				Forge: "gitlab", Host: host, Owner: owner, Repo: repo, Number: n,
				URL: fmt.Sprintf("https://%s/%s/%s/-/merge_requests/%d", host, owner, repo, n),
			}, nil
		}
	}
	return PRRef{}, fmt.Errorf("forge: 不支持识别的变更请求 URL: %q", u)
}

func indexSlice(ss []string, want string) int {
	for i, s := range ss {
		if s == want {
			return i
		}
	}
	return -1
}

func parsePosInt(s string) (int, bool) {
	n := 0
	if s == "" || len(s) > 9 {
		return 0, false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, n > 0
}

func (s *Service) proxyArgs(extraEnv ...string) string {
	if s.Proxy != nil {
		return strings.TrimSpace(s.Proxy())
	}
	return ""
}

func proxyEnvPairs(raw string) []string {
	if raw == "" {
		return nil
	}
	return netproxy.Env(raw)
}

// EnvForHost 返回带代理、非交互与指定主机的子进程 env（在 clitool 已清理的基础上补 host 环境变量）。
//
// **必须按工具区分**：gh 只认 `GH_HOST`，glab 只认 `GITLAB_HOST`（且我们的 --repo 只传 owner/repo
// 不带 host）。过去统一只写 GH_HOST，导致自建 GitLab 的所有 mr view / merge / 评论都落到了
// 默认的 gitlab.com 上——如果 gitlab.com 上恰好存在同名 group/proj，合并或关闭会作用到错误平台。
func (s *Service) EnvForHost(m *clitool.Manager, host string) []string {
	env := m.Env()
	out := []string{}
	for _, kv := range env {
		if strings.HasPrefix(kv, "GH_HOST=") || strings.HasPrefix(kv, "GITLAB_HOST=") {
			continue
		}
		out = append(out, kv)
	}
	host = strings.TrimSpace(host)
	if host != "" {
		if m == s.Glab {
			out = append(out, "GITLAB_HOST="+host)
		} else {
			out = append(out, "GH_HOST="+host)
		}
	}
	return out
}

// ViewerPR 是「代码评审」列表里的轻量条目（不含逐条 diff/检查明细，避免几十次 gh pr view）。
type ViewerPR struct {
	Ref       PRRef  `json:"ref"`
	Title     string `json:"title"`
	State     string `json:"state"` // OPEN / CLOSED / MERGED
	Draft     bool   `json:"draft"`
	Author    string `json:"author,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// PRCommit 是 PR 的一个提交摘要。
type PRCommit struct {
	OID             string `json:"oid"`
	MessageHeadline string `json:"message_headline"`
	AuthorName      string `json:"author_name,omitempty"`
	AuthoredDate    string `json:"authored_date,omitempty"`
}
