package connectorcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ccweb/backend/internal/clitool"
)

// SandboxReadonlyAllowRules 生成「工作区内修改」沙箱下预放行的只读 CLI 命令规则。
//
// 为什么必须挂沙箱开关：这些规则的本质是 `Bash(<绝对路径> <子命令>*)` 免审批，
// 前提是命令还在沙箱里执行（发消息/写操作不在名单里；即便只读命令外发数据，也在沙箱网络策略内）。
// 一旦用户关掉沙箱，返回 nil——不留下「无沙箱免审批」的半条命（与 BashPrefixes 同一铁律）。
//
// 为什么经 `--settings` 的 `permissions.allow` 下发而不走 `--allowedTools`：
// `--allowedTools` 是逗号拼接的单个参数，规则里的空格会被 CLI 切成两条畸形规则导致静默失效。
func (s *Service) SandboxReadonlyAllowRules(sandboxEnabled bool) []string {
	if !sandboxEnabled {
		return nil
	}
	var rules []string
	add := func(mgr *clitool.Manager, prefixes ...string) {
		if mgr == nil || mgr.InstalledPath() == "" {
			return
		}
		bin := mgr.StableBinaryPath()
		// Claude Code 的 Bash 权限规则语法：`Bash(前缀:*)` 匹配「前缀后跟任意参数」的命令。
		// 实测（claude 2.1.358）：`Bash(bin auth show:*)` 生效，`Bash(bin auth show*)`（少冒号）不生效。
		// 一律走 `--allowedTools` 下发（settings.permissions.allow 里的带空格 Bash 规则实测不生效）。
		for _, pre := range prefixes {
			rules = append(rules, "Bash("+bin+" "+strings.TrimSuffix(pre, ":*")+":*)")
		}
	}

	// lark-cli：明确只读的查询子命令（不放任何写操作）
	larkReadOnly := []string{
		"auth status:*", "auth check:*", "auth scopes:*", "auth list:*",
		"skills list:*", "skills read:*", "config show:*", "doctor:*",
	}
	add(s.deps.Lark, larkReadOnly...)

	// dws：只读子命令（auth status --readonly / profile list / 各查询子命令；带 --profile 在前的不命中则照常审批）
	dwsReadOnly := []string{
		"auth status --readonly:*", "profile list:*", "version:*",
		"contact user search:*", "contact user get:*",
		"todo task list:*", "todo task get:*",
		"calendar event list:*", "calendar event get:*",
		"drive search:*", "drive list:*",
	}
	add(s.deps.DWS, dwsReadOnly...)

	// wecom-cli：按实测 1.3.6 的子命令结构精确列出只读项（绝不放 send/create/update/delete/cancel/import/finish）
	wecomReadOnly := []string{
		"auth show:*", "identity whoami:*", "--version:*",
		"contact users search:*",
		"calendar schedules get:*", "calendar schedules list:*", "calendar schedules search:*", "calendar schedules free:*",
		"todo get:*", "todo list:*",
		"mail get:*", "mail search:*",
		"chat groups list:*", "chat messages list:*",
		"disk files list:*", "disk files search:*", "disk folders list:*",
		"doc search:*",
	}
	add(s.deps.WeCom, wecomReadOnly...)

	return rules
}

/* --------------------------- 手动 Bot ID / Secret 导入 --------------------------- */

// ConnectWeComBot 用已有的 Bot ID 与 Secret 直接完成 wecom-cli 授权（不走扫码）。
// wecom-cli 原生支持隐藏参数 `--bot-id` 与 `--secret`（非 tty stderr 下走 init_with_bot 原子写凭据）。
// 注意：
//   - 参数只进 exec argv，不经 shell（不引 shell 注入，但进程 ps 可见——所以执行完立即清理）；
//   - 返回给前端的错误文案绝不回显 stderr 里的 secret；
//   - 同一工具与扫码流程互斥（共用 flows[ToolWeCom] 锁槽位）。
func (s *Service) ConnectWeComBot(ctx context.Context, botID, secret string) (*Flow, error) {
	mgr, err := s.mgrFor(ToolWeCom)
	if err != nil {
		return nil, err
	}
	if mgr.InstalledPath() == "" {
		return nil, errors.New("请先安装企业微信 CLI")
	}
	botID = strings.TrimSpace(botID)
	secret = strings.TrimSpace(secret)
	if botID == "" || secret == "" {
		return nil, errors.New("Bot ID 与 Secret 均不能为空")
	}
	if !weComSafeCredentialRE.MatchString(botID) || !weComSafeCredentialRE.MatchString(secret) {
		return nil, errors.New("Bot ID 或 Secret 包含非法字符")
	}

	s.mu.Lock()
	if _, exists := s.flows[ToolWeCom]; exists {
		s.mu.Unlock()
		return nil, ErrFlowRunning
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	run := &flowRun{
		view:   Flow{ID: fmt.Sprintf("wecom-manual-%d", time.Now().UnixNano()), Tool: ToolWeCom, Kind: "sign_in", Phase: "running", Message: "正在验证 Bot ID 与 Secret…", StartedAt: time.Now().Unix()},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	s.flows[ToolWeCom] = run
	s.mu.Unlock()
	s.notify()

	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.flows, ToolWeCom)
		final := run.view
		s.latest[ToolWeCom] = &final
		s.mu.Unlock()
		close(run.done)
		s.notify()
	}()

	cctx, cCancel := context.WithTimeout(ctx, 40*time.Second)
	defer cCancel()
	cmd := exec.CommandContext(cctx, mgr.InstalledPath(), "auth", "init", "--bot-id", botID, "--secret", secret)
	cmd.Dir = filepath.Dir(weComConfigDir(mgr))
	cmd.Env = mgr.Env()
	_ = os.MkdirAll(cmd.Dir, 0o700)
	// stderr 重定向到非 tty buffer 才能触发 `!stderr().is_terminal()` 的非交互分支（exec.Cmd 管道本来就不是 tty）
	var stderrBuf limitedBuffer
	cmd.Stderr = &stderrBuf
	cmd.Stdout = &stderrBuf
	runErr := cmd.Run()

	acc := s.checkAccount(context.Background(), ToolWeCom)
	s.mu.Lock()
	s.account[ToolWeCom] = acc
	s.mu.Unlock()
	if acc.State == "connected" {
		s.setFlowPhase(run, "done", "已通过 Bot ID / Secret 连接企业微信", "")
		return &run.view, nil
	}
	detail := extractFlowFailure(ToolWeCom, string(stderrBuf.buf), strings.Split(string(stderrBuf.buf), "\n"))
	// 再次兜底脱敏 secret（万一 CLI 把 secret 原样回显在报错里）
	if detail != "" {
		detail = strings.ReplaceAll(detail, secret, "***")
	}
	if detail == "" && runErr != nil {
		detail = "凭据验证未通过（请检查 Bot ID / Secret 是否正确、该机器人是否属于当前企业）"
	}
	s.setFlowPhase(run, "error", "", detail)
	return &run.view, nil
}

var weComSafeCredentialRE = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{4,256}$`)

/* --------------------------------- doctor 自检 --------------------------------- */

// DoctorCheckItem 是 wecom-cli doctor 单项自检结果的脱敏视图（不返回文件路径与原始报错细节）。
type DoctorCheckItem struct {
	ID     string `json:"id"`
	Group  string `json:"group"`
	Status string `json:"status"` // PASS / FAIL / SKIP
	Detail string `json:"detail"` // 中文简短结论（非 PASS 时给通用原因提示）
}

// RunWeComDoctor 执行 `wecom-cli doctor`（跳过重量级 10MB 大文件往返，只查 env/fs/crypto/net/output），
// 把报告解析成脱敏后的 pass/fail 列表返回。
func (s *Service) RunWeComDoctor(ctx context.Context) (map[string]any, error) {
	mgr, err := s.mgrFor(ToolWeCom)
	if err != nil {
		return nil, err
	}
	if mgr.InstalledPath() == "" {
		return nil, errors.New("企业微信 CLI 尚未安装")
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if mkErr := os.MkdirAll(weComConfigDir(mgr), 0o700); mkErr != nil {
		return nil, mkErr
	}
	workDir, err := os.MkdirTemp(weComConfigDir(mgr), "doctor-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	outPath := filepath.Join(workDir, "report.json")

	cmd := exec.CommandContext(cctx, mgr.InstalledPath(), "doctor", "--phase", "env,fs,crypto,net,output", "--max-mb", "1", "--out", outPath)
	cmd.Dir = workDir
	cmd.Env = mgr.Env()
	runErr := cmd.Run()

	raw, readErr := os.ReadFile(outPath)
	if readErr != nil {
		return nil, fmt.Errorf("自检未生成报告（%v）", runErr)
	}
	var report struct {
		Summary struct {
			Pass int `json:"pass"`
			Fail int `json:"fail"`
			Skip int `json:"skip"`
		} `json:"summary"`
		Checks []struct {
			ID     string `json:"id"`
			Group  string `json:"group"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, fmt.Errorf("自检报告解析失败: %w", err)
	}
	items := make([]DoctorCheckItem, 0, len(report.Checks))
	for _, c := range report.Checks {
		detail := scrubDoctorDetail(c.Group, c.Status, c.Detail)
		items = append(items, DoctorCheckItem{ID: c.ID, Group: c.Group, Status: strings.ToUpper(c.Status), Detail: detail})
	}
	return map[string]any{
		"ok":      report.Summary.Fail == 0,
		"summary": report.Summary,
		"checks":  items,
	}, nil
}

var absPathRE = regexp.MustCompile(`(?:/[A-Za-z0-9._-]+){2,}`)

func scrubDoctorDetail(group, status, detail string) string {
	if strings.ToUpper(status) == "PASS" {
		return "正常"
	}
	// 把绝对路径统一替换成 <路径>，并限制长度，避免泄露目录结构/用户名
	detail = absPathRE.ReplaceAllString(detail, "<路径>")
	detail = strings.Join(strings.Fields(detail), " ")
	r := []rune(detail)
	if len(r) > 140 {
		detail = string(r[:140]) + "…"
	}
	if detail == "" {
		return fmt.Sprintf("%s 检查未通过", group)
	}
	return detail
}
