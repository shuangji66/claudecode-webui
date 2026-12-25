package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// InlineCommentDraft 一条行内评论草稿：锚定用户在界面上看到的 head 提交与文件行。
type InlineCommentDraft struct {
	Path      string `json:"path"`
	Side      string `json:"side"` // RIGHT（新代码，默认）/ LEFT（旧代码）
	Line      int    `json:"line"`
	StartLine int    `json:"start_line,omitempty"` // 多行选中时的起始行
	Body      string `json:"body"`
}

// ReviewSubmitInput 提交一次评审。
//   - Event: COMMENT / APPROVE / REQUEST_CHANGES（GitHub 还支持仅有正文无行内评论的纯评论走 issue comment）
//   - HeadSHA 必填：写入前由调用方（Service）再拉实时 head 复核，head 移动了返回 ErrStaleHead，绝不重试。
type ReviewSubmitInput struct {
	HeadSHA  string                `json:"head_sha"`
	Event    string                `json:"event"`
	Body     string                `json:"body"`
	Comments []InlineCommentDraft  `json:"comments"`
}

var ErrStaleHead = errors.New("forge: PR head 已变更（有新提交），未写入任何评论，请刷新后重试")

const maxInlineComments = 50

// SubmitReview 提交评审（原子一次 REST 调用提交全部行内评论与评审结论，绝不自动重试——
// 网络超时返回给调用方「结果未知，请先到网页核对再重试」，避免产生重复评论）。
func (s *Service) SubmitReview(ctx context.Context, ref PRRef, in ReviewSubmitInput) (*PRRef, error) {
	headSHA := strings.TrimSpace(in.HeadSHA)
	if headSHA == "" || !isHexSHA(headSHA) {
		return nil, errors.New("forge: 提交评审必须指定有效的 head_sha")
	}
	in.Event = strings.ToUpper(strings.TrimSpace(in.Event))
	if in.Event == "" {
		in.Event = "COMMENT"
	}
	switch in.Event {
	case "COMMENT", "APPROVE", "REQUEST_CHANGES":
	default:
		return nil, errors.New("forge: 评审结论必须是 COMMENT / APPROVE / REQUEST_CHANGES")
	}
	in.Body = strings.TrimSpace(in.Body)
	if len(in.Comments) > maxInlineComments {
		return nil, fmt.Errorf("forge: 单次评审行内评论最多 %d 条", maxInlineComments)
	}
	for i := range in.Comments {
		c := &in.Comments[i]
		c.Path = strings.TrimSpace(c.Path)
		c.Body = strings.TrimSpace(c.Body)
		c.Side = strings.ToUpper(strings.TrimSpace(c.Side))
		if c.Side == "" {
			c.Side = "RIGHT"
		}
		if c.Path == "" || strings.HasPrefix(c.Path, "-") || strings.ContainsAny(c.Path, "\r\n\x00") {
			return nil, errors.New("forge: 行内评论文件路径无效")
		}
		if c.Line <= 0 || c.Line > 10_000_000 {
			return nil, errors.New("forge: 行内评论行号无效")
		}
		if c.Side != "RIGHT" && c.Side != "LEFT" {
			return nil, errors.New("forge: 行内评论 side 必须是 RIGHT 或 LEFT")
		}
		if c.Body == "" || len(c.Body) > 32_000 {
			return nil, errors.New("forge: 行内评论内容不能为空且单条不能超过 32KB")
		}
		if c.StartLine < 0 || c.StartLine >= c.Line {
			c.StartLine = 0
		}
	}
	if len(in.Comments) == 0 && in.Body == "" && in.Event == "COMMENT" {
		return nil, errors.New("forge: 评论或评审内容不能为空")
	}
	if len(in.Body) > 60_000 {
		return nil, errors.New("forge: 评审总结不能超过 60KB")
	}

	// 写入前核对 head（用未走缓存的 Snapshot，保证拿到当前真实 head）。
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	snap, err := s.Snapshot(cctx, ref)
	if err != nil {
		return nil, fmt.Errorf("提交前核对 head 失败: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(snap.HeadSHA), headSHA) {
		return nil, ErrStaleHead
	}
	s.invalidatePR(ref)

	switch ref.Forge {
	case "github":
		// 普通评论（无行内、非 APPROVE/REQUEST_CHANGES）：直接发 issue comment，避免受远端已有 pending review 影响。
		if len(in.Comments) == 0 && in.Event == "COMMENT" {
			payload, _ := json.Marshal(map[string]any{"body": in.Body})
			out, se, err := s.runPRStdin(cctx, ref, string(payload), "api", "--method", "POST",
				fmt.Sprintf("repos/%s/issues/%d/comments", ref.repoSlug(), ref.Number), "--input", "-")
			if err != nil {
				return nil, commentWriteErr(err, se)
			}
			s.invalidatePR(ref)
			return parseIssueURL(out, ref), nil
		}
		type ghComment struct {
			Path      string `json:"path"`
			Line      int    `json:"line"`
			Side      string `json:"side"`
			StartLine int    `json:"start_line,omitempty"`
			StartSide string `json:"start_side,omitempty"`
			Body      string `json:"body"`
		}
		gcs := make([]ghComment, 0, len(in.Comments))
		for _, c := range in.Comments {
			gc := ghComment{Path: c.Path, Line: c.Line, Side: c.Side, Body: c.Body}
			if c.StartLine > 0 {
				gc.StartLine = c.StartLine
				gc.StartSide = c.Side
			}
			gcs = append(gcs, gc)
		}
		payload, _ := json.Marshal(map[string]any{
			"commit_id": headSHA,
			"event":     in.Event,
			"body":      in.Body,
			"comments":  gcs,
		})
		out, se, err := s.runPRStdin(cctx, ref, string(payload), "api", "--method", "POST",
			fmt.Sprintf("repos/%s/pulls/%d/reviews", ref.repoSlug(), ref.Number), "--input", "-")
		if err != nil {
			return nil, commentWriteErr(err, se)
		}
		s.invalidatePR(ref)
		return parseIssueURL(out, ref), nil

	case "gitlab":
		// GitLab：普通评论走 notes；评审通过（APPROVE）走 approve API；GitLab 行内评审暂不在面板开放。
		if len(in.Comments) > 0 {
			return nil, errors.New("forge: GitLab 行内评审暂不支持，请先用普通评论或引用给模型")
		}
		if in.Event == "APPROVE" {
			_, se, err := s.runPR(cctx, ref, "api", "--method", "POST",
				fmt.Sprintf("projects/%s/merge_requests/%d/approve", urlQueryEscape(ref.repoSlug()), ref.Number))
			if err != nil {
				return nil, errors.New("批准 MR 失败: " + cliErrMsg(err, se))
			}
			s.invalidatePR(ref)
			return &ref, nil
		}
		if in.Event == "REQUEST_CHANGES" {
			return nil, errors.New("forge: GitLab 请通过普通评论说明需要修改的地方")
		}
		payload, _ := json.Marshal(map[string]any{"body": in.Body})
		out, se, err := s.runPRStdin(cctx, ref, string(payload), "api", "--method", "POST",
			fmt.Sprintf("projects/%s/merge_requests/%d/notes", urlQueryEscape(ref.repoSlug()), ref.Number), "-H", "Content-Type: application/json", "--input", "-")
		if err != nil {
			return nil, errors.New("评论结果未知，请先到网页核对：" + cliErrMsg(err, se))
		}
		s.invalidatePR(ref)
		return parseIssueURL(out, ref), nil
	default:
		return nil, errors.New("forge: 不支持的平台")
	}
}

func (s *Service) runPRStdin(ctx context.Context, ref PRRef, input string, args ...string) (string, string, error) {
	m, err := s.providerManager(ref.Forge)
	if err != nil {
		return "", "", err
	}
	return m.ExecDirEnvStdin(ctx, "", s.EnvForHost(m, ref.Host), input, args...)
}

func parseIssueURL(out string, fallback PRRef) *PRRef {
	var v struct {
		HTMLURL string `json:"html_url"`
	}
	if json.Unmarshal([]byte(out), &v) == nil && strings.HasPrefix(v.HTMLURL, "https://") {
		cp := fallback
		cp.URL = v.HTMLURL
		return &cp
	}
	return &fallback
}

// SummaryBrief 是会话列表徽标用的轻量状态摘要。
type SummaryBrief struct {
	URL            string `json:"url"`
	Number         int    `json:"number"`
	Title          string `json:"title"`
	State          string `json:"state"`
	Draft          bool   `json:"draft"`
	ChecksState    string `json:"checks_state"`
	ReviewDecision string `json:"review_decision,omitempty"`
	Error          string `json:"error,omitempty"`
}

func commentWriteErr(err error, se string) error {
	msg := cliErrMsg(err, se)
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "http 422") || strings.Contains(lower, "http 400") || strings.Contains(lower, "http 403") || strings.Contains(lower, "http 404") {
		if strings.Contains(lower, "pending") {
			return errors.New("GitHub 上你已有一条未提交的草稿评审（Pending Review），与单次评审冲突；请先到网页处理该草稿评审：" + msg)
		}
		return errors.New("写入被代码托管平台拒绝：" + msg)
	}
	return errors.New("评审/评论结果未知（可能已写入），请先到网页核对后再重试，避免重复评论：" + msg)
}
