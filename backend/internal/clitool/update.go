package clitool

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CheckUpdate 查询最新版本号。
//
// 不走 api.github.com（匿名共享 IP 极易 403 rate-limit）：用 releases/latest 的
// 302 Location 末段取 tag（只走官方源：配了加速代理走代理，未配直连）。
func (m *Manager) CheckUpdate(ctx context.Context) {
	ver, err := m.fetchLatestVersion(ctx)
	m.stateMu.Lock()
	if err != nil {
		m.st.CheckError = err.Error()
	} else {
		m.st.CheckError = ""
		m.st.Latest = ver
	}
	m.stateMu.Unlock()
	m.persistState()
}

func (m *Manager) fetchLatestVersion(ctx context.Context) (string, error) {
	if IsVendorConnectorTool(m.tool) {
		return m.fetchNpmLatestVersion(ctx)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var endpoints []string
	switch m.tool {
	case ToolGH:
		endpoints = append(endpoints, "https://github.com/cli/cli/releases/latest")
	case ToolGlab:
		endpoints = append(endpoints,
			"https://gitlab.com/gitlab-org/cli/-/releases/permalink/latest",
			"https://gitlab.com/api/v4/projects/gitlab-org%2Fcli/releases/permalink/latest",
		)
	default:
		return "", ErrBadTool
	}
	var lastErr error
	for _, u := range endpoints {
		v, err := m.resolveLatest(cctx, u)
		if err == nil {
			return v, nil
		}
		lastErr = err
	}
	return "", lastErr
}

func (m *Manager) resolveLatest(ctx context.Context, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Range", "bytes=0-0")
	// 不自动跟到最终 HTML 页面之外的下载大文件：只跟到第一个带 tag 的 Location。
	noRedirect := &http.Client{
		Transport: m.client.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	cur := u
	for hop := 0; hop < 4; hop++ {
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, cur, nil)
		if err != nil {
			return "", err
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			return "", err
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			if loc == "" {
				return "", fmt.Errorf("重定向缺少 Location")
			}
			base, berr := http.NewRequest("GET", cur, nil)
			if berr != nil {
				return "", berr
			}
			uu, perr := base.URL.Parse(loc)
			if perr != nil {
				return "", perr
			}
			cur = uu.String()
			if tag := tagFromURL(cur); tag != "" {
				return tag, nil
			}
			continue
		}
		return "", fmt.Errorf("返回 HTTP %d，未跳转到 release tag", resp.StatusCode)
	}
	return "", fmt.Errorf("重定向次数过多，未能定位版本号")
}

func tagFromURL(u string) string {
	for _, marker := range []string{"/releases/tag/", "/-/releases/"} {
		idx := strings.Index(u, marker)
		if idx >= 0 {
			rest := u[idx+len(marker):]
			if cut := strings.IndexAny(rest, "?#/"); cut >= 0 {
				rest = rest[:cut]
			}
			if strings.HasPrefix(rest, "v") {
				rest = strings.TrimPrefix(rest, "v")
			}
			if validVersion(rest) && strings.Contains(rest, ".") {
				return rest
			}
		}
	}
	return ""
}

// Remove 删除托管文件与版本目录（保留 config 里的登录凭据）。
func (m *Manager) Remove() error {
	m.mu.Lock()
	if m.job.Running {
		m.mu.Unlock()
		return ErrBusy
	}
	target := filepath.Join(m.dir, "versions")
	trash := filepath.Join(m.dir, fmt.Sprintf(".versions-remove-%d", time.Now().UnixNano()))
	if err := os.Rename(target, trash); err != nil && !os.IsNotExist(err) {
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	if err := os.RemoveAll(trash); err != nil {
		return err
	}
	m.stateMu.Lock()
	m.st.Version = ""
	m.stateMu.Unlock()
	m.persistState()
	if IsVendorConnectorTool(m.tool) {
		_ = os.Remove(m.currentLinkPath())
	}
	return nil
}

func (m *Manager) staleVersions() []string {
	keep := m.ActiveVersion()
	entries, err := os.ReadDir(filepath.Join(m.dir, "versions"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keep || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if validVersion(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// PruneStale 删除非当前生效版本的历史目录，返回清理的数量。
func (m *Manager) PruneStale() (int, error) {
	m.mu.Lock()
	if m.job.Running {
		m.mu.Unlock()
		return 0, ErrBusy
	}
	m.mu.Unlock()
	removed := 0
	for _, v := range m.staleVersions() {
		if err := os.RemoveAll(filepath.Join(m.dir, "versions", v)); err == nil {
			removed++
		}
	}
	return removed, nil
}
