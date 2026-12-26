package runtimebin

// 安装流程：下载 node 官方 tarball → 解包；下载 uv → 解包；用 uv 装 CPython →
// 建 Office 用的 venv 并装库。三步各自独立可重试，任何一步失败都清掉自己的半成品。

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"ccweb/backend/internal/netproxy"
)

// maxArchiveBytes 是单个归档的上限（node 32MB、uv 8MB，给 256MB 足够）。
// 是变量不是常量：测试要调小来钉住「超过上限就停」。
var maxArchiveBytes int64 = 256 << 20

// installTimeout 是整条安装链路的上限。
//
// 实测（2026-12，这台机器）：node 归档 8.5 秒、uv 6.5 秒、CPython 81 秒。
// 给 30 分钟覆盖「网慢 + 镜像慢」，超时仍然有上限。
const installTimeout = 30 * time.Minute

// StartInstall 启动**某一步骤**的安装（node / python / libs）。
//
// **三步各自独立**：下载的东西不同（node tarball、CPython 归档、PyPI wheel）、
// 失败原因也不同，所以状态与错误各报各的。做成一条流水线时，一次 Python 库
// 装失败会把已经装好的 node 一起清掉，界面上三行全退回「未安装」。
// 唯二的顺序约束是：python 必须先于 libs（venv 建在托管解释器上），
// node 与它们无关（它自带 npm）。
//
// **不带下载源参数**：源固定为阿里（见 runtimebin.go 的说明）。少一个参数就
// 少一类「选错了源，装到 30% 卡住」的问题。
func (m *Manager) StartInstall(target string) error {
	return m.startInstall(target, "", false)
}

// startInstall 启动「某一步骤」的安装；version 只对 node / python 有意义（空 = 当前
// 生效版本），pruneOld 为真时成功之后自动删掉其它旧版本目录（在线更新走这条）。
func (m *Manager) startInstall(target, version string, pruneOld bool) error {
	if !Supported() {
		return ErrUnsupported
	}
	var run func(ctx context.Context, job *installJob, pkgs []PyPkg) error
	switch target {
	case TargetNode:
		if version == "" {
			version = m.nodeVersion()
		}
		if !validVersion(version, NodeSeries) {
			version = NodeVersion
		}
		v := version
		run = func(ctx context.Context, job *installJob, _ []PyPkg) error {
			return m.installNode(ctx, job, v)
		}
	case TargetPython:
		if version == "" {
			version = m.pythonVersion()
		}
		if !validVersion(version, PythonSeries) {
			version = PythonVersion
		}
		v := version
		run = func(ctx context.Context, job *installJob, _ []PyPkg) error {
			if !isRegularFile(m.UVBin()) {
				if err := m.installUV(ctx, job); err != nil {
					return err
				}
			}
			return m.installPython(ctx, job, v)
		}
	case TargetLibs:
		// 库装在 uv 建的 venv 里，venv 建在托管解释器上：没有解释器就没有落点。
		// 先挡在这里，否则报出来的是 uv 的一句 "venv 失败"，看不出缺哪一步。
		if !m.PyInstalled() {
			return ErrNotReady
		}
		run = m.installVenv
	default:
		return ErrBadTarget
	}

	m.mu.Lock()
	if j := m.jobs[target]; j != nil && j.running {
		m.mu.Unlock()
		return ErrBusy
	}
	// Python 解释器与 Python 库共享 uv / venv：并发跑会互相删 uv 或并发改同一个 venv，互斥保护。
	other := TargetLibs
	if target == TargetLibs {
		other = TargetPython
	}
	if j := m.jobs[other]; j != nil && j.running {
		m.mu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	job := &installJob{phase: PhaseDownloading, running: true, cancel: cancel, note: "准备安装"}
	m.jobs[target] = job
	// 库装哪些，由装配层决定（Office 需要的那几个）。
	pkgs := append([]PyPkg{}, m.pyPkgs...)
	m.mu.Unlock()

	go m.run(ctx, job, target, pkgs, run, version, pruneOld)
	return nil
}

// PyPkg 是一项要装进 venv 的 Python 包（名字 + 锁死的版本）。
type PyPkg struct {
	Name    string
	Version string
}

// SetPyPackages 接上「往 venv 里装哪些库」。
//
// 由装配层（officebin）提供：那些库是 Office 生成文档用的，版本锁在那边，
// 这里只负责装。两边各写一份版本表必然漂移。
func (m *Manager) SetPyPackages(pkgs []PyPkg) {
	m.mu.Lock()
	m.pyPkgs = pkgs
	m.mu.Unlock()
}

// Cancel 取消进行中的安装（幂等）。
//
// target 为空时取消**所有**在跑的步骤（界面上「全部取消」的位置就在进度条旁边，
// 那里不该逼用户先分辨是哪一步）。
func (m *Manager) Cancel(target string) error {
	m.mu.Lock()
	var jobs []*installJob
	for k, j := range m.jobs {
		if j == nil || !j.running || j.cancel == nil {
			continue
		}
		if target == "" || k == target {
			jobs = append(jobs, j)
		}
	}
	m.mu.Unlock()
	for _, j := range jobs {
		j.cancel()
	}
	return nil
}

func (m *Manager) run(ctx context.Context, job *installJob, target string, pkgs []PyPkg, run func(context.Context, *installJob, []PyPkg) error, version string, pruneOld bool) {
	if job.cancel != nil {
		defer job.cancel()
	}
	err := run(ctx, job, pkgs)

	m.mu.Lock()
	job.running = false
	switch {
	case err == nil:
		job.phase, job.note, job.err = PhaseDone, "已安装", ""
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		job.phase, job.err, job.note = PhaseCancelled, "", "已取消"
	default:
		job.phase, job.err, job.note = PhaseError, err.Error(), ""
	}
	m.mu.Unlock()

	if err != nil {
		// installNode / installPython 用临时目录 + 原子换入，失败时自己清理半成品、
		// 不会碰正在生效的旧版本。只有 venv 是「一开始就删旧目录再建」的，失败时
		// 留的是这次建了半截的那个，必须清掉。
		if target == TargetLibs {
			_ = os.RemoveAll(m.VenvDir())
		}
		return
	}
	// 在线更新成功后自动删除旧运行时目录；普通重装保持旧版本留给用户手动清理。
	if pruneOld {
		switch target {
		case TargetNode:
			m.pruneNodeVersions(version)
		case TargetPython:
			m.prunePythonVersions(version)
		}
	}
	m.fireReady()
}

/* ---------------------------------------------------------------- node */

func nodeURL() (string, error) { return nodeURLFor(NodeVersion) }

func nodeURLFor(version string) (string, error) {
	arch, err := nodeArch()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/v%s/node-v%s-linux-%s.tar.xz", nodeBase, version, version, arch), nil
}

// swapDir 把 stage 目录原子换入 target；target 已存在时先挪到 .old 备份。
// 任何一步失败都尽量把旧目录还原（更新失败不能把还能用的旧版本弄丢）。
func swapDir(stage, target string) error {
	backup := target + ".old"
	_ = os.RemoveAll(backup)
	movedOld := false
	if _, err := os.Stat(target); err == nil {
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("runtimebin: 备份旧目录失败: %w", err)
		}
		movedOld = true
	}
	if err := os.Rename(stage, target); err != nil {
		if movedOld {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("runtimebin: 替换运行时目录失败: %w", err)
	}
	if movedOld {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func (m *Manager) installNode(ctx context.Context, job *installJob, version string) error {
	arch, err := nodeArch()
	if err != nil {
		return err
	}
	filename := fmt.Sprintf("node-v%s-linux-%s.tar.xz", version, arch)
	u := fmt.Sprintf("%s/v%s/%s", nodeBase, version, filename)
	want, err := m.nodeChecksum(ctx, version, filename)
	if err != nil {
		return err
	}

	m.setPhase(job, PhaseDownloading, "正在下载 Node.js "+version)
	base := filepath.Join(m.root, "node")
	if err := os.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("runtimebin: 创建 node 目录: %w", err)
	}
	archive := filepath.Join(m.root, ".tmp-node-"+version+".tar.xz")
	if err := m.fetchVerified(ctx, u, archive, want); err != nil {
		return err
	}
	defer os.Remove(archive)

	m.setPhase(job, PhaseExtracting, "正在解包 Node.js")
	stage := filepath.Join(base, ".tmp-"+version)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	// 官方 tarball 顶层是 `node-v<版本>-linux-<arch>/`，解包时去掉这一层。
	if err := extractTarXZ(ctx, archive, stage, true); err != nil {
		return err
	}
	if !isRegularFile(filepath.Join(stage, "bin", "node")) || !isRegularFile(filepath.Join(stage, "bin", "npm")) {
		return errors.New("runtimebin: node 解包后没有 bin/node 或 bin/npm")
	}
	// npm 是个指向 lib/node_modules/npm/bin/npm-cli.js 的相对符号链接。**必须用
	// 解包出来的 node 显式跑 npm-cli.js**，不能直接 exec `bin/npm`：它是
	// `#!/usr/bin/env node` 脚本，会去 PATH 找 node，而 ccweb 进程的 PATH 里通常
	// 没有托管 node（正是这个函数要装的那份）。实测裸跑会回 env: 'node': No such
	// file or directory。先在临时目录跑，确认能跑再换入。
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.runCapture(ctx2, m.env(), filepath.Join(stage, "bin", "node"), filepath.Join(stage, "bin", "npm"), "--version")
	if err != nil {
		return fmt.Errorf("runtimebin: 托管 npm 跑不起来（%s）: %w", strings.TrimSpace(out), err)
	}
	if err := swapDir(stage, m.nodeRuntimeDirFor(version)); err != nil {
		return err
	}
	m.setActiveVersion(TargetNode, version)
	return nil
}

/* ---------------------------------------------------------------- uv */

func (m *Manager) installUV(ctx context.Context, job *installJob) error {
	arch, err := uvArch()
	if err != nil {
		return err
	}
	want := uvWheelSHA256[platformID()]

	m.setPhase(job, PhaseDownloading, "正在下载 uv "+UVVersion)
	// **不走 GitHub**：uv 的 release 只在 GitHub 上，而本机直连 GitHub 实测超时。
	// 它同时发布在 PyPI（manylinux wheel，里面就是可执行文件），而 PyPI 有国内镜像。
	// 因此这里按「wheel 名 → simple 索引里的实际路径」取，而不是拼 release 地址。
	whlURL, whlSHA, err := m.resolveUVWheel(ctx, arch, want)
	if err != nil {
		return err
	}
	whl := filepath.Join(m.root, ".tmp-uv.whl")
	if err := m.fetchVerified(ctx, whlURL, whl, whlSHA); err != nil {
		return err
	}
	defer os.Remove(whl)

	m.setPhase(job, PhaseExtracting, "正在解包 uv")
	// 先解到同级临时目录再 swapDir 原子替换：不要原地 RemoveAll 正在被别人使用的 uv 目录。
	tmpUV := m.uvBinDir() + ".tmp-" + fmt.Sprint(time.Now().UnixNano())
	_ = os.RemoveAll(tmpUV)
	if err := os.MkdirAll(tmpUV, 0o755); err != nil {
		return fmt.Errorf("runtimebin: 创建 uv 临时目录: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpUV) }()
	if err := extractUVFromWheel(whl, filepath.Join(tmpUV, "uv")); err != nil {
		return err
	}
	if err := swapDir(tmpUV, m.uvBinDir()); err != nil {
		return err
	}
	_ = os.Chmod(m.UVBin(), 0o755)
	out, err := m.runCapture(ctx, m.env(), m.UVBin(), "--version")
	if err != nil {
		return fmt.Errorf("runtimebin: 托管 uv 跑不起来（%s）: %w", strings.TrimSpace(out), err)
	}
	return nil
}

// resolveUVWheel 在 PyPI 的 simple 索引里找到本平台 wheel 的地址与摘要。
//
// 为什么不在代码里写死一条 URL：镜像把文件挂在内容哈希路径下
// （`../../packages/98/42/.../uv-0.13.13-...whl`），这个路径在上游换版本/换镜像时
// 会变，而**索引页是稳定的**。索引里同时带 `#sha256=<hex>`，正好当摘要用。
//
// wantSHA 非空时优先用它（本平台钉死的那条）；为空（arm64）时用索引里的值。
func (m *Manager) resolveUVWheel(ctx context.Context, arch, wantSHA string) (string, string, error) {
	index := pypiSimpleURL(uvPyPkg)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, index, nil)
	if err != nil {
		return "", "", fmt.Errorf("runtimebin: 构造索引请求: %w", err)
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("runtimebin: 读取 uv 索引: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("runtimebin: 读取 uv 索引返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", "", fmt.Errorf("runtimebin: 读取 uv 索引内容: %w", err)
	}

	// 目标 wheel 名：`uv-<版本>-py3-none-manylinux*_<arch>*.whl`。
	want := fmt.Sprintf("uv-%s-py3-none-manylinux", UVVersion)
	archTag := map[string]string{"x86_64": "x86_64", "aarch64": "aarch64"}[arch]
	found := ""
	for _, line := range strings.Split(string(body), "\n") {
		if !strings.Contains(line, want) || !strings.Contains(line, archTag) || !strings.Contains(line, ".whl") {
			continue
		}
		found = line
		break
	}
	if found == "" {
		return "", "", fmt.Errorf("runtimebin: 镜像 %s 上没有 uv %s 的 %s wheel", index, UVVersion, arch)
	}

	var href, sha string
	if i := strings.Index(found, `href="`); i >= 0 {
		rest := found[i+6:]
		if j := strings.IndexByte(rest, '"'); j >= 0 {
			href = rest[:j]
		}
	}
	if i := strings.Index(found, "#sha256="); i >= 0 {
		rest := found[i+8:]
		end := len(rest)
		for k, c := range rest {
			if c == '"' || c == '<' || c == ' ' {
				end = k
				break
			}
		}
		sha = rest[:end]
	}
	if href == "" {
		return "", "", fmt.Errorf("runtimebin: uv wheel 的索引项里没有地址")
	}
	abs, err := resolveRelative(index, href)
	if err != nil {
		return "", "", err
	}
	if wantSHA != "" {
		sha = wantSHA
	}
	if len(sha) != 64 {
		return "", "", fmt.Errorf("%w: uv wheel 没有可用的 sha256（索引里是 %q）", ErrChecksum, sha)
	}
	return abs, sha, nil
}

// extractUVFromWheel 从 wheel（zip）里取出 uv 可执行文件放到 dst。
func extractUVFromWheel(whl, dst string) error {
	zr, err := zipOpen(whl)
	if err != nil {
		return fmt.Errorf("runtimebin: 打开 uv wheel: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		name := f.Name
		// 标准位置是 `<pkg>-<ver>.data/scripts/uv`；也接受 `uv/uv` 与裸 `uv`。
		if !(strings.HasSuffix(name, ".data/scripts/uv") || name == "uv/uv" || name == "uv") {
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("runtimebin: 读取 wheel 内文件: %w", err)
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return fmt.Errorf("runtimebin: 写入 uv: %w", err)
		}
		_, cpErr := io.Copy(out, rc)
		rc.Close()
		if closeErr := out.Close(); cpErr == nil {
			cpErr = closeErr
		}
		if cpErr != nil {
			return fmt.Errorf("runtimebin: 写入 uv: %w", cpErr)
		}
		return nil
	}
	return errors.New("runtimebin: uv wheel 里找不到可执行文件")
}

/* ---------------------------------------------------------------- python */

func (m *Manager) installPython(ctx context.Context, job *installJob, version string) error {
	m.setPhase(job, PhaseDownloading, "正在下载 Python "+version)
	art, err := m.findPythonArtifact(ctx, version, true)
	if err != nil {
		return err
	}
	archive := filepath.Join(m.root, ".tmp-python-"+version+".tar.gz")
	if err := m.fetchVerified(ctx, art.URL, archive, art.SHA256); err != nil {
		return err
	}
	defer os.Remove(archive)

	base := m.pythonInstallDir()
	if err := os.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("runtimebin: 创建 Python 目录: %w", err)
	}
	m.setPhase(job, PhaseExtracting, "正在解包 Python "+version)
	stage := filepath.Join(base, ".tmp-cpython-"+version)
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := extractTarGZ(archive, stage, true); err != nil {
		return err
	}
	if !isRegularFile(filepath.Join(stage, "bin", "python3")) {
		return errors.New("runtimebin: Python 归档里没有 bin/python3")
	}
	// 与 uv 安装出来的目录保持一致：BUILD 记发布批次（排障时能看出是哪一期构建）。
	_ = os.WriteFile(filepath.Join(stage, "BUILD"), []byte(art.Release), 0o644)
	ctx2, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.runCapture(ctx2, nil, filepath.Join(stage, "bin", "python3"), "-V")
	if err != nil || !strings.Contains(out, version) {
		return fmt.Errorf("runtimebin: Python 解包后版本不对（期望 %s，得到 %q）", version, truncate(strings.TrimSpace(out), 200))
	}
	if err := swapDir(stage, m.pythonRuntimeDirFor(version)); err != nil {
		return err
	}
	m.updatePythonMinorLink(version)
	// 现有 venv 的 pyvenv.cfg / bin/python 都指向上一版解释器，换绑到新目录；
	// 旧解释器目录随后在更新成功时自动删除。
	m.retargetVenv(ctx, version)
	m.setActiveVersion(TargetPython, version)
	return nil
}

// majorMinor 把 3.12.16 变成 3.12。
func majorMinor(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return v
	}
	return parts[0] + "." + parts[1]
}

/* ---------------------------------------------------------------- venv */

func (m *Manager) installVenv(ctx context.Context, job *installJob, pkgs []PyPkg) error {
	m.setPhase(job, PhaseInstalling, "正在创建 Python 环境")
	if err := os.RemoveAll(m.VenvDir()); err != nil {
		return fmt.Errorf("runtimebin: 清理旧 venv: %w", err)
	}
	// UV_PYTHON_DOWNLOADS=never：只用已经装好的那个解释器，不许它再去网上拉
	// 一个新的（那样会绕过我们钉的版本，而且下次安装又多一份几百 MB 的副本）。
	env := setEnv(m.env(), "UV_PYTHON_DOWNLOADS=never")
	pyVer := m.pythonVersion()
	out, err := m.runCapture(ctx, env, m.UVBin(), "venv", "--python", pyVer, m.VenvDir())
	if err != nil {
		return fmt.Errorf("runtimebin: 创建 venv 失败: %s", truncate(strings.TrimSpace(out), 500))
	}
	if len(pkgs) == 0 {
		return nil
	}

	m.setPhase(job, PhaseDownloading, "正在下载 Python 库")
	args := []string{"pip", "install", "--python", m.VenvPython(), "--index-url", pypiIndex}
	for _, p := range pkgs {
		args = append(args, p.Name+"=="+p.Version)
	}
	out, err = m.runCapture(ctx, env, m.UVBin(), args...)
	if err != nil {
		return fmt.Errorf("runtimebin: 安装 Python 库失败: %s", truncate(strings.TrimSpace(out), 800))
	}

	// 真跑一次：只 import 的话，坏掉的 wheel 要到调用才炸。
	m.setPhase(job, PhaseInstalling, "正在校验 Python 库")
	const probe = `import docx, openpyxl, pptx
from docx import Document
from openpyxl import Workbook
from pptx import Presentation
Document().add_paragraph("x")
wb = Workbook(); wb.active["A1"] = "x"
p = Presentation(); p.slides.add_slide(p.slide_layouts[6])
print("ok")`
	out, err = m.runCapture(ctx, env, m.VenvPython(), "-c", probe)
	if err != nil || !strings.Contains(out, "ok") {
		return fmt.Errorf("runtimebin: Python 库装上了但用不起来: %s", truncate(strings.TrimSpace(out), 600))
	}
	// .ready 标记：它存在 = 上面每一步都过了。
	return os.WriteFile(filepath.Join(m.VenvDir(), ".ready"), []byte(pyVer+"\n"), 0o644)
}

/* ---------------------------------------------------------------- 环境 */

// env 是给 uv / pip 的环境。
//
// 三件事必须显式给：
//   - UV_PYTHON_INSTALL_DIR：否则 uv 把解释器装到 ~/.local/share/uv/python，
//     而 claude 的 HOME 可能是只读挂载（实测 Permission denied）；
//   - UV_CACHE_DIR 同理（实测 uv 连 ~/.cache/uv 都建不出来）；
//   - UV_PYTHON_DOWNLOADS=never：`uv venv` 默认可能自己去网上拉一个新解释器，
//     那会绕过我们钉的版本。
//
// HOME 也换成运行时目录下的可写目录（与 browserbin / officebin 同一条口径）。
func (m *Manager) env() []string {
	home := filepath.Join(m.root, "home")
	tmp := filepath.Join(m.root, "tmp")
	cache := filepath.Join(m.root, "cache")
	for _, d := range []string{home, tmp, cache} {
		_ = os.MkdirAll(d, 0o755)
	}
	env := []string{
		"PATH=" + nodeBinOrDefault(m),
		"HOME=" + home,
		"TMPDIR=" + tmp,
		"UV_PYTHON_INSTALL_DIR=" + m.pythonInstallDir(),
		"UV_CACHE_DIR=" + cache,
		"UV_NO_CONFIG=1",
		"PIP_DISABLE_PIP_VERSION_CHECK=1",
		"NO_COLOR=1",
	}
	return append(env, netproxy.Env(proxySource())...)
}

// nodeBinOrDefault 给 uv 用的 PATH：托管 node 的 bin 在前，其余沿用当前进程。
func nodeBinOrDefault(m *Manager) string {
	base := os.Getenv("PATH")
	if base == "" {
		base = "/usr/local/bin:/usr/bin:/bin"
	}
	if m.NodeInstalled() {
		return filepath.Join(m.nodeRuntimeDir(), "bin") + ":" + base
	}
	return base
}

/* ---------------------------------------------------------------- 下载 */

// fetchVerified 下载 u 到 dst，并校验 sha256。
func (m *Manager) fetchVerified(ctx context.Context, u, dst, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("runtimebin: 构造请求: %w", err)
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return fmt.Errorf("runtimebin: 下载 %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("runtimebin: 下载 %s 返回 HTTP %d", u, resp.StatusCode)
	}
	if resp.ContentLength > maxArchiveBytes {
		return fmt.Errorf("runtimebin: 归档体积异常（%d 字节）: %s", resp.ContentLength, u)
	}

	f, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("runtimebin: 创建文件: %w", err)
	}
	defer f.Close()

	body := io.LimitReader(resp.Body, maxArchiveBytes+1)
	written, err := io.Copy(f, body)
	if err != nil {
		return fmt.Errorf("runtimebin: 写入文件: %w", err)
	}
	if written > maxArchiveBytes {
		_ = os.Remove(dst)
		return fmt.Errorf("runtimebin: 下载超过上限（%d MB）", maxArchiveBytes>>20)
	}

	got, err := sha256File(dst)
	if err != nil {
		return fmt.Errorf("runtimebin: 计算摘要: %w", err)
	}
	if !strings.EqualFold(got, want) {
		_ = os.Remove(dst)
		return fmt.Errorf("%w（期望 %s，实际 %s）：%s", ErrChecksum, want, got, u)
	}
	return nil
}

/* ---------------------------------------------------------------- 解包 */

// extractTarGZ / extractTarXZ 把归档解到 dst。
//
// stripTop 为 true 时去掉顶层目录（官方归档都套了一层 `<name>-<版本>/`）。
// 符号链接**保留**：node tarball 的 bin/npm → ../lib/node_modules/npm/bin/npm-cli.js
// 就是符号链接，丢掉它 npm 就不可用了。
func extractTarGZ(archive, dst string, stripTop bool) error {
	f, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("runtimebin: 打开归档: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("runtimebin: 解压 gzip: %w", err)
	}
	defer gz.Close()
	return extractTar(gz, dst, stripTop)
}

func extractTarXZ(ctx context.Context, archive, dst string, stripTop bool) error {
	// Go 标准库没有 xz。用系统 tar（Debian 自带，支持 -J）解一层，再交给 hash 校验。
	// 为什么不用第三方库：一个只用来解一次归档的依赖不值得引进来。
	//
	// `--strip-components=1` 依赖调用方已经建好 dst：tar 不会替我们创建目标目录，
	// 而报错是「Cannot open: No such file or directory」——看起来像归档坏了。
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return fmt.Errorf("runtimebin: 创建解包目录: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := commandContext(ctx, "tar", "-xJf", archive, "-C", dst, "--strip-components=1")
	setPgid(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("runtimebin: 解包 xz 失败（%s）: %w", truncate(strings.TrimSpace(string(out)), 300), err)
	}
	return nil
}

func extractTar(r io.Reader, dst string, stripTop bool) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("runtimebin: 读归档: %w", err)
		}
		name := hdr.Name
		if stripTop {
			if i := strings.IndexByte(name, '/'); i >= 0 {
				name = name[i+1:]
			} else {
				continue // 顶层目录本身
			}
		}
		name = strings.TrimPrefix(name, "./")
		if name == "" {
			continue
		}
		if strings.HasPrefix(name, "..") || strings.HasPrefix(name, "/") {
			return fmt.Errorf("runtimebin: 归档内路径非法: %q", hdr.Name)
		}
		// 拦截 `name == ".."` 或 `../evil`（只判 HasPrefix("..") 会把 `..foo` 也误杀，改为精确分量判断）。
		relClean := filepath.Clean(filepath.FromSlash(name))
		if relClean == ".." || strings.HasPrefix(relClean, ".."+string(filepath.Separator)) || filepath.IsAbs(relClean) {
			return fmt.Errorf("runtimebin: 归档内路径非法: %q", hdr.Name)
		}
		target := filepath.Join(dst, relClean)
		if err := ensureTarParentSafe(dst, target); err != nil {
			return err
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return fmt.Errorf("runtimebin: 创建目录: %w", err)
			}
		case tar.TypeSymlink:
			// 符号链接目标也必须在解包目录内（且不能是绝对路径），否则后续同包文件会穿过它写到外面。
			linkRel := filepath.Clean(filepath.Join(filepath.Dir(relClean), filepath.FromSlash(hdr.Linkname)))
			if filepath.IsAbs(filepath.FromSlash(hdr.Linkname)) ||
				linkRel == ".." || strings.HasPrefix(linkRel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("runtimebin: 符号链接目标越界: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("runtimebin: 创建目录: %w", err)
			}
			_ = os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return fmt.Errorf("runtimebin: 创建符号链接: %w", err)
			}
		case tar.TypeLink:
			srcLink := filepath.Clean(filepath.Join(dst, filepath.FromSlash(hdr.Linkname)))
			relSrc, rerr := filepath.Rel(dst, srcLink)
			if rerr != nil || relSrc == ".." || strings.HasPrefix(relSrc, ".."+string(filepath.Separator)) ||
				filepath.IsAbs(filepath.FromSlash(hdr.Linkname)) {
				return fmt.Errorf("runtimebin: 硬链接源路径越界: %q -> %q", hdr.Name, hdr.Linkname)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("runtimebin: 创建目录: %w", err)
			}
			_ = os.Remove(target)
			if err := os.Link(srcLink, target); err != nil {
				return fmt.Errorf("runtimebin: 创建硬链接: %w", err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fmt.Errorf("runtimebin: 创建目录: %w", err)
			}
			// target 本身若被前序条目建成指向目录外的软链，绝不跟随它写外部文件。
			if fi, lerr := os.Lstat(target); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				_ = os.Remove(target)
			}
			mode := os.FileMode(0o644)
			if hdr.Mode&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return fmt.Errorf("runtimebin: 写入文件: %w", err)
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return fmt.Errorf("runtimebin: 解包文件: %w", err)
			}
			if err := out.Close(); err != nil {
				return fmt.Errorf("runtimebin: 关闭文件: %w", err)
			}
		}
	}
}

/* ---------------------------------------------------------------- 杂项 */

func (m *Manager) setPhase(job *installJob, phase, note string) {
	if job == nil {
		return
	}
	m.mu.Lock()
	job.phase = phase
	if note != "" {
		job.note = note
	}
	m.mu.Unlock()
}

func truncate(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}

// runtimeID 给错误信息用。
func runtimeID() string { return platformID() }

// 平台相关的进程属性（Linux：独立进程组，取消时整组杀）。
func commandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	// 调用方都对返回的 cmd 调了 setPgid：取消时杀整个进程组，避免孙进程继续写目录。
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func setPgid(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// setEnv 在环境切片里覆盖一个 KEY=VALUE（没有就追加）。
//
// 存在的原因：uv 的 `python install` 需要 `UV_PYTHON_DOWNLOADS=manual`（它本身
// 就是下载动作），而 `venv` / `pip install` 必须是 `never`（不许它绕过我们钉的
// 版本去网上再拉一个）。同一个进程里两套值，只能按阶段覆盖。
func setEnv(env []string, kv string) []string {
	key := kv
	if i := strings.IndexByte(kv, '='); i >= 0 {
		key = kv[:i]
	}
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") {
			continue
		}
		out = append(out, e)
	}
	return append(out, kv)
}

// pypiSimpleURL 拼出某个包在 PyPI 镜像上的 simple 索引地址。
func pypiSimpleURL(pkg string) string {
	return strings.TrimRight(pypiIndex, "/") + "/" + pkg + "/"
}

// resolveRelative 把索引里的相对地址补成绝对 URL。
//
// 阿里云给的形如 `../../packages/98/42/.../uv-0.13.13-...whl`：这是相对**索引页**
// 的路径，直接拼 host 会 404（实测）。所以必须按 URL 语义解析，而不是字符串拼接。
func resolveRelative(index, href string) (string, error) {
	base, err := url.Parse(index)
	if err != nil {
		return "", fmt.Errorf("runtimebin: 解析索引地址: %w", err)
	}
	ref, err := url.Parse(href)
	if err != nil {
		return "", fmt.Errorf("runtimebin: 解析下载地址: %w", err)
	}
	return base.ResolveReference(ref).String(), nil
}

// zipOpen 是 archive/zip 的薄包装（单独列出来是为了让测试能替换成内存 zip）。
func zipOpen(path string) (*zip.ReadCloser, error) { return zip.OpenReader(path) }

// ensureTarParentSafe 校验 dst 到 target 的各级父目录不存在「指到 dst 外」的符号链接。
func ensureTarParentSafe(dst, target string) error {
	rel, err := filepath.Rel(dst, filepath.Dir(target))
	if err != nil || rel == "." {
		return nil
	}
	cur := dst
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("runtimebin: 归档目录路径穿过符号链接: %s", cur)
		}
	}
	return nil
}
