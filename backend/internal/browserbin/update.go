package browserbin

// 在线更新：检查当前 npm 源上 playwright 的最新版本，安装到独立版本目录并切换生效，
// 成功后自动删掉旧版本运行时目录。
//
// 以前 PlaywrightVersion 与 Kernels 都写死在代码里，只能跟着 ccweb 发版；解绑后
// 生效版本存在 <root>/state.json（默认常量只作为新装 / 状态丢失时的回退），
// 内核 build / 浏览器版本从安装的 playwright-core/browsers.json 动态读取。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"ccweb/backend/internal/atomicfile"
)

// ErrNoUpdate 表示没有可更新到的新版本（还没检查过，或当前已是最新）。
var ErrNoUpdate = errors.New("browserbin: 没有可更新的版本")

type browserState struct {
	Version    string `json:"version,omitempty"`
	Latest     string `json:"latest,omitempty"`
	CheckError string `json:"check_error,omitempty"`
}

func (m *Manager) loadState() {
	var st browserState
	if b, err := os.ReadFile(m.statePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Version != "" && !validPlaywrightVersion(st.Version) {
		st.Version = ""
	}
	if st.Latest != "" && !validPlaywrightVersion(st.Latest) {
		st.Latest = ""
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

// validPlaywrightVersion 判断 v 是否是三段数字版本（如 1.66.1）。
func validPlaywrightVersion(v string) bool {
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

// comparePlaywrightVersion 按数值段比较版本（a 新返回 1，相同返回 0，a 旧返回 -1）。
func comparePlaywrightVersion(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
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
	for i := 0; i < 3; i++ {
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

// playwrightVersion 返回当前生效的 playwright 版本；状态不可用时回退默认常量。
func (m *Manager) playwrightVersion() string {
	m.stateMu.RLock()
	v := m.st.Version
	m.stateMu.RUnlock()
	if !validPlaywrightVersion(v) {
		return PlaywrightVersion
	}
	return v
}

func (m *Manager) updateInfo() (latest, checkErr string) {
	m.stateMu.RLock()
	defer m.stateMu.RUnlock()
	return m.st.Latest, m.st.CheckError
}

func (m *Manager) setActiveVersion(version string) {
	m.stateMu.Lock()
	m.st.Version = version
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) clearRuntimeState() {
	m.stateMu.Lock()
	m.st = browserState{}
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) registryURL() string {
	m.mu.Lock()
	src := m.source
	m.mu.Unlock()
	if u := registries[src]; u != "" {
		return u
	}
	return registries[SourceNpmmirror]
}

// fetchLatest 从 npm 源读 playwright 的 latest 版本。
func (m *Manager) fetchLatest(ctx context.Context, registry string) (string, error) {
	u := strings.TrimRight(registry, "/") + "/playwright/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("browserbin: 构造最新版请求: %w", err)
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("browserbin: 读取 playwright 最新版: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("browserbin: 读取 playwright 最新版返回 HTTP %d", resp.StatusCode)
	}
	var meta struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&meta); err != nil {
		return "", fmt.Errorf("browserbin: 解析 playwright 最新版: %w", err)
	}
	if !validPlaywrightVersion(meta.Version) {
		return "", fmt.Errorf("browserbin: 镜像返回的 playwright 版本号无法识别: %q", meta.Version)
	}
	return meta.Version, nil
}

// CheckUpdates 查当前 npm 源上 playwright 的最新版本，结果记入状态。
func (m *Manager) CheckUpdates(ctx context.Context) {
	latest, err := m.fetchLatest(ctx, m.registryURL())
	m.stateMu.Lock()
	if err != nil {
		m.st.CheckError = err.Error()
	} else {
		m.st.CheckError = ""
		m.st.Latest = latest
	}
	m.stateMu.Unlock()
	m.persistState()
}

// StartUpdate 按最近一次检查结果启动更新；成功后自动删掉旧版本目录。
func (m *Manager) StartUpdate() error {
	latest, _ := m.updateInfo()
	active := m.playwrightVersion()
	if latest == "" || !validPlaywrightVersion(latest) || comparePlaywrightVersion(latest, active) <= 0 {
		return ErrNoUpdate
	}
	return m.startInstall(latest, "", true)
}

// pruneOldVersions 删掉 playwright/ 下除 keep 之外的版本目录（保留隐藏临时目录）。
func (m *Manager) pruneOldVersions(keep string) {
	base := filepath.Join(m.dir, "playwright")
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
