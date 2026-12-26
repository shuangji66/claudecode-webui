package runtimebin

// 在线更新：检查 Node.js / Python 的新版本（限定 26.x / 3.14.x），安装并切换，
// 成功后自动删掉旧运行时目录。
//
// 版本线由 NodeSeries / PythonSeries 限定，镜像索引/摘要表决定可更新到的版本
// （Node 用 SHASUMS256.txt，python-build-standalone 用 SHA256SUMS）。
// 浏览器 / Office / 字体 / bubblewrap 各自在对应包里实现在线检查与更新。
//
// 状态落在 <root>/state.json：当前生效版本（更新后不再是编译期常量）与最近一次
// 检查结果。两者都用原子写盘；读不到时退回默认常量，并从磁盘上的目录恢复生效版本。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
)

// ErrNoUpdate 表示没有可更新到的新版本（还没检查过，或当前已是最新）。
var ErrNoUpdate = errors.New("runtimebin: 没有可更新的版本")

type runtimeState struct {
	NodeVersion   string `json:"node_version,omitempty"`
	PythonVersion string `json:"python_version,omitempty"`
	NodeLatest    string `json:"node_latest,omitempty"`
	PythonLatest  string `json:"python_latest,omitempty"`
}

// ------------------------------------------------------------------ 版本比较

// validVersion 判断 v 是否是 series 下的三段数字版本（如 26.15.1 / 3.14.10）。
func validVersion(v, series string) bool {
	parts := strings.Split(v, ".")
	want := strings.Split(series, ".")
	// 版本固定三段（major.minor.patch），且前几段必须等于 series（26 / 3.14）。
	if len(parts) != 3 || len(parts) <= len(want) {
		return false
	}
	for i, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
		if i < len(want) && p != want[i] {
			return false
		}
	}
	return true
}

// compareVersion 按数值段比较版本（a 新返回 1，相同返回 0，a 旧返回 -1）。
// 非法版本按 0 段补齐，只用于比较合法版本时的安全兜底。
func compareVersion(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	atoi := func(s string) int {
		n := 0
		for _, r := range s {
			if r < '0' || r > '9' {
				return 0
			}
			n = n*10 + int(r-'0')
		}
		return n
	}
	for i := 0; i < n; i++ {
		var x, y int
		if i < len(pa) {
			x = atoi(pa[i])
		}
		if i < len(pb) {
			y = atoi(pb[i])
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

// ------------------------------------------------------------------ 状态存取

func (m *Manager) loadState() {
	var st runtimeState
	if b, err := os.ReadFile(m.statePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.NodeVersion != "" && !validVersion(st.NodeVersion, NodeSeries) {
		st.NodeVersion = ""
	}
	if st.PythonVersion != "" && !validVersion(st.PythonVersion, PythonSeries) {
		st.PythonVersion = ""
	}
	if st.NodeLatest != "" && !validVersion(st.NodeLatest, NodeSeries) {
		st.NodeLatest = ""
	}
	if st.PythonLatest != "" && !validVersion(st.PythonLatest, PythonSeries) {
		st.PythonLatest = ""
	}
	m.stateMu.Lock()
	m.st = st
	m.stateMu.Unlock()
	m.reconcileActiveVersion(TargetNode)
	m.reconcileActiveVersion(TargetPython)
}

// reconcileActiveVersion 让「记录的生效版本」和磁盘目录对得上：状态文件丢失 / 目录
// 被手删 / 旧版本遗留时，优先默认版本，再退到磁盘上同线的最高已装版本；都没有就
// 回默认版本（下次安装装默认）。
func (m *Manager) reconcileActiveVersion(target string) {
	var cur, series, defaultVer string
	switch target {
	case TargetNode:
		cur = m.nodeVersion()
		series, defaultVer = NodeSeries, NodeVersion
	case TargetPython:
		cur = m.pythonVersion()
		series, defaultVer = PythonSeries, PythonVersion
	default:
		return
	}
	// nodeVersion() 已经回默认；判断「当前实际是不是默认且磁盘上有没有它」。
	if m.versionInstalled(target, cur) && cur != "" {
		return
	}
	next := ""
	if !m.versionInstalled(target, defaultVer) {
		if vs := m.installedVersions(target, series); len(vs) > 0 {
			next = vs[0]
		}
	}
	var old string
	m.stateMu.RLock()
	if target == TargetNode {
		old = m.st.NodeVersion
	} else {
		old = m.st.PythonVersion
	}
	m.stateMu.RUnlock()
	if old == next {
		return
	}
	m.stateMu.Lock()
	if target == TargetNode {
		m.st.NodeVersion = next
	} else {
		m.st.PythonVersion = next
	}
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) installedVersions(target, series string) []string {
	var out []string
	switch target {
	case TargetNode:
		entries, err := os.ReadDir(filepath.Join(m.root, "node"))
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() || !validVersion(e.Name(), series) {
				continue
			}
			if isRegularFile(filepath.Join(m.nodeRuntimeDirFor(e.Name()), "bin", "node")) &&
				isRegularFile(filepath.Join(m.nodeRuntimeDirFor(e.Name()), "bin", "npm")) {
				out = append(out, e.Name())
			}
		}
	case TargetPython:
		entries, err := os.ReadDir(m.pythonInstallDir())
		if err != nil {
			return nil
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "cpython-") {
				continue
			}
			v := pythonVersionFromDir(e.Name())
			if !validVersion(v, series) {
				continue
			}
			if isRegularFile(filepath.Join(m.pythonRuntimeDirFor(v), "bin", "python3")) {
				out = append(out, v)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return compareVersion(out[i], out[j]) > 0 })
	return out
}

// pythonVersionFromDir 从 `cpython-3.14.11-linux-x86_64-gnu` 里取版本段。
func pythonVersionFromDir(name string) string {
	if !strings.HasPrefix(name, "cpython-") {
		return ""
	}
	rest := strings.TrimPrefix(name, "cpython-")
	if i := strings.IndexByte(rest, '-'); i >= 0 {
		return rest[:i]
	}
	return ""
}

func (m *Manager) versionInstalled(target, version string) bool {
	if version == "" {
		return false
	}
	switch target {
	case TargetNode:
		return isRegularFile(filepath.Join(m.nodeRuntimeDirFor(version), "bin", "node")) &&
			isRegularFile(filepath.Join(m.nodeRuntimeDirFor(version), "bin", "npm"))
	case TargetPython:
		return isRegularFile(filepath.Join(m.pythonRuntimeDirFor(version), "bin", "python3"))
	}
	return false
}

func (m *Manager) nodeVersion() string {
	m.stateMu.RLock()
	v := m.st.NodeVersion
	m.stateMu.RUnlock()
	if v == "" {
		return NodeVersion
	}
	return v
}

func (m *Manager) pythonVersion() string {
	m.stateMu.RLock()
	v := m.st.PythonVersion
	m.stateMu.RUnlock()
	if v == "" {
		return PythonVersion
	}
	return v
}

func (m *Manager) updateState() (nodeLatest, pyLatest, nodeErr, pyErr string) {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.st.NodeLatest, m.st.PythonLatest, m.nodeCheckErr, m.pythonCheckErr
}

func (m *Manager) setActiveVersion(target, version string) {
	m.stateMu.Lock()
	if target == TargetNode {
		m.st.NodeVersion = version
	} else if target == TargetPython {
		m.st.PythonVersion = version
	}
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) clearRuntimeState(target string) {
	m.stateMu.Lock()
	switch target {
	case TargetNode:
		m.st.NodeVersion = ""
		m.st.NodeLatest = ""
		m.nodeCheckErr = ""
	case TargetPython:
		m.st.PythonVersion = ""
		m.st.PythonLatest = ""
		m.pythonCheckErr = ""
	}
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) persistState() {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.stateMu.RLock()
	st := m.st
	m.stateMu.RUnlock()
	// 状态文件丢了可从磁盘目录与重新检查恢复；写失败只影响持久化，不影响本次生效。
	_ = atomicfile.WriteJSON(m.statePath, st, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o755})
}

// ------------------------------------------------------------------ 检查更新

// CheckUpdates 并发检查 Node.js(26.x) 与 Python(3.14.x) 的最新版本。
// 每个运行时的失败各自记在 CheckError 里，不影响另一个；结果写回并持久化。
func (m *Manager) CheckUpdates(ctx context.Context) {
	m.CheckTargetUpdates(ctx, true, true)
}

// CheckTargetUpdates 只检查指定的那条通道（node / python）；没选中的通道不请求网络、不改状态。
func (m *Manager) CheckTargetUpdates(ctx context.Context, node, python bool) {
	var wg sync.WaitGroup
	var nodeLatest, pyLatest string
	var nodeErr, pyErr error
	if node {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nodeLatest, nodeErr = m.checkNodeLatest(ctx)
		}()
	}
	if python {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pyLatest, pyErr = m.checkPythonLatest(ctx)
		}()
	}
	wg.Wait()

	m.stateMu.Lock()
	if node {
		if nodeErr != nil {
			m.nodeCheckErr = nodeErr.Error()
		} else {
			m.nodeCheckErr = ""
			m.st.NodeLatest = nodeLatest
		}
	}
	if python {
		if pyErr != nil {
			m.pythonCheckErr = pyErr.Error()
		} else {
			m.pythonCheckErr = ""
			m.st.PythonLatest = pyLatest
		}
	}
	m.stateMu.Unlock()
	m.persistState()
}

// StartUpdate 按最近一次检查到的版本启动更新（后台任务）；成功后会自动删掉旧运行时。
func (m *Manager) StartUpdate(target string) error {
	var active, latest, series string
	m.stateMu.RLock()
	switch target {
	case TargetNode:
		active, latest, series = m.nodeVersion(), m.st.NodeLatest, NodeSeries
	case TargetPython:
		active, latest, series = m.pythonVersion(), m.st.PythonLatest, PythonSeries
	default:
		m.stateMu.RUnlock()
		return ErrBadTarget
	}
	m.stateMu.RUnlock()
	if latest == "" || !validVersion(latest, series) || compareVersion(latest, active) <= 0 {
		return ErrNoUpdate
	}
	return m.startInstall(target, latest, true)
}

func (m *Manager) checkNodeLatest(ctx context.Context) (string, error) {
	b, err := m.getBytes(ctx, nodeBase+"/index.json", 8<<20)
	if err != nil {
		return "", fmt.Errorf("读取 Node.js 版本目录: %w", err)
	}
	var entries []struct {
		Version string   `json:"version"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal(b, &entries); err != nil {
		return "", fmt.Errorf("解析 Node.js 版本目录: %w", err)
	}
	arch, err := nodeArch()
	if err != nil {
		return "", err
	}
	linuxFile := "linux-" + arch
	best := ""
	for _, e := range entries {
		v := strings.TrimPrefix(e.Version, "v")
		if !validVersion(v, NodeSeries) {
			continue
		}
		if len(e.Files) > 0 {
			has := false
			for _, f := range e.Files {
				if f == linuxFile {
					has = true
					break
				}
			}
			if !has {
				continue
			}
		}
		if best == "" || compareVersion(v, best) > 0 {
			best = v
		}
	}
	if best == "" {
		return "", fmt.Errorf("镜像上没有 Node.js %s.x 的可用版本", NodeSeries)
	}
	return best, nil
}

func (m *Manager) checkPythonLatest(ctx context.Context) (string, error) {
	art, err := m.findPythonArtifact(ctx, "", false)
	if err != nil {
		return "", err
	}
	return art.Version, nil
}

// ------------------------------------------------------------------ 下载与校验

func (m *Manager) getBytes(ctx context.Context, u string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s 返回 HTTP %d", u, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("响应超过上限（%d MB）: %s", max>>20, u)
	}
	return b, nil
}

// parseChecksumFile 从 `hash  filename` 行里取目标文件的 sha256。
func parseChecksumFile(text, filename string) (string, error) {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[len(fields)-1], "*")
		if name != filename {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			return "", fmt.Errorf("%w：%s 的摘要长度不对（%q）", ErrChecksum, filename, sum)
		}
		for _, r := range sum {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
				return "", fmt.Errorf("%w：%s 的摘要不是十六进制（%q）", ErrChecksum, filename, sum)
			}
		}
		return sum, nil
	}
	return "", fmt.Errorf("%w：摘要文件里没有 %s", ErrChecksum, filename)
}

// nodeChecksum 取指定 Node 版本归档的 sha256：钉死的默认版本用内置表，其它版本
// 从同目录的 SHASUMS256.txt 读（与归档同一镜像）。
func (m *Manager) nodeChecksum(ctx context.Context, version, filename string) (string, error) {
	if version == NodeVersion {
		if sum := nodeSHA256[platformID()]; sum != "" {
			return sum, nil
		}
	}
	u := nodeBase + "/v" + version + "/SHASUMS256.txt"
	b, err := m.getBytes(ctx, u, 2<<20)
	if err != nil {
		return "", fmt.Errorf("读取 Node.js %s 摘要: %w", version, err)
	}
	return parseChecksumFile(string(b), filename)
}

// pythonArtifactFromName 从 `cpython-3.14.11+20261215-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz`
// 里取版本与发布批次；只认指定版本线、指定架构的非 freethreaded 构建。
// 用 stripped 版与 uv 安装出来的大小一致（非 stripped 解出来大 ~115MB，纯属调试符号）。
func pythonArtifactFromName(name, arch, series string) (version, release string, ok bool) {
	if !strings.HasPrefix(name, "cpython-") {
		return "", "", false
	}
	suffix := fmt.Sprintf("-%s-unknown-linux-gnu-install_only_stripped.tar.gz", arch)
	if !strings.HasSuffix(name, suffix) {
		return "", "", false
	}
	tail := strings.TrimSuffix(strings.TrimPrefix(name, "cpython-"), suffix)
	parts := strings.SplitN(tail, "+", 2)
	if len(parts) != 2 || !validVersion(parts[0], series) {
		return "", "", false
	}
	return parts[0], parts[1], true
}

type pythonArtifact struct {
	Version  string
	Release  string
	Filename string
	URL      string
	SHA256   string
}

// findPythonArtifact 在 python-build-standalone 镜像里找匹配的站内构建：
//   - wantVersion 非空：精确找该版本（重新安装 / 已知版本升级）；
//   - 为空：找 3.14.x 里版本号最高的一个（检查更新）。
//
// 镜像的最新发布目录通常只有当前补丁版本，老的补丁版本还在更早的日期目录里，
// 所以按日期倒序找到出现目标版本的那一期为止。
func (m *Manager) findPythonArtifact(ctx context.Context, wantVersion string, withSum bool) (pythonArtifact, error) {
	arch, err := uvArch()
	if err != nil {
		return pythonArtifact{}, err
	}
	b, err := m.getBytes(ctx, pyBuildBase+"/", 4<<20)
	if err != nil {
		return pythonArtifact{}, fmt.Errorf("读取 Python 构建目录: %w", err)
	}
	var dirs []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if err := json.Unmarshal(b, &dirs); err != nil {
		return pythonArtifact{}, fmt.Errorf("解析 Python 构建目录: %w", err)
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name > dirs[j].Name })
	const maxDirs = 40
	for i, d := range dirs {
		if i >= maxDirs {
			break
		}
		dirURL := d.URL
		if dirURL == "" {
			dirURL = pyBuildBase + "/" + d.Name
		}
		if !strings.HasSuffix(dirURL, "/") {
			dirURL += "/"
		}
		filesJSON, err := m.getBytes(ctx, dirURL, 8<<20)
		if err != nil {
			continue
		}
		var files []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		}
		if err := json.Unmarshal(filesJSON, &files); err != nil {
			continue
		}
		var best pythonArtifact
		for _, f := range files {
			version, release, ok := pythonArtifactFromName(f.Name, arch, PythonSeries)
			if !ok || (wantVersion != "" && version != wantVersion) {
				continue
			}
			if best.Version == "" || compareVersion(version, best.Version) > 0 {
				best = pythonArtifact{Version: version, Release: release, Filename: f.Name, URL: f.URL}
			}
		}
		if best.Version == "" {
			continue
		}
		if !withSum {
			return best, nil
		}
		sumText, err := m.getBytes(ctx, dirURL+"SHA256SUMS", 4<<20)
		if err != nil {
			return pythonArtifact{}, fmt.Errorf("读取 Python %s 摘要: %w", best.Version, err)
		}
		sum, err := parseChecksumFile(string(sumText), best.Filename)
		if err != nil {
			return pythonArtifact{}, err
		}
		best.SHA256 = sum
		return best, nil
	}
	if wantVersion != "" {
		return pythonArtifact{}, fmt.Errorf("镜像上没有 Python %s 的可用构建", wantVersion)
	}
	return pythonArtifact{}, fmt.Errorf("镜像上没有 Python %s.x 的可用构建", PythonSeries)
}

// ------------------------------------------------------------------ 清理

// pruneNodeVersions 删掉除 keep 之外的 node 版本目录（更新成功后的自动清理）。
func (m *Manager) pruneNodeVersions(keep string) {
	base := filepath.Join(m.root, "node")
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == keep || strings.HasPrefix(name, ".") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, name))
	}
}

// prunePythonVersions 删掉除当前版本解释器之外的 cpython-* 目录；uv / venv 等不动。
func (m *Manager) prunePythonVersions(keep string) {
	base := m.pythonInstallDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	keepDir := filepath.Base(m.pythonRuntimeDirFor(keep))
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, "cpython-") || name == keepDir {
			continue
		}
		// 仅删版本目录（cpython-<版本>-linux-...-gnu），不碰 symlink（e.IsDir 对符号链接通常为 false）。
		_ = os.RemoveAll(filepath.Join(base, name))
	}
}

// updatePythonMinorLink 维护 uv 风格的次版本符号链接
// （cpython-3.14-linux-x86_64-gnu -> cpython-3.14.11-linux-x86_64-gnu）。
func (m *Manager) updatePythonMinorLink(version string) {
	link := filepath.Join(m.pythonInstallDir(),
		fmt.Sprintf("cpython-%s-linux-%s-gnu", majorMinor(version), uvArchOrEmpty()))
	target := m.pythonRuntimeDirFor(version)
	_ = os.Remove(link)
	_ = os.Symlink(target, link)
}

// retargetVenv 在 Python 更新后把现有 venv 从旧解释器改绑到新解释器。
//
// venv 里的 pyvenv.cfg 与 bin/python 符号链接都写着上一版解释器的绝对路径；
// 旧目录被自动删除后它们会变成死链。3.14.x 内部补丁升级 ABI 一致，第三方库
// （纯 Python + cp314 扩展）不用重装，改绑后跑一次 import 探测确认可用；
// 探测失败就把 .ready 摘掉，让界面如实显示「Python 库未安装」，可一键重装。
func (m *Manager) retargetVenv(ctx context.Context, version string) {
	if _, err := os.Stat(m.VenvDir()); err != nil {
		return
	}
	if !m.VenvInstalled() {
		// 没有就绪标记的半成品 venv 本来就没法用；旧解释器要删了，直接丢掉。
		_ = os.RemoveAll(m.VenvDir())
		return
	}
	newDir := m.pythonRuntimeDirFor(version)
	exe := filepath.Join(newDir, "bin", "python"+majorMinor(version))
	if !isRegularFile(exe) {
		exe = filepath.Join(newDir, "bin", "python3")
	}
	if !isRegularFile(exe) {
		_ = os.Remove(filepath.Join(m.VenvDir(), ".ready"))
		return
	}
	link := filepath.Join(m.VenvDir(), "bin", "python")
	_ = os.Remove(link)
	if err := os.Symlink(exe, link); err != nil {
		_ = os.Remove(filepath.Join(m.VenvDir(), ".ready"))
		return
	}
	cfgPath := filepath.Join(m.VenvDir(), "pyvenv.cfg")
	if raw, err := os.ReadFile(cfgPath); err == nil {
		lines := strings.Split(string(raw), "\n")
		sawHome, sawVer := false, false
		for i, line := range lines {
			if strings.HasPrefix(line, "home = ") {
				lines[i] = "home = " + filepath.Join(newDir, "bin")
				sawHome = true
			} else if strings.HasPrefix(line, "version_info = ") {
				lines[i] = "version_info = " + version
				sawVer = true
			}
		}
		if !sawHome {
			lines = append([]string{"home = " + filepath.Join(newDir, "bin")}, lines...)
		}
		if !sawVer {
			lines = append(lines, "version_info = "+version)
		}
		_ = os.WriteFile(cfgPath, []byte(strings.Join(lines, "\n")), 0o644)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := m.runCapture(cctx, m.env(), m.VenvPython(), "-c", "import docx, openpyxl, pptx; print('ok')")
	if err != nil || !strings.Contains(out, "ok") {
		_ = os.Remove(filepath.Join(m.VenvDir(), ".ready"))
		return
	}
	_ = os.WriteFile(filepath.Join(m.VenvDir(), ".ready"), []byte(version+"\n"), 0o644)
}
