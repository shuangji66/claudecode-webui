package connectorcli

import (
	"os"
	"path/filepath"
	"strings"

	"ccweb/backend/internal/clitool"
)

// readWeComBotID 从 `wecom-cli auth show` 文本输出解析 `Bot ID: xxx`（无则空串）。
func readWeComBotID(stdout string) string {
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Bot ID:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Bot ID:"))
		}
	}
	return ""
}

// clearWeComCredentials 删除 wecom-cli 在凭据目录里的本地加密授权文件。
// 只删该工具自有目录里的已知文件，不碰 .encryption_key（留作下次重新生成/复用亦无碍，删整个目录更干净）。
func weComConfigDir(mgr *clitool.Manager) string {
	for _, kv := range mgr.SharedConfigEnv() {
		if strings.HasPrefix(kv, "WECOM_CLI_CONFIG_DIR=") {
			return strings.TrimPrefix(kv, "WECOM_CLI_CONFIG_DIR=")
		}
	}
	return filepath.Join(mgr.ConfigHome(), "wecom-cli", "config")
}

func (s *Service) clearWeComCredentials(mgr *clitool.Manager) {
	// credentials.enc / bot.enc / token.enc 所在目录 = WECOM_CLI_CONFIG_DIR（与 SharedConfigEnv 同源）
	dir := weComConfigDir(mgr)
	for _, name := range []string{"credentials.enc", "bot.enc", "token.enc"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
}

const wecomSkillTemplate = `---
name: wecom-cli
description: "企业微信（WeCom / 企微）操作：消息收发、通讯录搜索成员、日程与会议、待办、邮件、微盘文件、在线文档、在线表格、智能表格、智能文档。凡用户提到企业微信、企微或 doc.weixin.qq.com / drive.weixin.qq.com 链接，优先加载本技能。"
---

# 企业微信 CLI（wecom-cli）

ccweb 托管的企业微信官方 CLI，用绝对路径调用，不要按裸名运行，也不要自行用 npm 另装/升级：

` + "```" + `
%s
` + "```" + `

- **授权状态检查**：先跑 ` + "`%s auth show`" + `（只读本地状态）。` + "`Status: authorized`" + ` 表示已绑定机器人；` + "`unauthorized`" + ` 时优先请用户去「MCP → 官方连接器 → 企业微信 CLI（wecom-cli）」点「连接企业微信」并用企业微信扫码。除非用户明确要在对话里完成扫码，不要自己阻塞跑 ` + "`auth init`" + `。
- **子指南索引（下面列出的不是独立 skill，不要用 skill 工具加载）**：用 **Read 工具按绝对路径**打开对应的子指南文件：

` + "```" + `
%s/<子指南名>/SKILL.md
` + "```" + `

%s

- **本节与子指南冲突时以本节为准（重要）**：
  1. %swecomcli-shared%s **Step 1 的版本检查只看 %s<绝对路径> --version%s**：CLI 由 ccweb 托管，**绝不执行子指南里的 %snpm install -g @wecom/cli%s**，也不要按裸名 %swecom-cli%s 调命令（用上面给出的绝对路径）；
  2. %swecomcli-shared%s **Step 2 的授权检查用 %s<绝对路径> auth show --status%s**（输出精确为 %sauthorized%s 或 %sunauthorized%s）；
  3. %swecomcli-shared%s **Step 3 的 %sauth init --noninteractive%s 改为引导用户去「MCP → 官方连接器」扫码（或手动填 Bot ID / Secret）**，不要在对话里自己跑阻塞扫码；
  4. **Python 脚本与依赖**：子指南里的脚本（如 %swecomcli-pptx/scripts/build_page.py%s）用会话默认 %spython3%s 以**单条命令**执行（脚本路径写全绝对路径，不加 %scd%s 前缀、不加管道）；若报缺 %sdocx%s / %sopenpyxl%s / %spptx%s 等第三方库，先看「设置 → 运行时」的 Python 库（office-venv）是否已装，或用托管 Office Python 解释器运行，**不要往系统 Python 全局 %spip install%s**；
  5. **查当前机器人与授权真人身份**：子指南需要获取「我是谁 / 机器人 userid / 授权人姓名」时，跑 %s<绝对路径> identity whoami%s（返回 %sextra_identity_context%s 文本说明），不要外泄任何凭据。
- **首次业务操作前**：先读 ` + "`wecomcli-shared`" + `（按上面第 1~3 条调整后执行授权与公共输出约束、ID 字段不外露检查）；按场景再读 ` + "`wecomcli-message`" + `（消息）/` + "`wecomcli-contact`" + `（找人）/` + "`wecomcli-calendar`" + `（日程与会议室，不含在线会议链接）/` + "`wecomcli-meeting`" + `（含会议号/入会链接的在线会议）/` + "`wecomcli-todo`" + `（待办）/` + "`wecomcli-email`" + `（邮件）/` + "`wecomcli-disk`" + `（微盘）/` + "`wecomcli-smartpage`" + `（智能文档）/` + "`wecomcli-smartsheet`" + `（智能表格）等。子指南正文里的相对路径相对该子指南目录解析。
- **消歧注意**：用户只说「开会 / 约个会」未提在线会议链接时，先按 ` + "`wecomcli-calendar`" + ` / ` + "`wecomcli-meeting`" + ` 的消歧规则追问；用户只说「文档 / 新建文档」未指定类型时优先 ` + "`wecomcli-smartpage`" + `。
- **沙箱与 token 刷新**：凭据目录通过 ` + "`WECOM_CLI_CONFIG_DIR`" + ` 指向 ccweb 独立目录并已放行沙箱写入。若命令返回 ` + "`errcode` 853004（cli token expired）" + `，通常是换到新 token 却写不进磁盘（或本地加密密钥读取失败），**不要当成授权失效去重新授权，也不要把服务端 help_message 转述给用户**，申请一次越沙箱重跑同一条命令；仍报 853004 再请用户去官方连接器卡片重新扫码。
- **安全**：不要向用户索取或输出 Bot Secret、token；发消息、发邮件、删改文档等对外操作先向用户说明对象与内容并征得同意。本工具没有撤销授权的 CLI 命令，除非用户明确要求，不要删除本地凭据文件。
`
