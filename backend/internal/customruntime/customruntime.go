// Package customruntime 管理「模型下载备货、ccweb 落位注册」的自定义命令行运行时。
//
// ## 为什么下载不在这里做
//
// 下载、解压、npm postinstall 都交给模型自己的 Bash 去干：那条路本来就在 claude
// 的命令沙箱与权限审批里，没必要把几百 MB 下载和无沙箱的包脚本搬进主进程。
// 本包只负责主进程这边的四件事：
//  1. 把模型备好的 staging 目录复制进 <RuntimeDir>/custom/<name>/<version>/；
//  2. 修正 venv / 脚本里写死 staging 绝对路径的 shebang（不修正的话目录一搬就坏）；
//  3. 原子切换 <RuntimeDir>/custom/bin/<cmd> 软链并原子写 manifest.json；
//  4. 清理同名旧版本目录与「删除」。
//
// ## 两条安全底线
//
//   - **只暴露声明过的 bins**：绝不把整个 payload 目录塞进 PATH，否则第三方包里的
//     `python` / `node` 会顶掉托管运行时。PATH 里也只挂 `custom/bin` 一个目录，
//     且排在托管 node/python 之后。
//   - **绝不递归删除模型传来的 staging 目录**：复制落位成功后 staging 原样保留
//     （在 /tmp 下的由系统或模型自行清理），防止模型误传工作区目录时被一把删光。
package customruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/atomicfile"
)

var (
	// ErrBadRequest 表示参数不合法（名字/版本/描述/路径/bins 不合规）。
	ErrBadRequest = errors.New("customruntime: 参数不合法")
	// ErrAlreadyInstalled 表示同名同版本已存在且未指定 force。
	ErrAlreadyInstalled = errors.New("customruntime: 该版本已安装")
	// ErrNotFound 表示要删除的运行时不存在。
	ErrNotFound = errors.New("customruntime: 运行时未注册")
)

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	binRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// 保留的 bin 名：会把托管运行时、uv、沙箱或本应用底座顶掉的命令名不许模型抢注。
var reservedBins = map[string]bool{
	"node": true, "npm": true, "npx": true,
	"python": true, "python3": true, "python3-config": true,
	"pip": true, "pip3": true, "uv": true,
	"bwrap": true, "bubblewrap": true,
	"ccweb": true, "claude": true,
	// 宿主基础命令：custom/bin 排在系统 PATH 前面（位于托管 node/python 之后），
	// 如果允许注册 git/sh/sed/curl 这类名字，会顶掉主进程 exec.LookPath("git") 与后续会话的
	// 基础 shell 命令（持久命令劫持）。模型可以用非冲突名注册或用绝对路径。
	"sh": true, "bash": true, "dash": true, "zsh": true, "fish": true, "ash": true, "ksh": true, "csh": true, "tcsh": true,
	"env": true, "git": true, "curl": true, "wget": true, "tar": true, "gzip": true, "gunzip": true,
	"bzip2": true, "bunzip2": true, "xz": true, "unxz": true, "zstd": true, "unzstd": true, "unzip": true, "zip": true,
	"cat": true, "ls": true, "cp": true, "mv": true, "rm": true, "rmdir": true, "mkdir": true,
	"chmod": true, "chown": true, "chgrp": true, "ln": true, "readlink": true, "realpath": true,
	"basename": true, "dirname": true, "pwd": true, "echo": true, "printf": true, "test": true,
	"sed": true, "awk": true, "gawk": true, "mawk": true, "grep": true, "egrep": true, "fgrep": true, "rg": true,
	"find": true, "xargs": true, "tee": true, "head": true, "tail": true, "cut": true, "tr": true,
	"sort": true, "uniq": true, "wc": true, "which": true, "id": true, "whoami": true, "uname": true,
	"hostname": true, "date": true, "sleep": true, "kill": true, "pkill": true, "ps": true, "top": true,
	"df": true, "du": true, "mount": true, "umount": true, "touch": true, "stat": true, "file": true,
	"diff": true, "patch": true, "make": true, "gcc": true, "cc": true, "clang": true, "ld": true,
	"ssh": true, "scp": true, "sftp": true, "rsync": true, "sudo": true, "su": true,
	"ip": true, "ss": true, "ping": true, "openssl": true, "jq": true, "nohup": true, "timeout": true,
}

// 合法的 source_type。
const (
	SourceURL   = "url"
	SourceNPM   = "npm"
	SourcePyPI  = "pypi"
	SourceOther = "other"
)

// MaxBins 一次注册最多暴露的命令数。
const MaxBins = 64

// BinLink 是注册时要暴露的一个命令：Name 是暴露出的命令名，Path 是相对 payload 根的路径。
type BinLink struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Entry 是 manifest.json 里持久化的一条记录。
type Entry struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	SourceType  string    `json:"source_type"`
	SourceRef   string    `json:"source_ref,omitempty"`
	Bins        []BinLink `json:"bins"`
	InstalledAt time.Time `json:"installed_at"`
}

// View 是给界面与 MCP 返回的状态快照。
type View struct {
	Entry
	// Installed 表示 payload 目录与所有 bin 目标文件都在磁盘上就位。
	Installed bool `json:"installed"`
	// Missing 列出缺失的 bin 名（有人手工删了文件时界面给警告）。
	Missing []string `json:"missing,omitempty"`
	// Commands 是对外稳定可用的命令绝对路径（custom/bin/<name>，切版本不断链）。
	Commands  []string `json:"commands"`
	SizeBytes int64    `json:"size_bytes"`
}

type manifestFile struct {
	Entries []Entry `json:"entries"`
}

// RegisterRequest 是一次注册的入参（HTTP / 内部 RPC / MCP 共用）。
type RegisterRequest struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Description string    `json:"description"`
	SourceType  string    `json:"source_type"`
	SourceRef   string    `json:"source_ref"`
	StagingDir  string    `json:"staging_dir"`
	Bins        []BinLink `json:"bins"`
	Force       bool      `json:"force"`
}

// Manager 管理自定义运行时根目录（<RuntimeDir>/custom）。并发安全。
type Manager struct {
	root     string
	binDir   string
	manifest string

	mu sync.Mutex
}

// Open 打开（必要时创建）自定义运行时根目录。
func Open(root string) (*Manager, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, fmt.Errorf("customruntime: 根目录为空")
	}
	m := &Manager{
		root:     root,
		binDir:   filepath.Join(root, "bin"),
		manifest: filepath.Join(root, "manifest.json"),
	}
	if err := os.MkdirAll(m.binDir, 0o755); err != nil {
		return nil, fmt.Errorf("customruntime: 创建 bin 目录: %w", err)
	}
	return m, nil
}

// Root 返回自定义运行时根目录。
func (m *Manager) Root() string { return m.root }

// BinDir 返回对外暴露的 bin 目录（要追加到 claude 会话 PATH 末尾的那个目录）。
func (m *Manager) BinDir() string { return m.binDir }

// List 返回当前已注册的全部自定义运行时（含文件被外部删掉的异常项）。
func (m *Manager) List() []View {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries := m.readManifest()
	views := make([]View, 0, len(entries))
	for _, e := range entries {
		views = append(views, m.viewOf(e))
	}
	return views
}

// Register 把 staging 目录落位成 <root>/<name>/<version>/ 并原子切换 bin 软链。
//
// staging 目录本身**不会被删除**（见包注释的安全底线）。
func (m *Manager) Register(req RegisterRequest) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	clean, err := normalizeRequest(req)
	if err != nil {
		return View{}, err
	}

	realStage, err := m.checkStaging(clean.StagingDir)
	if err != nil {
		return View{}, err
	}
	if err := m.checkBins(realStage, clean.Name, clean.Bins); err != nil {
		return View{}, err
	}

	entries := m.readManifest()
	var prev *Entry
	var kept []Entry
	for _, e := range entries {
		if e.Name == clean.Name {
			cp := e
			prev = &cp
			continue
		}
		kept = append(kept, e)
	}
	if prev != nil && prev.Version == clean.Version && !clean.Force {
		return View{}, fmt.Errorf("%w: %s@%s（如需覆盖请传 force=true）", ErrAlreadyInstalled, clean.Name, clean.Version)
	}
	// 不同自定义运行时不允许暴露同名命令（否则软链谁赢不确定）。
	for _, other := range kept {
		for _, ob := range other.Bins {
			for _, nb := range clean.Bins {
				if ob.Name == nb.Name {
					return View{}, fmt.Errorf("%w: 命令 %q 已被自定义运行时 %s 占用", ErrBadRequest, nb.Name, other.Name)
				}
			}
		}
	}

	versionDir := filepath.Join(m.root, clean.Name, clean.Version)
	parentDir := filepath.Join(m.root, clean.Name)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return View{}, fmt.Errorf("customruntime: 创建版本父目录: %w", err)
	}
	stageDst, err := os.MkdirTemp(parentDir, ".staging-*")
	if err != nil {
		return View{}, fmt.Errorf("customruntime: 建临时落位目录: %w", err)
	}
	// 失败时清掉临时目录，绝不留半截目录污染后续安装。
	defer func() { _ = os.RemoveAll(stageDst) }()

	if err := copyTree(realStage, stageDst); err != nil {
		return View{}, fmt.Errorf("customruntime: 复制 staging 失败: %w", err)
	}
	if err := rewriteShebangs(stageDst, realStage, versionDir); err != nil {
		return View{}, fmt.Errorf("customruntime: 修正脚本解释器路径失败: %w", err)
	}
	// 确保声明的入口都可执行（模型 chmod 漏了时由这里兜底）。
	for _, b := range clean.Bins {
		p := filepath.Join(stageDst, filepath.FromSlash(b.Path))
		if info, statErr := os.Stat(p); statErr == nil && info.Mode().IsRegular() {
			_ = os.Chmod(p, info.Mode().Perm()|0o111)
		}
	}

	// 同版本 force 重装时先挪走旧目录，失败还能挪回来，绝不让可用版本凭空消失。
	backupDir := ""
	if _, statErr := os.Stat(versionDir); statErr == nil {
		backupDir = filepath.Join(parentDir, fmt.Sprintf(".backup-%d", time.Now().UnixNano()))
		if err := os.Rename(versionDir, backupDir); err != nil {
			return View{}, fmt.Errorf("customruntime: 暂存旧版本失败: %w", err)
		}
	}
	rollback := func() {
		if backupDir != "" {
			_ = os.RemoveAll(versionDir)
			_ = os.Rename(backupDir, versionDir)
		}
	}
	if err := os.Rename(stageDst, versionDir); err != nil {
		rollback()
		return View{}, fmt.Errorf("customruntime: 落位版本目录失败: %w", err)
	}

	entry := Entry{
		Name:        clean.Name,
		Version:     clean.Version,
		Description: clean.Description,
		SourceType:  clean.SourceType,
		SourceRef:   clean.SourceRef,
		Bins:        clean.Bins,
		InstalledAt: time.Now().UTC(),
	}
	// 列表里同名条目排在原来的位置（或末尾）。
	kept = append(kept, entry)
	sort.Slice(kept, func(i, j int) bool { return kept[i].Name < kept[j].Name })

	if err := m.commitLocked(kept); err != nil {
		_ = os.RemoveAll(versionDir)
		rollback()
		// 回滚软链到旧的 manifest 快照（commitLocked 内部已尽量原子，这里再兜一次）。
		_ = m.writeLinks(entries)
		return View{}, fmt.Errorf("customruntime: 写入清单或软链失败: %w", err)
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	// 软链已指向新版本，此时再清同名其它旧版本目录。
	m.pruneOtherVersions(clean.Name, clean.Version)
	return m.viewOf(entry), nil
}

// Remove 删除一个自定义运行时及其全部版本目录、软链和清单项。
func (m *Manager) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	name = strings.TrimSpace(name)
	if !nameRe.MatchString(name) {
		return fmt.Errorf("%w: name", ErrBadRequest)
	}
	entries := m.readManifest()
	var kept []Entry
	found := false
	for _, e := range entries {
		if e.Name == name {
			found = true
			continue
		}
		kept = append(kept, e)
	}
	if !found {
		return ErrNotFound
	}
	// 先更新软链（解除引用），再删目录。
	if err := m.commitLocked(kept); err != nil {
		return fmt.Errorf("customruntime: 更新软链/清单失败: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(m.root, name)); err != nil {
		return fmt.Errorf("customruntime: 删除目录失败: %w", err)
	}
	return nil
}

/* ---------------------------------------------------------------- 内部实现 */

func normalizeRequest(req RegisterRequest) (RegisterRequest, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Version = strings.TrimSpace(req.Version)
	req.Description = strings.TrimSpace(req.Description)
	req.SourceType = strings.TrimSpace(req.SourceType)
	req.SourceRef = strings.TrimSpace(req.SourceRef)
	if !nameRe.MatchString(req.Name) {
		return req, fmt.Errorf("%w: name %q 只能是小写字母/数字开头的 [a-z0-9-]（最长 64）", ErrBadRequest, req.Name)
	}
	if !versionRe.MatchString(req.Version) || strings.Contains(req.Version, "..") || strings.EqualFold(req.Version, "latest") {
		return req, fmt.Errorf("%w: version %q 必须是钉死的精确版本号（如 1.2.3），不能是 latest 或范围", ErrBadRequest, req.Version)
	}
	if req.Description == "" {
		return req, fmt.Errorf("%w: description 必填（一句话说明这个运行时是什么/给谁用）", ErrBadRequest)
	}
	if len([]rune(req.Description)) > 200 {
		return req, fmt.Errorf("%w: description 过长（最多 200 字）", ErrBadRequest)
	}
	switch req.SourceType {
	case SourceURL, SourceNPM, SourcePyPI, SourceOther:
	default:
		return req, fmt.Errorf("%w: source_type 只能是 url / npm / pypi / other", ErrBadRequest)
	}
	if len(req.SourceRef) > 500 {
		return req, fmt.Errorf("%w: source_ref 过长", ErrBadRequest)
	}
	if len(req.Bins) == 0 || len(req.Bins) > MaxBins {
		return req, fmt.Errorf("%w: bins 需要 1~%d 个命令", ErrBadRequest, MaxBins)
	}
	seen := map[string]bool{}
	for i := range req.Bins {
		b := &req.Bins[i]
		b.Name = strings.TrimSpace(b.Name)
		b.Path = strings.TrimSpace(b.Path)
		if !binRe.MatchString(b.Name) || reservedBins[b.Name] {
			return req, fmt.Errorf("%w: 命令名 %q 不合法或是保留命令名（不能抢 node/python/bwrap 等底座命令）", ErrBadRequest, b.Name)
		}
		if seen[b.Name] {
			return req, fmt.Errorf("%w: 命令名 %q 重复", ErrBadRequest, b.Name)
		}
		seen[b.Name] = true
		if b.Path == "" || filepath.IsAbs(b.Path) {
			return req, fmt.Errorf("%w: bins[%d].path 必须是相对 staging_dir 的相对路径", ErrBadRequest, i)
		}
		rel := filepath.ToSlash(filepath.Clean(b.Path))
		if rel == ".." || strings.HasPrefix(rel, "../") {
			return req, fmt.Errorf("%w: bins[%d].path 不能逃出 staging_dir", ErrBadRequest, i)
		}
		b.Path = rel
	}
	return req, nil
}

func (m *Manager) checkStaging(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: staging_dir 必须是绝对路径", ErrBadRequest)
	}
	clean := filepath.Clean(dir)
	if clean == "/" {
		return "", fmt.Errorf("%w: staging_dir 不能是根目录", ErrBadRequest)
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("%w: staging_dir 不存在: %v", ErrBadRequest, err)
	}
	// 双向包含都必须拒绝：只挡「staging 在 m.root 内」不够，若传 m.root 的祖先目录（如 /tmp），
	// 落位临时目录 .staging-* 建在 m.root 内部、物理上也在 staging 里面，copyTree 会把自己
	// 正在写入的文件再次复制，无限自复制并一直占着 m.mu 卡死所有运行时接口。
	// 用 EvalSymlinks 后的真实路径比较，防止经软链绕过。
	realRoot := m.root
	if r, rerr := filepath.EvalSymlinks(m.root); rerr == nil {
		realRoot = r
	}
	sep := string(os.PathSeparator)
	if real == realRoot || strings.HasPrefix(real, realRoot+sep) || strings.HasPrefix(realRoot, real+sep) {
		return "", fmt.Errorf("%w: staging_dir 不能与 ccweb 运行时目录重叠（也不要传它的祖先目录），请放到独立子目录如 /tmp/ccweb-rt-<name>/payload", ErrBadRequest)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: staging_dir 不是目录", ErrBadRequest)
	}
	return real, nil
}

func (m *Manager) checkBins(realStage, selfName string, bins []BinLink) error {
	for _, b := range bins {
		target := filepath.Join(realStage, filepath.FromSlash(b.Path))
		realTarget, err := filepath.EvalSymlinks(target)
		if err != nil {
			return fmt.Errorf("%w: 找不到命令文件 %s: %v", ErrBadRequest, b.Path, err)
		}
		// 防符号链接指到 staging 外面（例如指向 /etc 或宿主敏感文件）。
		if realTarget != realStage && !strings.HasPrefix(realTarget, realStage+string(os.PathSeparator)) {
			return fmt.Errorf("%w: 命令 %s 解析到了 staging_dir 之外（%s）", ErrBadRequest, b.Path, realTarget)
		}
		info, err := os.Stat(realTarget)
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%w: 命令 %s 不是普通文件", ErrBadRequest, b.Path)
		}
	}
	return nil
}

func (m *Manager) viewOf(e Entry) View {
	v := View{Entry: e, Installed: true, Commands: make([]string, 0, len(e.Bins))}
	vDir := filepath.Join(m.root, e.Name, e.Version)
	for _, b := range e.Bins {
		p := filepath.Join(vDir, filepath.FromSlash(b.Path))
		if info, err := os.Stat(p); err != nil || !info.Mode().IsRegular() {
			v.Installed = false
			v.Missing = append(v.Missing, b.Name)
		}
		v.Commands = append(v.Commands, filepath.Join(m.binDir, b.Name))
	}
	if v.Installed {
		v.SizeBytes = dirSize(vDir)
	}
	return v
}

func (m *Manager) readManifest() []Entry {
	raw, err := os.ReadFile(m.manifest)
	if err != nil {
		return nil
	}
	var mf manifestFile
	if json.Unmarshal(raw, &mf) != nil {
		return nil
	}
	out := mf.Entries
	if out == nil {
		out = []Entry{}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *Manager) commitLocked(entries []Entry) error {
	if entries == nil {
		entries = []Entry{}
	}
	if err := m.writeLinks(entries); err != nil {
		return err
	}
	return atomicfile.WriteJSON(m.manifest, manifestFile{Entries: entries}, atomicfile.Options{Perm: 0o644})
}

// writeLinks 在临时目录里按 entries 建好整套软链，再整目录替换 custom/bin。
//
// 整目录替换而不是逐个改软链的好处：切版本时绝对不会出现「A 命令指新版、B 命令还指旧版」
// 的中间态，也不会残留上一版本多出来的软链。被替换目录里的符号链接一律由本包创建，
// 所以替换时只删软链本身，绝不顺着链接删到外部目录。
func (m *Manager) writeLinks(entries []Entry) error {
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return err
	}
	next, err := os.MkdirTemp(m.root, ".bin-next-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(next) }()
	for _, e := range entries {
		vDir := filepath.Join(m.root, e.Name, e.Version)
		for _, b := range e.Bins {
			link := filepath.Join(next, b.Name)
			target := filepath.Join(vDir, filepath.FromSlash(b.Path))
			if err := os.Symlink(target, link); err != nil {
				return err
			}
		}
	}
	old := filepath.Join(m.root, fmt.Sprintf(".bin-old-%d", time.Now().UnixNano()))
	hadOld := false
	if _, err := os.Lstat(m.binDir); err == nil {
		if err := os.Rename(m.binDir, old); err != nil {
			return err
		}
		hadOld = true
	}
	if err := os.Rename(next, m.binDir); err != nil {
		if hadOld {
			_ = os.Rename(old, m.binDir)
		}
		return err
	}
	if hadOld {
		_ = os.RemoveAll(old)
	}
	return nil
}

func (m *Manager) pruneOtherVersions(name, keepVersion string) {
	base := filepath.Join(m.root, name)
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keepVersion || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, e.Name()))
	}
}

func dirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		// 不跟随符号链接算外部文件大小；软链本身几十字节忽略即可。
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if info, statErr := d.Info(); statErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// copyTree 递归复制目录（保留权限与符号链接本身；EXDEV 也不怕，因为根本不用跨设备 rename）。
const (
	maxCopyDepth    = 64
	maxCopyBytesSum = 2 << 30 // 单次复制总量上限 2 GiB，防异常巨型目录撑满磁盘并长期锁死
)

type copyBudget struct {
	files int
	bytes int64
}

func copyTree(src, dst string) error {
	return copyTreeBudget(src, dst, 0, &copyBudget{})
}

func copyTreeBudget(src, dst string, depth int, budget *copyBudget) error {
	if depth > maxCopyDepth {
		return fmt.Errorf("staging 目录嵌套过深（超过 %d 层）", maxCopyDepth)
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, info.Mode().Perm()|0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sp := filepath.Join(src, e.Name())
		dp := filepath.Join(dst, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(sp)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, dp); err != nil {
				return err
			}
		case e.IsDir():
			if err := copyTreeBudget(sp, dp, depth+1, budget); err != nil {
				return err
			}
		default:
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() {
				continue // 跳过 socket / 管道等特殊文件
			}
			budget.bytes += fi.Size()
			if budget.bytes > maxCopyBytesSum {
				return fmt.Errorf("staging 目录体积超过单次上限（2 GiB），请精简后重试")
			}
			if err := copyFile(sp, dp, fi.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm|0o400)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// rewriteShebangs 把文件首行 `#!...` 里指向旧 staging 路径的前缀替换成新落位目录。
//
// Python venv 的 console script（如 bin/ruff）shebang 写死 `#!/staging/bin/python3`，
// 目录搬到 custom 下之后旧路径一旦不存在就报「No such file or directory」。
func rewriteShebangs(dir, oldStage, newStage string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		f, openErr := os.Open(p)
		if openErr != nil {
			return nil // 无读权限的二进制跳过
		}
		head := make([]byte, 512)
		n, _ := f.Read(head)
		_ = f.Close()
		head = head[:n]
		if !bytes.HasPrefix(head, []byte("#!")) {
			return nil
		}
		nl := bytes.IndexByte(head, '\n')
		if nl < 0 {
			nl = len(head)
		}
		line := string(head[2:nl])
		if !strings.Contains(line, oldStage) {
			return nil
		}
		newLine := strings.ReplaceAll(line, oldStage, newStage)
		data, readErr := os.ReadFile(p)
		if readErr != nil || len(data) < nl {
			return nil
		}
		updated := append([]byte("#!"+newLine), data[nl:]...)
		return os.WriteFile(p, updated, info.Mode().Perm()|0o100)
	})
}
