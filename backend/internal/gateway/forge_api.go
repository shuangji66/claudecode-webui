package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/forge"
	"ccweb/backend/internal/gitctl"
	"ccweb/backend/internal/terminal"
)

func (s *Server) forgeService(w http.ResponseWriter) (*forge.Service, bool) {
	if s.d.Forge == nil {
		writeErr(w, "代码托管服务未启用", http.StatusServiceUnavailable)
		return nil, false
	}
	return s.d.Forge, true
}

func (s *Server) handleForgeAuthStatus(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	out := map[string]any{
		"github_enabled": s.d.Settings != nil && s.d.Settings.Get().GitHubEnabled,
		"gitlab_enabled": s.d.Settings != nil && s.d.Settings.Get().GitLabEnabled,
	}
	force := r.URL.Query().Get("refresh") == "1"
	for _, item := range []struct {
		key  string
		tool string
	}{{"gh", "gh"}, {"glab", "glab"}} {
		tool := item.tool
		var status any = map[string]any{"installed": false, "hosts": []any{}}
		m := s.d.GH
		if tool == "glab" {
			m = s.d.Glab
		}
		if m != nil && m.InstalledPath() != "" {
			hosts, err := svc.AuthStatusCached(r.Context(), tool, force)
			if err != nil {
				status = map[string]any{"installed": true, "version": m.ActiveVersion(), "error": err.Error(), "hosts": []any{}}
			} else {
				status = map[string]any{"installed": true, "version": m.ActiveVersion(), "hosts": hosts}
			}
		}
		out[item.key] = status
	}
	writeJSON(w, out)
}

type forgeAuthReq struct {
	Tool     string `json:"tool"` // gh | glab
	Host     string `json:"host"`
	Token    string `json:"token"`
	Hostname string `json:"hostname"`
}

func (s *Server) handleForgeAuthLogin(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	var req forgeAuthReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	tool := strings.TrimSpace(req.Tool)
	if tool != "gh" && tool != "glab" {
		writeErr(w, "tool 只支持 gh 或 glab", http.StatusBadRequest)
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		host = strings.TrimSpace(req.Hostname)
	}
	if host == "" {
		if tool == "gh" {
			host = "github.com"
		} else {
			host = "gitlab.com"
		}
	}
	if err := svc.LoginWithToken(r.Context(), tool, host, req.Token); err != nil {
		writeErr(w, "登录失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleForgeAuthLogout(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	var req forgeAuthReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败", http.StatusBadRequest)
		return
	}
	host := strings.TrimSpace(req.Host)
	if host == "" {
		if req.Tool == "gh" {
			host = "github.com"
		} else {
			host = "gitlab.com"
		}
	}
	if err := svc.Logout(r.Context(), strings.TrimSpace(req.Tool), host); err != nil {
		writeErr(w, "登出失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleForgeWebTerminal 创建一个专用终端跑官方 OAuth/Device Flow（--web / --device），
// 命令由后端按白名单拼好（不接受前端传任意 argv / 二进制路径），凭据不回显给 HTTP。
func (s *Server) handleForgeWebTerminal(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	var req struct {
		Tool string `json:"tool"`
		Host string `json:"host"`
		Cwd  string `json:"cwd"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeErr(w, "参数解析失败", http.StatusBadRequest)
		return
	}
	req.Tool = strings.TrimSpace(req.Tool)
	if req.Tool != "gh" && req.Tool != "glab" {
		writeErr(w, "tool 只支持 gh 或 glab", http.StatusBadRequest)
		return
	}
	argv, envMap, err := svc.WebLoginArgv(req.Tool, req.Host)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	// cwd 必须在授权目录内；没传则用第一个授权工作区（终端总要有落脚目录）。
	cwd := strings.TrimSpace(req.Cwd)
	if cwd == "" && s.d.Workspaces != nil {
		if paths := s.d.Workspaces.Paths(); len(paths) > 0 {
			cwd = paths[0]
		}
	}
	if cwd == "" {
		writeErr(w, "没有可用的授权工作区目录", http.StatusBadRequest)
		return
	}
	cwd, err = s.authorizedCwd(cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	// 包装成 sh -c 'exec "$@" ; exec bash'：登录结束后保留 shell，方便用户看结果或接着用 CLI。
	// 合并基础环境（剔除 token / secret / CCWEB_* / NO_PROMPT 键）与托管 CLI 的配置目录/代理键，
	// 每个变量名只出现一次，避免同键多份时环境覆盖顺序不确定。
	skip := func(k string) bool {
		return strings.HasPrefix(k, "CCWEB_") || strings.Contains(k, "TOKEN") || strings.Contains(k, "SECRET") ||
			strings.Contains(k, "KEY") || k == "GLAB_NO_PROMPT" || k == "GH_PROMPT_DISABLED" || strings.Contains(k, "NO_PROMPT")
	}
	merged := map[string]string{}
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			k, v := kv[:i], kv[i+1:]
			if !skip(k) {
				merged[k] = v
			}
		}
	}
	for k, v := range envMap {
		if !skip(k) {
			merged[k] = v
		}
	}
	env := make([]string, 0, len(merged))
	for k, v := range merged {
		env = append(env, k+"="+v)
	}
	sort.Strings(env)
	wrapperArgv := []string{"/bin/sh", "-c", `printf '\n登录完成后此终端仍保留，可直接使用 CLI；也可关闭本标签。\n'; "$@"; code=$?; printf '\n退出码: %s\n' "$code"; exec "${SHELL:-/bin/sh}"`, "forge-login"}
	wrapperArgv = append(wrapperArgv, argv...)

	info, err := s.terminals.Spawn(terminal.CreateRequest{
		Cwd:          cwd,
		Cols:         100,
		Rows:         32,
		Conversation: "",
		Title:        strings.ToUpper(req.Tool) + " 登录",
		Origin:       terminal.OriginUser,
		Control:      terminal.ControlUser,
		Argv:         wrapperArgv,
		Env:          env,
	})
	if err != nil {
		writeErr(w, "创建登录终端失败: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, info)
}

/* ---------------------------------------------------------------- PR 查询与操作 */

type forgeTrackReq struct {
	URL string `json:"url"`
	Cwd string `json:"cwd"`
}

// handleForgePulls 返回某个工作目录下「已绑定的变更请求」快照列表 + 登录提示状态。
func (s *Server) handleForgePulls(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	cwd, err := s.authorizedCwd(r.URL.Query().Get("cwd"))
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if err := s.gitScopeAllowed(r.Context(), cwd); err != nil {
		s.writeCwdError(w, err)
		return
	}
	q := r.URL.Query()
	forcePulls := q.Get("refresh") == "1"
	manualURLs := append(parseCSVURLs(q.Get("urls")), s.loadForgeBindings(cwd)...)
	sort.Strings(manualURLs)
	refs := make([]forge.PRRef, 0)
	seen := map[string]bool{}
	for _, u := range manualURLs {
		ref, perr := forge.ParsePRURL(u)
		if perr != nil || seen[ref.Key()] {
			continue
		}
		seen[ref.Key()] = true
		refs = append(refs, ref)
	}

	// 自动发现当前分支对应的 PR（启用状态与 CLI 安装都满足时才查）
	repo := forgeRepoAt(r.Context(), cwd)
	discoveryErr := ""
	if s.forgeEnabledForRepo(repo) {
		branch := strings.TrimSpace(q.Get("branch"))
		if branch == "" {
			if st, serr := gitctl.ReadStatus(r.Context(), cwd); serr == nil {
				branch = st.Branch
			}
		}
		if branch != "" {
			found, derr := svc.FindByBranch(r.Context(), repo, branch)
			if derr != nil {
				discoveryErr = derr.Error()
			} else {
				_, dismissedKeys := s.readForgeBindings()
				dismissSet := map[string]bool{}
				for _, dk := range dismissedKeys {
					dismissSet[dk] = true
				}
				for _, ref := range found {
					if dismissSet[cwd+"|"+ref.URL] {
						continue
					}
					if !seen[ref.Key()] {
						seen[ref.Key()] = true
						refs = append(refs, ref)
					}
				}
			}
		}
	}

	snaps := make([]*forge.PRSnapshot, 0, len(refs))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for _, ref := range refs {
		ref := ref
		if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge, Host: ref.Host}) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			snap, err := svc.SnapshotCached(r.Context(), ref, forcePulls)
			if err != nil {
				snap = &forge.PRSnapshot{Ref: ref, State: "UNKNOWN", Error: err.Error(), FetchedAt: time.Now()}
			}
			mu.Lock()
			snaps = append(snaps, snap)
			mu.Unlock()
		}()
	}
	wg.Wait()
	// 按 ref 首次出现顺序排列（map 顺序不稳定，用 Key 排保持确定性）
	sortSnapshots(snaps, refs)
	var repoInfo any = nil
	if repo.Forge != "" {
		repoInfo = repo
	}
	writeJSON(w, map[string]any{
		"repo": repoInfo, "pulls": snaps, "discovery_error": discoveryErr,
	})
}

func (s *Server) handleForgeDiscover(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	var req struct {
		Cwd    string `json:"cwd"`
		Branch string `json:"branch"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "参数错误", http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if err := s.gitScopeAllowed(r.Context(), cwd); err != nil {
		s.writeCwdError(w, err)
		return
	}
	repo := forgeRepoAt(r.Context(), cwd)
	if repo.Forge == "" {
		writeJSON(w, map[string]any{"refs": []any{}, "note": "未识别到 GitHub / GitLab 远端仓库"})
		return
	}
	branch := strings.TrimSpace(req.Branch)
	if branch == "" {
		if st, serr := gitctl.ReadStatus(r.Context(), cwd); serr == nil {
			branch = st.Branch
		}
	}
	refs, err := svc.FindByBranch(r.Context(), repo, branch)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"refs": refs})
}

func (s *Server) handleForgeTrack(w http.ResponseWriter, r *http.Request) {
	var req forgeTrackReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "参数错误", http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	ref, err := forge.ParsePRURL(req.URL)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	tracked, dismissed := s.readForgeBindings()
	key := cwd + "|" + ref.URL
	// 幂等写入：dismissed 里去掉、tracked 里加入
	nd := []string{}
	for _, k := range dismissed {
		if k != key {
			nd = append(nd, k)
		}
	}
	exists := false
	nt := append([]string(nil), tracked...)
	for _, k := range nt {
		if k == key {
			exists = true
		}
	}
	if !exists {
		nt = append(nt, key)
	}
	_ = s.saveForgeBindings(nt, nd)
	writeJSON(w, map[string]any{"ok": true, "ref": ref})
}

func (s *Server) handleForgeDismiss(w http.ResponseWriter, r *http.Request) {
	var req forgeTrackReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "参数错误", http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	ref, err := forge.ParsePRURL(req.URL)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	tracked, dismissed := s.readForgeBindings()
	key := cwd + "|" + ref.URL
	nt := []string{}
	for _, k := range tracked {
		if k != key {
			nt = append(nt, k)
		}
	}
	hasD := false
	for _, k := range dismissed {
		if k == key {
			hasD = true
		}
	}
	if !hasD {
		dismissed = append(dismissed, key)
	}
	_ = s.saveForgeBindings(nt, dismissed)
	writeJSON(w, map[string]any{"ok": true})
}

func forgeRefFromQuery(w http.ResponseWriter, r *http.Request) (forge.PRRef, bool) {
	q := r.URL.Query()
	forgeKind := q.Get("forge")
	if forgeKind == "" {
		forgeKind = q.Get("platform")
	}
	if rawURL := strings.TrimSpace(q.Get("url")); rawURL != "" {
		ref, err := forge.ParsePRURL(rawURL)
		if err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return forge.PRRef{}, false
		}
		return ref, true
	}
	ref := forge.PRRef{
		Forge: forgeKind,
		Host:  q.Get("host"),
		Owner: q.Get("owner"),
		Repo:  q.Get("repo"),
	}
	num := 0
	_, _ = fmt.Sscan(q.Get("number"), &num)
	ref.Number = num
	if ref.Forge == "" || ref.Host == "" || ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		writeErr(w, "缺少变更请求参数（传 url，或 forge/host/owner/repo/number）", http.StatusBadRequest)
		return forge.PRRef{}, false
	}
	return ref, true
}

func (s *Server) handleForgeSnapshot(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeRefFromQuery(w, r)
	if !ok {
		return
	}
	snap, err := svc.SnapshotCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, snap)
}

func (s *Server) handleForgeDiff(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeRefFromQuery(w, r)
	if !ok {
		return
	}
	diff, err := svc.DiffCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	if len(diff) > 8<<20 {
		diff = diff[:8<<20] + "\n\n…（补丁过大，已截断显示前 8MB）\n"
	}
	writeJSON(w, map[string]string{"diff": diff})
}

func (s *Server) handleForgeComments(w http.ResponseWriter, r *http.Request) {
	svc, ok := s.forgeService(w)
	if !ok {
		return
	}
	ref, ok := forgeRefFromQuery(w, r)
	if !ok {
		return
	}
	comments, err := svc.ReviewCommentsCached(r.Context(), ref, r.URL.Query().Get("refresh") == "1")
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"comments": comments})
}

type prActionReq struct {
	URL          string `json:"url"`
	Forge        string `json:"forge"`
	Host         string `json:"host"`
	Owner        string `json:"owner"`
	Repo         string `json:"repo"`
	Number       int    `json:"number"`
	HeadSHA      string `json:"head_sha"`
	Method       string `json:"method"`
	Auto         bool   `json:"auto"`
	DeleteBranch bool   `json:"delete_branch"`
}

func (s *Server) decodePRAction(w http.ResponseWriter, r *http.Request) (forge.PRRef, prActionReq, bool) {
	svc, ok := s.forgeService(w)
	_ = svc
	if !ok {
		return forge.PRRef{}, prActionReq{}, false
	}
	var req prActionReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, "参数解析失败", http.StatusBadRequest)
		return forge.PRRef{}, req, false
	}
	var ref forge.PRRef
	if strings.TrimSpace(req.URL) != "" {
		var err error
		ref, err = forge.ParsePRURL(req.URL)
		if err != nil {
			writeErr(w, err.Error(), http.StatusBadRequest)
			return forge.PRRef{}, req, false
		}
	} else {
		ref = forge.PRRef{Forge: req.Forge, Host: req.Host, Owner: req.Owner, Repo: req.Repo, Number: req.Number}
	}
	if ref.Forge == "" || ref.Host == "" || ref.Owner == "" || ref.Repo == "" || ref.Number <= 0 {
		writeErr(w, "缺少变更请求参数", http.StatusBadRequest)
		return forge.PRRef{}, req, false
	}
	return ref, req, true
}

func (s *Server) handleForgeReady(w http.ResponseWriter, r *http.Request) {
	ref, _, ok := s.decodePRAction(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge}) {
		writeErr(w, "对应平台的变更请求功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	if err := s.d.Forge.Ready(r.Context(), ref); err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) handleForgeMerge(w http.ResponseWriter, r *http.Request) {
	ref, req, ok := s.decodePRAction(w, r)
	if !ok {
		return
	}
	if !s.forgeEnabledForRepo(forge.RepoRemote{Forge: ref.Forge}) {
		writeErr(w, "对应平台的变更请求功能未启用或 CLI 未安装", http.StatusForbidden)
		return
	}
	// 合并前服务端再核一次远端实时 head，挡住用户在旧页面点合并时已有人推了新提交的情况。
	snap, err := s.d.Forge.Snapshot(r.Context(), ref)
	if err != nil {
		writeErr(w, "合并前读取 PR 状态失败: "+err.Error(), http.StatusBadGateway)
		return
	}
	if strings.TrimSpace(req.HeadSHA) == "" || strings.TrimSpace(snap.HeadSHA) != strings.TrimSpace(req.HeadSHA) {
		writeErr(w, "PR 已有新提交（或缺少确认的 head SHA），请刷新查看最新改动后再确认合并", http.StatusConflict)
		return
	}
	if err := s.d.Forge.Merge(r.Context(), ref, req.Method, req.HeadSHA, req.Auto, req.DeleteBranch); err != nil {
		// 合并失败时 host 可能拒绝（冲突/未过检查/权限不足），返回 400 + 原始原因，不伪装成 500。
		writeErr(w, "合并失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) forgeEnabledForRepo(repo forge.RepoRemote) bool {
	if repo.Forge == "" {
		return false
	}
	if s.d.Settings == nil {
		return false
	}
	cur := s.d.Settings.Get()
	return forge.EnabledForgeEnabled(repo.Forge, cur.GitHubEnabled, cur.GitLabEnabled)
}

func forgeRepoAt(ctx context.Context, cwd string) forge.RepoRemote {
	urls, err := gitctl.RemoteURLs(ctx, cwd)
	if err != nil {
		return forge.RepoRemote{}
	}
	for _, u := range urls {
		if r, err := forge.ParseRepoRemote(u); err == nil && r.Forge != "" {
			return r
		}
	}
	return forge.RepoRemote{}
}

func sortSnapshots(snaps []*forge.PRSnapshot, order []forge.PRRef) {
	rank := make(map[string]int, len(order))
	for i, r := range order {
		rank[r.Key()] = i
	}
	sort.SliceStable(snaps, func(i, j int) bool {
		return rank[snaps[i].Ref.Key()] < rank[snaps[j].Ref.Key()]
	})
}

func parseCSVURLs(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, u := range strings.Split(raw, ",") {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// forge-bindings.json 落盘格式：键是 "<cwd>|<canonicalURL>"，这样同一 URL 在不同工作区各自隐藏。
var forgeBindMu sync.Mutex

func (s *Server) forgeBindPath() string {
	return filepath.Join(s.d.Cfg.DataDir, "forge-bindings.json")
}

func (s *Server) readForgeBindings() (tracked, dismissed []string) {
	forgeBindMu.Lock()
	defer forgeBindMu.Unlock()
	b, err := os.ReadFile(s.forgeBindPath())
	if err != nil {
		return nil, nil
	}
	var v struct {
		Tracked   []string `json:"tracked"`
		Dismissed []string `json:"dismissed"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil, nil
	}
	return v.Tracked, v.Dismissed
}

func (s *Server) saveForgeBindings(tracked, dismissed []string) error {
	forgeBindMu.Lock()
	defer forgeBindMu.Unlock()
	b, err := json.MarshalIndent(map[string]any{"tracked": tracked, "dismissed": dismissed}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.forgeBindPath(), b, 0o600)
}

func (s *Server) loadForgeBindings(cwd string) []string {
	tracked, _ := s.readForgeBindings()
	prefix := cwd + "|"
	var out []string
	for _, k := range tracked {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out
}
