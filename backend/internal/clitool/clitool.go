// Package clitool 托管 gh（GitHub CLI）与 glab（GitLab CLI）两个独立可执行文件。
//
// 与 runtimebin / browserbin 同一条约定：
//   - 按版本放在 <root>/versions/<version>/bin/<bin>，生效版本记在 state.json；
//   - 只使用托管版本执行 API / 状态查询，不回退 PATH；
//   - 下载物先按 SHA-256 校验（摘要优先取官方 checksums，离线时用钉死的默认版本摘要），
//     再从 tar.gz 中只抽出需要的那个二进制；
//   - 下载只走官方源（GitHub Releases / GitLab Package Registry）：配置了「加速」页
//     HTTP 代理时走代理，未配置时直连；不经过任何第三方加速镜像中转。
package clitool

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
	"ccweb/backend/internal/envpath"
	"ccweb/backend/internal/netproxy"
)

// 支持的托管工具标识。
const (
	ToolGH    = "gh"
	ToolGlab  = "glab"
	ToolLark  = "lark-cli"
	ToolDWS   = "dws"
	ToolWeCom = "wecom-cli"
)

// 默认版本与钉死的 SHA-256（离线或镜像首查失败时的回退）。
// 对 dws 而言这是**内层** `dws-linux-<arch>.tar.gz` 的 SHA-256（外层的 npm tgz 摘要
// 随 npm 版本发布，由外层 npm integrity 覆盖）。
var defaultRelease = map[string]struct {
	version string
	shaAMD  string
	shaARM  string
}{
	ToolGH: {
		version: "2.108.0",
		shaAMD:  "09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e",
		shaARM:  "46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02",
	},
	ToolGlab: {
		version: "1.141.0",
		shaAMD:  "0147da1669cc0833533cc31d444294a9cac14577637eb181a327383c7a063893",
		shaARM:  "0ecd71faac5a744fbf0abd35224d2bda3a008f6211effd7190020c1f461d0e5e",
	},
	ToolLark: {
		version: "1.0.102",
		shaAMD:  "4cc1d7b6b9c24421ee6a4e16341928640e3d007251b55437c0070e4d53b3d28a",
		shaARM:  "09a7b2a0d0bb22ba578203ced14b98eadbbb0a92b7940818f39f585319d64e8b",
	},
	ToolDWS: {
		version: "1.0.74",
		shaAMD:  "bb763cf81661c0d3e32120846bfdea4fc53de3ad2ce7ba455da28be01e9c0934",
		shaARM:  "c0266a6384775d3512b114407a1238a7eb64f33bf52e9fc692dac0952df40579",
	},
	ToolWeCom: {
		version: "1.3.6",
		// wecom 平台 npm 包直接装 bin/wecom-cli（内层无 tar.gz），
		// 完整性由外层 npm dist.integrity（sha512）保证；此处留空表示必须拿到 registry integrity。
		shaAMD: "",
		shaARM: "",
	},
}

// IsVendorConnectorTool 报告该托管工具是否为官方连接器厂商 CLI（lark-cli / dws）。
func IsVendorConnectorTool(tool string) bool {
	return tool == ToolLark || tool == ToolDWS || tool == ToolWeCom
}

var (
	ErrBusy        = errors.New("clitool: 已有安装任务在进行")
	ErrNotReady    = errors.New("clitool: 托管工具尚未安装")
	ErrNoUpdate    = errors.New("clitool: 没有可更新的版本")
	ErrUnsupported = errors.New("clitool: 当前平台不支持托管此工具")
	ErrBadTool     = errors.New("clitool: 未知的工具")
)

// Job 是安装/更新任务状态（与 runtimereg.Job 对齐）。
type Job struct {
	Phase    string `json:"phase"`
	Note     string `json:"note"`
	Error    string `json:"error"`
	Running  bool   `json:"running"`
	Progress int64  `json:"progress,omitempty"`
	Total    int64  `json:"total,omitempty"`
}

// Status 是 clitool 的状态快照。
type Status struct {
	Tool            string   `json:"tool"`
	Installed       bool     `json:"installed"`
	Version         string   `json:"version"`
	Path            string   `json:"path"`
	SizeBytes       int64    `json:"size_bytes"`
	Latest          string   `json:"latest,omitempty"`
	UpdateAvailable bool     `json:"update_available"`
	CheckError      string   `json:"check_error,omitempty"`
	StaleVersions   []string `json:"stale_versions,omitempty"`
	Job             Job      `json:"job"`
}

type toolState struct {
	Version    string `json:"version,omitempty"`
	Latest     string `json:"latest,omitempty"`
	CheckError string `json:"check_error,omitempty"`
}

// ReleaseURLs 返回指定版本的资产名、直连下载 URL 与 checksums URL（导出便于测试核对命名）。
func ReleaseURLs(tool, version string) (asset string, archiveURL string, checksumsURL string, err error) {
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		return "", "", "", fmt.Errorf("%w: 架构 %s", ErrUnsupported, arch)
	}
	if runtime.GOOS != "linux" {
		return "", "", "", fmt.Errorf("%w: 系统 %s", ErrUnsupported, runtime.GOOS)
	}
	switch tool {
	case ToolGH:
		asset = fmt.Sprintf("gh_%s_linux_%s.tar.gz", version, arch)
		base := fmt.Sprintf("https://github.com/cli/cli/releases/download/v%s", version)
		return asset, base + "/" + asset, base + fmt.Sprintf("/gh_%s_checksums.txt", version), nil
	case ToolGlab:
		asset = fmt.Sprintf("glab_%s_linux_%s.tar.gz", version, arch)
		// glab 发布在 GitLab Package Registry（GitHub 仓库不挂 release 附件）。
		base := fmt.Sprintf("https://gitlab.com/api/v4/projects/gitlab-org%%2Fcli/packages/generic/glab/%s", version)
		return asset, base + "/" + asset, base + "/checksums.txt", nil
	default:
		return "", "", "", ErrBadTool
	}
}

// Manager 管理单个工具（gh 或 glab）的托管版本。
type Manager struct {
	tool      string
	dir       string
	statePath string

	mu       sync.Mutex
	job      Job
	cancel   context.CancelFunc
	stateMu  sync.RWMutex
	st       toolState
	writeMu  sync.Mutex
	client   *http.Client
	latestMu sync.Mutex
}

// New 创建工具管理器；dir 例如 CCWEB_DATA_DIR/clitool/gh。
func New(tool, dir string) *Manager {
	m := &Manager{
		tool:      tool,
		dir:       dir,
		statePath: filepath.Join(dir, "state.json"),
		client: &http.Client{
			Timeout: 10 * time.Minute,
			Transport: &http.Transport{
				Proxy: proxyForRequest,
			},
		},
	}
	m.loadState()
	return m
}

// Tool 返回工具标识（gh / glab）。
func (m *Manager) Tool() string { return m.tool }

var proxySource func() string

// SetProxySource 注册全局代理来源（装配层调用一次）。
func SetProxySource(fn func() string) { proxySource = fn }

func proxyForRequest(req *http.Request) (*url.URL, error) {
	if proxySource != nil {
		if p := strings.TrimSpace(proxySource()); p != "" {
			return netproxy.Func(p)(req)
		}
	}
	return http.ProxyFromEnvironment(req)
}

func (m *Manager) defaultVersion() string {
	return defaultRelease[m.tool].version
}

// ActiveVersion 返回当前生效版本（state.json 记的版本优先）。
func (m *Manager) ActiveVersion() string {
	m.stateMu.RLock()
	v := m.st.Version
	m.stateMu.RUnlock()
	if v == "" {
		v = m.defaultVersion()
	}
	return v
}

// BinaryPath 返回当前生效版本的二进制路径；未安装时仍返回预期路径。
func (m *Manager) BinaryPath() string {
	return m.binaryAt(m.ActiveVersion())
}

func (m *Manager) binaryAt(version string) string {
	return filepath.Join(m.dir, "versions", version, "bin", m.tool)
}

// InstalledPath 返回已安装可执行文件的绝对路径；没装时返回空串。
func (m *Manager) InstalledPath() string {
	p := m.BinaryPath()
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return ""
}

// PathDirs 返回要放进子进程 PATH 的目录（供会话里模型直接敲 `gh`）。
func (m *Manager) PathDirs() []string {
	p := m.InstalledPath()
	if p == "" {
		return nil
	}
	return []string{filepath.Dir(p)}
}

func (m *Manager) loadState() {
	var st toolState
	if b, err := os.ReadFile(m.statePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	m.stateMu.Lock()
	m.st = st
	m.stateMu.Unlock()
}

func (m *Manager) persistState() {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.stateMu.RLock()
	st := m.st
	m.stateMu.RUnlock()
	_ = atomicfile.WriteJSON(m.statePath, st, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o755})
}

// Status 返回快照；自测二进制不做（由 ProbeVersion 显式做），避免列表接口频繁 spawn。
func (m *Manager) Status() Status {
	m.mu.Lock()
	job := m.job
	m.mu.Unlock()
	active := m.ActiveVersion()
	binPath := m.binaryAt(active)
	st := Status{
		Tool: m.tool,
		Job:  job,
	}
	if fi, err := os.Stat(binPath); err == nil {
		st.Installed = true
		st.Version = active
		st.Path = binPath
		st.SizeBytes = fi.Size()
	}
	m.stateMu.RLock()
	st.Latest = m.st.Latest
	st.CheckError = m.st.CheckError
	m.stateMu.RUnlock()
	if st.Installed {
		st.UpdateAvailable = st.Latest != "" && compareSemver(st.Latest, st.Version) > 0
	}
	st.StaleVersions = m.staleVersions()
	return st
}

// ProbeVersion 跑二进制自身的 version 命令做自检（安装完成时调用）。
func (m *Manager) ProbeVersion(ctx context.Context, path string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, "--version")
	cmd.Env = m.Env()
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text != "" {
			return "", fmt.Errorf("%v: %s", err, firstLine(text))
		}
		return "", err
	}
	return text, nil
}

// ConfigHome 是托管 CLI 存放凭据的独立目录（不与宿主机其它 claude 共用凭据，也不依赖宿主 HOME）。
// 返回后应作为 XDG_CONFIG_HOME（gh 读 $XDG_CONFIG_HOME/gh，glab 读 $XDG_CONFIG_HOME/glab-cli）。
func (m *Manager) ConfigHome() string {
	return filepath.Join(filepath.Dir(m.dir), "config")
}

// Env 返回托管 CLI 子进程的基础环境：清理敏感重定向变量，固定配置目录与代理，禁交互。
func (m *Manager) Env(extra ...string) []string {
	return m.toolEnv(extra)
}

func toolEnv(m *Manager, extra []string) []string {
	out := []string{}
	skipPrefix := []string{
		"GH_TOKEN=", "GITHUB_TOKEN=", "GITLAB_TOKEN=", "GL_TOKEN=", "OAUTH_TOKEN=",
		"GIT_DIR=", "GIT_WORK_TREE=", "GIT_INDEX_FILE=",
		"GITLAB_HOST=", "GITLAB_URI=", "GL_HOST=", "GITLAB_API_HOST=", "GITLAB_REPO=",
		"GLAB_REMOTE_ALIAS=", "GH_HOST=",
		// 厂商连接器的 token 环境变量不能从宿主透传：否则面板里看着「未登录」，
		// CLI 却因为继承到宿主的环境变量直接用了另一份身份。
		"LARKSUITE_CLI_USER_ACCESS_TOKEN=", "LARKSUITE_CLI_TENANT_ACCESS_TOKEN=",
		"LARKSUITE_CLI_APP_ID=", "LARKSUITE_CLI_APP_SECRET=",
		"DWS_CLIENT_ID=", "DWS_CLIENT_SECRET=", "DWS_DISABLE_KEYCHAIN=",
		"WECOM_CLI_ACCESS_TOKEN=",
	}
	for _, kv := range os.Environ() {
		skip := false
		for _, p := range skipPrefix {
			if strings.HasPrefix(kv, p) {
				skip = true
				break
			}
		}
		if !skip {
			out = append(out, kv)
		}
	}
	out = netproxy.StripEnv(out)
	if proxySource != nil {
		out = append(out, netproxy.Env(proxySource())...)
	}
	out = append(out,
		"XDG_CONFIG_HOME="+m.ConfigHome(),
		"GH_CONFIG_DIR="+filepath.Join(m.ConfigHome(), "gh"),
		"GLAB_CONFIG_DIR="+filepath.Join(m.ConfigHome(), "glab-cli"),
		"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_PAGER=cat",
		"GLAB_NO_PROMPT=1", "GLAB_CHECK_UPDATE=false", "GLAB_SEND_TELEMETRY=false", "GLAB_PAGER=cat",
		// 服务器通常没有 OS keyring（dbus secret-service）：固定用文件存储，否则
		// 登录时报 keyring 不可用或弹交互确认。
		"CI=false",
		"NO_COLOR=1", "CLICOLOR=0", "GIT_TERMINAL_PROMPT=0",
	)
	out = append(out, extra...)
	// 厂商连接器自带独立的配置/密钥目录环境变量（SharedConfigEnv 同源），
	// 既让面板子进程与 claude 会话读写同一份登录态，又把可写凭据限定在自己的子目录内。
	out = append(out, m.connectorEnv()...)
	return envpath.Ensure(out)
}

// connectorEnv 是厂商连接器专用的目录与行为环境变量；与 SharedConfigEnv 保持一致。
func (m *Manager) connectorEnv() []string {
	base := m.connectorDataRoot()
	switch m.tool {
	case ToolLark:
		// LARKSUITE_CLI_DATA_DIR 存加密密钥与 token（appsecret_*.enc / master.key），
		// LARKSUITE_CLI_CONFIG_DIR 存 config.json；两个都显式固定，不依赖 HOME。
		return []string{
			"LARKSUITE_CLI_CONFIG_DIR=" + filepath.Join(base, "config"),
			"LARKSUITE_CLI_DATA_DIR=" + filepath.Join(base, "data"),
			"LARKSUITE_CLI_NO_UPDATE_NOTIFIER=1",
			"LARKSUITE_CLI_NO_SKILLS_NOTIFIER=1",
		}
	case ToolDWS:
		return []string{
			"DWS_CONFIG_DIR=" + filepath.Join(base, "config"),
			"DWS_KEYCHAIN_DIR=" + filepath.Join(base, "keychain"),
			// 把 dws 的 XDG 缓存也收进凭据根目录下，避免往 claude 的 HOME/.cache 写文件
			// （ClaudeHome/.cache 不在沙箱写白名单里）。
			"XDG_CACHE_HOME=" + filepath.Join(base, "cache"),
		}
	case ToolWeCom:
		// wecom-cli 的 credentials.enc 与 .encryption_key 均落在 WECOM_CLI_CONFIG_DIR 下
		// （源码 auth/store.rs 与 auth/crypto/keystore.rs 均以 default_home_dir() 为准）。
		return []string{
			"WECOM_CLI_CONFIG_DIR=" + filepath.Join(base, "config"),
			"XDG_CACHE_HOME=" + filepath.Join(base, "cache"),
		}
	default:
		return nil
	}
}

// connectorDataRoot 是厂商连接器凭据与配置的独立根目录（位于 ConfigHome 下，删除二进制时保留）。
func (m *Manager) connectorDataRoot() string {
	return filepath.Join(m.ConfigHome(), m.tool)
}

// SharedWriteDirs 返回会话沙箱「工作区内修改」档里需要额外允许写入的凭据目录（工作区外绝对路径）。
// 只含 CLI 自身的配置/密钥目录，绝不包含整个 claude HOME。
func (m *Manager) SharedWriteDirs() []string {
	switch m.tool {
	case ToolLark, ToolDWS, ToolWeCom:
		if m.InstalledPath() == "" {
			return nil
		}
		return []string{m.connectorDataRoot()}
	default:
		return nil
	}
}

func (m *Manager) toolEnv(extra []string) []string { return toolEnv(m, extra) }

// Exec 运行托管 CLI 的一条命令（不走 shell），超时由 ctx 控制。
func (m *Manager) Exec(ctx context.Context, args ...string) (string, string, error) {
	bin := m.InstalledPath()
	if bin == "" {
		return "", "", ErrNotReady
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(m.ConfigHome())
	cmd.Env = m.Env()
	var stdout, stderr limitedBuf
	stdout.max = 16 << 20
	stderr.max = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.truncated {
		return "", "", errors.New("clitool: 输出超过 16MB，已中止")
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

type limitedBuf struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuf) Write(p []byte) (int, error) {
	if b.max <= 0 {
		return b.buf.Write(p)
	}
	room := b.max - b.buf.Len()
	if room <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > room {
		_, _ = b.buf.Write(p[:room])
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuf) String() string { return b.buf.String() }

// StartInstall 在后台安装（version 为空时 gh/glab 装 ActiveVersion 或 Latest，
// lark-cli / dws 在后台任务里现查 registry latest 装最新版；pruneOld 为真时清理旧版本目录）。
func (m *Manager) StartInstall(version string, pruneOld bool) error {
	m.mu.Lock()
	if m.job.Running {
		m.mu.Unlock()
		return ErrBusy
	}
	if version == "" && IsVendorConnectorTool(m.tool) {
		// 厂商 CLI 不钉默认版本：留空交给后台任务现查 registry 的 latest。
	} else if version == "" {
		version = m.ActiveVersion()
		m.stateMu.RLock()
		if m.st.Latest != "" && compareSemver(m.st.Latest, version) > 0 {
			version = m.st.Latest
		}
		m.stateMu.RUnlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	note := "准备下载 " + version
	if version == "" {
		note = "查询最新版本…"
	}
	m.job = Job{Phase: "downloading", Note: note, Running: true}
	m.cancel = cancel
	m.mu.Unlock()

	go func() {
		defer cancel()
		err := m.install(ctx, version, pruneOld)
		m.mu.Lock()
		j := m.job
		j.Running = false
		if err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				j.Phase = "cancelled"
				j.Error = "已取消"
			} else {
				j.Phase = "error"
				j.Error = err.Error()
			}
		} else {
			j.Phase = "done"
			j.Note = "已就绪"
			j.Progress = 100
		}
		m.job = j
		m.mu.Unlock()
	}()
	return nil
}

// Cancel 取消进行中的安装（幂等）。
func (m *Manager) Cancel() error {
	m.mu.Lock()
	cancel := m.cancel
	running := m.job.Running
	m.mu.Unlock()
	if running && cancel != nil {
		cancel()
	}
	return nil
}

// StartUpdate 更新到最近检查到的最新版本。
func (m *Manager) StartUpdate() error {
	m.stateMu.RLock()
	latest := m.st.Latest
	m.stateMu.RUnlock()
	if latest == "" {
		return ErrNoUpdate
	}
	return m.StartInstall(latest, true)
}

func (m *Manager) install(ctx context.Context, version string, pruneOld bool) error {
	if IsVendorConnectorTool(m.tool) {
		return m.installConnectorCLI(ctx, version, pruneOld)
	}
	if !validVersion(version) {
		return fmt.Errorf("clitool: 非法的版本号 %q", version)
	}
	asset, archiveURL, checksumsURL, err := ReleaseURLs(m.tool, version)
	if err != nil {
		return err
	}

	m.setJob(Job{Phase: "verifying", Note: "获取 SHA-256 校验清单"})
	wantSHA := ""
	sums, serr := m.fetchChecksums(ctx, checksumsURL)
	if serr == nil {
		wantSHA = lookupSHA256(sums, asset)
	}
	if wantSHA == "" {
		def := defaultRelease[m.tool]
		if version == def.version {
			if runtime.GOARCH == "arm64" {
				wantSHA = def.shaARM
			} else {
				wantSHA = def.shaAMD
			}
		} else if serr != nil {
			return fmt.Errorf("clitool: 无法获取校验清单（%v），拒绝安装未经摘要校验的包", serr)
		} else {
			return fmt.Errorf("clitool: 校验清单里没有 %s", asset)
		}
	}

	// 下载压缩包到临时文件（带镜像回退）。
	var tmpPath string
	m.setJob(Job{Phase: "downloading", Note: "下载 " + asset})
	tmp, err := os.CreateTemp(m.dir, ".download-*.tar.gz")
	if err != nil {
		if mkErr := os.MkdirAll(m.dir, 0o755); mkErr != nil {
			return mkErr
		}
		tmp, err = os.CreateTemp(m.dir, ".download-*.tar.gz")
		if err != nil {
			return err
		}
	}
	tmpPath = tmp.Name()
	defer os.Remove(tmpPath)
	_ = tmp.Close()

	if err := m.downloadAsset(ctx, archiveURL, tmpPath, wantSHA); err != nil {
		return err
	}

	m.setJob(Job{Phase: "extracting", Note: "解压可执行文件"})
	finalDir := filepath.Join(m.dir, "versions", version)
	stageDir := filepath.Join(m.dir, "versions", ".staging-"+version)
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(filepath.Join(stageDir, "bin"), 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)
	binInArchive := "bin/" + m.tool
	if m.tool == ToolGH {
		// gh 归档里是 gh_<ver>_linux_<arch>/bin/gh
		binInArchive = ""
	}
	binDst := filepath.Join(stageDir, "bin", m.tool)
	if err := extractBinary(tmpPath, binInArchive, m.tool, binDst); err != nil {
		return err
	}
	if _, err := m.ProbeVersion(ctx, binDst); err != nil {
		return fmt.Errorf("clitool: 版本自检失败: %w", err)
	}
	backupDir := filepath.Join(m.dir, "versions", ".backup-"+version)
	_ = os.RemoveAll(backupDir)
	hadOld := false
	if _, err := os.Stat(finalDir); err == nil {
		if err := os.Rename(finalDir, backupDir); err != nil {
			return fmt.Errorf("clitool: 备份旧版本失败: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(stageDir, finalDir); err != nil {
		if hadOld {
			_ = os.Rename(backupDir, finalDir)
		}
		return fmt.Errorf("clitool: 落位失败: %w", err)
	}
	if hadOld {
		_ = os.RemoveAll(backupDir)
	}

	m.stateMu.Lock()
	m.st.Version = version
	if m.st.Latest == "" || compareSemver(version, m.st.Latest) >= 0 {
		m.st.Latest = version
	}
	m.stateMu.Unlock()
	m.persistState()

	if pruneOld {
		_, _ = m.PruneStale()
	}
	return nil
}

func (m *Manager) setJob(p Job) {
	m.mu.Lock()
	p.Running = m.job.Running
	p.Progress = m.job.Progress
	p.Total = m.job.Total
	if p.Phase == "downloading" {
		p.Progress, p.Total = 0, 0
	}
	m.job = p
	m.mu.Unlock()
}

func (m *Manager) fetchChecksums(ctx context.Context, url string) (string, error) {
	// 只走代理或直连：给 20s 上限；拿不到时默认版本回退到内置钉死的 SHA-256，非默认版本拒绝安装。
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return string(b), err
}

func (m *Manager) downloadAsset(ctx context.Context, directURL, dst, wantSHA string) error {
	via := "直连"
	if proxySource != nil && strings.TrimSpace(proxySource()) != "" {
		via = "代理"
	}
	m.setJob(Job{Phase: "downloading", Note: fmt.Sprintf("从官方源下载 %s（走%s）", pathBase(directURL), via)})
	if err := m.downloadOnce(ctx, directURL, dst); err != nil {
		return fmt.Errorf("下载失败（%s）：%w", via, err)
	}
	got, err := sha256OfFile(dst)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, wantSHA) {
		_ = os.Remove(dst)
		return fmt.Errorf("SHA-256 不匹配（期望 %s，实际 %s），已删除文件拒绝安装", wantSHA, got)
	}
	return nil
}

func (m *Manager) downloadOnce(ctx context.Context, u, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	// 流式进度：每写满 256KB 更新一次进度快照，前端 1.5s 轮询能看到实时字节与百分比。
	n, copyErr := io.Copy(&countingWriter{f: f, m: m, total: resp.ContentLength}, resp.Body)
	_ = f.Close()
	m.mu.Lock()
	m.job.Progress = n
	m.job.Total = resp.ContentLength
	m.mu.Unlock()
	if copyErr != nil {
		return copyErr
	}
	return nil
}

func sha256OfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func lookupSHA256(sums, asset string) string {
	sc := bufio.NewScanner(strings.NewReader(sums))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if name == asset {
			return fields[0]
		}
	}
	return ""
}

// extractBinary 从 tar.gz 里抽取目标二进制（不含路径穿越）。
// wantRel 非空时精确匹配末尾路径；wantName 非空时匹配 basename == tool。
func extractBinary(archivePath, wantRel, wantBase, dst string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(hdr.Name))
		name := pathBase(clean)
		match := false
		if wantRel != "" {
			match = strings.HasSuffix(clean, "/"+wantRel) || clean == wantRel
		} else {
			match = name == wantBase
		}
		if !match {
			continue
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, io.LimitReader(tr, 200<<20))
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	return fmt.Errorf("clitool: 归档里找不到可执行文件 %s", wantBase)
}

func pathBase(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func validVersion(v string) bool {
	if len(v) == 0 || len(v) > 64 || strings.HasPrefix(v, ".") || strings.ContainsAny(v, "/\\") {
		return false
	}
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' || r == '+' {
			continue
		}
		return false
	}
	return true
}

// compareSemver 比较 x.y.z[-pre] 版本号（忽略前导 v）。
func compareSemver(a, b string) int {
	a = strings.TrimPrefix(strings.TrimSpace(a), "v")
	b = strings.TrimPrefix(strings.TrimSpace(b), "v")
	pa := strings.FieldsFunc(a, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	pb := strings.FieldsFunc(b, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		sa, sb := "0", "0"
		if i < len(pa) {
			sa = pa[i]
		}
		if i < len(pb) {
			sb = pb[i]
		}
		na, errA := strconv.Atoi(sa)
		nb, errB := strconv.Atoi(sb)
		switch {
		case errA == nil && errB == nil:
			if na != nb {
				if na > nb {
					return 1
				}
				return -1
			}
		case errA == nil && errB != nil:
			return -1
		case errA != nil && errB == nil:
			return 1
		default:
			if sa != sb {
				if strings.Compare(sa, sb) > 0 {
					return 1
				}
				return -1
			}
		}
	}
	return 0
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// ExecStdin 与 Exec 相同，但把 input 写到子进程标准输入（用于 token 传递，避免进 argv / ps）。
func (m *Manager) ExecStdin(ctx context.Context, input string, args ...string) error {
	bin := m.InstalledPath()
	if bin == "" {
		return ErrNotReady
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = filepath.Dir(m.ConfigHome())
	cmd.Env = m.Env()
	cmd.Stdin = strings.NewReader(input)
	var stderr limitedBuf
	stderr.max = 32 << 10
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := stderr.String()
		if msg != "" {
			return errors.New(firstLine(msg))
		}
		return err
	}
	return nil
}

// ExecDir 在指定目录执行托管 CLI（git 相关操作需要 cwd 在检出里，glab 尤其按 cwd 解析远端）。
func (m *Manager) ExecDir(ctx context.Context, dir string, args ...string) (string, string, error) {
	bin := m.InstalledPath()
	if bin == "" {
		return "", "", ErrNotReady
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	} else {
		cmd.Dir = filepath.Dir(m.ConfigHome())
	}
	cmd.Env = m.Env()
	var stdout, stderr limitedBuf
	stdout.max = 16 << 20
	stderr.max = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.truncated {
		return "", "", errors.New("clitool: 输出超过 16MB，已中止")
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

// ExecDirEnv 在指定目录与额外环境变量下执行托管 CLI。
func (m *Manager) ExecDirEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (string, string, error) {
	bin := m.InstalledPath()
	if bin == "" {
		return "", "", ErrNotReady
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	} else {
		cmd.Dir = filepath.Dir(m.ConfigHome())
	}
	cmd.Env = append(m.Env(), extraEnv...)
	var stdout, stderr limitedBuf
	stdout.max = 16 << 20
	stderr.max = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.truncated {
		return "", "", errors.New("clitool: 输出超过 16MB，已中止")
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

// SharedConfigEnv 返回与面板托管 CLI 子进程一致的配置目录环境变量（供 claude 会话注入）。
// 只注入目录路径，不注入任何 token。
func (m *Manager) SharedConfigEnv() []string {
	switch m.tool {
	case ToolGH:
		return []string{"GH_CONFIG_DIR=" + filepath.Join(m.ConfigHome(), "gh")}
	case ToolGlab:
		return []string{"GLAB_CONFIG_DIR=" + filepath.Join(m.ConfigHome(), "glab-cli")}
	default:
		return m.connectorEnv()
	}
}

type countingWriter struct {
	f     *os.File
	m     *Manager
	total int64
	last  int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	w.last += int64(n)
	if w.last%(256<<10) < int64(n) {
		w.m.mu.Lock()
		w.m.job.Progress = w.last
		if w.total > 0 {
			w.m.job.Total = w.total
		}
		w.m.mu.Unlock()
	}
	return n, err
}

// ExecDirEnvStdin 与 ExecDirEnv 相同，额外把 input 写到子进程标准输入
// （用于 gh api --input - 传 JSON 请求体，避免长正文/特殊字符进入 argv）。
func (m *Manager) ExecDirEnvStdin(ctx context.Context, dir string, extraEnv []string, input string, args ...string) (string, string, error) {
	bin := m.InstalledPath()
	if bin == "" {
		return "", "", ErrNotReady
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if dir != "" {
		cmd.Dir = dir
	} else {
		cmd.Dir = filepath.Dir(m.ConfigHome())
	}
	cmd.Env = append(m.Env(), extraEnv...)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr limitedBuf
	stdout.max = 16 << 20
	stderr.max = 64 << 10
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if stdout.truncated {
		return "", "", errors.New("clitool: 输出超过 16MB，已中止")
	}
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}
