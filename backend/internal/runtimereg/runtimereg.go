// Package runtimereg 把内置托管运行时的分散 Manager 收敛成一张注册表。
//
// ## 为什么做适配层而不合并底层 Manager
//
// 七项各自的安装器都在生产路径上跑了很久（语言运行时走 uv/镜像索引、浏览器走
// playwright + 内核自检、Office 走 npm 装 kit + 预编译引擎、字体抽 TTC、沙箱走 deb）：
// 强行合并成一个包风险大，也没必要。统一发生在这一层：**对运行时页和 MCP
// 只暴露同一种 Item 结构与一组动作**，具体怎么做仍委派回各自的 Manager。
//
// 内置 id：sandbox / node / python / libs / browser / office / fonts / gh / glab / lark-cli / dws / wecom-cli。
// 加新的内置运行时只需往 Default 里追加一个实现 Item 适配器的条目。
package runtimereg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/browserbin"
	"ccweb/backend/internal/clitool"
	"ccweb/backend/internal/officebin"
	"ccweb/backend/internal/runtimebin"
	"ccweb/backend/internal/sandboxbin"
)

// 七个内置运行时 id（前端按 id 渲染标题/描述/删除确认文案与警告）。
const (
	IDSandbox = "sandbox"
	IDNode    = "node"
	IDPython  = "python"
	IDLibs    = "libs"
	IDBrowser = "browser"
	IDOffice  = "office"
	IDFonts   = "fonts"
	IDGh      = "gh"
	IDGlab    = "glab"
	IDLark    = "lark-cli"
	IDDWS     = "dws"
	IDWeCom   = "wecom-cli"
)

var (
	// ErrUnknownID 表示未知或不可操作的内置运行时 id。
	ErrUnknownID = errors.New("runtimereg: 未知的内置运行时 id")
	// ErrUnsupportedAction 表示该运行时没有这项能力（如 libs 没有独立更新线、
	// sandbox 是同步安装没有 cancel）。
	ErrUnsupportedAction = errors.New("runtimereg: 该运行时支持不了此操作")
)

// Job 是统一的安装/更新进度状态（与前端 RuntimeJobStatus 对齐）。
type Job struct {
	Phase   string `json:"phase"`
	Note    string `json:"note"`
	Error   string `json:"error"`
	Running bool   `json:"running"`
	// Progress / Total 用于有字节进度的通道（浏览器下载），0 表示不定长。
	Progress int64 `json:"progress,omitempty"`
	Total    int64 `json:"total,omitempty"`
}

// BuiltinItem 是一个内置托管运行时在统一门面下的快照。
type BuiltinItem struct {
	ID              string   `json:"id"`
	Version         string   `json:"version"`
	Installed       bool     `json:"installed"`
	SizeBytes       int64    `json:"size_bytes"`
	Outdated        string   `json:"outdated,omitempty"` // 生效版没装、只剩旧版本时的版本串
	Latest          string   `json:"latest,omitempty"`
	UpdateAvailable bool     `json:"update_available"`
	CheckError      string   `json:"check_error,omitempty"`
	StaleVersions   []string `json:"stale_versions,omitempty"`
	Job             Job      `json:"job"`
	// 能力位：界面据此决定显示哪些按钮（libs 不支持独立更新、sandbox 不支持取消）。
	CanInstall bool `json:"can_install"`
	CanCancel  bool `json:"can_cancel"`
	CanUpdate  bool `json:"can_update"`
	CanCheck   bool `json:"can_check"`
	CanPrune   bool `json:"can_prune"`
	CanRemove  bool `json:"can_remove"` // 当前有托管文件可删
	// 非状态码能表达的轻量事实标记（前端映射成文案，例如缺 node、平台无引擎包、系统 bwrap）。
	Flags []string `json:"flags,omitempty"`
	// 额外事实文本（如「实测 v26.15.1」），已做好国际化无关的处理（版本号本身无语言）。
	Notes []string `json:"notes,omitempty"`
}

// Deps 是门面需要的底层管理器集合（允许部分为 nil，方便单测只装配一部分）。
type Deps struct {
	Lang    *runtimebin.Manager
	Browser *browserbin.Manager
	Office  *officebin.Manager
	Sandbox *sandboxbin.Manager
	GH      *clitool.Manager
	Glab    *clitool.Manager
	Lark    *clitool.Manager
	DWS     *clitool.Manager
	WeCom   *clitool.Manager
}

// Registry 持有内置运行时适配器（注册顺序即界面展示顺序）。
type Registry struct {
	mu    sync.Mutex
	order []string
	// 内置条目是固定七个 id 的结构体分派；用 map 存起来便于查 id。
	deps Deps
}

// New 创建注册表。
func New(deps Deps) *Registry {
	return &Registry{
		deps:  deps,
		order: []string{IDSandbox, IDNode, IDPython, IDLibs, IDBrowser, IDOffice, IDFonts, IDGh, IDGlab, IDLark, IDDWS, IDWeCom},
	}
}

// Lang 返回底层语言运行时 Manager（给 MCP 判断 node/uv 可用性用）。
func (r *Registry) Lang() *runtimebin.Manager { return r.deps.Lang }

// CliTool 返回 gh / glab / lark-cli / dws 底层管理器（非 cli 工具 id 或 nil 时返回 nil）。
func (r *Registry) CliTool(id string) *clitool.Manager {
	switch id {
	case IDGh:
		return r.deps.GH
	case IDGlab:
		return r.deps.Glab
	case IDLark:
		return r.deps.Lark
	case IDDWS:
		return r.deps.DWS
	case IDWeCom:
		return r.deps.WeCom
	default:
		return nil
	}
}

// validID 校验内置 id。
func (r *Registry) validID(id string) error {
	for _, known := range r.order {
		if id == known {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrUnknownID, id)
}

// Builtin 汇总内置运行时的快照（顺序固定）。
func (r *Registry) Builtin(ctx context.Context) []BuiltinItem {
	out := make([]BuiltinItem, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.item(ctx, id))
	}
	return out
}

func (r *Registry) item(ctx context.Context, id string) BuiltinItem {
	b := BuiltinItem{
		ID:         id,
		CanInstall: true,
		CanCancel:  true,
		CanUpdate:  true,
		CanCheck:   true,
		CanRemove:  false,
	}
	switch id {
	case IDSandbox:
		b.CanCancel = false // 47KB deb 同步装，没有后台任务可取消
		if r.deps.Sandbox != nil {
			st := r.deps.Sandbox.Probe(ctx)
			b.Version = strings.TrimSpace(strings.TrimPrefix(st.Version, "bubblewrap"))
			// 系统 bwrap 也算「沙箱可用」，但非托管时不能删托管文件。
			b.Installed = st.Available
			b.SizeBytes = st.SizeBytes
			b.Latest = st.Latest
			b.UpdateAvailable = st.Available && st.Managed && st.UpdateAvailable
			b.CheckError = st.CheckError
			b.CanUpdate = st.Managed
			b.CanRemove = st.Available && st.Managed
			if st.Available && !st.Managed {
				b.Flags = append(b.Flags, "system")
			}
			if !st.Available && st.Note != "" {
				b.Notes = append(b.Notes, st.Note)
			}
		} else {
			b.Installed = false
		}
	case IDNode:
		if m := r.deps.Lang; m != nil {
			st := m.Status()
			b.Version = st.Node.Version
			b.Installed = st.Node.Installed
			b.SizeBytes = st.Node.SizeBytes
			b.Outdated = st.Node.OutdatedVersion
			b.Latest = st.Node.Latest
			b.UpdateAvailable = st.Node.UpdateAvailable
			b.CheckError = st.Node.CheckError
			b.Job = jobOf(st.Install.Node)
			b.CanRemove = st.Node.Installed
			if st.Node.Version2 != "" && st.Node.Version2 != "v"+st.Node.Version {
				b.Notes = append(b.Notes, "实测 "+st.Node.Version2)
			}
		}
	case IDPython:
		if m := r.deps.Lang; m != nil {
			st := m.Status()
			b.Version = st.Python.PyVersion
			b.Installed = st.Python.Installed
			b.SizeBytes = st.Python.SizeBytes
			b.Outdated = st.Python.OutdatedVersion
			b.Latest = st.Python.Latest
			b.UpdateAvailable = st.Python.UpdateAvailable
			b.CheckError = st.Python.CheckError
			b.Job = jobOf(st.Install.Python)
			b.CanRemove = st.Python.Installed
		}
	case IDLibs:
		b.CanUpdate = false
		b.CanCheck = false
		if m := r.deps.Lang; m != nil {
			st := m.Status()
			b.Version = "Python " + st.Python.PyVersion
			b.Installed = st.Python.VenvInstalled
			b.SizeBytes = st.Python.VenvSizeBytes
			b.Job = jobOf(st.Install.Libs)
			b.CanRemove = st.Python.VenvInstalled
			if !st.Python.Installed {
				b.Flags = append(b.Flags, "need_python")
			}
		}
	case IDBrowser:
		if m := r.deps.Browser; m != nil {
			st := m.Status()
			b.Version = "playwright " + st.Playwright
			b.Installed = st.Installed
			b.SizeBytes = st.SizeBytes
			b.Latest = st.Latest
			b.UpdateAvailable = st.UpdateAvailable
			b.CheckError = st.CheckError
			b.StaleVersions = st.StaleVersions
			b.Job = Job{Phase: st.Phase, Note: st.Note, Error: st.Error, Running: st.Running, Progress: st.Progress, Total: st.Total}
			b.CanRemove = st.Installed
			if st.NodePath == "" {
				b.Flags = append(b.Flags, "need_node")
			}
			if st.UpdateAvailable && st.Latest != "" {
				b.Outdated = st.Latest
			} else if !st.Installed && len(st.StaleVersions) > 0 {
				b.Outdated = strings.Join(st.StaleVersions, "、")
			}
			if st.Testing {
				b.Flags = append(b.Flags, "testing")
			}
			for _, k := range st.Kernels {
				if k.Installed && !k.Available {
					b.Flags = append(b.Flags, "kernel_broken:"+k.Label+" "+k.Version)
				}
			}
		}
	case IDOffice:
		if m := r.deps.Office; m != nil {
			st := m.Status()
			b.Version = "libreoffice-kit " + st.KitVersion
			b.Installed = st.Installed
			b.SizeBytes = st.SizeBytes
			b.Latest = st.Latest
			b.UpdateAvailable = st.UpdateAvailable
			b.CheckError = st.CheckError
			b.StaleVersions = st.StaleVersions
			b.Job = Job{Phase: st.Phase, Note: st.Note, Error: st.Error, Running: st.Running}
			b.CanRemove = st.Installed
			if st.UpdateAvailable && st.Latest != "" {
				b.Outdated = st.Latest
			} else if !st.Installed && len(st.StaleVersions) > 0 {
				b.Outdated = strings.Join(st.StaleVersions, "、")
			}
			// 引擎与字体共用 Office 任务锁：任一方在跑时禁止另一方安装/更新。
			if st.Fonts != nil && st.Fonts.Running {
				b.Job.Running = true
				if b.Job.Phase == "" || b.Job.Phase == "done" {
					b.Job.Phase = "downloading"
				}
			}
			if st.EnginePackage == "" {
				b.Flags = append(b.Flags, "unsupported_engine")
			} else if st.NodePath == "" {
				b.Flags = append(b.Flags, "need_node")
			} else if st.NpmPath == "" {
				b.Flags = append(b.Flags, "need_npm")
			}
			if st.Installed && st.NodePath != "" && st.Backend == "unavailable" {
				b.Flags = append(b.Flags, "backend_unavailable")
			}
		}
	case IDFonts:
		if m := r.deps.Office; m != nil {
			st := m.Status()
			if f := st.Fonts; f != nil {
				b.Version = f.Version
				b.Installed = f.Installed
				b.SizeBytes = f.SizeBytes
				b.Latest = f.Latest
				b.UpdateAvailable = f.UpdateAvailable
				b.CheckError = f.CheckError
				b.Job = Job{Phase: fontPhase(f.Running), Running: f.Running}
				b.CanRemove = f.Installed
				// 与引擎共用任务锁。
				if st.Running {
					b.Job.Running = true
				}
			} else {
				b.CanCheck = false
				b.CanUpdate = false
				b.CanCancel = false
			}
			if !b.Installed {
				b.Flags = append(b.Flags, "font_missing_warn")
			}
		} else {
			b.CanCheck = false
			b.CanUpdate = false
			b.CanCancel = false
		}
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		if m := r.CliTool(id); m != nil {
			st := m.Status()
			b.Version = st.Version
			b.Installed = st.Installed
			b.SizeBytes = st.SizeBytes
			b.Latest = st.Latest
			b.UpdateAvailable = st.UpdateAvailable
			b.CheckError = st.CheckError
			b.StaleVersions = st.StaleVersions
			b.Job = Job{Phase: st.Job.Phase, Note: st.Job.Note, Error: st.Job.Error, Running: st.Job.Running, Progress: st.Job.Progress, Total: st.Job.Total}
			b.CanRemove = st.Installed
			if st.UpdateAvailable && st.Latest != "" {
				b.Outdated = st.Latest
			}
			b.CanPrune = len(st.StaleVersions) > 0
		}
	}
	return b
}

func fontPhase(running bool) string {
	if running {
		return "downloading"
	}
	return "done"
}

func jobOf(j runtimebin.JobStatus) Job {
	return Job{Phase: j.Phase, Note: j.Note, Error: j.Error, Running: j.Running}
}

// Install 安装（或重装）指定内置运行时。pruneOld 在底层各自已是默认行为。
func (r *Registry) Install(ctx context.Context, id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDSandbox:
		if r.deps.Sandbox == nil {
			return errors.New("命令沙箱未启用")
		}
		_, err := r.deps.Sandbox.Install(ctx)
		return err
	case IDNode, IDPython, IDLibs:
		return requireLang(r.deps.Lang, func(m *runtimebin.Manager) error { return m.StartInstall(id) })
	case IDBrowser:
		if r.deps.Browser == nil {
			return errors.New("内置浏览器未启用")
		}
		return r.deps.Browser.StartInstall("")
	case IDOffice:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.StartInstall()
	case IDFonts:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.StartFontInstall()
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		m := r.CliTool(id)
		if m == nil {
			return ErrUnknownID
		}
		return m.StartInstall("", false)
	}
	return ErrUnknownID
}

// Cancel 取消安装。仅对声明了 CanCancel 的内置项有效。
func (r *Registry) Cancel(id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDNode, IDPython, IDLibs:
		return requireLang(r.deps.Lang, func(m *runtimebin.Manager) error { return m.Cancel(id) })
	case IDBrowser:
		if r.deps.Browser == nil {
			return errors.New("内置浏览器未启用")
		}
		return r.deps.Browser.Cancel()
	case IDOffice:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.Cancel()
	case IDFonts:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.CancelFonts()
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		m := r.CliTool(id)
		if m == nil {
			return ErrUnknownID
		}
		return m.Cancel()
	default:
		return fmt.Errorf("%w: %s 安装很快，不支持取消", ErrUnsupportedAction, id)
	}
}

// CheckOne 检查指定内置运行时的最新版本（同步等待该通道检查完）。
// **未安装的运行时直接跳过**：不发起网络请求，也不写 check_error。
func (r *Registry) CheckOne(ctx context.Context, id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDSandbox:
		if r.deps.Sandbox != nil && r.deps.Sandbox.Probe(ctx).Available {
			r.deps.Sandbox.CheckUpdate(ctx)
		}
	case IDNode, IDPython:
		if m := r.deps.Lang; m != nil {
			if id == IDNode && m.NodeInstalled() {
				m.CheckTargetUpdates(ctx, true, false)
			} else if id == IDPython && m.PyInstalled() {
				m.CheckTargetUpdates(ctx, false, true)
			}
		}
	case IDBrowser:
		if m := r.deps.Browser; m != nil && m.Status().Installed {
			m.CheckUpdates(ctx)
		}
	case IDOffice:
		if m := r.deps.Office; m != nil && m.Installed() {
			m.CheckUpdates(ctx)
		}
	case IDFonts:
		if m := r.deps.Office; m != nil {
			if f := m.Status().Fonts; f != nil && f.Installed {
				_ = m.CheckFontsUpdate(ctx)
			}
		}
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		if m := r.CliTool(id); m != nil && m.Status().Installed {
			m.CheckUpdate(ctx)
		}
	}
	return nil
}

// CheckAll 并发检查全部已安装且支持检查更新的内置运行时，总超时由调用方 ctx 控制。
func (r *Registry) CheckAll(ctx context.Context) {
	var wg sync.WaitGroup
	// CheckOne 内部各自只查已安装的那一项；node / python 并发写 state 由底层 stateMu / writeMu 保护。
	for _, id := range []string{IDSandbox, IDNode, IDPython, IDBrowser, IDOffice, IDFonts, IDGh, IDGlab, IDLark, IDDWS, IDWeCom} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_ = r.CheckOne(ctx, id)
		}(id)
	}
	wg.Wait()
}

// Update 更新指定内置运行时到最近一次检查发现的最新版本（后台任务或同步）。
func (r *Registry) Update(ctx context.Context, id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDSandbox:
		if r.deps.Sandbox == nil {
			return errors.New("命令沙箱未启用")
		}
		_, err := r.deps.Sandbox.Update(ctx)
		return err
	case IDNode, IDPython:
		return requireLang(r.deps.Lang, func(m *runtimebin.Manager) error { return m.StartUpdate(id) })
	case IDLibs:
		return fmt.Errorf("%w: Python 库随解释器版本配套，没有独立更新线", ErrUnsupportedAction)
	case IDBrowser:
		if r.deps.Browser == nil {
			return errors.New("内置浏览器未启用")
		}
		return r.deps.Browser.StartUpdate()
	case IDOffice:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.StartUpdate()
	case IDFonts:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.StartFontUpdate()
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		m := r.CliTool(id)
		if m == nil {
			return ErrUnknownID
		}
		return m.StartUpdate()
	}
	return ErrUnknownID
}

// Prune 清理指定运行时的旧版本目录。
func (r *Registry) Prune(id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDBrowser:
		if r.deps.Browser != nil {
			_, err := r.deps.Browser.PruneStale()
			return err
		}
	case IDOffice:
		if r.deps.Office != nil {
			_, err := r.deps.Office.PruneStale()
			return err
		}
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		if m := r.CliTool(id); m != nil {
			_, err := m.PruneStale()
			return err
		}
		return ErrUnknownID
	default:
		return fmt.Errorf("%w: %s 的旧版本在更新时已自动清理", ErrUnsupportedAction, id)
	}
	return nil
}

// RemoveFiles 删除该运行时的托管文件。
//
// **不做副作用收尾**（不同步 MCP、不清预览缓存、不关沙箱开关）：这些动作属于网关层
// 职责（EnsureOfficeMCP / OfficePreview.Clear / 沙箱重开），统一由 HTTP 层在调完
// RemoveFiles 后执行，保证旧接口与统一门面走的是同一套收尾代码。
func (r *Registry) RemoveFiles(id string) error {
	if err := r.validID(id); err != nil {
		return err
	}
	switch id {
	case IDSandbox:
		if r.deps.Sandbox == nil {
			return errors.New("命令沙箱未启用")
		}
		return r.deps.Sandbox.Remove()
	case IDNode, IDPython, IDLibs:
		return requireLang(r.deps.Lang, func(m *runtimebin.Manager) error { return m.Remove(id) })
	case IDBrowser:
		if r.deps.Browser == nil {
			return errors.New("内置浏览器未启用")
		}
		return r.deps.Browser.Remove()
	case IDOffice:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.Remove()
	case IDFonts:
		if r.deps.Office == nil {
			return errors.New("内置 Office 未启用")
		}
		return r.deps.Office.RemoveFonts()
	case IDGh, IDGlab, IDLark, IDDWS, IDWeCom:
		m := r.CliTool(id)
		if m == nil {
			return ErrUnknownID
		}
		return m.Remove()
	}
	return ErrUnknownID
}

func requireLang(m *runtimebin.Manager, fn func(*runtimebin.Manager) error) error {
	if m == nil {
		return errors.New("托管语言运行时未启用")
	}
	return fn(m)
}

// CheckTimeout 建议给 CheckAll 的超时上限。
const CheckTimeout = 60 * time.Second
