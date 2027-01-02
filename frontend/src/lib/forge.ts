// 变更请求（GitHub PR / GitLab MR）与工作树的 API 封装与类型。
import { apiFetch } from "./runtime";

export interface WorktreeEntry {
  path: string;
  head?: string;
  branch?: string;
  detached?: boolean;
  locked?: boolean;
  prunable?: boolean;
  is_main: boolean;
  managed?: boolean;
  exists: boolean;
}

export interface WorktreeBase {
  ref: string;
  name: string;
  remote: boolean;
  /** 远程分支所属的 remote（remote 名可含 `/`）；本地分支为空。 */
  remote_name?: string;
  /** 该远程分支是 `refs/remotes/<remote>/HEAD` 指向的默认分支。 */
  default?: boolean;
  commit_ts?: number;
}

export interface WorktreeListResponse {
  worktrees: WorktreeEntry[];
  bases: WorktreeBase[] | null;
  current: string;
  root: string;
  worktree_dir: string;
}

export interface LocalFileDiff {
  path: string;
  previous_path?: string;
  status: string;
  binary?: boolean;
  untracked?: boolean;
  additions: number;
  deletions: number;
  diff: string;
}

export interface LocalDiffResult {
  scope: string;
  base?: string;
  branch?: string;
  base_commit?: string;
  files: LocalFileDiff[];
  total_added: number;
  total_removed: number;
  oversized?: boolean;
}

export function fetchGitWorktrees(cwd: string): Promise<WorktreeListResponse> {
  return apiFetch<WorktreeListResponse>(`/api/git/worktrees?cwd=${encodeURIComponent(cwd)}`);
}

export function createGitWorktree(
  cwd: string,
  opts: { branch?: string; from?: string; fetch?: boolean; existingBranch?: string },
): Promise<{ path: string; branch: string; base_commit: string }> {
  return apiFetch("/api/git/worktrees/create", {
    method: "POST",
    body: JSON.stringify({
      cwd,
      branch: opts.branch ?? "",
      from: opts.from ?? "",
      fetch: opts.fetch ?? false,
      existing_branch: opts.existingBranch ?? "",
    }),
  });
}

export interface LocalBranchEntry {
  name: string;
  head?: string;
  upstream?: string;
  checked_out_at?: string;
  merged: boolean;
  current: boolean;
}

export interface RemoteBranchEntry {
  ref: string;
  name: string;
  remote: boolean;
}

export interface BranchManageResponse {
  local: LocalBranchEntry[];
  remote: RemoteBranchEntry[];
  current: string;
  /** 已配置的 git remote 名称；`refs/remotes/` 下首段不在其中的只是本地引用。 */
  remotes?: string[];
}

export function fetchGitBranchesManage(cwd: string): Promise<BranchManageResponse> {
  return apiFetch<BranchManageResponse>(`/api/git/branches/manage?cwd=${encodeURIComponent(cwd)}`);
}

export function createGitBranch(
  cwd: string,
  opts: { branch: string; from?: string; checkout?: boolean },
): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/branches/create", {
    method: "POST",
    body: JSON.stringify({ cwd, branch: opts.branch, from: opts.from ?? "", checkout: opts.checkout ?? false }),
  });
}

export function checkoutRemoteGitBranch(cwd: string, ref: string): Promise<{ ok: boolean; branch: string }> {
  return apiFetch("/api/git/branches/checkout-remote", {
    method: "POST",
    body: JSON.stringify({ cwd, ref }),
  });
}

export function deleteGitBranch(cwd: string, branch: string, force = false): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/branches/delete", {
    method: "POST",
    body: JSON.stringify({ cwd, branch, force }),
  });
}

export function renameGitBranch(cwd: string, branch: string, newName: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/branches/rename", {
    method: "POST",
    body: JSON.stringify({ cwd, branch, new_name: newName }),
  });
}

export function pruneGitWorktrees(cwd: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/worktrees/prune", { method: "POST", body: JSON.stringify({ cwd }) });
}

export function removeGitWorktree(
  cwd: string,
  path: string,
  opts: { force?: boolean; deleteBranch?: boolean } = {},
): Promise<{ ok: boolean; branch_deleted: boolean }> {
  return apiFetch("/api/git/worktrees/remove", {
    method: "POST",
    body: JSON.stringify({
      cwd,
      path,
      force: opts.force ?? false,
      delete_branch: opts.deleteBranch ?? false,
    }),
  });
}

export function fetchLocalDiff(cwd: string, scope: string, base = "", head = ""): Promise<LocalDiffResult> {
  const q = new URLSearchParams({ cwd, scope });
  if (base) q.set("base", base);
  if (head) q.set("head", head);
  return apiFetch<LocalDiffResult>(`/api/git/local-diff?${q.toString()}`);
}

/* ------------------------------------------------------------------ forge */

export interface HostAuth {
  host: string;
  logged_in: boolean;
  user?: string;
  state: string;
  error?: string;
  sign_in_cmd?: string;
  git_protocol?: string;
}

export interface ForgeToolStatus {
  installed: boolean;
  version?: string;
  error?: string;
  hosts: HostAuth[];
}

export interface ForgeAuthOverview {
  github_enabled: boolean;
  gitlab_enabled: boolean;
  gh: ForgeToolStatus;
  glab: ForgeToolStatus;
}

export interface PRRef {
  forge: "github" | "gitlab" | string;
  host: string;
  owner: string;
  repo: string;
  number: number;
  url: string;
}

export interface PRCheck {
  name: string;
  state: string;
  link?: string;
}

export interface PRReviewer {
  login: string;
  state?: string;
}

export interface PRSnapshot {
  ref: PRRef;
  title: string;
  body?: string;
  state: string;
  draft: boolean;
  author?: string;
  head_branch: string;
  base_branch: string;
  head_sha: string;
  additions: number;
  deletions: number;
  checks?: PRCheck[];
  checks_state: string;
  review_decision?: string;
  reviewers?: PRReviewer[];
  mergeable?: string;
  merge_state?: string;
  can_merge: boolean;
  can_ready: boolean;
  merge_methods?: string[];
  auto_merge?: boolean;
  labels?: string[];
  updated_at?: string;
  error?: string;
  fetched_at: string;
}

export interface PRCommentItem {
  author: string;
  body: string;
  url?: string;
  kind?: "issue" | "inline" | "review" | string;
  review_state?: string;
  path?: string;
  line?: number;
  created_at?: string;
}

export interface InlineCommentDraft {
  path: string;
  side?: "RIGHT" | "LEFT";
  line: number;
  start_line?: number;
  body: string;
}

export function forgePRSubmitReview(
  pr: PRRef,
  opts: { headSha: string; event: "COMMENT" | "APPROVE" | "REQUEST_CHANGES"; body?: string; comments?: InlineCommentDraft[] },
): Promise<{ ok: boolean; url?: string }> {
  return apiFetch("/api/forge/pr/review", {
    method: "POST",
    body: JSON.stringify({
      url: pr.url,
      head_sha: opts.headSha,
      event: opts.event,
      body: opts.body ?? "",
      comments: opts.comments ?? [],
    }),
  });
}

export interface PRSummaryBrief {
  url: string;
  number: number;
  title: string;
  state: string;
  draft: boolean;
  checks_state: string;
  review_decision?: string;
  error?: string;
}

export function fetchForgeBriefs(urls: string[]): Promise<{ briefs: PRSummaryBrief[] }> {
  return apiFetch("/api/forge/briefs", { method: "POST", body: JSON.stringify({ urls }) });
}

export function fetchSessionPRBindings(): Promise<{ sessions: Record<string, string[]> }> {
  return apiFetch("/api/forge/session-bindings");
}

export function fetchForgeAuth(refresh = false): Promise<ForgeAuthOverview> {
  return apiFetch<ForgeAuthOverview>(refresh ? "/api/forge/auth?refresh=1" : "/api/forge/auth");
}

export function forgeLoginToken(tool: "gh" | "glab", host: string, token: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/auth/login", {
    method: "POST",
    body: JSON.stringify({ tool, host, token }),
  });
}

export function forgeLogout(tool: "gh" | "glab", host: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/auth/logout", {
    method: "POST",
    body: JSON.stringify({ tool, host }),
  });
}

export function forgeOpenWebLoginTerminal(
  tool: "gh" | "glab",
  host: string,
  cwd?: string,
): Promise<{ id: string; title?: string }> {
  return apiFetch("/api/forge/auth/web-terminal", {
    method: "POST",
    body: JSON.stringify({ tool, host, cwd: cwd ?? "" }),
  });
}

export function fetchForgePulls(
  cwd: string,
  refresh = false,
  sessionId = "",
): Promise<{
  repo: { forge: string; host: string; owner: string; name: string } | null;
  pulls: PRSnapshot[];
  discovery_error: string;
}> {
  const q = new URLSearchParams({ cwd });
  if (refresh) q.set("refresh", "1");
  if (sessionId) q.set("session_id", sessionId);
  return apiFetch(`/api/forge/pulls?${q.toString()}`);
}

/* ------------------------------------------------------------------ issues */

export interface IssueRef {
  forge: "github" | "gitlab" | string;
  host: string;
  owner: string;
  repo: string;
  number: number;
  url: string;
}

export interface IssueListItem {
  ref: IssueRef;
  title: string;
  state: string;
  author?: string;
  labels?: string[];
  updated_at?: string;
}

export interface IssueDetail {
  ref: IssueRef;
  title: string;
  body?: string;
  state: string;
  author?: string;
  labels?: string[];
  assignees?: string[];
  created_at?: string;
  updated_at?: string;
  closed_at?: string;
  fetched_at: string;
}

export interface IssueCommentItem {
  author: string;
  body: string;
  url?: string;
  created_at?: string;
}

export type IssueStateFilter = "open" | "closed" | "all";

export function fetchForgeIssues(
  cwd: string,
  state: IssueStateFilter,
  refresh = false,
): Promise<{
  repo: { forge: string; host: string; owner: string; name: string } | null;
  issues: IssueListItem[];
  disabled?: boolean;
  error: string;
}> {
  const q = new URLSearchParams({ cwd, state });
  if (refresh) q.set("refresh", "1");
  return apiFetch(`/api/forge/issues?${q.toString()}`);
}

export function fetchIssue(ref: IssueRef, refresh = false): Promise<IssueDetail> {
  return apiFetch<IssueDetail>(`/api/forge/issue?url=${encodeURIComponent(ref.url)}${refresh ? "&refresh=1" : ""}`);
}

export function fetchIssueComments(ref: IssueRef, refresh = false): Promise<{ comments: IssueCommentItem[] }> {
  return apiFetch<{ comments: IssueCommentItem[] }>(
    `/api/forge/issue/comments?url=${encodeURIComponent(ref.url)}${refresh ? "&refresh=1" : ""}`,
  );
}

/* ------------------------------------------------------------ discussions */

export interface DiscussionRef {
  forge: "github" | string;
  host: string;
  owner: string;
  repo: string;
  number: number;
  url: string;
}

export interface DiscussionListItem {
  ref: DiscussionRef;
  title: string;
  state: string;
  category?: string;
  author?: string;
  answered?: boolean;
  labels?: string[];
  updated_at?: string;
}

export interface DiscussionDetail {
  ref: DiscussionRef;
  title: string;
  body?: string;
  state: string;
  category?: string;
  author?: string;
  labels?: string[];
  answered?: boolean;
  answer_chosen_at?: string;
  answer_chosen_by?: string;
  created_at?: string;
  updated_at?: string;
  closed_at?: string;
  fetched_at: string;
}

export interface DiscussionCommentItem {
  id?: string;
  author: string;
  body: string;
  url?: string;
  created_at?: string;
  is_answer?: boolean;
  replies?: DiscussionCommentItem[];
  replies_total_count?: number;
}

export type DiscussionStateFilter = IssueStateFilter;

export function fetchForgeDiscussions(
  cwd: string,
  state: DiscussionStateFilter,
  refresh = false,
): Promise<{
  repo: { forge: string; host: string; owner: string; name: string } | null;
  discussions: DiscussionListItem[];
  disabled: boolean;
  error: string;
}> {
  const q = new URLSearchParams({ cwd, state });
  if (refresh) q.set("refresh", "1");
  return apiFetch(`/api/forge/discussions?${q.toString()}`);
}

export function fetchDiscussion(ref: DiscussionRef, refresh = false): Promise<DiscussionDetail> {
  return apiFetch<DiscussionDetail>(`/api/forge/discussion?url=${encodeURIComponent(ref.url)}${refresh ? "&refresh=1" : ""}`);
}

export function fetchDiscussionComments(
  ref: DiscussionRef,
  refresh = false,
): Promise<{ comments: DiscussionCommentItem[]; total?: number }> {
  return apiFetch<{ comments: DiscussionCommentItem[]; total?: number }>(
    `/api/forge/discussion/comments?url=${encodeURIComponent(ref.url)}${refresh ? "&refresh=1" : ""}`,
  );
}

export function trackForgePR(cwd: string, url: string, sessionId = ""): Promise<{ ok: boolean; ref: PRRef }> {
  return apiFetch("/api/forge/pulls/track", {
    method: "POST",
    body: JSON.stringify({ cwd, url, session_id: sessionId }),
  });
}

export function dismissForgePR(cwd: string, url: string, sessionId = ""): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pulls/dismiss", {
    method: "POST",
    body: JSON.stringify({ cwd, url, session_id: sessionId }),
  });
}

export function fetchPRDiff(pr: PRRef, refresh = false): Promise<{ diff: string }> {
  return apiFetch<{ diff: string }>(`/api/forge/pr/diff?url=${encodeURIComponent(pr.url)}${refresh ? "&refresh=1" : ""}`);
}

export function fetchPRComments(pr: PRRef, refresh = false): Promise<{ comments: PRCommentItem[] }> {
  return apiFetch<{ comments: PRCommentItem[] }>(`/api/forge/pr/comments?url=${encodeURIComponent(pr.url)}${refresh ? "&refresh=1" : ""}`);
}

export function forgePRReady(pr: PRRef): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pr/ready", { method: "POST", body: JSON.stringify({ url: pr.url }) });
}

export function forgePRMerge(
  pr: PRRef,
  opts: { headSha: string; method: string; auto?: boolean; deleteBranch?: boolean },
): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pr/merge", {
    method: "POST",
    body: JSON.stringify({
      url: pr.url,
      head_sha: opts.headSha,
      method: opts.method,
      auto: opts.auto ?? false,
      delete_branch: opts.deleteBranch ?? false,
    }),
  });
}

export function restoreConversationWorktree(
  id: string,
  mode: "restore" | "leave",
): Promise<{ ok: boolean; cwd: string }> {
  return apiFetch("/api/session/worktree", {
    method: "POST",
    body: JSON.stringify({ id, mode }),
  });
}

export function checkoutGitBranch(cwd: string, branch: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/checkout", {
    method: "POST",
    body: JSON.stringify({ cwd, branch }),
  });
}

export function fetchGitRemoteRefs(cwd: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/git/fetch", { method: "POST", body: JSON.stringify({ cwd }) });
}

export function deleteGitRemoteBranch(
  cwd: string,
  opts: { ref?: string; pruneAll?: boolean; remote?: string } = {},
): Promise<{ ok: boolean; deleted_remote?: boolean; pruned?: boolean; pruned_local_refs?: number }> {
  return apiFetch("/api/git/remote-branch/delete", {
    method: "POST",
    body: JSON.stringify({
      cwd,
      ref: opts.ref ?? "",
      prune_all: opts.pruneAll ?? false,
      remote: opts.remote ?? "",
    }),
  });
}

export function fetchPRSnapshot(pr: PRRef, refresh = false): Promise<PRSnapshot> {
  return apiFetch<PRSnapshot>(`/api/forge/pr?url=${encodeURIComponent(pr.url)}${refresh ? "&refresh=1" : ""}`);
}

export interface ViewerPR {
  ref: PRRef;
  title: string;
  state: string;
  draft: boolean;
  author?: string;
  updated_at?: string;
}

export type ViewerFilter = "review-requested" | "authored" | "involved";

export function fetchViewerPRList(
  forgeKind: "github" | "gitlab",
  filter: ViewerFilter,
  refresh = false,
): Promise<{ pulls: ViewerPR[] }> {
  const q = new URLSearchParams({ forge: forgeKind, filter });
  if (refresh) q.set("refresh", "1");
  return apiFetch(`/api/forge/viewer-list?${q.toString()}`);
}

export function fetchViewerIssueList(
  forgeKind: "github" | "gitlab",
  filter: ViewerFilter,
  refresh = false,
): Promise<{ issues: IssueListItem[] }> {
  const q = new URLSearchParams({ forge: forgeKind, filter });
  if (refresh) q.set("refresh", "1");
  return apiFetch(`/api/forge/viewer-issues?${q.toString()}`);
}

export function fetchViewerDiscussionList(
  forgeKind: "github" | "gitlab",
  filter: ViewerFilter,
  refresh = false,
): Promise<{ discussions: DiscussionListItem[] }> {
  const q = new URLSearchParams({ forge: forgeKind, filter });
  if (refresh) q.set("refresh", "1");
  return apiFetch(`/api/forge/viewer-discussions?${q.toString()}`);
}

export function forgePRState(pr: PRRef, action: "draft" | "close" | "reopen"): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pr/state", {
    method: "POST",
    body: JSON.stringify({ url: pr.url, action }),
  });
}

export function forgePRAutoMerge(
  pr: PRRef,
  opts: { enable: boolean; method?: string; headSha?: string },
): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pr/auto-merge", {
    method: "POST",
    body: JSON.stringify({ url: pr.url, enable: opts.enable, method: opts.method ?? "squash", head_sha: opts.headSha ?? "" }),
  });
}

export function forgePRUpdateBranch(pr: PRRef, headSha: string): Promise<{ ok: boolean }> {
  return apiFetch("/api/forge/pr/update-branch", {
    method: "POST",
    body: JSON.stringify({ url: pr.url, head_sha: headSha }),
  });
}

export interface PRCommitItem {
  oid: string;
  message_headline: string;
  author_name?: string;
  authored_date?: string;
}

export function fetchPRCommits(pr: PRRef): Promise<{ commits: PRCommitItem[] }> {
  return apiFetch(`/api/forge/pr/commits?url=${encodeURIComponent(pr.url)}`);
}

export function fetchPRCommitDiff(pr: PRRef, sha: string): Promise<{ diff: string }> {
  return apiFetch(`/api/forge/pr/commit-diff?url=${encodeURIComponent(pr.url)}&sha=${encodeURIComponent(sha)}`);
}
