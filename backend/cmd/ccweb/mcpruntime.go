// 内置增强 MCP（ccweb mcp-ccweb）的 runtime_list / runtime_register 工具实现。
//
// 分工（为什么这么拆）：
//   - **模型用 Bash 下载/安装到暂存目录**（如 /tmp/ccweb-rt-<name>/payload）：下载、
//     解压、npm postinstall 都在 claude 自己的命令沙箱与权限规则里跑，不把无沙箱的
//     下载执行挪进主进程；
//   - **runtime_register 只把备好的目录交给主进程落位**：走 can_use_tool 审批卡
//     （不在 ccwebAllowedTools 预放行名单里），用户批准后由主进程复制进
//     <RuntimeDir>/custom/<name>/<version>/、修 shebang、切 custom/bin 软链。
//   - MCP 子进程本身不碰运行时目录，只通过本机 unix socket 调主进程内部 RPC
//     （与 mcp-terminal 同一套模式）。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"ccweb/backend/internal/config"
)

// runtimeRegisterHint 追加进 ccweb MCP instructions，把「备货规矩」一次讲清，
// 避免模型把文件直接下到只读的 custom 目录、或只装不说路径。
const runtimeRegisterHint = "\n\n" +
	"**第三方命令行运行时（runtime_list / runtime_register）**：用户需要某个 CLI 工具（如 ffmpeg、ruff、prettier、jq 等），" +
	"且工作区内局部安装不够用、设置 → 运行时的内置托管项里没有时：\n" +
	"1. 先调 `runtime_list`（已预放行）查内置底座（托管 node/npm、python、uv 的路径与可用性）和已注册的自定义命令，别重复装；" +
	"Node/Python/uv 底座未装时先告诉用户去「设置 → 运行时」安装内置底座，或用静态二进制替代。\n" +
	"2. 用 Bash 把工具备好到一个全新的暂存目录（如 `/tmp/ccweb-rt-<name>/payload`），**不要直接写 ccweb 的运行时目录**（沙箱里只读）：\n" +
	"   - url 来源：下载到 `/tmp/ccweb-rt-<name>/dl` 后用 `sha256sum` 核对摘要再解压进 `payload`（裸二进制直接放进 `payload/bin/` 并 `chmod +x`）；\n" +
	"   - npm 包：用 runtime_list 返回的托管 npm 执行 `npm install --prefix <payload> --cache /tmp/ccweb-rt-npm-cache --registry https://registry.npmmirror.com <pkg>@<精确版本>`（严禁 latest 或 ^/~ 范围），" +
	"命令入口是 `<payload>/node_modules/.bin/<cmd>`；\n" +
	"   - pypi 包：用托管 uv 执行 `UV_CACHE_DIR=/tmp/ccweb-rt-uv-cache uv venv <payload> && UV_CACHE_DIR=/tmp/ccweb-rt-uv-cache uv pip install --python <payload>/bin/python3 <pkg>==<精确版本>`（固定阿里云镜像），" +
	"命令入口是 `<payload>/bin/<cmd>`，**绝不装进 python office-venv**。\n" +
	"3. 备好并亲自用 `--version` 或 `-V` 在 staging 里验证能跑后，调 `runtime_register`（会弹审批给用户看来源、版本与命令名）：" +
	"传 `name`（小写字母/数字/连字符）、精确 `version`、`description`（必填，一句话写清它是什么，会显示在设置页）、`source_type`（url/npm/pypi/other）、`source_ref`（原始 URL 或 pkg@版本）、`staging_dir`（payload 绝对路径）与 `bins`（[{name, path}]，path 相对 staging_dir）。\n" +
	"4. 升级/重装同一个工具直接再次调 `runtime_register`（新版本号自动替换并清旧目录；同版本覆盖需 `force=true`），不需要用户在面板点删除——面板自定义区只有删除按钮。" +
	"注册成功后**本轮直接用返回的绝对路径执行命令**；新建会话起已自动进 PATH（排在托管 node/python 之后）。"

func runtimeToolDefs() []map[string]any {
	return []map[string]any{
		{
			"name": "runtime_list",
			"description": "列出运行时状态（只读、免审批）：内置托管运行时（Node/Python/浏览器/Office/字体/沙箱）的就绪与版本、" +
				"托管 node/npm/python/uv 的绝对路径与 npm/pypi 镜像地址，以及已注册的自定义命令行运行时（版本、说明、来源、命令绝对路径）。" +
				"装第三方命令行工具前先调它查重并确认底座可用。",
			"inputSchema": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{},
				"additionalProperties": false,
			},
		},
		{
			"name": "runtime_register",
			"description": "把已经用 Bash 下载并验证好的命令行工具目录落位注册为自定义运行时（**需用户审批**；本工具只搬运与登记，不负责下载）。" +
				"调用前必须先用 Bash 把文件备进暂存目录（如 /tmp/ccweb-rt-<name>/payload，绝不要直接写 ccweb 运行时目录）并在暂存目录里跑通验证。" +
				"同名新版本会自动替换并清理旧版本；同名同版本默认报错，确需重装传 force=true。" +
				"注册后返回每个命令的绝对路径，本轮请用绝对路径执行；新会话起已加入 PATH 末尾。" +
				"完整下载备货规范见本服务 instructions。",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":        map[string]any{"type": "string", "description": "工具名（小写字母或数字开头，仅 [a-z0-9-]，最长 64），如 ffmpeg、ruff"},
					"version":     map[string]any{"type": "string", "description": "精确版本号（如 7.1.1、0.14.0），禁止 latest 或范围写法"},
					"description": map[string]any{"type": "string", "description": "必填：一句话说明这个运行时是什么/给谁用（≤200 字），原样显示在「设置 → 运行时」"},
					"source_type": map[string]any{"type": "string", "enum": []string{"url", "npm", "pypi", "other"}, "description": "来源类型：url 直链 / npm 包 / pypi 包 / other 其它"},
					"source_ref":  map[string]any{"type": "string", "description": "来源引用：下载 URL、npm 的 pkg@version 或 pypi 的 pkg==version，便于界面展示与追溯"},
					"staging_dir": map[string]any{"type": "string", "description": "Bash 备好的暂存目录绝对路径（如 /tmp/ccweb-rt-<name>/payload），会复制进托管目录，原目录不会被删除"},
					"force":       map[string]any{"type": "boolean", "description": "同名同版本已存在时是否强制覆盖重装，默认 false"},
					"bins": map[string]any{
						"type":     "array",
						"minItems": 1,
						"maxItems": 64,
						"items": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"required":             []string{"name", "path"},
							"properties": map[string]any{
								"name": map[string]any{"type": "string", "description": "对外暴露的命令名（如 ffmpeg、ruff）；不得抢占 node/npm/python3/pip/uv/bwrap 等内置底座名"},
								"path": map[string]any{"type": "string", "description": "相对 staging_dir 的可执行文件路径（如 bin/ruff、node_modules/.bin/prettier）"},
							},
						},
						"description": "要注册成命令的文件清单（只把这些软链到 custom/bin，绝不整目录加进 PATH）",
					},
				},
				"required":             []string{"name", "version", "description", "source_type", "staging_dir", "bins"},
				"additionalProperties": false,
			},
		},
	}
}

// postInternalRuntime 通过主进程 unix socket 调内部运行时接口。
// 与 mcp-terminal 一致：只走 unix socket 通道 + Bearer AuthToken。
func postInternalRuntime(ctx context.Context, path string, body any, out any) error {
	cfg := config.Load(version)
	if strings.TrimSpace(cfg.AdminSock) == "" {
		return errors.New("无法确定主进程 unix socket（CCWEB_ADMIN_SOCK 为空）")
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 5 * time.Second}
			return d.DialContext(ctx, "unix", cfg.AdminSock)
		},
		Proxy: nil,
	}
	defer transport.CloseIdleConnections()
	base := "http://unix" + strings.TrimRight(cfg.BaseURL, "/")
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	}
	// 注册是本地目录复制（几十 MB ~ 几百 MB），给 120 秒绰绰有余。
	client := &http.Client{Transport: transport, Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连接主进程失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var payload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			return errors.New(payload.Error)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析响应失败: %w", err)
		}
	}
	return nil
}

func runtimeListTool() toolContent {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var payload map[string]any
	if err := postInternalRuntime(ctx, "/api/internal/runtimes/list", map[string]any{}, &payload); err != nil {
		return errResult("查询运行时状态失败: " + err.Error())
	}
	pretty, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return errResult("序列化结果失败: " + err.Error())
	}
	return okResult(string(pretty))
}

func runtimeRegisterTool(raw json.RawMessage) toolContent {
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return errResult("参数解析失败: " + err.Error())
	}
	// 参数原样交给后端 normalizeRequest 校验（后端是权威校验方，两边规则只有一份）。
	ctx, cancel := context.WithTimeout(context.Background(), 125*time.Second)
	defer cancel()
	var view struct {
		Name        string   `json:"name"`
		Version     string   `json:"version"`
		Description string   `json:"description"`
		Commands    []string `json:"commands"`
	}
	if err := postInternalRuntime(ctx, "/api/internal/runtimes/register", args, &view); err != nil {
		return errResult("注册运行时失败: " + err.Error())
	}
	cmdLines := make([]string, 0, len(view.Commands))
	for _, p := range view.Commands {
		cmdLines = append(cmdLines, "  - "+p)
	}
	return okResult(fmt.Sprintf(
		"已注册自定义运行时 %s@%s（%s）。\n可直接执行的命令绝对路径（本轮请用这些路径调用）：\n%s\n"+
			"说明：命令软链也已放进 %s（custom/bin 已加入新会话 PATH 末尾）；旧版本已清理。",
		view.Name, view.Version, view.Description, strings.Join(cmdLines, "\n"),
		filepath.Join(config.Load(version).RuntimeDir, "custom", "bin")))
}
