package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/forge"
	"ccweb/backend/internal/gitctl"
)

// netOptsForRemote 为指定 remote 构造 `git -c ...` 凭据配置与附加环境：
// 若 remote 的 fetch URL 是 http(s) 且属于 gh / glab 已安装的平台，则配置该 host 的
// `credential.<scheme>://<host>.helper` 调用托管 CLI 的 `auth git-credential`。
// 这样 git 直接向 gh/glab 要凭据，后端既不读 token 也不改用户全局 gitconfig。
func (s *Server) netOptsForRemote(r *http.Request, cwd, remote string) (gitctl.NetOpts, error) {
	opts := gitctl.NetOpts{}
	u, err := gitctl.RemoteGetURL(r.Context(), cwd, remote)
	if err != nil || u == "" {
		return opts, err
	}
	if !(strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://")) {
		// SSH / 本地路径远端由 ssh-agent / 文件系统权限负责，不需要 https 凭据 helper。
		return opts, nil
	}
	scheme, rest, ok := strings.Cut(u, "://")
	if !ok {
		return opts, nil
	}
	hostPart := rest
	if slash := strings.IndexByte(hostPart, '/'); slash >= 0 {
		hostPart = hostPart[:slash]
	}
	if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
		hostPart = hostPart[at+1:]
	}
	hostPart = strings.ToLower(strings.TrimSpace(hostPart))
	if hostPart == "" {
		return opts, nil
	}

	var mgr *clitool.Manager
	if s.d.GH != nil && s.d.GH.InstalledPath() != "" &&
		(hostPart == "github.com" || strings.Contains(hostPart, "github")) {
		mgr = s.d.GH
	} else if s.d.Glab != nil && s.d.Glab.InstalledPath() != "" {
		// glab 支持自建 GitLab 域名（例如 gitlab.example.internal）：优先按是否命中 glab 已知 host 判断，
		// 判断不了但域名含 gitlab 时也挂上。
		matched := strings.Contains(hostPart, "gitlab")
		if s.d.Forge != nil {
			if hosts, herr := s.d.Forge.AuthStatus(r.Context(), clitool.ToolGlab); herr == nil {
				for _, h := range hosts {
					if strings.EqualFold(h.Host, hostPart) {
						matched = true
					}
				}
			}
		}
		if matched {
			mgr = s.d.Glab
		}
	}
	if mgr == nil {
		return opts, nil
	}
	bin := mgr.InstalledPath()
	key := fmt.Sprintf("credential.%s://%s.helper", scheme, hostPart)
	// 先置空键：只覆盖该 https host 的 helper 链，不影响用户全局 credential.helper 或其它主机。
	opts.GitConfig = append(opts.GitConfig, key+"=", key+"=!"+bin+" auth git-credential")
	opts.Env = append(opts.Env, mgr.SharedConfigEnv()...)
	return opts, nil
}

type gitPushReq struct {
	Cwd            string `json:"cwd"`
	Remote         string `json:"remote"`
	Branch         string `json:"branch"`
	SetUpstream    bool   `json:"set_upstream"`
	ForceWithLease bool   `json:"force_with_lease"`
}

func (s *Server) handleGitPush(w http.ResponseWriter, r *http.Request) {
	var req gitPushReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if !s.gitRootAuthorized(w, r, cwd) {
		return
	}
	if !s.anyForgeEnabled() {
		writeErr(w, "推送需在「设置 → 变更请求」启用 GitHub 或 GitLab（托管 gh/glab）后使用", http.StatusForbidden)
		return
	}
	n, nerr := s.netOptsForRemote(r, cwd, req.Remote)
	if nerr != nil {
		writeGitError(w, nerr)
		return
	}
	err = gitctl.Push(r.Context(), cwd, gitctl.PushOptions{
		Remote: req.Remote, Branch: req.Branch, SetUpstream: req.SetUpstream, ForceWithLease: req.ForceWithLease,
	}, n)
	if err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

// handleGitSync 参考 DSH 的同步：先 pull --ff-only 再 push。
func (s *Server) handleGitSync(w http.ResponseWriter, r *http.Request) {
	_, cwd, ok := s.decodeGitReq(w, r)
	if !ok {
		return
	}
	if !s.anyForgeEnabled() {
		writeErr(w, "同步（含推送）需在启用 GitHub 或 GitLab 后使用", http.StatusForbidden)
		return
	}
	n, nerr := s.netOptsForRemote(r, cwd, gitctl.UpstreamRemote(r.Context(), cwd))
	if nerr != nil {
		writeGitError(w, nerr)
		return
	}
	if err := gitctl.Sync(r.Context(), cwd, n); err != nil {
		writeGitError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}

type remoteBranchDeleteReq struct {
	Cwd      string `json:"cwd"`
	Remote   string `json:"remote"`
	Ref      string `json:"ref"`
	PruneAll bool   `json:"prune_all"`
}

// handleGitRemoteBranchDelete 删除「远程分支」：
//  1. PruneAll=true：执行 `git fetch --prune` 清理所有远端已不存在的本地跟踪引用（只清本地，不碰远端分支）。
//  2. 指定 ref（refs/remotes/<remote>/<branch>）：
//     - 通过托管 gh / glab API 查询远端分支：远端已不存在 → 直接删除本地跟踪引用（不报错）。
//     - 远端仍在 → 调托管 gh / glab 删除远端分支，成功后清理本地跟踪引用（本地分支保留）。
//     - 非 gh/glab 平台或未安装托管 CLI → 回退 `git push <remote> --delete`（走 git 凭据）。
func (s *Server) handleGitRemoteBranchDelete(w http.ResponseWriter, r *http.Request) {
	var req remoteBranchDeleteReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeErr(w, "请求体解析失败: "+err.Error(), http.StatusBadRequest)
		return
	}
	cwd, err := s.authorizedCwd(req.Cwd)
	if err != nil {
		s.writeCwdError(w, err)
		return
	}
	if !s.gitRootAuthorized(w, r, cwd) {
		return
	}
	if req.PruneAll {
		remote := strings.TrimSpace(req.Remote)
		if remote == "" {
			remote = "origin"
		}
		n, _ := s.netOptsForRemote(r, cwd, remote)
		if err := gitctl.FetchPrune(r.Context(), cwd, remote, n); err != nil {
			writeGitError(w, err)
			return
		}
		// `fetch --prune` 管不到非 remote 前缀的 `refs/remotes/<ns>/...`（如手动 fetch PR 留下的 pr1/head）。
		orphans, _ := gitctl.PruneNonRemoteRefs(r.Context(), cwd)
		writeJSON(w, map[string]any{"ok": true, "pruned": true, "pruned_local_refs": len(orphans)})
		return
	}

	remote, branch, isRemote, err := gitctl.SplitRemoteTrackingRef(r.Context(), cwd, req.Ref)
	if err != nil {
		writeErr(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !isRemote {
		// refs/remotes/ 下但并非已配置远程仓库的引用（如 pr1/head）：只删本地引用，不碰远端。
		if err := gitctl.DeleteRemoteTrackingRef(r.Context(), cwd, req.Ref); err != nil {
			writeGitError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "deleted_remote": false, "local_only": true, "branch": branch})
		return
	}
	n, _ := s.netOptsForRemote(r, cwd, remote)
	repo := remoteRepoFor(r, cwd, remote)

	deletedRemote := false
	if s.d.Forge != nil && repo.Forge != "" && s.forgeEnabledForRepo(repo) &&
		((repo.Forge == "github" && s.d.GH != nil && s.d.GH.InstalledPath() != "") ||
			(repo.Forge == "gitlab" && s.d.Glab != nil && s.d.Glab.InstalledPath() != "")) {
		err := s.d.Forge.DeleteRemoteBranch(r.Context(), repo, branch)
		switch {
		case err == nil:
			deletedRemote = true
		case errors.Is(err, forge.ErrBranchNotFound):
			// 远端分支早已不在（例如 PR 合并时已在 GitHub 删除）：只清理本地残留跟踪引用。
			deletedRemote = false
		default:
			writeErr(w, "删除远端分支失败（"+branch+"）："+err.Error(), http.StatusBadRequest)
			return
		}
	} else {
		// 非 gh/glab 托管或开关未开启：先 ls-remote 探测远端是否还在，再决定是否 push --delete。
		sha, serr := gitctl.RemoteBranchSha(r.Context(), cwd, remote, branch, n)
		if serr != nil {
			writeGitError(w, serr)
			return
		}
		if sha != "" {
			if err := gitctl.DeleteRemoteBranchGit(r.Context(), cwd, remote, branch, n); err != nil {
				writeGitError(w, err)
				return
			}
			deletedRemote = true
		}
	}

	// 清理本地跟踪引用（若仍存在）。远端已删掉时 tracking ref 本地缓存还在，一并删掉让列表与历史立即一致。
	_ = gitctl.DeleteRemoteTrackingRef(r.Context(), cwd, req.Ref)
	// 再执行一次轻量 fetch --prune 收敛远端已删的其它悬挂引用？不强制：只删用户指定的那条，避免误删刚 fetch 未刷新的引用。
	writeJSON(w, map[string]any{"ok": true, "deleted_remote": deletedRemote, "branch": branch, "remote": remote})
}

// remoteRepoFor 解析指定 remote 的托管仓库信息（用于 gh/glab API 调用）。
func remoteRepoFor(r *http.Request, cwd, remote string) forge.RepoRemote {
	u, err := gitctl.RemoteGetURL(r.Context(), cwd, remote)
	if err != nil || u == "" {
		return forge.RepoRemote{}
	}
	repo, _ := forge.ParseRepoRemote(u)
	return repo
}

func (s *Server) anyForgeEnabled() bool {
	if s.d.Settings == nil {
		return false
	}
	cur := s.d.Settings.Get()
	return cur.GitHubEnabled || cur.GitLabEnabled
}
