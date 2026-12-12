package gateway

import (
	"context"
	"log"
	"time"

	"ccweb/backend/internal/usagestat"
)

// usageScanInterval 是定时扫描的周期。
//
// **不做实时记账**（作者明确要求）：用量是「事后统计」，15 分钟一次足够——
// 界面上还有「立即统计」按钮，用户等不及可以自己点。
//
// 周期只决定「新产生的用量最多多久之后出现在界面上」，**不决定统计准不准**：
// 桶按 UTC 整点存，扫描把每一行按它自己的 timestamp 归到对应小时，所以一轮扫描
// 不管隔多久跑，补进来的数都落在正确的小时里。曾经把「最近一小时的用量少了一截」
// 当成周期问题，其实那是 `Store.Query` 右端裁剪用了 `>=` 的 bug（`to = 现在`
// 时把当前小时整桶丢掉，已修，回归用例见 usagestat.TestQueryIncludesCurrentHour）。
// 把周期调到 1 小时也「补」不回那个损失，只会让界面更晚看到新数据。
const usageScanInterval = 15 * time.Minute

// StartUsageScanLoop 起一个后台循环，定期扫描转录计入账本。
//
// 启动时**立刻扫一轮**（首次是 1.46GB / 3.8 秒的全扫，之后都是增量），
// 但不等它跑完就返回：装配层接着去监听端口，不能因为统计把启动卡住。
func (s *Server) StartUsageScanLoop(ctx context.Context) {
	if s.d.Usage == nil {
		return
	}
	t := time.NewTicker(usageScanInterval)
	defer t.Stop()
	s.ScanUsageAsync()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.ScanUsageAsync()
		}
	}
}

// ScanUsageAsync 在后台扫一轮；已有一轮在跑时直接返回。
//
// 去重是必需的：定时器、页面上的「立即统计」、刚打开开关这三条路径都会调用它，
// 而首次全扫要几秒——叠两遍只是把同样的文件读两遍。
func (s *Server) ScanUsageAsync() {
	if s.d.Usage == nil {
		return
	}
	s.usageMu.Lock()
	if s.usageScanning {
		s.usageMu.Unlock()
		return
	}
	s.usageScanning = true
	s.usageStatus.Running = true
	s.usageMu.Unlock()

	go func() {
		res, err := s.d.Usage.Scan(s.d.HistoryDir)
		s.usageMu.Lock()
		s.usageScanning = false
		s.usageStatus.Running = false
		s.usageStatus.At = time.Now()
		if err != nil {
			s.usageStatus.Error = err.Error()
			log.Printf("usagestat: 扫描失败: %v", err)
		} else {
			s.usageStatus.Error = ""
			s.usageStatus.Files = res.Files
			s.usageStatus.Messages = res.Messages
		}
		s.usageMu.Unlock()
	}()
}

// ScanUsageNow 同步扫一轮（测试用：断言扫完立刻能查到）。
func (s *Server) ScanUsageNow() (usagestat.ScanResult, error) {
	return s.d.Usage.Scan(s.d.HistoryDir)
}
