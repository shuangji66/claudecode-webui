package main

import (
	"ccweb/backend/internal/claudebin"
	"ccweb/backend/internal/claudeid"
	"ccweb/backend/internal/config"
)

// wireSubcommandClaudeIdentity 给 MCP 子命令进程接上 Claude Code 身份头的版本来源。
//
// 子命令（mcp-web / mcp-image）是每个会话一个的独立进程，不经过 main 的装配，
// 拿不到 claudeMgr；只能只读版本目录的 state.json（不能调 claudebin.Open——
// Open 会 persist 写盘）。
func wireSubcommandClaudeIdentity() {
	dir := config.Load(version).ClaudeVersions
	claudeid.SetVersionSource(func() string { return claudebin.ActiveVersion(dir) })
}
