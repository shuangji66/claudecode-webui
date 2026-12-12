package main

import (
	"context"
	"errors"
	"log"
	"time"

	"ccweb/backend/internal/claudebin"
)

// claudeUpdateInterval 是后台检查新版本的间隔。
const claudeUpdateInterval = time.Hour

// claudeUpdateCheckTimeout 限制一次 registry 查询：国内镜像通常几秒，
// 但拉的是 600KB packument，卡住的连接不能把 tick 占死。
const claudeUpdateCheckTimeout = 30 * time.Second

// updateChecker 只暴露「查一次 registry」；网关不参与定时策略，测试也不碰网络。
type updateChecker interface {
	Check(ctx context.Context) (claudebin.CheckResult, error)
}

// updateNotifier 是推送出口（网关的系统通道广播）。
type updateNotifier interface {
	BroadcastClaudeUpdate()
}

// maintainer 是「一轮版本维护」的入口（切到已装最新 + 清理旧版）。
type maintainer interface {
	// 参数 force 表示「人工触发的这一轮」：无事可做时不落账，但强制时
	// 也要落一条说明「为什么没动」。
	HandleClaudeMaintenance(force bool) error
}

// installer 是自动安装的入口：只负责「把已知道的最新版装上」，不参与切换决策。
type installer interface {
	StartInstall(version, source string) error
}

// autoInstallGate 回答「现在要不要自动装最新版」。
//
// 拆成函数而不是直接读 Manager，是为了让测试能精确地控制「开关 + 有没有可装版本」，
// 不用去拼一个真实 registry。
type autoInstallGate func() (version string, want bool)

// startClaudeMaintenanceWatch 周期性跑版本维护与自动安装。
//
// 与「检查更新」分开一个 ticker、但同一条链路：更新检查负责「registry 有没有新版」，
// 这里负责「已装的要不要切 / 旧的要不要清 / 开了自动安装就把新版装上」。
// 两个 ticker 都是 1 小时，维护这一路启动后先等一个周期再动手——
// 启动瞬间去删目录、切版本，会让「刚重启完」的用户看到一个自己没要求的变动。
func startClaudeMaintenanceWatch(ctx context.Context, m maintainer, gate autoInstallGate, inst installer, interval time.Duration, logger *log.Logger) {
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if inst != nil && gate != nil {
					if version, want := gate(); want && version != "" {
						if err := inst.StartInstall(version, ""); err != nil && !errors.Is(err, claudebin.ErrInstalled) {
							logger.Printf("自动安装 claude %s 失败: %v", version, err)
						}
					}
				}
				if m == nil {
					continue
				}
				if err := m.HandleClaudeMaintenance(false); err != nil {
					logger.Printf("版本维护失败: %v", err)
				}
			}
		}
	}()
}

// startClaudeUpdateWatch 启动后台检查：启动即查一次，之后每 interval 一次。
//
// 检查走面板里选中的下载源（claudebin.Check 内部按 source 取 registry），
// 与「设置 → 部署 → 检查更新」完全等价，只是不需要人工触发。有新版时由
// notify 推给系统通道，前端据此刷新状态并点亮侧栏的更新提示。
//
// 失败只记日志、不推送：内网/离线是常态，一次探测失败不该变成界面上的红条。
func startClaudeUpdateWatch(ctx context.Context, check updateChecker, notify updateNotifier, interval time.Duration, logger *log.Logger) {
	run := func() {
		cctx, cancel := context.WithTimeout(ctx, claudeUpdateCheckTimeout)
		defer cancel()
		if _, err := check.Check(cctx); err != nil {
			// 退出时 ctx 被取消会让在途请求报 context canceled，那不是故障。
			if ctx.Err() == nil {
				logger.Printf("检查 claude 更新失败: %v", err)
			}
			return
		}
		notify.BroadcastClaudeUpdate()
	}
	go func() {
		// 启动即查：面板首屏就该知道有没有新版，不必等第一个 tick。
		run()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()
}
