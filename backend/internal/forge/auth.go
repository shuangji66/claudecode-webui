package forge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"

	"strings"
	"time"

	"ccweb/backend/internal/clitool"
)

// ErrNotInstalled 表示对应平台的托管 CLI 还没安装。
var ErrNotInstalled = errors.New("forge: 托管 CLI 尚未安装（请在 设置 → 运行时 里安装）")

// HostAuth 是一个代码托管主机上的登录状态。
type HostAuth struct {
	Host        string `json:"host"`
	LoggedIn    bool   `json:"logged_in"`
	User        string `json:"user,omitempty"`
	State       string `json:"state"` // ready / unauthenticated / error / tool-missing
	Error       string `json:"error,omitempty"`
	SignInCmd   string `json:"sign_in_cmd,omitempty"`
	GitProtocol string `json:"git_protocol,omitempty"` // https / ssh（展示给用户的基本信息，非凭据）
}

type authStatusCacheEntry struct {
	version string
	hosts   []HostAuth
	errStr  string
	expires time.Time
}

// AuthStatusCached 带短时缓存（15s）与版本失效的登录态查询：
// `/api/forge/auth` 每次都被切页重挂触发，现场 spawn gh/glab auth status 常需数百毫秒，
// 导致代码托管页每次进入都要白等一轮「CLI 状态没有缓存」。OAuth 网页登录在面板外终端完成，
// 所以仍保留短 TTL；面板内登录/登出、CLI 版本切换则立即失效或换 key。
func (s *Service) AuthStatusCached(ctx context.Context, tool string, force bool) ([]HostAuth, error) {
	m := s.managerFor(tool)
	if m == nil || m.InstalledPath() == "" {
		return nil, ErrNotInstalled
	}
	key := tool + "|" + m.InstalledPath() + "|" + m.ActiveVersion()
	now := time.Now()
	s.mu.Lock()
	if s.authCache == nil {
		s.authCache = make(map[string]authStatusCacheEntry)
	}
	if !force {
		if e, ok := s.authCache[key]; ok && now.Before(e.expires) {
			s.mu.Unlock()
			return e.hosts, errFromCached(e.errStr)
		}
	}
	s.mu.Unlock()

	hosts, err := s.AuthStatus(ctx, tool)
	errStr := ""
	if err != nil {
		errStr = err.Error()
	}
	s.mu.Lock()
	s.authCache[key] = authStatusCacheEntry{version: m.ActiveVersion(), hosts: hosts, errStr: errStr, expires: now.Add(15 * time.Second)}
	s.mu.Unlock()
	return hosts, err
}

func errFromCached(s string) error {
	if s == "" {
		return nil
	}
	return errors.New(s)
}

func (s *Service) invalidateAuthStatus(tool string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.authCache {
		if strings.HasPrefix(k, tool+"|") {
			delete(s.authCache, k)
		}
	}
	// 凭据/账号变更后：viewer 列表（「我创建/请我评审」按用户）与 PR 快照/评论/diff、
	// 议题、讨论的缓存都必须失效。否则退出 A 登录 B 后 45s 内界面还在显示 A 的列表，
	// 甚至展示无权限仓库的缓存。登录/登出是极低频动作，直接清空这几张内存缓存最稳妥。
	clear(s.viewerCache)
	clear(s.snapCache)
	clear(s.diffCache)
	clear(s.cmtCache)
	clear(s.issueListCache)
	clear(s.issueCache)
	clear(s.issueCmtCache)
	clear(s.discListCache)
	clear(s.discCache)
	clear(s.discCmtCache)
	clear(s.viewerIssueCache)
	clear(s.viewerDiscCache)
}

// AuthStatus 汇总 gh 或 glab 已登录主机列表。
func (s *Service) AuthStatus(ctx context.Context, tool string) ([]HostAuth, error) {
	m := s.managerFor(tool)
	if m == nil || m.InstalledPath() == "" {
		return nil, ErrNotInstalled
	}
	switch tool {
	case clitool.ToolGH:
		return s.ghAuthStatus(ctx, m)
	case clitool.ToolGlab:
		return s.glabAuthStatus(ctx, m)
	default:
		return nil, errors.New("forge: 未知的工具 " + tool)
	}
}

func (s *Service) ghAuthStatus(ctx context.Context, m *clitool.Manager) ([]HostAuth, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	// 优先用 --json hosts：输出在 stdout，结构里直接有 login / state / active / gitProtocol（不含 token）。
	if out, _, err := m.Exec(cctx, "auth", "status", "--active", "--json", "hosts"); err == nil && strings.TrimSpace(out) != "" {
		var parsed struct {
			Hosts map[string][]struct {
				Host        string `json:"host"`
				Login       string `json:"login"`
				State       string `json:"state"`
				Active      bool   `json:"active"`
				GitProtocol string `json:"gitProtocol"`
			} `json:"hosts"`
		}
		if json.Unmarshal([]byte(out), &parsed) == nil && parsed.Hosts != nil {
			outList := make([]HostAuth, 0, len(parsed.Hosts))
			// 保证展示顺序稳定：github.com 在最前，其余按字母排序
			keys := make([]string, 0, len(parsed.Hosts))
			for k := range parsed.Hosts {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool {
				if keys[i] == "github.com" {
					return true
				}
				if keys[j] == "github.com" {
					return false
				}
				return keys[i] < keys[j]
			})
			for _, hostKey := range keys {
				entries := parsed.Hosts[hostKey]
				if len(entries) == 0 {
					continue
				}
				chosen := entries[0]
				for _, e := range entries {
					if e.Active {
						chosen = e
						break
					}
				}
				hostName := chosen.Host
				if hostName == "" {
					hostName = hostKey
				}
				ha := HostAuth{
					Host: hostName, GitProtocol: chosen.GitProtocol,
					SignInCmd: "gh auth login --hostname " + hostName,
				}
				if chosen.State == "success" {
					ha.LoggedIn = true
					ha.State = "ready"
					ha.User = chosen.Login
				} else {
					ha.State = "unauthenticated"
					if chosen.Login != "" {
						ha.Error = chosen.Login + " 的登录已失效"
					}
				}
				outList = append(outList, ha)
			}
			return outList, nil
		}
	}

	// 老版本 gh 不支持 --json 时退回文本输出（注意 gh auth status 打在 stdout，不在 stderr）。
	hosts := s.configuredGHHosts(m)
	if len(hosts) == 0 {
		hosts = []string{"github.com"}
	}
	outList := make([]HostAuth, 0, len(hosts))
	for _, h := range hosts {
		stdout, stderr, err := m.Exec(cctx, "auth", "status", "--hostname", h)
		msgOut := stdout
		if strings.TrimSpace(msgOut) == "" {
			msgOut = stderr
		}
		if err == nil {
			outList = append(outList, HostAuth{
				Host: h, LoggedIn: true, State: "ready", User: extractGHUser(msgOut),
				GitProtocol: extractGHProtocol(msgOut),
				SignInCmd:   "gh auth login --hostname " + h,
			})
		} else {
			msg := firstLine(msgOut)
			if msg == "" {
				msg = err.Error()
			}
			state := "unauthenticated"
			if strings.Contains(strings.ToLower(msg), "could not connect") || strings.Contains(strings.ToLower(msg), "timeout") {
				state = "error"
			}
			outList = append(outList, HostAuth{
				Host: h, LoggedIn: false, State: state, Error: msg,
				SignInCmd: "gh auth login --hostname " + h,
			})
		}
	}
	return outList, nil
}

func (s *Service) configuredGHHosts(m *clitool.Manager) []string {
	_ = s
	for _, kv := range m.Env() {
		if strings.HasPrefix(kv, "GH_CONFIG_DIR=") {
			return readTopLevelYAMLKeys(strings.TrimPrefix(kv, "GH_CONFIG_DIR=") + "/hosts.yml")
		}
	}
	return nil
}

// extractGHUser 兼容旧版/新版文本格式：
//   - 新版: "✓ Logged in to github.com account shuangji66 (...)"
//   - 旧版: "✓ Logged in to github.com as username (...)"
func extractGHUser(out string) string {
	for _, line := range strings.Split(out, "\n") {
		idx := strings.Index(line, "Logged in to ")
		if idx < 0 {
			continue
		}
		rest := line[idx+len("Logged in to "):]
		for _, marker := range []string{" account ", " as "} {
			if m := strings.Index(rest, marker); m >= 0 {
				after := rest[m+len(marker):]
				fields := strings.Fields(after)
				if len(fields) > 0 {
					return strings.Trim(fields[0], "'\"")
				}
			}
		}
	}
	return ""
}

func extractGHProtocol(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if idx := strings.Index(line, "Git operations protocol:"); idx >= 0 {
			return strings.TrimSpace(line[idx+len("Git operations protocol:"):])
		}
	}
	return ""
}

func (s *Service) glabAuthStatus(ctx context.Context, m *clitool.Manager) ([]HostAuth, error) {
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	outStr, _, err := m.Exec(cctx, "auth", "status", "--all", "--output", "json")
	if err == nil && strings.TrimSpace(outStr) != "" {
		// 新版 glab：形如 {"hosts":[{"host":"...","state":"success","user":"..."}]}
		// 或 {"gitlab.com":[{"host":...}]} 的旧 map 变体，这里兼容两种。
		var wrap struct {
			Hosts []struct {
				Host  string `json:"host"`
				State string `json:"state"`
				User  string `json:"user"`
				Error string `json:"error"`
			} `json:"hosts"`
		}
		var list []HostAuth
		if json.Unmarshal([]byte(outStr), &wrap) == nil && wrap.Hosts != nil {
			for _, h := range wrap.Hosts {
				ha := HostAuth{
					Host: h.Host, LoggedIn: h.State == "success", State: h.State,
					User: h.User, Error: h.Error, SignInCmd: "glab auth login --hostname " + h.Host,
				}
				if ha.State == "error" {
					ha.State = "error"
				}
				list = append(list, ha)
			}
			return list, nil
		}
		var mMap map[string][]struct {
			Host string `json:"host"`
			OK   bool   `json:"ok"`
		}
		_ = mMap
	}
	// 老版本 / 不支持 --all --output json 时退回 --hostname 探测已配置主机。
	var out []HostAuth
	for _, h := range configuredGLABHosts(m) {
		_, se, herr := m.Exec(cctx, "auth", "status", "--hostname", h)
		if herr == nil {
			out = append(out, HostAuth{Host: h, LoggedIn: true, State: "ready", SignInCmd: "glab auth login --hostname " + h})
		} else {
			msg := firstLine(se)
			if msg == "" {
				msg = herr.Error()
			}
			out = append(out, HostAuth{Host: h, State: "unauthenticated", Error: msg, SignInCmd: "glab auth login --hostname " + h})
		}
	}
	if len(out) == 0 && err != nil {
		// 没有任何已认证主机：对默认 gitlab.com 回一条未登录状态，让界面有入口。
		return []HostAuth{{
			Host: "gitlab.com", LoggedIn: false, State: "unauthenticated",
			SignInCmd: "glab auth login --hostname gitlab.com",
		}}, nil
	}
	return out, nil
}

func configuredGLABHosts(m *clitool.Manager) []string {
	home := m.Env()
	for _, kv := range home {
		if strings.HasPrefix(kv, "GLAB_CONFIG_DIR=") {
			return readTopLevelYAMLKeys(strings.TrimPrefix(kv, "GLAB_CONFIG_DIR=") + "/config.yml")
		}
	}
	return nil
}

// readTopLevelYAMLKeys 读 YAML 顶层的 key（不带缩进的 `key:` 或嵌套 hosts 下两空格 key）。
// gh hosts.yml 顶层就是主机名；glab config.yml 的顶层 hosts: 下缩进两格是主机名。
func readTopLevelYAMLKeys(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	inHosts := false
	for _, raw := range strings.Split(string(b), "\n") {
		if raw == "" || strings.HasPrefix(strings.TrimSpace(raw), "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		trim := strings.TrimSpace(raw)
		colon := strings.IndexByte(trim, ':')
		if colon <= 0 {
			continue
		}
		key := strings.TrimSpace(trim[:colon])
		if indent == 0 {
			if key == "hosts" {
				inHosts = true
				continue
			}
			inHosts = false
			if !strings.HasPrefix(key, "http") && strings.Contains(key, ".") || key == "localhost" {
				out = append(out, key)
			}
		} else if inHosts && (indent == 2 || indent == 4) && (strings.Contains(key, ".") || key == "localhost") {
			out = append(out, key)
		}
	}
	return out
}

// LoginWithToken 通过标准输入把 token 交给 CLI（不进 argv、不进 shell、不进日志）。
func (s *Service) LoginWithToken(ctx context.Context, tool, host, token string) error {
	m := s.managerFor(tool)
	if m == nil || m.InstalledPath() == "" {
		return ErrNotInstalled
	}
	host = strings.TrimSpace(host)
	token = strings.TrimSpace(token)
	if host == "" || token == "" {
		return errors.New("forge: 主机名和 Token 不能为空")
	}
	if !validHostnameArg(host) {
		return errors.New("forge: 非法的主机名")
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()

	var args []string
	switch tool {
	case clitool.ToolGH:
		// --insecure-storage 避免 Linux 无 keyring 环境失败；--skip-ssh-key 跳过交互。
		args = []string{"auth", "login", "--hostname", host, "--with-token", "--insecure-storage"}
	case clitool.ToolGlab:
		args = []string{"auth", "login", "--hostname", host, "--stdin", "--insecure-storage"}
	default:
		return errors.New("forge: 未知的工具 " + tool)
	}
	if err := m.ExecStdin(cctx, token, args...); err != nil {
		return err
	}
	s.invalidateAuthStatus(tool)
	return nil
}

// Logout 登出指定主机（删除保存的凭据）。
func (s *Service) Logout(ctx context.Context, tool, host string) error {
	m := s.managerFor(tool)
	if m == nil || m.InstalledPath() == "" {
		return ErrNotInstalled
	}
	host = strings.TrimSpace(host)
	if !validHostnameArg(host) {
		return errors.New("forge: 非法的主机名")
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, _, err := m.Exec(cctx, "auth", "logout", "--hostname", host)
	s.invalidateAuthStatus(tool)
	return err
}

// WebLoginArgv 返回「在终端里跑官方 OAuth/Device Flow」的命令与参数（不走 shell 拼接）。
//   - gh：--web 走 OAuth Device Flow（打印一次性 code + URL，任意设备浏览器授权）。
//   - glab：--device 走 OAuth Device Flow（NAS 无浏览器可用；要求 GitLab 17.9+）。
func (s *Service) WebLoginArgv(tool, host string) ([]string, map[string]string, error) {
	m := s.managerFor(tool)
	if m == nil || m.InstalledPath() == "" {
		return nil, nil, ErrNotInstalled
	}
	host = strings.TrimSpace(host)
	if host == "" {
		if tool == clitool.ToolGH {
			host = "github.com"
		} else {
			host = "gitlab.com"
		}
	}
	if !validHostnameArg(host) {
		return nil, nil, errors.New("forge: 非法的主机名")
	}
	bin := m.InstalledPath()
	envMap := map[string]string{}
	for _, kv := range m.Env() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			envMap[kv[:i]] = kv[i+1:]
		}
	}
	// 终端是交互 shell，用户会看到提示；CLI 交互流程由人直接操作。
	switch tool {
	case clitool.ToolGH:
		return []string{bin, "auth", "login", "--hostname", host, "--web", "--git-protocol", "https", "--skip-ssh-key", "--insecure-storage"}, envMap, nil
	case clitool.ToolGlab:
		return []string{bin, "auth", "login", "--hostname", host, "--device", "--git-protocol", "https", "--insecure-storage"}, envMap, nil
	default:
		return nil, nil, errors.New("forge: 未知的工具 " + tool)
	}
}

func validHostnameArg(h string) bool {
	if len(h) == 0 || len(h) > 255 || strings.HasPrefix(h, "-") {
		return false
	}
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}

// PR 启用检查：GitHub 或 GitLab 任一开启且对应 CLI 已安装即可用。
func EnabledForgeEnabled(f string, githubOn, gitlabOn bool) bool {
	switch f {
	case "github":
		return githubOn
	case "gitlab":
		return gitlabOn
	default:
		return false
	}
}
