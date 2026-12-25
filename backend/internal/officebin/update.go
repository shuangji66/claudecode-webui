package officebin

// 在线更新：检查 libreoffice-kit 在 npm 镜像上的最新版（连同它 optionalDependencies
// 里锁定的当前平台引擎包版本），更新后切换生效目录并自动删掉旧版本目录。
//
// 以前 KitVersion / EngineVersion 写死在代码里，只能跟着 ccweb 发版；解绑后二者
// 存在 <OfficeDir>/state.json，默认常量只作为新装 / 状态丢失时的回退。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"ccweb/backend/internal/atomicfile"
)

// officeState 持久化生效版本与最近一次检查结果。Source 是旧 state.json 里的字段，
// 读写时保留下来（目前未使用）。
type officeState struct {
	Source        string `json:"source,omitempty"`
	KitVersion    string `json:"kit_version,omitempty"`
	EngineVersion string `json:"engine_version,omitempty"`
	LatestKit     string `json:"latest_kit,omitempty"`
	LatestEngine  string `json:"latest_engine,omitempty"`
}

func (m *Manager) loadState() {
	var st officeState
	if b, err := os.ReadFile(m.statePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Source == "" {
		st.Source = SourceNpmmirror
	}
	if st.KitVersion != "" && !validSemver3(st.KitVersion) {
		st.KitVersion = ""
	}
	if st.EngineVersion != "" && !validSemver3(st.EngineVersion) {
		st.EngineVersion = ""
	}
	if st.LatestKit != "" && !validSemver3(st.LatestKit) {
		st.LatestKit = ""
	}
	if st.LatestEngine != "" && !validSemver3(st.LatestEngine) {
		st.LatestEngine = ""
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
	if st.Source == "" {
		st.Source = SourceNpmmirror
	}
	_ = atomicfile.WriteJSON(m.statePath, st, atomicfile.Options{Perm: 0o600, MkdirPerm: 0o755})
}

func validSemver3(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return false
			}
		}
	}
	return true
}

func compareKitVersion(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		var x, y int
		if i < len(pa) {
			x = atoiDigits(pa[i])
		}
		if i < len(pb) {
			y = atoiDigits(pb[i])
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

func atoiDigits(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func (m *Manager) kitVersion() string {
	m.stateMu.RLock()
	v := m.st.KitVersion
	m.stateMu.RUnlock()
	if v == "" {
		return KitVersion
	}
	return v
}

func (m *Manager) engineVersion() string {
	m.stateMu.RLock()
	v := m.st.EngineVersion
	m.stateMu.RUnlock()
	if v == "" {
		return EngineVersion
	}
	return v
}

func (m *Manager) latestInfo() (latest, checkErr string) {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.st.LatestKit, m.checkErr
}

func (m *Manager) setActiveVersion(kit, engine string) {
	m.stateMu.Lock()
	m.st.KitVersion = kit
	m.st.EngineVersion = engine
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) clearRuntimeState() {
	m.stateMu.Lock()
	src := m.st.Source
	if src == "" {
		src = SourceNpmmirror
	}
	m.st = officeState{Source: src}
	m.checkErr = ""
	m.stateMu.Unlock()
	m.persistState()
}

// CheckUpdates 查 npm 镜像上 libreoffice-kit 的最新版，并从它的 optionalDependencies
// 里取当前平台引擎包对应的版本（kit 总是锁着一个验证过的引擎版本）。
func (m *Manager) CheckUpdates(ctx context.Context) {
	pkgName := "@deepseek-ai/libreoffice-kit"
	pkgEngine := EnginePackage()
	u := strings.TrimRight(npmRegistry, "/") + "/" + url.PathEscape(pkgName) + "/latest"
	client := m.client()
	defer client.CloseIdleConnections()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		m.setCheckErr(err)
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		m.setCheckErr(err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		m.setCheckErr(fmt.Errorf("读取 %s 最新版返回 HTTP %d", pkgName, resp.StatusCode))
		return
	}
	var meta struct {
		Version              string            `json:"version"`
		OptionalDependencies map[string]string `json:"optionalDependencies"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); err != nil {
		m.setCheckErr(fmt.Errorf("解析 %s 元数据: %w", pkgName, err))
		return
	}
	if !validSemver3(meta.Version) {
		m.setCheckErr(fmt.Errorf("镜像返回的 %s 版本号无法识别: %q", pkgName, meta.Version))
		return
	}
	if pkgEngine == "" {
		m.setCheckErr(fmt.Errorf("当前平台没有可用的 Office 引擎包"))
		return
	}
	engineVer := meta.OptionalDependencies[pkgEngine]
	if engineVer == "" {
		m.setCheckErr(fmt.Errorf("%s@%s 的 optionalDependencies 里没有 %s", pkgName, meta.Version, pkgEngine))
		return
	}
	if strings.HasPrefix(engineVer, "^") || strings.HasPrefix(engineVer, "~") {
		engineVer = strings.TrimLeft(engineVer, "^~")
	}
	if !validSemver3(engineVer) {
		m.setCheckErr(fmt.Errorf("引擎版本无法识别: %q", engineVer))
		return
	}
	m.stateMu.Lock()
	m.st.LatestKit = meta.Version
	m.st.LatestEngine = engineVer
	m.checkErr = ""
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) setCheckErr(err error) {
	m.stateMu.Lock()
	m.checkErr = err.Error()
	m.stateMu.Unlock()
	m.persistState()
}

// StartUpdate 按最近一次检查结果启动更新；成功后自动删旧 kit 版本目录。
func (m *Manager) StartUpdate() error {
	m.stateMu.RLock()
	latestKit, latestEngine := m.st.LatestKit, m.st.LatestEngine
	m.stateMu.RUnlock()
	if latestKit == "" || latestEngine == "" {
		return ErrNoUpdate
	}
	active := m.kitVersion()
	if !validSemver3(latestKit) || compareKitVersion(latestKit, active) <= 0 {
		return ErrNoUpdate
	}
	return m.startInstall(latestKit, latestEngine, true)
}

// CheckFontsUpdate 查 Debian 索引里的最新字体版本（结果记在字体管理器自己的状态里）。
func (m *Manager) CheckFontsUpdate(ctx context.Context) error {
	m.mu.Lock()
	fonts := m.fonts
	m.mu.Unlock()
	if fonts == nil {
		return errors.New("officebin: 未接字体管理器")
	}
	fonts.CheckUpdate(ctx)
	return nil
}

// StartFontUpdate 启动「更新字体」后台任务；成功后删掉旧字体目录。
func (m *Manager) StartFontUpdate() error {
	m.mu.Lock()
	fonts := m.fonts
	m.mu.Unlock()
	if fonts == nil {
		return errors.New("officebin: 未接字体管理器")
	}
	if _, updateAvailable, _ := fonts.UpdateInfo(); !updateAvailable {
		return ErrNoUpdate
	}
	return m.startFontTask(fonts.InstallLatest)
}

// pruneOldKitVersions 删掉 office/ 下除 keep 之外的 kit 版本目录（保留临时目录）。
func (m *Manager) pruneOldKitVersions(keep string) {
	base := filepath.Join(m.dir, "office")
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || name == keep || name == legacyScratchName || strings.HasPrefix(name, ".") {
			continue
		}
		_ = os.RemoveAll(filepath.Join(base, name))
	}
}
