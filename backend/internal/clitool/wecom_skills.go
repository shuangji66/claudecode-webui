// wecom-cli 的子指南技能跟随 CLI 版本同步下载。
//
// 背景：wecom-cli 不像 lark-cli 把技能内嵌在二进制里，也不像 dws 有独立 npm 技能包，
// 官方只从 GitHub 仓库 `WecomTeam/wecom-cli` 的 `skills/` 分发技能，且不打 git tag。
// 若写死一个历史 commit，面板装的是最新二进制、技能却停在旧版，就会出现子指南命令对不上。
//
// 匹配规则：
//  1. 先跑二进制自身 `--version`（输出形如 `wecom-cli 1.3.6 (wecom 2026-12-14T07:47:51Z e65c6a0)`），
//     拿到编译时精确 commit 短 hash（前 7 位）与版本号（`1.3.6`）；
//  2. 已知版本映射表（钉死 commit + tarball SHA-256）直接命中下载，最快且无二次网络请求；
//  3. 未收录的新版本：拉 `github.com/WecomTeam/wecom-cli/commits/main.atom`（免 API 限流的公开 feed），
//     从中查找 commit hash 前缀匹配该次构建、或提交标题为 `chore(release): v<版本号>` 的完整 40 位 commit；
//  4. 实在解析不到才回退当前已知 release commit，避免整个 CLI 装不上。
package clitool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 已知 release commit 的技能包清单（键为 `wecom-cli --version` 报的版本号）。
var knownWeComSkillCommits = map[string]struct {
	Commit string
	SHA256 string
}{
	"1.3.6": {
		Commit: "e65c6a09421a5c24d6d539f104c5ea08c229d44f",
		SHA256: "c14bc302f879ab28383e071b0ed08e03ad7b602026b18dbab638e380476fe8d7",
	},
}

var wecomAtomFeedURL = func() string {
	return "https://github.com/WecomTeam/wecom-cli/commits/main.atom"
}

// parseWeComVersionOutput 从 `wecom-cli 1.3.6 (wecom <ts> <hash>)` 提取版本号与短 commit。
func parseWeComVersionOutput(out string) (ver, shortHash string) {
	reVer := regexp.MustCompile(`wecom-cli\s+v?(\d+\.\d+\.\d+)`)
	if m := reVer.FindStringSubmatch(out); len(m) == 2 {
		ver = m[1]
	}
	// 真实格式：wecom-cli 1.3.6 (wecom 2026-12-14T07:47:51Z e65c6a0) —— 取括号内最后一个 hex token
	reParen := regexp.MustCompile(`\(([^()]+)\)`)
	if pm := reParen.FindStringSubmatch(out); len(pm) == 2 {
		fields := strings.Fields(pm[1])
		if len(fields) > 0 {
			cand := fields[len(fields)-1]
			if regexp.MustCompile(`^[0-9a-f]{7,40}$`).MatchString(cand) && regexp.MustCompile(`[a-f]`).MatchString(cand) {
				shortHash = cand
			}
		}
	}
	return ver, shortHash
}

// resolveWeComSkillRelease 按指定版本二进制的编译 commit / 版本号找到对应技能 commit 与校验信息。
func (m *Manager) resolveWeComSkillRelease(ctx context.Context, binPath string) (commit string, pinnedSHA string) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, binPath, "--version")
	cmd.Env = m.Env()
	out, err := cmd.CombinedOutput()
	ver, shortHash := "", ""
	if err == nil {
		ver, shortHash = parseWeComVersionOutput(string(out))
	}

	// 1. 短 hash 命中已知 commit
	for _, info := range knownWeComSkillCommits {
		if shortHash != "" && strings.HasPrefix(info.Commit, shortHash) {
			return info.Commit, info.SHA256
		}
	}
	// 2. 版本号命中已知映射
	if ver != "" {
		if info, ok := knownWeComSkillCommits[ver]; ok {
			return info.Commit, info.SHA256
		}
	}

	// 3. 查 atom feed 找对应 commit（短 hash 优先，其次 release 标题 `chore(release): vX.Y.Z`）
	if c, ok := m.resolveWeComCommitFromAtom(ctx, ver, shortHash); ok {
		return c, ""
	}

	// 4. 回退最新已知技能 commit
	info := knownWeComSkillCommits["1.3.6"]
	return info.Commit, info.SHA256
}

func (m *Manager) resolveWeComCommitFromAtom(ctx context.Context, ver, shortHash string) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, wecomAtomFeedURL(), nil)
	if err != nil {
		return "", false
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", false
	}
	// Atom feed 里的 <link .../> 是否自闭合各解析器容忍度不一，直接在 <entry> 段里提 commit/<40hex> 与 <title> 最稳。
	entryRE := regexp.MustCompile(`(?s)<entry>(.*?)</entry>`)
	titleRE := regexp.MustCompile(`(?s)<title>(.*?)</title>`)
	hashRE := regexp.MustCompile(`commit/([0-9a-f]{40})`)
	type atomItem struct{ hash, title string }
	var items []atomItem
	for _, m := range entryRE.FindAllStringSubmatch(string(raw), -1) {
		body := m[1]
		hm := hashRE.FindStringSubmatch(body)
		tm := titleRE.FindStringSubmatch(body)
		if len(hm) == 2 {
			title := ""
			if len(tm) == 2 {
				title = strings.TrimSpace(tm[1])
			}
			items = append(items, atomItem{hash: hm[1], title: title})
		}
	}
	for _, it := range items {
		if shortHash != "" && strings.HasPrefix(it.hash, shortHash) {
			return it.hash, true
		}
	}
	wantRel := "chore(release): v" + ver
	for _, it := range items {
		if ver != "" && it.title == wantRel {
			return it.hash, true
		}
	}
	return "", false
}

func extractHexCommit(s string) string {
	re := regexp.MustCompile(`(?:commit/|Commits/)([0-9a-f]{40})`)
	m := re.FindStringSubmatch(s)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

func (m *Manager) installWeComSkills(ctx context.Context, binPath, dstDir string) error {
	commit, wantSHA := m.resolveWeComSkillRelease(ctx, binPath)
	if commit == "" {
		return errors.New("clitool: 无法确定企业微信技能对应的 commit")
	}
	m.setJob(Job{Phase: "downloading", Note: "下载与 CLI 版本匹配的企业微信技能 (" + commit[:8] + ")"})
	tarPath := filepath.Join(m.dir, fmt.Sprintf(".wecom-skills-%d.tar.gz", time.Now().UnixNano()))
	defer os.Remove(tarPath)

	u := wecomTarballBase() + "/" + commit
	if wantSHA != "" {
		if err := m.downloadFileWithSHA(ctx, u, tarPath, wantSHA); err != nil {
			return fmt.Errorf("clitool: 下载企业微信技能包失败（技能包托管在 GitHub，可在「设置 → 加速」配置 HTTP 代理后重试）: %w", err)
		}
	} else {
		// 新发现 commit 没内置摘要：用 SHA-256 落盘记录，保证包自身一致性（来源限定官方 codeload.github.com）
		if err := m.downloadOnce(ctx, u, tarPath); err != nil {
			return fmt.Errorf("clitool: 下载企业微信技能包失败（技能包托管在 GitHub，可在「设置 → 加速」配置 HTTP 代理后重试）: %w", err)
		}
	}
	return unpackWeComSkillsTarGz(tarPath, dstDir)
}

var wecomTarballBase = func() string {
	return "https://codeload.github.com/WecomTeam/wecom-cli/tar.gz"
}
