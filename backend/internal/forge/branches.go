package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

// ErrBranchNotFound 表示远端平台上已经不存在该分支（可用于只清理本地跟踪引用）。
var ErrBranchNotFound = errors.New("forge: 远端分支不存在")

func validBranchPathArg(branch string) error {
	b := strings.TrimSpace(branch)
	if b == "" || len(b) > 250 || strings.HasPrefix(b, "-") ||
		strings.ContainsAny(b, " \t\r\n") || strings.Contains(b, "..") || strings.Contains(b, "~") ||
		strings.Contains(b, "^") || strings.Contains(b, ":") {
		return errors.New("forge: 非法的分支名")
	}
	return nil
}

// BranchExistsRemote 通过托管 gh / glab API 查询远端分支是否存在，返回分支 head SHA。
func (s *Service) BranchExistsRemote(ctx context.Context, repo RepoRemote, branch string) (string, error) {
	if err := validBranchPathArg(branch); err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	m, err := s.providerManager(repo.Forge)
	if err != nil {
		return "", err
	}
	esc := url.PathEscape(branch)
	switch repo.Forge {
	case "github":
		out, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
			"api", "--hostname", repo.Host, "repos/"+repo.Owner+"/"+repo.Name+"/branches/"+esc)
		if err != nil {
			if isNotFoundErr(se, err) {
				return "", ErrBranchNotFound
			}
			return "", errors.New(cliErrMsg(err, se))
		}
		return extractCommitSHA(out), nil
	case "gitlab":
		// 项目路径需要整体 URL escape（group/sub/repo → group%2Fsub%2Frepo）。
		proj := url.PathEscape(repo.Owner + "/" + repo.Name)
		out, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
			"api", "--hostname", repo.Host, "projects/"+proj+"/repository/branches/"+esc)
		if err != nil {
			if isNotFoundErr(se, err) {
				return "", ErrBranchNotFound
			}
			return "", errors.New(cliErrMsg(err, se))
		}
		return extractCommitSHA(out), nil
	}
	return "", errors.New("forge: 不支持的平台")
}

// DeleteRemoteBranch 通过托管 gh / glab 删除远端分支（不删除本地分支）。
// 远端已不存在时返回 ErrBranchNotFound，调用方据此只清理本地跟踪引用即可。
func (s *Service) DeleteRemoteBranch(ctx context.Context, repo RepoRemote, branch string) error {
	if err := validBranchPathArg(branch); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	m, err := s.providerManager(repo.Forge)
	if err != nil {
		return err
	}
	esc := url.PathEscape(branch)
	switch repo.Forge {
	case "github":
		_, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
			"api", "--hostname", repo.Host, "--method", "DELETE",
			"repos/"+repo.Owner+"/"+repo.Name+"/git/refs/heads/"+esc)
		if err != nil {
			if isNotFoundErr(se, err) {
				return ErrBranchNotFound
			}
			return errors.New(cliErrMsg(err, se))
		}
		return nil
	case "gitlab":
		proj := url.PathEscape(repo.Owner + "/" + repo.Name)
		_, se, err := m.ExecDirEnv(cctx, "", s.EnvForHost(m, repo.Host),
			"api", "--hostname", repo.Host, "--method", "DELETE",
			"projects/"+proj+"/repository/branches/"+esc)
		if err != nil {
			if isNotFoundErr(se, err) {
				return ErrBranchNotFound
			}
			return errors.New(cliErrMsg(err, se))
		}
		return nil
	}
	return errors.New("forge: 不支持的平台")
}

func isNotFoundErr(stderr string, err error) bool {
	s := strings.ToLower(stderr + " " + err.Error())
	return strings.Contains(s, "404") || strings.Contains(s, "not found") || strings.Contains(s, "branch_not_found") || strings.Contains(s, "422")
}

func extractCommitSHA(jsonStr string) string {
	var raw map[string]any
	if err := json.Unmarshal([]byte(jsonStr), &raw); err != nil {
		return ""
	}
	// GitLab 的分支接口 sha 在 commit.id 下。
	if c, ok := raw["commit"].(map[string]any); ok {
		if id, ok := c["id"].(string); ok && id != "" {
			return id
		}
	}
	if sha, ok := raw["sha"].(string); ok {
		return sha
	}
	return ""
}
