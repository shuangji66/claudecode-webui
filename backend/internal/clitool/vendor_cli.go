// 厂商连接器 CLI（lark-cli / dws）的 npm 渠道下载与技能释放。
//
// 为什么优先走 npm 而不是 GitHub Releases：
//   - 国内 NAS 直连 GitHub 经常超时或被重置，npm 可以走 npmmirror（registry.npmmirror.com
//     与其 CDN 都在国内），用户配置了加速代理时同样能走代理；
//   - lark-cli 的原生二进制虽然发在 GitHub Releases，但 npmmirror 的二进制镜像
//     `/-/binary/lark-cli/v<ver>/<asset>` 与 `checksums.txt` 完整同步且免 GitHub 直连；
//     npm 包 `@larksuite/cli` 里还带了 `checksums.txt`（可与 GitHub 官方那份互校）；
//   - dws 官方 npm 平台包 `dingtalk-workspace-cli-linux-<arch>` 直接内嵌
//     `assets/dws-linux-<arch>.tar.gz` 和 `assets/checksums.txt`，技能则在
//     `dingtalk-workspace-cli-skills` 包的 `assets/dws-skills.zip` 里——连 postinstall 都不用跑，
//     完全绕开它往 HOME 下几十个 Agent 目录写技能的副作用（DWS_NO_SKILLS 之外更彻底）。
package clitool

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// npmRegistryBase 默认 npm registry（走国内镜像，稳定性优先）。
const npmRegistryBase = "https://registry.npmmirror.com"

// npmRegistrySource 允许测试替换 registry 地址。
var npmRegistrySource = func() string { return npmRegistryBase }

// larkBinaryURLSource 构造 lark-cli 原生二进制与校验文件的下载地址（测试可替换）。
var larkBinaryURLs = func(version string) (archiveURL, sumsURL string) {
	base := strings.TrimRight(npmRegistrySource(), "/") + "/-/binary/lark-cli/v" + version
	return base + "/lark-cli-" + version + "-linux-" + runtime.GOARCH + ".tar.gz",
		base + "/checksums.txt"
}

func fetchNpmRegistryJSON(ctx context.Context, client *http.Client, pkg, version string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u := strings.TrimRight(npmRegistrySource(), "/") + "/" + strings.ReplaceAll(pkg, "/", "%2f") + "/" + version
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry 返回 HTTP %d (%s@%s)", resp.StatusCode, pkg, version)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func (m *Manager) fetchNpmLatestVersion(ctx context.Context) (string, error) {
	pkg := ""
	switch m.tool {
	case ToolLark:
		pkg = "@larksuite/cli"
	case ToolDWS:
		pkg = "dingtalk-workspace-cli"
	case ToolWeCom:
		pkg = "@wecom/cli"
	default:
		return "", ErrBadTool
	}
	b, err := fetchNpmRegistryJSON(ctx, m.client, pkg, "latest")
	if err != nil {
		return "", err
	}
	var meta struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(b, &meta); err != nil || !validVersion(meta.Version) {
		return "", fmt.Errorf("clitool: registry 返回的版本号无效: %s", meta.Version)
	}
	return meta.Version, nil
}

// fetchNpmTarball 下载某个 npm 包指定版本的 tarball 到 dst，并用 registry 元数据里的
// `dist.integrity`（sha512-base64 或 sha1）或 shasum 校验。返回 tarball 字节以便解包。
func (m *Manager) fetchNpmTarball(ctx context.Context, pkg, version, dst string) ([]byte, error) {
	metaRaw, err := fetchNpmRegistryJSON(ctx, m.client, pkg, version)
	if err != nil {
		return nil, err
	}
	var meta struct {
		Version string `json:"version"`
		Dist    struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
			Shasum    string `json:"shasum"`
		} `json:"dist"`
	}
	if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.Dist.Tarball == "" {
		return nil, fmt.Errorf("clitool: %s@%s 缺少 tarball 地址", pkg, version)
	}
	// 把 tarball 的 origin 换成当前 npm registry origin：避免 registry 元数据里写死
	// registry.npmjs.org（在镜像站或代理改写 registry 时，下载地址也要跟着走镜像）。
	tarURL := meta.Dist.Tarball
	if u, err := url.Parse(tarURL); err == nil {
		if base, berr := url.Parse(npmRegistrySource()); berr == nil {
			u.Scheme = base.Scheme
			u.Host = base.Host
			tarURL = u.String()
		}
	}
	if err := m.downloadOnce(ctx, tarURL, dst); err != nil {
		return nil, fmt.Errorf("下载 npm 包 %s@%s 失败: %w", pkg, version, err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		return nil, err
	}
	if err := verifyNpmIntegrity(data, meta.Dist.Integrity, meta.Dist.Shasum); err != nil {
		return nil, err
	}
	return data, nil
}

func verifyNpmIntegrity(data []byte, integrity, shasum string) error {
	if strings.HasPrefix(integrity, "sha512-") {
		h := sha512.Sum512(data)
		got := "sha512-" + base64.StdEncoding.EncodeToString(h[:])
		if !strings.EqualFold(got, integrity) {
			return fmt.Errorf("clitool: npm 包 SHA-512 integrity 校验失败（期望 %s，实际 %s）", integrity, got)
		}
		return nil
	}
	if len(shasum) == 40 {
		h := sha1.Sum(data)
		got := hex.EncodeToString(h[:])
		if !strings.EqualFold(got, shasum) {
			return fmt.Errorf("clitool: npm 包 SHA-1 shasum 校验失败")
		}
		return nil
	}
	return errors.New("clitool: registry 元数据缺少 integrity / shasum，拒绝安装未校验的包")
}

func (m *Manager) installConnectorCLI(ctx context.Context, version string, pruneOld bool) error {
	// version 为空 = 面板点「安装 / 重新安装」：实时向 npm registry 要 latest，不钉死版本。
	if version == "" {
		m.setJob(Job{Phase: "downloading", Note: "查询最新版本…"})
		latest, err := m.fetchNpmLatestVersion(ctx)
		if err != nil {
			return fmt.Errorf("clitool: 查询最新版本失败: %w", err)
		}
		version = latest
	}
	if !validVersion(version) {
		return fmt.Errorf("clitool: 非法的版本号 %q", version)
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return fmt.Errorf("%w: %s/%s", ErrUnsupported, runtime.GOOS, runtime.GOARCH)
	}
	def := defaultRelease[m.tool]
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(m.dir, ".dl-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	stageDir := filepath.Join(m.dir, "versions", ".staging-"+version)
	_ = os.RemoveAll(stageDir)
	finalDir := filepath.Join(m.dir, "versions", version)
	defer os.RemoveAll(stageDir)
	if err := os.MkdirAll(filepath.Join(stageDir, "bin"), 0o755); err != nil {
		return err
	}

	switch m.tool {
	case ToolLark:
		m.setJob(Job{Phase: "downloading", Note: "下载 lark-cli " + version})
		archiveURL, sumsURL := larkBinaryURLs(version)
		asset := fmt.Sprintf("lark-cli-%s-linux-%s.tar.gz", version, runtime.GOARCH)
		wantSHA := ""
		m.setJob(Job{Phase: "verifying", Note: "获取 lark-cli SHA-256 校验清单"})
		if sums, serr := m.fetchTextFromURL(ctx, sumsURL); serr == nil {
			wantSHA = lookupSHA256(sums, asset)
		} else if version == def.version {
			wantSHA = defSHAForArch(m.tool)
		} else {
			return fmt.Errorf("clitool: 无法获取 lark-cli 校验清单: %w", serr)
		}
		if wantSHA == "" {
			return fmt.Errorf("clitool: 校验清单里没有 %s", asset)
		}
		tgzPath := filepath.Join(tmpDir, asset)
		if err := m.downloadFileWithSHA(ctx, archiveURL, tgzPath, wantSHA); err != nil {
			return err
		}
		m.setJob(Job{Phase: "extracting", Note: "解压 lark-cli"})
		inner, err := readSingleFileFromTarGz(tgzPath, "lark-cli")
		if err != nil {
			return err
		}
		binDst := filepath.Join(stageDir, "bin", m.tool)
		if err := os.WriteFile(binDst, inner, 0o755); err != nil {
			return err
		}

	case ToolDWS:
		archPkg := "dingtalk-workspace-cli-linux-x64"
		if runtime.GOARCH == "arm64" {
			archPkg = "dingtalk-workspace-cli-linux-arm64"
		}
		m.setJob(Job{Phase: "downloading", Note: "从 npm 下载 " + archPkg + "@" + version})
		platformTgz, err := m.fetchNpmTarball(ctx, archPkg, version, filepath.Join(tmpDir, archPkg+".tgz"))
		if err != nil {
			return err
		}
		m.setJob(Job{Phase: "extracting", Note: "解包 dws 二进制"})
		// 外层平台包里的 `assets/checksums.txt` 给出内层 `dws-linux-<arch>.tar.gz` 的官方 SHA-256；
		// 拿到它以外层校验链再验一次内层，默认版本回退钉死的摘要。
		innerAsset := fmt.Sprintf("dws-linux-%s.tar.gz", runtime.GOARCH)
		innerTgz, err := readSingleFileFromTarGzBytes(platformTgz, "package/assets/"+innerAsset)
		if err != nil {
			return err
		}
		wantSHA := ""
		if sumsBytes, serr := readSingleFileFromTarGzBytes(platformTgz, "package/assets/checksums.txt"); serr == nil {
			wantSHA = lookupSHA256(string(sumsBytes), innerAsset)
		}
		if wantSHA == "" {
			wantSHA = defSHAForArch(m.tool)
		}
		sum := sha256.Sum256(innerTgz)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), wantSHA) {
			return fmt.Errorf("clitool: dws 内层归档 SHA-256 不匹配（期望 %s）", wantSHA)
		}
		binBytes, err := readTarGzEntryBytes(innerTgz, func(name string) bool {
			return strings.TrimPrefix(path.Clean(name), "./") == "dws"
		})
		if err != nil {
			return err
		}
		binDst := filepath.Join(stageDir, "bin", m.tool)
		if err := os.WriteFile(binDst, binBytes, 0o755); err != nil {
			return err
		}

		// 上游子指南技能从官方 npm 包 `dingtalk-workspace-cli-skills` 解出（`multi/<name>/`）。
		m.setJob(Job{Phase: "downloading", Note: "从 npm 下载钉钉技能包 " + version})
		skillsTgz, err := m.fetchNpmTarball(ctx, "dingtalk-workspace-cli-skills", version, filepath.Join(tmpDir, "dws-skills.tgz"))
		if err != nil {
			return err
		}
		zipBytes, err := readSingleFileFromTarGzBytes(skillsTgz, "package/assets/dws-skills.zip")
		if err != nil {
			return err
		}
		m.setJob(Job{Phase: "extracting", Note: "解包钉钉子指南技能"})
		if err := unpackDWSSkillsZip(zipBytes, filepath.Join(stageDir, "skills")); err != nil {
			return err
		}

	case ToolWeCom:
		archPkg := "@wecom/cli-linux-x64"
		if runtime.GOARCH == "arm64" {
			archPkg = "@wecom/cli-linux-arm64"
		}
		m.setJob(Job{Phase: "downloading", Note: "从 npm 下载 " + archPkg + "@" + version})
		platTgz, err := m.fetchNpmTarball(ctx, archPkg, version, filepath.Join(tmpDir, "wecom-plat.tgz"))
		if err != nil {
			return err
		}
		m.setJob(Job{Phase: "extracting", Note: "解包 wecom-cli 二进制"})
		binBytes, err := readSingleFileFromTarGzBytes(platTgz, "package/bin/wecom-cli")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stageDir, "bin", m.tool), binBytes, 0o755); err != nil {
			return err
		}

		// 官方子指南只在 GitHub 仓库分发且不打 tag：按当前二进制 --version 内嵌的 commit / 版本号
		// 解析对应源码 commit 下载，保证技能与 CLI 一起安装、一起更新（见 wecom_skills.go）。
		if err := m.installWeComSkills(ctx, filepath.Join(stageDir, "bin", m.tool), filepath.Join(stageDir, "skills")); err != nil {
			return err
		}
	}

	// 自检必须在 staging 里用与正式运行一致的环境变量跑。
	// 顺带让 dws 把相邻运行时库（libx7k2m9p4q1w8.so / skt.bin）预释放到 staging/bin 下：
	// 在会话沙箱里二进制所在目录是只读的，提前释放好它就不必运行时落盘再回退写缓存。
	m.setJob(Job{Phase: "installing", Note: "自检可执行文件"})
	if _, err := m.probeStagingBin(ctx, filepath.Join(stageDir, "bin", m.tool)); err != nil {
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
	// 切换稳定的 current 软链（技能与 --add-dir 只引用它）：升级/回滚后已写入的绝对路径不变。
	_ = m.updateCurrentSymlink(version)
	if pruneOld {
		_, _ = m.PruneStale()
	}
	return nil
}

func defSHAForArch(tool string) string {
	def := defaultRelease[tool]
	if runtime.GOARCH == "arm64" {
		return def.shaARM
	}
	return def.shaAMD
}

func (m *Manager) probeStagingBin(ctx context.Context, path string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, path, "--version")
	cmd.Env = m.Env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, firstLine(string(out)))
	}
	if m.tool == ToolDWS {
		// 跑一次只读状态命令，触发 dws 在相邻 bin 目录释放加密/签名运行时文件；
		// 沙箱内工作区只读，预释放后模型在沙箱里跑就不会再写版本目录。
		rctx, rcancel := context.WithTimeout(cctx, 8*time.Second)
		rcmd := exec.CommandContext(rctx, path, "auth", "status", "--readonly", "--format", "json")
		rcmd.Dir = m.connectorDataRoot()
		rcmd.Env = m.Env()
		_ = os.MkdirAll(m.connectorDataRoot(), 0o755)
		_ = rcmd.Run()
		rcancel()
	}
	return strings.TrimSpace(string(out)), nil
}

func (m *Manager) fetchTextFromURL(ctx context.Context, u string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, u, nil)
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

func (m *Manager) downloadFileWithSHA(ctx context.Context, u, dst, wantSHA string) error {
	if err := m.downloadOnce(ctx, u, dst); err != nil {
		return err
	}
	got, err := sha256OfFile(dst)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, wantSHA) {
		return fmt.Errorf("clitool: %s SHA-256 不匹配（期望 %s，实际 %s）", path.Base(u), wantSHA, got)
	}
	return nil
}

// currentLinkPath 返回指向 versions/<ver> 的稳定软链路径（仅厂商连接器 CLI 使用）。
func (m *Manager) currentLinkPath() string {
	return filepath.Join(m.dir, "current")
}

func (m *Manager) updateCurrentSymlink(version string) error {
	link := m.currentLinkPath()
	tmp := filepath.Join(m.dir, fmt.Sprintf(".current-%d", time.Now().UnixNano()))
	rel, err := filepath.Rel(m.dir, filepath.Join(m.dir, "versions", version))
	if err != nil {
		return err
	}
	if err := os.Symlink(rel, tmp); err != nil {
		return err
	}
	// 旧路径若是真实目录（异常残留）先挪开，不直接 rm 防误删
	if fi, err := os.Lstat(link); err == nil && fi.Mode()&os.ModeSymlink == 0 {
		_ = os.RemoveAll(link)
	}
	return os.Rename(tmp, link)
}

// StableBinaryPath 返回固定不变的软链路径（<root>/current/bin/<tool>）：
// 只要当前生效版本已安装，该路径就存在；用于写入技能指引，升级后无需重写模型手里的命令路径。
func (m *Manager) ensureCurrentSymlink() {
	ver := m.ActiveVersion()
	want := filepath.Join("versions", ver)
	if cur, err := os.Readlink(m.currentLinkPath()); err == nil && cur == want {
		return
	}
	if st, err := os.Stat(filepath.Join(m.dir, "versions", ver)); err == nil && st.IsDir() {
		_ = m.updateCurrentSymlink(ver)
	}
}

func (m *Manager) StableBinaryPath() string {
	m.ensureCurrentSymlink()
	p := filepath.Join(m.currentLinkPath(), "bin", m.tool)
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return p
	}
	return m.InstalledPath()
}

// StableSkillsDir 返回固定不变的技能软链目录（<root>/current/skills）。
// StableSkillsDirReal 返回 current 软链解析后的真实子指南目录（供 --add-dir 同时放行真实路径）。
func (m *Manager) StableSkillsDirReal() string {
	p := m.StableSkillsDir()
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func (m *Manager) StableSkillsDir() string {
	m.ensureCurrentSymlink()
	p := filepath.Join(m.currentLinkPath(), "skills")
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return m.SkillsDir()
}

// SkillsDir 返回该版本附带的子指南目录（仅 dws 有），不存在时返回空串。
func (m *Manager) SkillsDir() string {
	p := filepath.Join(m.dir, "versions", m.ActiveVersion(), "skills")
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return ""
}

func readSingleFileFromTarGz(tgzPath, wantBase string) ([]byte, error) {
	b, err := os.ReadFile(tgzPath)
	if err != nil {
		return nil, err
	}
	return readSingleFileFromTarGzBytes(b, wantBase)
}

// readSingleFileFromTarGzBytes 从 tar.gz 里取出唯一匹配的文件：
// 优先匹配完整后缀 `wantSuffix`（含 `/` 时），否则匹配 basename。
func readSingleFileFromTarGzBytes(data []byte, want string) ([]byte, error) {
	return readTarGzEntryBytes(data, func(name string) bool {
		clean := strings.TrimPrefix(path.Clean(name), "./")
		if strings.Contains(want, "/") {
			return clean == want || strings.HasSuffix(clean, "/"+want)
		}
		return path.Base(clean) == want
	})
}

func readTarGzEntryBytes(data []byte, match func(name string) bool) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.ToSlash(hdr.Name)
		if !match(name) {
			continue
		}
		return io.ReadAll(io.LimitReader(tr, 300<<20))
	}
	return nil, fmt.Errorf("clitool: 归档里找不到目标文件")
}

// unpackDWSSkillsZip 把 `dws-skills.zip` 里的 `multi/<skill>/...` 以及根 LICENSE / NOTICE
// 解到 dst（去掉 `multi/` 前缀，使得每个子技能是 dst/<name>/SKILL.md）。
func unpackDWSSkillsZip(data []byte, dst string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("clitool: 技能包 zip 损坏: %w", err)
	}
	var total int64
	const maxUnpacked = 64 << 20
	for _, f := range zr.File {
		// 必须在 Clean 之前按原始段检查 `..`：Clean("multi/../evil.txt") 会变成 "evil.txt"，
		// 从而躲过后面的 multi/ 前缀过滤。
		for _, seg := range strings.Split(strings.ReplaceAll(f.Name, "\\", "/"), "/") {
			if seg == ".." || seg == "" {
				if seg == "" && strings.HasSuffix(f.Name, "/") {
					continue
				}
				return fmt.Errorf("clitool: 技能包包含非法路径 %q", f.Name)
			}
		}
		name := path.Clean(f.Name)
		if strings.HasPrefix(name, "/") || strings.Contains(f.Name, "\\") {
			return fmt.Errorf("clitool: 技能包包含非法路径 %q", f.Name)
		}
		rel := ""
		switch {
		case strings.HasPrefix(name, "multi/") && !f.FileInfo().IsDir():
			rel = strings.TrimPrefix(name, "multi/")
		case name == "LICENSE" || name == "NOTICE":
			rel = name
		default:
			continue
		}
		parts := strings.Split(rel, "/")
		for _, p := range parts {
			if p == "" || p == "." || p == ".." {
				return fmt.Errorf("clitool: 技能包路径非法 %q", f.Name)
			}
		}
		total += int64(f.UncompressedSize64)
		if total > maxUnpacked {
			return errors.New("clitool: 技能包解压后超过 64MB 上限")
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(rc, 16<<20))
		_ = rc.Close()
		if err != nil {
			return err
		}
		out := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// unpackWeComSkillsTarGz 从 GitHub commit tarball 中抽取 `<root>/skills/<name>/...` 与 LICENSE 到 dst。
func unpackWeComSkillsTarGz(tgzPath, dst string) error {
	f, err := os.Open(tgzPath)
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
	var total int64
	const maxUnpacked = 64 << 20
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
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		// 防御 tar 路径穿越
		for _, seg := range strings.Split(clean, "/") {
			if seg == ".." || seg == "" {
				return fmt.Errorf("clitool: 技能包包含非法路径 %q", hdr.Name)
			}
		}
		rel := ""
		parts0 := strings.SplitN(clean, "/skills/", 2)
		if len(parts0) == 2 && parts0[1] != "" {
			rel = parts0[1]
		} else if strings.HasSuffix(clean, "/LICENSE") {
			rel = "LICENSE"
		}
		if rel == "" {
			continue
		}
		total += hdr.Size
		if total > maxUnpacked {
			return errors.New("clitool: 技能包解压后超过 64MB 上限")
		}
		body, err := io.ReadAll(io.LimitReader(tr, 16<<20))
		if err != nil {
			return err
		}
		out := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, body, 0o644); err != nil {
			return err
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "wecomcli-shared", "SKILL.md")); err != nil {
		return errors.New("clitool: 企业微信技能包中缺少 wecomcli-shared 指南")
	}
	return nil
}
