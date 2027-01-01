package gitctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// WorktreeDirRel 是面板/会话创建的工作树统一放置位置（相对源仓库根目录）。
// 与 Claude CLI 原生 EnterWorktree 默认目录一致。
const WorktreeDirRel = ".claude/worktrees"

// Worktree 是 `git worktree list --porcelain` 的一条登记记录。
type Worktree struct {
	Path     string `json:"path"`
	Head     string `json:"head,omitempty"`
	Branch   string `json:"branch,omitempty"` // 短分支名（refs/heads/ 之后），分离 HEAD 为空
	Detached bool   `json:"detached,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	IsMain   bool   `json:"is_main"`
	// Managed 表示目录落在本仓库的 .claude/worktrees/ 下（可由面板/会话托管清理）。
	Managed bool `json:"managed,omitempty"`
	// Exists 表示目录当前在文件系统上存在。
	Exists bool `json:"exists"`
}

// ListWorktrees 返回仓库登记的全部工作树（含主检出）。
func ListWorktrees(ctx context.Context, cwd string) ([]Worktree, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return nil, err
	}
	return ListWorktreesAt(ctx, root)
}

// ListWorktreesAt 在已确定的仓库根目录运行 `worktree list --porcelain -z`（老版本无 -z 时降级文本）。
func ListWorktreesAt(ctx context.Context, root string) ([]Worktree, error) {
	raw, err := run(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		// -z 是 git 2.35+ 特性；老版本退回行格式。
		raw, err = run(ctx, root, "worktree", "list", "--porcelain")
		if err != nil {
			return nil, err
		}
		return parseWorktrees(strings.Split(raw, "\n"), root), nil
	}
	return parseWorktrees(strings.Split(raw, "\x00"), root), nil
}

func parseWorktrees(tokens []string, mainRoot string) []Worktree {
	out := []Worktree{}
	cur := Worktree{}
	flush := func() {
		if cur.Path == "" {
			return
		}
		rel, err := filepath.Rel(mainRoot, cur.Path)
		cur.IsMain = cur.Path == mainRoot
		cur.Managed = err == nil && strings.HasPrefix(rel, ".claude"+string(filepath.Separator)+"worktrees"+string(filepath.Separator))
		if st, err := os.Stat(cur.Path); err == nil && st.IsDir() {
			cur.Exists = true
		}
		out = append(out, cur)
		cur = Worktree{}
	}
	for _, tok := range tokens {
		line := strings.TrimSpace(tok)
		if line == "" {
			// -z 模式属性间是 NUL，属性块之间也是空 token；非 -z 模式空行分隔块。
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur.Path = strings.TrimPrefix(line, "worktree ")
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "detached":
			cur.Detached = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return out
}

// ValidateBranchName 校验新分支名：只用字母数字开头，避免任何以 `-` 开头的选项注入。
func ValidateBranchName(ctx context.Context, root, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.ContainsRune(name, 0) {
		return errors.New("git: 分支名不能为空且不超过 200 字符")
	}
	first := rune(name[0])
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return errors.New("git: 分支名必须以字母或数字开头")
	}
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, "-") {
			return errors.New("git: 分支名的每段不能以 - 开头")
		}
	}
	if _, err := run(ctx, root, "check-ref-format", "--branch", name); err != nil {
		return errors.New("git: 非法的分支名: " + name)
	}
	return nil
}

// WorktreeBases 返回可作为工作树基准的本地分支与远程跟踪分支完整 ref 列表（供前端下拉）。
//
// RemoteName 是远程分支所属的 remote（remote 名可以含 '/'，按配置的最长前缀匹配）；
// Default 标记该远程分支是 `refs/remotes/<remote>/HEAD` 指向的远程默认分支。
type WorktreeBase struct {
	Ref        string `json:"ref"`
	Name       string `json:"name"`
	Remote     bool   `json:"remote"`
	RemoteName string `json:"remote_name,omitempty"`
	Default    bool   `json:"default,omitempty"`
	CommitTs   int64  `json:"commit_ts,omitempty"`
}

// worktreeRemoteNames 返回仓库配置的 remote 名列表（按 git remote 的顺序）。
func worktreeRemoteNames(ctx context.Context, root string) []string {
	raw, err := run(ctx, root, "remote")
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// worktreeOwningRemote 找出跟踪分支 `<remote>/<branch>` 属于哪个 remote：
// remote 名可能自身含 '/'，所以按已配置 remote 里的最长前缀匹配；找不到配置时退回首段。
func worktreeOwningRemote(branch string, remotes []string) string {
	best := ""
	for _, remote := range remotes {
		if strings.HasPrefix(branch, remote+"/") && len(remote) > len(best) {
			best = remote
		}
	}
	if best != "" {
		return best
	}
	if i := strings.Index(branch, "/"); i > 0 {
		return branch[:i]
	}
	return ""
}

func ListWorktreeBases(ctx context.Context, cwd string) ([]WorktreeBase, string, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return nil, "", err
	}
	raw, err := run(ctx, root,
		"for-each-ref", "--sort=-committerdate", "--count=200",
		"--format=%(refname)%1f%(objectname)%1f%(committerdate:unix)%1f%(symref)",
		"refs/heads", "refs/remotes")
	if err != nil {
		return nil, "", err
	}
	type baseEntry struct {
		ref    string
		name   string
		remote bool
		ts     int64
	}
	var entries []baseEntry
	defaultRefs := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.Split(line, "\x1f")
		if len(parts) < 4 {
			continue
		}
		ref, symref := parts[0], parts[3]
		if symref != "" {
			// `refs/remotes/<remote>/HEAD` 的 symref 指向该远程的默认分支；
			// HEAD 自身不能作为基准，但用它给目标分支打上 Default 标记。
			if strings.HasPrefix(ref, "refs/remotes/") && strings.HasSuffix(ref, "/HEAD") && strings.HasPrefix(symref, "refs/remotes/") {
				defaultRefs[symref] = true
			}
			continue
		}
		ts, _ := strconv.ParseInt(parts[2], 10, 64)
		remote := strings.HasPrefix(ref, "refs/remotes/")
		name := strings.TrimPrefix(ref, "refs/heads/")
		if remote {
			name = strings.TrimPrefix(ref, "refs/remotes/")
		}
		if name == "" || strings.HasSuffix(ref, "/HEAD") {
			continue
		}
		entries = append(entries, baseEntry{ref: ref, name: name, remote: remote, ts: ts})
	}
	remotes := worktreeRemoteNames(ctx, root)
	out := make([]WorktreeBase, 0, len(entries))
	for _, e := range entries {
		remoteName := ""
		if e.remote {
			remoteName = worktreeOwningRemote(e.name, remotes)
		}
		out = append(out, WorktreeBase{
			Ref:        e.ref,
			Name:       e.name,
			Remote:     e.remote,
			RemoteName: remoteName,
			Default:    defaultRefs[e.ref],
			CommitTs:   e.ts,
		})
	}
	current := ""
	if rawBranch, err := run(ctx, root, "symbolic-ref", "--short", "-q", "HEAD"); err == nil {
		current = strings.TrimSpace(rawBranch)
	}
	return out, current, nil
}

// WorktreeNameErrorCode 标识创建工作树时的命名冲突类别，供前端弹出「改名重试」。
const (
	WTCodeBranchExists  = "branch_exists"
	WTCodeDirExists     = "dir_exists"
	WTCodeInvalidBranch = "invalid_branch"
	WTCodeBranchChecked = "branch_checked_out"
	WTCodeBranchMissing = "branch_missing"
)

// WorktreeNameError 是可由用户改名后重试的创建工作树错误。
type WorktreeNameError struct {
	Code    string
	Branch  string
	Message string
}

func (e *WorktreeNameError) Error() string { return e.Message }

// WorktreeNameErrorOf 返回 err 对应的命名错误（没有则返回 nil）。
func WorktreeNameErrorOf(err error) *WorktreeNameError {
	var ne *WorktreeNameError
	if errors.As(err, &ne) {
		return ne
	}
	return nil
}

// CreateWorktreeOptions 是创建工作树的参数。
type CreateWorktreeOptions struct {
	// Name 是分支名（ExistingBranch 非空时忽略 Name）。
	Name string
	// AutoNameSeed 非空且 Name 为空时，自动分支名取 "ccweb/"+AutoNameSeed
	// （撞名再加 4 位随机短后缀）；两者都空时退回纯随机名。
	AutoNameSeed string
	// From 是完整 ref（refs/heads/... 或 refs/remotes/...）；空串 = 当前 HEAD。
	From string
	// Fetch 为真时，From 必须是 refs/remotes/<remote>/<branch>，先只 fetch 该分支。
	Fetch bool
	// ExistingBranch 非空表示「为已存在的本地分支建工作树」，不新建分支、忽略 From。
	ExistingBranch string
}

// CreateWorktreeResult 返回创建工作树的结果。
type CreateWorktreeResult struct {
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	BaseCommit string `json:"base_commit"`
}

// WorktreeNameExists 报告同名分支是否已存在。
func WorktreeBranchExists(ctx context.Context, root, branch string) (bool, error) {
	out, err := run(ctx, root, "show-ref", "--verify", "--quiet", "--end-of-options", "refs/heads/"+branch)
	_ = out
	if err != nil {
		if ce := new(CommandError); errors.As(err, &ce) && ce.Code == 1 {
			return false, nil
		}
		return false, nil
	}
	return true, nil
}

// AddWorktree 在 `<root>/.claude/worktrees/<安全名>` 创建新分支工作树。
//
// 目录名由分支名派生（`/` 换成 `-`），只落在主仓 `.claude/worktrees/` 下，
// 并自动往 `<commonDir>/info/exclude` 写 `.claude/worktrees/` 忽略项，
// 避免主仓 `git status --untracked-files=all` 把工作树文件全列出来。
func AddWorktree(ctx context.Context, cwd string, opts CreateWorktreeOptions) (CreateWorktreeResult, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	commonDir, err := commonGitDir(ctx, root)
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	branch := strings.TrimSpace(opts.Name)
	existingBranch := strings.TrimSpace(opts.ExistingBranch)
	autoSeed := strings.TrimSpace(opts.AutoNameSeed)
	autoGenerated := branch == "" && existingBranch == ""
	if existingBranch != "" {
		// 为已有本地分支建工作树（不新建分支）。
		branch = existingBranch
		if err := ValidateBranchName(ctx, root, branch); err != nil {
			return CreateWorktreeResult{}, err
		}
		exists, _ := WorktreeBranchExists(ctx, root, branch)
		if !exists {
			return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeBranchMissing, Branch: branch, Message: "git: 本地分支不存在: " + branch}
		}
		for _, w := range wtsMustList(ctx, root) {
			if w.Branch == branch {
				return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeBranchChecked, Branch: branch, Message: "git: 分支「" + branch + "」已在工作树中检出: " + w.Path}
			}
		}
	} else {
		if branch == "" {
			if autoSeed != "" {
				branch = uniqueAutoWorktreeBranch(ctx, root, "ccweb/"+autoSeed)
			} else {
				branch = "ccweb/" + strings.ToLower(randomHex4()[:8])
			}
		}
		if err := ValidateBranchName(ctx, root, branch); err != nil {
			return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeInvalidBranch, Branch: branch, Message: err.Error()}
		}
		exists, _ := WorktreeBranchExists(ctx, root, branch)
		if exists {
			return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeBranchExists, Branch: branch, Message: "git: 分支已存在: " + branch + "（可在「本地分支」里为它创建工作树，或换一个分支名）"}
		}
	}

	startPoint := "HEAD"
	remote := ""
	remoteBranch := ""
	if existingBranch == "" && strings.TrimSpace(opts.From) != "" {
		ref := strings.TrimSpace(opts.From)
		if strings.HasPrefix(ref, "refs/remotes/") {
			rest := strings.TrimPrefix(ref, "refs/remotes/")
			parts := strings.SplitN(rest, "/", 2)
			if len(parts) != 2 || parts[1] == "" {
				return CreateWorktreeResult{}, errors.New("git: 无效的远程基准分支")
			}
			remote, remoteBranch = parts[0], parts[1]
		} else if !strings.HasPrefix(ref, "refs/heads/") {
			return CreateWorktreeResult{}, errors.New("git: 基准分支必须是本地或远程分支 ref")
		}
		verified, verr := knownBranchRef(ctx, root, ref)
		if verr != nil {
			return CreateWorktreeResult{}, verr
		}
		startPoint = verified
	}

	if opts.Fetch {
		if remote == "" {
			return CreateWorktreeResult{}, errors.New("git: 只有远程分支基准支持 fetch")
		}
		// 只拉取这一个分支、不写 FETCH_HEAD、不带 tag，不碰其它引用。
		if _, ferr := run(ctx, root, "fetch", "--no-tags", "--no-recurse-submodules",
			"--no-write-fetch-head", "--no-auto-maintenance",
			"--end-of-options", remote, "+refs/heads/"+remoteBranch+":refs/remotes/"+remote+"/"+remoteBranch); ferr != nil {
			return CreateWorktreeResult{}, ferr
		}
	}

	// 基准解析固定为提交 oid，再传给 worktree add。
	sha, err := run(ctx, root, "rev-parse", "--verify", "--end-of-options", startPoint+"^{commit}")
	if err != nil {
		return CreateWorktreeResult{}, err
	}
	sha = strings.TrimSpace(sha)

	// 目录名仍由分支名派生（`/` 换成 `-`），只是分支本身改为 ccweb/<短码> 两段式。
	dirName := strings.ReplaceAll(branch, "/", "-")
	wtDir := filepath.Join(root, WorktreeDirRel, dirName)
	// 已存在的目录一律拒绝，不覆盖用户数据；自动命名推导出的目录被撞时换后缀重试。
	if autoGenerated {
		for attempt := 0; ; attempt++ {
			if _, statErr := os.Lstat(wtDir); os.IsNotExist(statErr) {
				break
			}
			if attempt >= 7 {
				return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeDirExists, Branch: branch, Message: "git: 工作树目录已存在: " + wtDir}
			}
			branch = uniqueAutoWorktreeBranch(ctx, root, "ccweb/"+autoSeed+"-"+randomHex4()[:4])
			dirName = strings.ReplaceAll(branch, "/", "-")
			wtDir = filepath.Join(root, WorktreeDirRel, dirName)
		}
	} else if _, statErr := os.Lstat(wtDir); statErr == nil {
		return CreateWorktreeResult{}, &WorktreeNameError{Code: WTCodeDirExists, Branch: branch, Message: "git: 工作树目录已存在: " + wtDir + "（分支名推导出的目录被占用，请换一个分支名）"}
	}
	if err := os.MkdirAll(filepath.Join(root, WorktreeDirRel), 0o755); err != nil {
		return CreateWorktreeResult{}, err
	}

	// 写 info/exclude（在跑 worktree add 之前写，避免 add 之后触发状态噪声）。
	_ = ensureWorktreeExcluded(commonDir)

	// --no-checkout 建好后在禁 LFS filter 下 reset 出文件，避免触发 smudge 下载。
	// 参数序统一为 <wtDir> <commit-ish|branch>（worktree add 的 <path> 在前）；wtDir 是
	// 绝对路径（以 / 开头）而 branch 已校验首字符非 `-`，再加 --end-of-options 挡住 sha 侧的选项注入。
	addArgs := []string{"-c", "core.hooksPath=/dev/null", "worktree", "add", "--no-checkout"}
	if existingBranch != "" {
		addArgs = append(addArgs, wtDir, "--end-of-options", branch)
	} else {
		if remote != "" {
			// --track 的起点必须是分支 ref 本身（传 sha 会报 "starting point is not a branch"）。
			addArgs = append(addArgs, "--track", "-b", branch, wtDir, "--end-of-options", startPoint)
		} else {
			addArgs = append(addArgs, "-b", branch, wtDir, "--end-of-options", sha)
		}
	}
	if _, err := run(ctx, root, addArgs...); err != nil {
		return CreateWorktreeResult{}, err
	}
	if _, err := runInWorktree(ctx, root, wtDir, "-c", "filter.lfs.required=false", "-c", "core.hooksPath=/dev/null", "reset", "--hard", "HEAD"); err != nil {
		// 失败时回收刚建的登记与目录，避免留下半截工作树。
		_, _ = run(ctx, root, "worktree", "remove", "--force", wtDir)
		if existingBranch == "" {
			_, _ = run(ctx, root, "branch", "-D", "--end-of-options", branch)
		}
		return CreateWorktreeResult{}, err
	}
	return CreateWorktreeResult{Path: wtDir, Branch: branch, BaseCommit: sha}, nil
}

func wtsMustList(ctx context.Context, root string) []Worktree {
	wts, err := ListWorktreesAt(ctx, root)
	if err != nil {
		return nil
	}
	return wts
}

// runInWorktree 在指定目录跑 git（repoRoot 校验仍以 mainRoot 为准防止越界）。
func runInWorktree(ctx context.Context, mainRoot, dir string, args ...string) (string, error) {
	rel, err := filepath.Rel(mainRoot, dir)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("git: 工作树目录不在主仓内")
	}
	return run(ctx, dir, args...)
}

func commonGitDir(ctx context.Context, root string) (string, error) {
	raw, err := run(ctx, root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(raw)
	if !filepath.IsAbs(s) {
		s = filepath.Join(root, s)
	}
	return filepath.Clean(s), nil
}

func ensureWorktreeExcluded(commonDir string) error {
	infoDir := filepath.Join(commonDir, "info")
	if err := os.MkdirAll(infoDir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(infoDir, "exclude")
	existing := ""
	if b, err := os.ReadFile(p); err == nil {
		existing = string(b)
	}
	needle := ".claude/worktrees/"
	for _, line := range strings.Split(existing, "\n") {
		if strings.TrimSpace(line) == needle || strings.TrimSpace(line) == "/.claude/worktrees/" {
			return nil
		}
	}
	if existing != "" && !strings.HasSuffix(existing, "\n") {
		existing += "\n"
	}
	existing += "\n# ccweb managed worktrees\n" + needle + "\n"
	return os.WriteFile(p, []byte(existing), 0o644)
}

// RemoveWorktree 移除已登记的工作树。
//
// force=false 时走 `git worktree remove`（脏工作树 Git 会拒绝，保护未提交改动）；
// deleteBranch 为真时在移除成功后尝试 `branch -d`（只在已合并时删分支，失败不视为整体失败）。
func RemoveWorktree(ctx context.Context, cwd, path string, force, deleteBranch bool) (branchDeleted bool, err error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(path) == "" {
		return false, errors.New("git: 必须指定工作树路径")
	}
	wts, err := ListWorktreesAt(ctx, root)
	if err != nil {
		return false, err
	}
	cleanTarget := filepath.Clean(path)
	realTarget := cleanTarget
	if r, err := filepath.EvalSymlinks(cleanTarget); err == nil {
		realTarget = r
	}
	var found *Worktree
	for i := range wts {
		wtClean := filepath.Clean(wts[i].Path)
		wtReal := wtClean
		if r, err := filepath.EvalSymlinks(wtClean); err == nil {
			wtReal = r
		}
		if wtClean == cleanTarget || wtReal == realTarget {
			found = &wts[i]
			break
		}
	}
	if found == nil {
		return false, errors.New("git: 该路径不是本仓库已登记的工作树")
	}
	if found.IsMain {
		return false, errors.New("git: 不能移除主工作目录")
	}
	// 只允许移除 .claude/worktrees/ 下的目录（面板托管池），其它手工 worktree 只列不删。
	if !found.Managed {
		return false, errors.New("git: 只能移除由 ccweb 托管的工作树（.claude/worktrees/ 下）")
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	// 用匹配到的已登记路径执行 remove：避免用户传软链别名时操作到另一条路径。
	args = append(args, "--end-of-options", found.Path)
	if _, err := run(ctx, root, args...); err != nil {
		return false, err
	}
	if deleteBranch && found.Branch != "" {
		if _, berr := run(ctx, root, "branch", "-d", "--end-of-options", found.Branch); berr == nil {
			branchDeleted = true
		}
	}
	return branchDeleted, nil
}

// --- 本地变更范围 diff ---

// LocalScopeKind 是本地 diff 的范围。
type LocalScopeKind string

const (
	ScopeBranch      LocalScopeKind = "branch"
	ScopeUncommitted LocalScopeKind = "uncommitted"
	ScopeUnstaged    LocalScopeKind = "unstaged"
	ScopeStaged      LocalScopeKind = "staged"
)

// LocalFileDiff 是单个文件的补丁摘要（在 Host 侧切分，前端不用收整份 patch 自己拆）。
type LocalFileDiff struct {
	Path         string `json:"path"`
	PreviousPath string `json:"previous_path,omitempty"`
	Status       string `json:"status"` // added / deleted / modified / renamed
	Binary       bool   `json:"binary,omitempty"`
	Untracked    bool   `json:"untracked,omitempty"`
	Additions    int    `json:"additions"`
	Deletions    int    `json:"deletions"`
	Diff         string `json:"diff"`
}

// LocalDiffResult 是某个范围的结果。
type LocalDiffResult struct {
	Scope        string          `json:"scope"`
	Base         string          `json:"base,omitempty"` // 基准名，如 origin/main
	Branch       string          `json:"branch,omitempty"`
	BaseCommit   string          `json:"base_commit,omitempty"` // fork point oid
	Files        []LocalFileDiff `json:"files"`
	TotalAdded   int             `json:"total_added"`
	TotalRemoved int             `json:"total_removed"`
	Oversized    bool            `json:"oversized,omitempty"`
}

// AutomaticBaseRef 返回默认分叉点基准 ref（origin/<默认分支> 或 refs/heads/...）。
func AutomaticBaseRef(ctx context.Context, root string) string {
	for _, candidate := range []string{"refs/remotes/origin/HEAD"} {
		if raw, err := run(ctx, root, "symbolic-ref", "-q", "--end-of-options", candidate); err == nil {
			r := strings.TrimSpace(raw)
			if strings.HasPrefix(r, "refs/") {
				return r
			}
		}
	}
	for _, r := range []string{"refs/remotes/origin/main", "refs/remotes/origin/master", "refs/heads/main", "refs/heads/master"} {
		if out, err := run(ctx, root, "show-ref", "--verify", "--quiet", "--end-of-options", r); err == nil && out == "" {
			return r
		} else if err == nil {
			return r
		}
	}
	return ""
}

func resolveBaseRef(ctx context.Context, root, base string) (string, string, error) {
	b := strings.TrimSpace(base)
	if b == "" {
		b = AutomaticBaseRef(ctx, root)
		if b == "" {
			return "", "", errors.New("git: 找不到默认基准分支，请手动选择基准分支")
		}
	}
	ref, err := knownBranchRef(ctx, root, b)
	if err != nil {
		return "", "", err
	}
	name := strings.TrimPrefix(ref, "refs/heads/")
	name = strings.TrimPrefix(name, "refs/remotes/")
	return ref, name, nil
}

// LocalDiffScope 按指定范围读取仓库的 diff（path 为空 = 全部文件）。
func LocalDiffScope(ctx context.Context, cwd, scope, base, headRef string) (LocalDiffResult, error) {
	root, err := repoRoot(ctx, cwd)
	if err != nil {
		return LocalDiffResult{}, err
	}
	res := LocalDiffResult{Scope: scope, Files: []LocalFileDiff{}}
	switch LocalScopeKind(scope) {
	case ScopeBranch, ScopeUncommitted, ScopeUnstaged, ScopeStaged:
	default:
		return res, errors.New("git: 未知的变更范围: " + scope)
	}

	refish := "HEAD"
	branchLabel := "HEAD"
	if strings.TrimSpace(headRef) != "" {
		ref, err := knownBranchRef(ctx, root, strings.TrimSpace(headRef))
		if err != nil {
			return res, err
		}
		refish = ref
		branchLabel = strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
	}
	res.Branch = branchLabel

	if LocalScopeKind(scope) == ScopeBranch {
		bRef, bName, err := resolveBaseRef(ctx, root, base)
		if err != nil {
			return res, err
		}
		res.Base = bName
		mb, err := run(ctx, root, "merge-base", "--end-of-options", refish, bRef)
		if err != nil {
			return res, errors.New("git: 与基准分支没有共同祖先: " + err.Error())
		}
		res.BaseCommit = strings.TrimSpace(mb)
		return localPatch(ctx, root, refish, true, scope, res)
	}

	switch LocalScopeKind(scope) {
	case ScopeUncommitted:
		return localPatch(ctx, root, refish, true, "uncommitted", res)
	case ScopeUnstaged:
		return localPatch(ctx, root, "", false, "unstaged", res)
	case ScopeStaged:
		return localPatch(ctx, root, "HEAD", false, "staged", res)
	}
	return res, nil
}

// localPatch 拼一个范围的 patch。
// mode 决定比较对：
//   - branch:   git diff <fork> [<branchRef>] + 工作树相对 HEAD 的未提交改动（branchRef==HEAD 时）
//   - uncommitted: git diff <HEAD>（工作树+暂存区相对 HEAD）
//   - unstaged: git diff（工作树相对索引）
//   - staged: git diff --cached（索引相对 HEAD）
func localPatch(ctx context.Context, root, commitRef string, includeUntracked bool, mode string, res LocalDiffResult) (LocalDiffResult, error) {
	// 先拿 numstat（决定行数与二进制）再逐文件 diff，避免整份 patch 超 8MB 直接全丢。
	var diffArgs []string
	switch mode {
	case "branch":
		fork := res.BaseCommit
		diffArgs = []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-color", "-M", fork}
		if commitRef != "HEAD" {
			diffArgs = append(diffArgs, commitRef)
		}
	case "uncommitted":
		diffArgs = []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-color", "-M", commitRef}
	case "unstaged":
		diffArgs = []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-color", "-M"}
	case "staged":
		diffArgs = []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-color", "-M", "--cached"}
	}

	// 文件级拆分：直接按 NUL 分隔跑 diff --name-status 拿清单，再逐文件拿 patch + numstat。
	statusArgs := append(append([]string{}, diffArgs...), "--name-status", "-z")
	stOut, err := run(ctx, root, statusArgs...)
	if err != nil {
		return res, err
	}
	type entry struct{ status, path, prev string }
	var entries []entry
	toks := strings.Split(stOut, "\x00")
	for i := 0; i < len(toks); i++ {
		s := toks[i]
		if s == "" {
			continue
		}
		code := s[0]
		switch code {
		case 'R', 'C':
			if i+2 >= len(toks) {
				continue
			}
			entries = append(entries, entry{status: "renamed", prev: toks[i+1], path: toks[i+2]})
			i += 2
		case 'A':
			if i+1 < len(toks) {
				entries = append(entries, entry{status: "added", path: toks[i+1]})
			}
			i++
		case 'D':
			if i+1 < len(toks) {
				entries = append(entries, entry{status: "deleted", path: toks[i+1]})
			}
			i++
		default:
			if i+1 < len(toks) {
				entries = append(entries, entry{status: "modified", path: toks[i+1]})
			}
			i++
		}
	}
	// numstat（与 stOut 同参数）。
	nsOut, _ := run(ctx, root, append(append([]string{}, diffArgs...), "--numstat", "-z")...)
	nsMap := parseNumstat(nsOut)

	for _, e := range entries {
		fd := LocalFileDiff{Path: e.path, PreviousPath: e.prev, Status: e.status}

		patchArgs := append(append([]string{}, diffArgs...), "--", e.path)

		patch, perr := run(ctx, root, patchArgs...)
		if perr == nil {
			fd.Diff = patch
		}
		if ns, ok := nsMap[e.path]; ok && ns != nil {
			fd.Additions = ns.Additions
			fd.Deletions = ns.Deletions
			fd.Binary = ns.Binary
		} else {
			fd.Additions, fd.Deletions = countDiffLines(fd.Diff)
		}
		res.TotalAdded += fd.Additions
		res.TotalRemoved += fd.Deletions
		res.Files = append(res.Files, fd)
		if len(res.Files) >= maxEntries {
			res.Oversized = true
			break
		}
	}

	// 未跟踪文件（branch / uncommitted 范围）：列出来作为新增文件，最多 200 个。
	if includeUntracked && len(res.Files) < maxEntries {
		unOut, uerr := run(ctx, root, "--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z")
		if uerr == nil {
			omitted := 0
			for _, rel := range strings.Split(unOut, "\x00") {
				if rel == "" {
					continue
				}
				cleaned, cerr := cleanPath(rel)
				if cerr != nil || cleaned == "" {
					continue
				}
				if len(res.Files) >= 300 {
					omitted++
					continue
				}
				fd := LocalFileDiff{Path: cleaned, Status: "added", Untracked: true}
				full := filepath.Join(root, filepath.FromSlash(cleaned))
				// 只用 Lstat 且不跟随符号链接：未跟踪软链可能指向 /etc/passwd 等仓库外路径，
				// 读进 diff 等于工作区越界读取。真文件也再核一次 EvalSymlinks 留在 root 内。
				fi, serr := os.Lstat(full)
				if serr != nil || fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
					continue
				}
				if real, rerr := filepath.EvalSymlinks(full); rerr != nil || !strings.HasPrefix(real+string(filepath.Separator), filepath.Clean(root)+string(filepath.Separator)) {
					continue
				}
				if fi.Size() > 512<<10 {
					fd.Binary = true
				} else if b, rerr := os.ReadFile(full); rerr == nil {
					if isBinaryContent(b) {
						fd.Binary = true
					} else {
						lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
						fd.Additions = len(lines)
						fd.Diff = synthAddedDiff(cleaned, string(b))
					}
				}
				res.TotalAdded += fd.Additions
				res.Files = append(res.Files, fd)
			}
			res.Oversized = res.Oversized || omitted > 0
		}
	}
	return res, nil
}

func countDiffLines(patch string) (int, int) {
	add, del := 0, 0
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			add++
		} else if strings.HasPrefix(line, "-") {
			del++
		}
	}
	return add, del
}

func isBinaryContent(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return bytesIndexByte(b[:n], 0) >= 0 || !utf8.Valid(b[:n])
}

func bytesIndexByte(b []byte, c byte) int {
	for i := 0; i < len(b); i++ {
		if b[i] == c {
			return i
		}
	}
	return -1
}

func synthAddedDiff(path, content string) string {
	body := strings.TrimSuffix(content, "\n")
	lines := []string{}
	if body != "" {
		for _, l := range strings.Split(body, "\n") {
			lines = append(lines, "+"+l)
		}
	}
	return fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n%s\n",
		path, path, path, len(lines), strings.Join(lines, "\n"))
}

func randomHex4() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// uniqueAutoWorktreeBranch 在候选分支已存在时追加 4 位短后缀，直到不冲突或重试耗尽。
func uniqueAutoWorktreeBranch(ctx context.Context, root, base string) string {
	candidate := base
	for i := 0; i < 8; i++ {
		if ok, _ := WorktreeBranchExists(ctx, root, candidate); !ok {
			return candidate
		}
		candidate = base + "-" + randomHex4()[:4]
	}
	return candidate
}

// RenameWorktreeBranch 把检出在 targetPath 工作树里的分支从 oldBranch 改名为 newBranch。
//
// 只改分支名（`git branch -m`），**绝不移动目录**：会话进程 cwd、转录归档路径、
// `Record.Cwd` 与 `WorktreeRecord.Path` 都绑在这个目录上，搬目录会让整串路径失效。
// 要求调用时 targetPath 里检出的仍是 oldBranch（读分支后、改分支前被外部改掉的窗口用
// HEAD 分支名复核挡住）；newBranch 已存在、或非法时返回对应错误。
func RenameWorktreeBranch(ctx context.Context, targetPath, oldBranch, newBranch string) error {
	targetPath = strings.TrimSpace(targetPath)
	oldBranch = strings.TrimSpace(oldBranch)
	newBranch = strings.TrimSpace(newBranch)
	if targetPath == "" || oldBranch == "" {
		return errors.New("git: 缺少工作树路径或原分支名")
	}
	if newBranch == oldBranch {
		return nil
	}
	st, err := ReadStatus(ctx, targetPath)
	if err != nil || !st.IsRepo {
		return errors.New("git: 工作树目录不存在或不是 Git 仓库: " + targetPath)
	}
	if st.Branch != oldBranch {
		return errors.New("git: 工作树当前分支已变为「" + st.Branch + "」，跳过自动改名")
	}
	return RenameBranch(ctx, targetPath, oldBranch, newBranch)
}

// IsCleanWorktree 报告指定工作树目录是否没有已跟踪改动与未跟踪文件（供归档清理判断）。
func IsCleanWorktree(ctx context.Context, path string) (bool, error) {
	out, err := run(ctx, path, "status", "--porcelain=v1", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "", nil
}

// RestoreWorktreeAt 在指定路径重新检出已有分支（目录不存在时用），供 worktree 被外部删除后恢复。
func RestoreWorktreeAt(ctx context.Context, root, branch, targetPath string) error {
	if branch == "" || targetPath == "" {
		return errors.New("git: 缺少分支或目标路径")
	}
	if err := ValidateBranchName(ctx, root, branch); err != nil {
		return err
	}
	exists, err := WorktreeBranchExists(ctx, root, branch)
	if err != nil || !exists {
		return errors.New("git: 原分支已不存在，无法恢复工作树: " + branch)
	}
	if _, err := os.Stat(targetPath); err == nil {
		return errors.New("git: 目标目录已存在")
	}
	// 若只是 git 登记残留，先 prune 清掉 prunable 条目。
	_, _ = run(ctx, root, "worktree", "prune")
	_, err = run(ctx, root, "-c", "core.hooksPath=/dev/null", "worktree", "add", "--end-of-options", targetPath, branch)
	return err
}
