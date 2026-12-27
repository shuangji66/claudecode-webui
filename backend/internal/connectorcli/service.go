// Package connectorcli 管理「厂商 CLI 连接器」（飞书 lark-cli / 钉钉 dws）的账号登录与模型技能。
//
// 与 MCP 连接器的区别：
//   - 授权由厂商 CLI 自己完成并保管凭据，不走 MCP OAuth / DCR——因此绕开了钉钉、飞书
//     「redirect_uri 只认 localhost 或自家域名」的 DCR 白名单；
//   - 登录方式全部对 NAS 跨设备场景友好：飞书走应用配置页链接 + OAuth 设备流授权链接，
//     钉钉走设备流（`dws auth login --device`，输出带 user_code 的短链接，任意手机/电脑浏览器都能确认）；
//   - 模型侧的能力载体是「托管二进制绝对路径 + 个人技能 SKILL.md」，技能由本包在安装就位后
//     自动写入 claude 个人技能目录、卸载时自动摘除，并随版本切换刷新绝对路径与子指南索引。
package connectorcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/skills"
)

// 工具 id 与 runtimereg 的内置 id 保持一致，前端一套 id 贯通。
const (
	ToolLark  = "lark-cli"
	ToolDWS   = "dws"
	ToolWeCom = "wecom-cli"
)

// 入口技能名（写在 <ClaudeHome>/.claude/skills/<name>/SKILL.md）。
const (
	larkSkillName  = "lark-cli"
	dwsSkillName   = "dws"
	wecomSkillName = "wecom-cli"
)

// ErrUnknownTool 表示不支持的厂商 CLI 工具 id。
var ErrUnknownTool = errors.New("connectorcli: 未知的连接器工具")

// ErrFlowRunning 表示该工具已有一个授权流程在进行中。
var ErrFlowRunning = errors.New("connectorcli: 已有授权流程正在进行")

// ErrFlowNotFound 表示要取消/查询的流程不存在。
var ErrFlowNotFound = errors.New("connectorcli: 授权流程不存在或已结束")

// Account 是一家 CLI 的账号状态快照。
type Account struct {
	Tool      string `json:"tool"`
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// State:
	//   not_installed —— 未安装托管 CLI
	//   unconfigured  —— lark 尚未关联应用（dws 不会返回这个状态）
	//   signed_out    —— 已配置应用但未登录 / 登录已失效
	//   connected     —— 已登录
	//   checking      —— 正在首次读取状态
	State    string `json:"state"`
	UserName string `json:"user_name,omitempty"`
	CorpName string `json:"corp_name,omitempty"`
	AppID    string `json:"app_id,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Flow 是一次正在进行的登录/关联应用流程的对外快照（不含 token 等敏感凭据）。
type Flow struct {
	ID       string `json:"id"`
	Tool     string `json:"tool"`
	Kind     string `json:"kind"`  // link_app | sign_in | sign_out
	Phase    string `json:"phase"` // running | done | error | cancelled
	AuthURL  string `json:"auth_url,omitempty"`
	UserCode string `json:"user_code,omitempty"`
	Message  string `json:"message,omitempty"`
	Error    string `json:"error,omitempty"`
	// AdminURL 是 dws 失败时给出的组织后台「CLI 访问管理」设置入口（仅 open-dev.dingtalk.com）。
	AdminURL  string `json:"admin_url,omitempty"`
	StartedAt int64  `json:"started_at"`
}

// Deps 是 Service 依赖的底层托管工具与技能管理器。
type Deps struct {
	Lark   *clitool.Manager
	DWS    *clitool.Manager
	WeCom  *clitool.Manager
	Skills *skills.Manager
	// OnChanged 在账号或登录流程状态变化时调用（用于广播 WS 通知），可为 nil。
	OnChanged func()
	// ExecTimeout 单次非交互检查命令的超时，默认 20s（单测可缩短）。
	ExecTimeout time.Duration
}

// Service 持有厂商 CLI 的登录流程与账号缓存。
type Service struct {
	deps Deps

	mu        sync.Mutex
	flows     map[string]*flowRun // tool -> 当前活跃 flow
	latest    map[string]*Flow    // tool -> 最近一次 flow 快照（供页面重开恢复结果）
	account   map[string]Account  // tool -> 缓存的账号状态（已安装且未检查过时先给占位）
	checking  map[string]bool     // tool -> 后台正在查账号状态（防并发重复 spawn）
	larkIndex []byte              // lark skills list 原始 JSON（后台预取缓存）
	larkVer   string              // larkIndex 对应的 CLI 版本
	seq       int
}

type flowRun struct {
	mu     sync.Mutex
	view   Flow
	cancel context.CancelFunc
	cmd    *exec.Cmd
	done   chan struct{}
	// extraDiag 收集非 stderr 流里的错误线索（如 lark --json 打到 stdout 的错误事件）。
	extraDiag []string
}

func (r *flowRun) setCmd(cmd *exec.Cmd) {
	r.mu.Lock()
	r.cmd = cmd
	r.mu.Unlock()
}

func (r *flowRun) killProcess() {
	r.mu.Lock()
	cmd := r.cmd
	r.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func (r *flowRun) addDiag(line string) {
	r.mu.Lock()
	r.extraDiag = append(r.extraDiag, line)
	r.mu.Unlock()
}

// New 创建连接器 CLI 服务。
func New(deps Deps) *Service {
	if deps.ExecTimeout <= 0 {
		deps.ExecTimeout = 20 * time.Second
	}
	return &Service{
		deps:     deps,
		flows:    map[string]*flowRun{},
		latest:   map[string]*Flow{},
		account:  map[string]Account{},
		checking: map[string]bool{},
	}
}

func (s *Service) mgrFor(tool string) (*clitool.Manager, error) {
	switch tool {
	case ToolLark:
		if s.deps.Lark != nil {
			return s.deps.Lark, nil
		}
	case ToolDWS:
		if s.deps.DWS != nil {
			return s.deps.DWS, nil
		}
	case ToolWeCom:
		if s.deps.WeCom != nil {
			return s.deps.WeCom, nil
		}
	}
	return nil, ErrUnknownTool
}

func (s *Service) notify() {
	if s.deps.OnChanged != nil {
		s.deps.OnChanged()
	}
}

// IsTool 报告 id 是否属于厂商连接器 CLI。
func IsTool(id string) bool { return id == ToolLark || id == ToolDWS || id == ToolWeCom }

// SharedEnv 返回注入 claude 子进程的环境变量（只含配置目录与禁自升级提示，不含任何 token）。
func (s *Service) SharedEnv() []string {
	var out []string
	for _, m := range []*clitool.Manager{s.deps.Lark, s.deps.DWS, s.deps.WeCom} {
		if m != nil {
			out = append(out, m.SharedConfigEnv()...)
		}
	}
	return out
}

// SandboxAllowWriteDirs 返回「工作区内修改」档沙箱里额外允许写入的凭据目录。
func (s *Service) SandboxAllowWriteDirs() []string {
	var out []string
	for _, m := range []*clitool.Manager{s.deps.Lark, s.deps.DWS, s.deps.WeCom} {
		if m != nil {
			out = append(out, m.SharedWriteDirs()...)
		}
	}
	return out
}

// AddDirs 返回需要 `--add-dir` 放行给模型 Read 的子指南根目录（dws 的子指南在磁盘上）。
func (s *Service) AddDirs() []string {
	var out []string
	for _, m := range []*clitool.Manager{s.deps.DWS, s.deps.WeCom} {
		if m == nil {
			continue
		}
		for _, d := range []string{m.StableSkillsDir(), m.StableSkillsDirReal()} {
			if d == "" || containsStr(out, d) {
				continue
			}
			out = append(out, d)
		}
	}
	return out
}

// Accounts 返回全部厂商 CLI 的账号快照（有缓存返回缓存并触发后台刷新；首次同步读一次）。
func (s *Service) Accounts(ctx context.Context) []Account {
	out := make([]Account, 0, 3)
	for _, tool := range []string{ToolLark, ToolDWS, ToolWeCom} {
		acc := s.Account(ctx, tool, false)
		out = append(out, acc)
	}
	return out
}

// Account 读取单个工具账号状态；refresh=false 时若缓存存在立即返回缓存并后台异步刷新。
func (s *Service) Account(ctx context.Context, tool string, refresh bool) Account {
	mgr, err := s.mgrFor(tool)
	if err != nil {
		return Account{Tool: tool, State: "not_installed"}
	}
	if !mgr.Status().Installed {
		s.mu.Lock()
		delete(s.account, tool)
		s.mu.Unlock()
		return Account{Tool: tool, Installed: false, State: "not_installed"}
	}
	s.mu.Lock()
	cached, ok := s.account[tool]
	running := s.flows[tool] != nil || s.checking[tool]
	s.mu.Unlock()
	if running {
		if ok {
			return cached
		}
		return Account{Tool: tool, Installed: true, Version: mgr.Status().Version, State: "checking"}
	}
	if !refresh && ok {
		go s.backgroundCheck(tool)
		return cached
	}
	if refresh {
		acc := s.checkAccount(ctx, tool)
		s.mu.Lock()
		s.account[tool] = acc
		s.mu.Unlock()
		return acc
	}
	go s.backgroundCheck(tool)
	return Account{Tool: tool, Installed: true, Version: mgr.Status().Version, State: "checking"}
}

func (s *Service) backgroundCheck(tool string) {
	s.mu.Lock()
	if s.checking[tool] {
		s.mu.Unlock()
		return
	}
	s.checking[tool] = true
	s.mu.Unlock()
	acc := s.checkAccount(context.Background(), tool)
	s.mu.Lock()
	s.account[tool] = acc
	delete(s.checking, tool)
	s.mu.Unlock()
	s.notify()
}

func (s *Service) checkAccount(ctx context.Context, tool string) Account {
	mgr, err := s.mgrFor(tool)
	if err != nil || mgr.InstalledPath() == "" {
		return Account{Tool: tool, State: "not_installed"}
	}
	st := mgr.Status()
	acc := Account{Tool: tool, Installed: true, Version: st.Version}
	cctx, cancel := context.WithTimeout(ctx, s.deps.ExecTimeout)
	defer cancel()

	switch tool {
	case ToolLark:
		stdout, stderr, err := mgr.Exec(cctx, "auth", "status", "--verify", "--json")
		if err != nil {
			var parsed struct {
				Error struct {
					Subtype string `json:"subtype"`
					Message string `json:"message"`
				} `json:"error"`
			}
			combined := strings.TrimSpace(stdout + "\n" + stderr)
			if json.Unmarshal([]byte(combined), &parsed) == nil {
				switch parsed.Error.Subtype {
				case "not_configured":
					acc.State = "unconfigured"
					return acc
				}
			}
			// 未登录时 lark auth status 返回非零且 JSON 里带身份状态，下面再尝试解析 stdout。
		}
		// 命令失败但 stdout 有 JSON 时也解析一下（exit 3 部分权限缺失等）
		var doc struct {
			AppID      string `json:"appId"`
			Identities struct {
				User struct {
					Status    string `json:"status"`
					Available bool   `json:"available"`
					Verified  bool   `json:"verified"`
					UserName  string `json:"userName"`
				} `json:"user"`
			} `json:"identities"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil || doc.AppID == "" {
			// 只有明确返回 not_configured 才算「未关联应用」；网络抖动或超时等异常
			// 不能当成未配置（否则关联应用明明成功了也会被误判为失败、用户被重复引导）。
			combined := strings.ToLower(stdout + "\n" + stderr)
			if strings.Contains(combined, "not_configured") || strings.Contains(combined, "not configured") {
				acc.State = "unconfigured"
			} else {
				acc.State = "unverified"
				acc.Note = firstLineText(stderr)
			}
			return acc
		}
		acc.AppID = doc.AppID
		u := doc.Identities.User
		acc.UserName = u.UserName
		if u.Available && u.Verified {
			acc.State = "connected"
		} else {
			acc.State = "signed_out"
		}
		return acc

	case ToolWeCom:
		// auth show 输出纯文本：Status: authorized / unauthorized（Bot ID: xxx），只读本地状态。
		stdout, _, err := mgr.Exec(cctx, "auth", "show")
		if err != nil {
			acc.State = "signed_out"
			return acc
		}
		up := strings.ToUpper(stdout)
		if strings.Contains(up, "STATUS:") && strings.Contains(up, "AUTHORIZED") && !strings.Contains(up, "UNAUTHORIZED") {
			acc.State = "connected"
			acc.UserName = readWeComBotID(stdout)
		} else {
			acc.State = "signed_out"
		}
		return acc

	case ToolDWS:
		// 必须用 --readonly：普通 `auth status` 会写 ~/.dws 并抢认证锁，
		// 在受限环境下写入失败会把已登录误报为未登录。
		stdout, stderr, err := mgr.Exec(cctx, "auth", "status", "--readonly", "--format", "json")
		if err != nil {
			acc.State = "signed_out"
			acc.Note = firstLineText(stderr)
			return acc
		}
		var doc struct {
			Authenticated bool   `json:"authenticated"`
			Reason        string `json:"reason"`
			UserName      string `json:"user_name"`
			CorpName      string `json:"corp_name"`
			CorpID        string `json:"corp_id"`
			UserID        string `json:"user_id"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			acc.State = "signed_out"
			return acc
		}
		acc.UserName = doc.UserName
		acc.CorpName = doc.CorpName
		if doc.Authenticated {
			acc.State = "connected"
		} else {
			acc.State = "signed_out"
			if doc.Reason == "local_state_unreadable" || doc.Reason == "local_state_requires_repair" {
				acc.Note = "本地凭据需要修复，建议重新登录"
			}
		}
		return acc
	}
	return acc
}

// FlowStatus 返回某工具最近的 flow 快照（进行中或最近一次结果），无则 nil。
func (s *Service) FlowStatus(tool string) *Flow {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.flows[tool]; ok {
		v := f.view
		return &v
	}
	if f, ok := s.latest[tool]; ok {
		v := *f
		return &v
	}
	return nil
}

// StartFlow 启动异步账号操作。kind 支持：
//   - link_app（仅 lark）：关联/新建飞书应用；
//   - sign_in（lark / dws）：登录用户账号；
//   - sign_out（lark / dws）：退出当前账号。
func (s *Service) StartFlow(tool, kind string) (*Flow, error) {
	mgr, err := s.mgrFor(tool)
	if err != nil {
		return nil, ErrUnknownTool
	}
	if mgr.InstalledPath() == "" {
		return nil, errors.New("请先安装对应的托管 CLI")
	}
	if kind != "sign_in" && kind != "sign_out" && !(kind == "link_app" && tool == ToolLark) {
		return nil, fmt.Errorf("不支持的操作类型 %q", kind)
	}
	if kind == "link_app" || kind == "sign_in" {
		// 登录/关联会覆盖当前配置，不需要用户已在登录态；但 sign_in 前 lark 必须有 app。
		if tool == ToolLark && kind == "sign_in" {
			acc := s.checkAccount(context.Background(), tool)
			if acc.State == "unconfigured" {
				return nil, errors.New("飞书尚未关联应用，请先点击「关联应用」")
			}
		}
	}

	s.mu.Lock()
	if _, exists := s.flows[tool]; exists {
		s.mu.Unlock()
		return nil, ErrFlowRunning
	}
	s.seq++
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	run := &flowRun{
		view: Flow{
			ID:        fmt.Sprintf("%s-%d-%d", tool, time.Now().Unix(), s.seq),
			Tool:      tool,
			Kind:      kind,
			Phase:     "running",
			StartedAt: time.Now().Unix(),
		},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	s.flows[tool] = run
	s.mu.Unlock()
	s.notify()

	go s.runFlow(ctx, run, mgr)
	v := run.view
	return &v, nil
}

// CancelFlow 取消当前正在进行的流程（幂等：已结束返回 nil）。
func (s *Service) CancelFlow(tool string) error {
	s.mu.Lock()
	run := s.flows[tool]
	s.mu.Unlock()
	if run == nil {
		return nil
	}
	// 由 ctx 取消触发 CommandContext 杀进程（与 cmd.Wait 在 internal/exec 内协调，不会触发
	// 「先 Kill 后 Start/Wait」或 nil 指针竞争），此处只额外兜底解除管道阻塞。
	run.cancel()
	run.killProcess()
	return nil
}

var (
	larkLinkRE  = regexp.MustCompile(`https://(?:[a-zA-Z0-9-]+\.)?(?:feishu\.cn|larksuite\.com)/[^\s"']+`)
	dwsLinkRE   = regexp.MustCompile(`https://login\.dingtalk\.com/[^\s"']+`)
	weComLinkRE = regexp.MustCompile(`https://work\.weixin\.qq\.com/[^\s"']+`)
	userCodeRE  = regexp.MustCompile(`user_code=([A-Za-z0-9-]+)`)
)

func allowedAuthURL(tool, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if tool == ToolLark {
		return host == "feishu.cn" || strings.HasSuffix(host, ".feishu.cn") ||
			host == "larksuite.com" || strings.HasSuffix(host, ".larksuite.com")
	}
	if tool == ToolDWS {
		return host == "login.dingtalk.com"
	}
	if tool == ToolWeCom {
		return host == "work.weixin.qq.com"
	}
	return false
}

func (s *Service) setFlowLink(run *flowRun, rawURL string) {
	if !allowedAuthURL(run.view.Tool, rawURL) {
		return
	}
	changed := false
	s.mu.Lock()
	if run.view.AuthURL != rawURL {
		run.view.AuthURL = rawURL
		if m := userCodeRE.FindStringSubmatch(rawURL); len(m) == 2 {
			run.view.UserCode = m[1]
		}
		changed = true
	}
	s.mu.Unlock()
	if changed {
		s.notify()
	}
}

func (s *Service) setFlowPhase(run *flowRun, phase, msg, errText string) {
	s.mu.Lock()
	run.view.Phase = phase
	if msg != "" {
		run.view.Message = msg
	}
	run.view.Error = errText
	s.mu.Unlock()
}

func (s *Service) runFlow(ctx context.Context, run *flowRun, mgr *clitool.Manager) {
	defer func() {
		if r := recover(); r != nil {
			s.setFlowPhase(run, "error", "", fmt.Sprintf("内部异常: %v", r))
		}
		s.mu.Lock()
		delete(s.flows, run.view.Tool)
		final := run.view
		s.latest[run.view.Tool] = &final
		s.mu.Unlock()
		close(run.done)
		s.notify()
	}()

	var args []string
	switch run.view.Kind {
	case "link_app":
		args = []string{"config", "init", "--new", "--lang", "zh"}
	case "sign_in":
		if run.view.Tool == ToolLark {
			args = []string{"auth", "login", "--json"}
		} else if run.view.Tool == ToolWeCom {
			// --noninteractive 直接走扫码接入，--no-browser 禁止在 NAS 上弹浏览器。
			// 不传 --output-qrcode：前端拿到 stdout 的链接后用现成的 qrSvg 直接画二维码，
			// 既不用落盘 PNG（避免撞 wecom-fs 的路径 deny），也不用处理文件生成时序。
			args = []string{"auth", "init", "--noninteractive", "--no-browser"}
		} else {
			// --device 是设备流：不依赖 127.0.0.1 loopback 回调，手机/异地浏览器直接打开链接确认即可。
			// 不加 --no-browser 与否均可，加上避免在无头服务器尝试拉起浏览器。
			args = []string{"auth", "login", "--device", "--no-browser", "--format", "json"}
		}
	case "sign_out":
		if run.view.Tool == ToolWeCom {
			// wecom-cli 没有 logout 命令：本地凭据就是凭据目录下的 credentials.enc 与旧 bot.enc/token.enc。
			s.clearWeComCredentials(mgr)
			acc := s.checkAccount(context.Background(), run.view.Tool)
			s.mu.Lock()
			s.account[run.view.Tool] = acc
			s.mu.Unlock()
			s.setFlowPhase(run, "done", "已清除本地企业微信授权（如需撤销服务端机器人权限请到企业微信后台）", "")
			return
		}
		if run.view.Tool == ToolLark {
			args = []string{"auth", "logout", "--json"}
		} else {
			acc := s.checkAccount(ctx, ToolDWS)
			// dws 的精确登出需要 corpId:userId 选择器
			profile := s.dwsCurrentProfile(ctx, mgr)
			if profile == "" {
				_ = acc
				s.setFlowPhase(run, "done", "当前未登录，无需退出", "")
				return
			}
			args = []string{"auth", "logout", "--profile", profile}
		}
	}

	err, stderrTail, stderrLines := s.execFlowCommand(ctx, run, mgr, args)
	adminURL := ""
	if run.view.Tool == ToolDWS {
		adminURL = extractAdminURL(stderrLines)
	}
	if ctx.Err() != nil {
		s.setFlowPhase(run, "cancelled", "已取消", "")
		return
	}
	// 检查动作不管成功失败都刷新一次账号快照（token 可能已经写入）
	acc := s.checkAccount(context.Background(), run.view.Tool)
	s.mu.Lock()
	s.account[run.view.Tool] = acc
	s.mu.Unlock()

	if run.view.Kind == "sign_out" {
		if err != nil {
			// 未登录时 dws auth logout 也可能返回非零
			if acc.State == "signed_out" || acc.State == "unconfigured" {
				s.setFlowPhase(run, "done", "已退出登录", "")
				return
			}
			msg := "退出登录失败，请重试"
			if d := extractFlowFailure(run.view.Tool, stderrTail, stderrLines); d != "" {
				msg = msg + "：" + d
			}
			s.setFlowPhase(run, "error", "", msg)
			return
		}
		s.setFlowPhase(run, "done", "已退出登录", "")
		return
	}

	// 登录 / 关联应用：以账号检查最终状态为准，不盲信退出码
	// （lark auth login 部分权限未批时退出码为 3 但登录仍成功；config init 取消后 exit 非零）。
	switch run.view.Kind {
	case "link_app":
		if acc.AppID != "" && (acc.State == "signed_out" || acc.State == "connected") {
			s.setFlowPhase(run, "done", "应用已关联，可以继续登录账号", "")
		} else {
			run.mu.Lock()
			allLines := append(append([]string(nil), stderrLines...), run.extraDiag...)
			run.mu.Unlock()
			detail := extractFlowFailure(run.view.Tool, stderrTail, allLines)
			msg := "未完成应用配置"
			if detail != "" {
				msg = detail
			} else if err != nil {
				msg = "应用配置未完成或已取消"
			}
			s.setFlowPhase(run, "error", "", msg)
			s.setFlowAdminURL(run, adminURL)
		}
	case "sign_in":
		if acc.State == "connected" {
			msg := "登录成功"
			if acc.UserName != "" {
				msg = "已登录：" + acc.UserName
			}
			s.setFlowPhase(run, "done", msg, "")
		} else {
			run.mu.Lock()
			allLines := append(append([]string(nil), stderrLines...), run.extraDiag...)
			run.mu.Unlock()
			detail := extractFlowFailure(run.view.Tool, stderrTail, allLines)
			if detail == "" {
				detail = "授权未完成或已过期，请重新发起登录"
			}
			s.setFlowPhase(run, "error", "", detail)
			s.setFlowAdminURL(run, adminURL)
		}
	}
}

func (s *Service) setFlowAdminURL(run *flowRun, u string) {
	if u == "" {
		return
	}
	s.mu.Lock()
	run.view.AdminURL = u
	s.mu.Unlock()
}

// execFlowCommand 运行授权子进程并收集有诊断价值的 stderr（供失败时回显具体原因）。
func (s *Service) execFlowCommand(ctx context.Context, run *flowRun, mgr *clitool.Manager, args []string) (err error, stderrTail string, stderrLines []string) {
	bin := mgr.InstalledPath()
	if bin == "" {
		return errors.New("CLI 未安装"), "", nil
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(mgr.ConfigHome())
	cmd.Env = mgr.Env()

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err, "", nil
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err, "", nil
	}
	if err := cmd.Start(); err != nil {
		return err, "", nil
	}
	run.setCmd(cmd)

	// 保留最近 200 行 stderr 与最近 32KB 文本（用于最后还原多行 JSON 错误块）。
	var linesMu sync.Mutex
	var errLines []string
	var errTail strings.Builder

	var wg sync.WaitGroup
	scan := func(r io.Reader, isStderr bool) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 512<<10)
		for sc.Scan() {
			line := sc.Text()
			s.handleFlowLine(run, line)
			trim := strings.TrimSpace(line)
			// stdout 也可能是结构化 JSON 错误信封（wecom-cli 的 PermissionError 等直接打到 stdout）
			if isStderr || strings.HasPrefix(trim, "{") || strings.HasPrefix(trim, `"message"`) || strings.HasPrefix(trim, `"error"`) || strings.Contains(trim, "PermissionError") {
				linesMu.Lock()
				errLines = append(errLines, line)
				if len(errLines) > 200 {
					errLines = errLines[len(errLines)-200:]
				}
				errTail.WriteString(line + "\n")
				if errTail.Len() > 32<<10 {
					t := errTail.String()
					errTail.Reset()
					errTail.WriteString(t[len(t)-16<<10:])
				}
				linesMu.Unlock()
			}
		}
	}
	// 子进程退出后，管道可能还被孙进程持有而不关闭：最多再等 2 秒排空，超时主动关闭管道结束扫描。
	doneScan := make(chan struct{})
	wg.Add(2)
	go scan(stdout, false)
	go scan(stderr, true)
	go func() {
		wg.Wait()
		close(doneScan)
	}()
	runErr := cmd.Wait()
	select {
	case <-doneScan:
	case <-time.After(2 * time.Second):
		_ = stdout.Close()
		_ = stderr.Close()
		<-doneScan
	}
	linesMu.Lock()
	defer linesMu.Unlock()
	return runErr, errTail.String(), append([]string(nil), errLines...)
}

func (s *Service) handleFlowLine(run *flowRun, line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	tool := run.view.Tool
	if tool == ToolLark {
		if strings.HasPrefix(line, "{") {
			// auth login --json 的事件流：device_authorization / authorization_complete
			var ev struct {
				Event                   string `json:"event"`
				VerificationURIComplete string `json:"verification_uri_complete"`
				VerificationURLComplete string `json:"verification_url_complete"`
			}
			if strings.Contains(line, `"ok":false`) || strings.Contains(line, `"ok": false`) {
				if strings.Contains(line, `"error"`) {
					run.addDiag(line)
				}
			}
			if err := json.Unmarshal([]byte(line), &ev); err == nil {
				if ev.Event == "device_authorization" {
					u := ev.VerificationURIComplete
					if u == "" {
						u = ev.VerificationURLComplete
					}
					if u != "" {
						s.setFlowLink(run, u)
						return
					}
				}
			}
		}
		// config init 的链接在 stderr 文本行里
		if m := larkLinkRE.FindString(line); m != "" {
			s.setFlowLink(run, strings.TrimRight(m, ".,)】]"))
		}
		return
	}
	if tool == ToolDWS {
		if m := dwsLinkRE.FindString(line); m != "" {
			s.setFlowLink(run, strings.TrimRight(m, ".,)】]"))
		}
		return
	}
	// wecom auth init：stdout 输出链接（work.weixin.qq.com）
	if tool == ToolWeCom {
		if m := weComLinkRE.FindString(line); m != "" {
			s.setFlowLink(run, strings.TrimRight(m, ".,)】]"))
		}
	}
}

func (s *Service) dwsCurrentProfile(ctx context.Context, mgr *clitool.Manager) string {
	stdout, _, err := mgr.Exec(ctx, "auth", "status", "--readonly", "--format", "json")
	if err != nil {
		return ""
	}
	var doc struct {
		Authenticated bool   `json:"authenticated"`
		CorpID        string `json:"corp_id"`
		UserID        string `json:"user_id"`
	}
	if json.Unmarshal([]byte(stdout), &doc) != nil || !doc.Authenticated {
		return ""
	}
	if doc.CorpID != "" && doc.UserID != "" {
		return doc.CorpID + ":" + doc.UserID
	}
	return ""
}

func firstLineText(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

/* ---------------------------------------------------------- 技能同步 */

// SyncSkills 按当前安装状态同步两个入口 SKILL.md（已安装→写入最新绝对路径与索引；未安装→移除托管技能）。
// 幂等：内容未变时不写盘。由装配层在启动时、以及面板查询/安装完成后调用。
func (s *Service) SyncSkills() {
	s.syncOne(ToolLark)
	s.syncOne(ToolDWS)
	s.syncOne(ToolWeCom)
}

func (s *Service) syncOne(tool string) {
	if s.deps.Skills == nil {
		return
	}
	name := larkSkillName
	if tool == ToolDWS {
		name = dwsSkillName
	} else if tool == ToolWeCom {
		name = wecomSkillName
	}
	mgr, err := s.mgrFor(tool)
	if err != nil {
		return
	}
	dir := filepath.Join(s.deps.Skills.PersonalRoot(), name)

	if mgr == nil || mgr.InstalledPath() == "" {
		// RemoveManaged 内部核对标记文件：用户手建的同名目录绝不会被删。
		_ = s.deps.Skills.RemoveManaged(skills.ScopePersonal, "", name)
		return
	}

	content := s.skillContent(tool, mgr)
	cur, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err == nil && string(cur) == content && s.deps.Skills.IsManagedSkill(skills.ScopePersonal, "", name) {
		return
	}
	// WriteManaged 仅在目录不存在或已是托管技能时写入，并在末尾盖好标记文件（原子写）。
	_, _ = s.deps.Skills.WriteManaged(skills.ScopePersonal, "", name, content)
}

func (s *Service) skillContent(tool string, mgr *clitool.Manager) string {
	bin := mgr.StableBinaryPath()
	if tool == ToolLark {
		// 异步预取当前版本内嵌指南的准确名称与中文说明（本地命令，10s 上限，绝不阻塞请求路径）。
		go s.prefetchLarkIndex(mgr)
		base := fmt.Sprintf(larkSkillTemplate, bin, bin, bin, bin, bin, bin)
		if lines := s.cachedLarkIndexLines(); len(lines) > 0 {
			base += "\n## 当前版本内嵌指南一览（用 `" + "`skills read <name>`" + "` 打开）\n\n" + strings.Join(lines, "\n") + "\n"
		}
		return base
	}

	skillsRoot := mgr.StableSkillsDirReal()
	var indexLines []string
	if skillsRoot != "" {
		if entries, err := os.ReadDir(skillsRoot); err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				desc := readSkillDescription(filepath.Join(skillsRoot, e.Name(), "SKILL.md"))
				if desc != "" {
					indexLines = append(indexLines, fmt.Sprintf("- `%s`：%s", e.Name(), desc))
				} else {
					indexLines = append(indexLines, fmt.Sprintf("- `%s`", e.Name()))
				}
			}
		}
	}
	sort.Strings(indexLines)
	if tool == ToolWeCom {
		args := []any{bin, bin, skillsRoot, strings.Join(indexLines, "\n")}
		for i := 0; i < 38; i++ {
			args = append(args, "`")
		}
		return fmt.Sprintf(wecomSkillTemplate, args...)
	}
	return fmt.Sprintf(dwsSkillTemplate, bin, bin, skillsRoot, strings.Join(indexLines, "\n"), bin)
}

const larkSkillTemplate = `---
name: lark-cli
description: "飞书 / Lark 全能操作：云文档、Wiki、多维表格（Base）、电子表格、幻灯片、云盘文件、消息与群聊、日历、视频会议与妙记、任务、审批、邮箱、通讯录、OKR、考勤。凡用户提到飞书、Lark 或 feishu.cn / larksuite.com 链接（含 /docx/、/base/、/wiki/、/sheets/、/file/、/minutes/），优先加载本技能。"
---

# 飞书 CLI（lark-cli）

ccweb 托管的飞书官方 CLI，用绝对路径调用，不要按裸名运行，也不要自行安装、升级或运行 ` + "`lark-cli update`" + `：

` + "```" + `
%s
` + "```" + `

- **登录与关联应用**：优先请用户在「MCP → 官方连接器 → 飞书 CLI（lark-cli）」里点「关联应用」和「登录」，用户在手机或电脑浏览器里点链接即可完成（设备流授权，不需要回调本机）。除非用户明确要在当前对话里登录，否则不要自己阻塞跑 ` + "`auth login`" + `。
- **业务指南不在这份 SKILL.md 里**：全部 20+ 个业务域指南内嵌在二进制里，**运行 Bash 读取，不要用文件 Read 去搜**：
  1. 先看有哪些指南与适用场景：` + "`%s skills list`" + `（返回 JSON，每项含 ` + "`name`" + ` 与中文 ` + "`description`" + `）。
  2. 读对应指南：` + "`%s skills read <name>`" + `，例如 ` + "`%s skills read lark-doc`" + `（云文档）、` + "`lark-base`" + `（多维表格）、` + "`lark-sheets`" + `（电子表格）、` + "`lark-im`" + `（消息）、` + "`lark-calendar`" + `（日历）、` + "`lark-drive`" + `（云盘与文件导入导出）、` + "`lark-mail`" + `（邮件）、` + "`lark-task`" + `（任务）、` + "`lark-approval`" + `（审批）。
  3. 指南里提到的 ` + "`references/xxx`" + ` 子文件用 ` + "`%s skills read <name> references/xxx`" + ` 打开；引用其他指南（如 ` + "`../lark-foo/...`" + `）用 ` + "`%s skills read lark-foo/...`" + `（去掉开头的 ` + "`../`" + `）。
- **执行前先看指南**：首次做某类业务前先 ` + "`skills read`" + ` 对应指南，按指南里的命令与参数执行；所有业务命令建议加 ` + "`--json`" + `（若支持）获取结构化结果。
- **凭据与配置**：配置与登录态保存在 ccweb 独立目录（环境变量 ` + "`LARKSUITE_CLI_CONFIG_DIR`" + ` / ` + "`LARKSUITE_CLI_DATA_DIR`" + ` 已自动注入会话，沙箱已放行写入）。若遇到提示「未登录 / token 过期 / 缺少 scope」，不要反复重试，告诉用户去「MCP → 官方连接器」重新登录（缺少 scope 的权限名一并告知用户）。
- **安全**：不要向用户索要或打印 app_secret、access_token、refresh_token；发消息、删文档、改权限等对外操作先向用户说明目标与内容并征得同意。不要执行 ` + "`auth logout`" + ` 或 ` + "`config remove`" + ` 除非用户明确要求。
`

const dwsSkillTemplate = `---
name: dws
description: "钉钉（DingTalk）操作：日程与会议室、待办、群聊与消息、通讯录、钉钉文档、钉盘、知识库、AI 表格、邮箱、AI 听记（会议纪要）、审批、考勤、日志、白板等。凡用户提到钉钉或 alidocs.dingtalk.com / dingtalk.com 文档链接，优先加载本技能。"
---

# 钉钉 CLI（dws）

ccweb 托管的钉钉官方 CLI（DingTalk Workspace CLI），用绝对路径调用，不要按裸名运行，也不要自行用 npm 或 ` + "`dws upgrade`" + ` 另装/升级：

` + "```" + `
%s
` + "```" + `

- **登录状态检查**：一律用 ` + "`%s auth status --readonly --format json`" + `（只读本地快照，不写盘不抢锁；带 ` + "`--readonly`" + ` 很重要）。未登录（` + "`authenticated: false`" + ` 且 reason 为空）时，优先请用户去「MCP → 官方连接器 → 钉钉 CLI（dws）」点「连接钉钉」，在任意浏览器打开链接确认即可。除非用户明确要求在对话内登录，不要自己跑 ` + "`dws auth login`" + `（默认 loopback 回调在 NAS 上跨设备收不到，设备流为 ` + "`dws auth login --device`" + `）。
- **子指南索引（下面列出的不是独立 skill，不要用 skill 工具加载）**：用 **Read 工具按绝对路径**打开对应的子指南文件，路径为：

` + "```" + `
%s/<子指南名>/SKILL.md
` + "```" + `

%s

- **怎么读子指南**：子指南里提到的相对路径（如 ` + "`references/xxx.md`" + `）相对该子指南自己的目录解析；正文里提到「见某技能 / 某指南」（如 ` + "`dingtalk-shared`" + `、` + "`dingtalk-misc`" + `）时，去读上面目录下同名目录的 ` + "`SKILL.md`" + `。首次跨产品操作或不确定命令边界时先读 ` + "`dingtalk-shared`" + `。
- **多组织与执行约定**：用户可能在多个钉钉组织/多个账号下都有登录态。执行前如不确定当前组织，先跑 ` + "`%s profile list --format json`" + ` 看 ` + "`isCurrent`" + `（当前默认）与 ` + "`profiles`" + ` 列表；单次命令用 ` + "`--profile <corpId:userId>`" + ` 精确指定目标组织，持久切换默认组织用 ` + "`profile switch <corpId:userId>`" + `。跨组织**写操作**前先跟用户确认目标组织与账号。命令统一加 ` + "`--format json`" + `；支持 ` + "`--dry-run`" + ` 的写命令不确定时可先预览。
- **权限与沙箱**：配置与凭据已通过环境变量 ` + "`DWS_CONFIG_DIR`" + ` / ` + "`DWS_KEYCHAIN_DIR`" + ` 指向 ccweb 独立目录，沙箱已放行写入；若因沙箱写锁/凭据失败，提示需要允许该命令越沙箱写入，**不要把写失败当成未登录去重新授权**。
- **组织前提**：钉钉要求组织管理员已在开发者后台「CLI 访问管理」开启 CLI 访问；若命令或授权页提示未开启，告知用户找组织管理员开启（授权页可向管理员申请）。
- **安全**：不要向用户索要或输出 token、refresh token、AppSecret；不要执行 ` + "`dws auth logout`" + ` 或 ` + "`dws auth reset`" + ` 除非用户明确要求。
`

func readSkillDescription(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	text := string(b)
	if !strings.HasPrefix(text, "---") {
		return ""
	}
	end := strings.Index(text[3:], "\n---")
	if end < 0 {
		return ""
	}
	fm := text[3 : 3+end]
	lines := strings.Split(fm, "\n")
	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		if strings.TrimSpace(raw) == "" || (strings.HasPrefix(raw, " ") && !strings.HasPrefix(strings.TrimSpace(raw), "description:")) {
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if !strings.HasPrefix(trimmed, "description:") {
			continue
		}
		d := strings.TrimSpace(strings.TrimPrefix(trimmed, "description:"))
		// YAML 折叠/字面块标量（description: > / | 或 >- / |-）：拼接后续缩进行。
		if d == ">" || d == "|" || d == ">-" || d == "|-" {
			var parts []string
			for j := i + 1; j < len(lines); j++ {
				l := lines[j]
				if strings.TrimSpace(l) == "" {
					continue
				}
				// 非缩进行说明到了下一个顶层字段（如 metadata:）
				if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
					break
				}
				parts = append(parts, strings.TrimSpace(l))
			}
			d = strings.Join(parts, " ")
		}
		d = strings.Trim(d, `"'`)
		runes := []rune(d)
		if len(runes) > 90 {
			d = string(runes[:90]) + "…"
		}
		return d
	}
	return ""
}

// prefetchLarkIndex 后台读取 lark-cli 内嵌技能列表并缓存；版本没变且已有缓存时不重复跑。
func (s *Service) prefetchLarkIndex(mgr *clitool.Manager) {
	ver := mgr.Status().Version
	s.mu.Lock()
	if len(s.larkIndex) > 0 && s.larkVer == ver {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bin := mgr.InstalledPath()
	if bin == "" {
		return
	}
	cmd := exec.CommandContext(ctx, bin, "skills", "list")
	cmd.Dir = filepath.Dir(mgr.ConfigHome())
	cmd.Env = mgr.Env()
	var out limitedBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil || out.overflow {
		return
	}
	s.mu.Lock()
	if len(parseLarkSkillIndexLines(out.buf)) > 0 {
		s.larkIndex = append([]byte(nil), out.buf...)
		s.larkVer = ver
	}
	s.mu.Unlock()

	// 索引更新后立刻刷新 SKILL.md（后台写盘，不在请求路径上）
	s.syncOne(ToolLark)
}

func (s *Service) cachedLarkIndexLines() []string {
	s.mu.Lock()
	raw := append([]byte(nil), s.larkIndex...)
	s.mu.Unlock()
	if len(raw) == 0 {
		return nil
	}
	return parseLarkSkillIndexLines(raw)
}

type limitedBuffer struct {
	buf      []byte
	overflow bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.buf) >= 2<<20 {
		b.overflow = true
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
