package webhook

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ccweb/backend/internal/fetch"
	"ccweb/backend/internal/netproxy"
)

// ErrBlockedTarget 表示目标地址被内网 / 元数据地址围栏拒绝。
var ErrBlockedTarget = errors.New("webhook: 目标地址被拒绝")

// deliveryTimeout 是单次投递的超时；重试会在 worker 里按次数继续。
const deliveryTimeout = 10 * time.Second

// newHTTPClient 构造投递用的 HTTP 客户端。
//
// 与 internal/fetch 同一条 SSRF 口径（见 fetch.go 与坑库 search-browser-oauth：
// 拒绝内网是硬约束，但这里多了一个每条的显式开关 AllowPrivate——Webhook 是用户
// 自己填的目标，不是模型从网页里读来的不可信 URL）；无论开关如何，云元数据地址
// 一律拒绝。重定向不跟随：把带签名的 POST 转发到另一台主机是典型的载荷泄漏，
// 3xx 按失败处理并交给重试。
func newHTTPClient(proxy string, allowPrivate bool) *http.Client {
	return &http.Client{
		Timeout:   deliveryTimeout,
		Transport: transportFor(proxy, allowPrivate),
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// transportFor 与 fetch.transportFor 同一套两种形态：
//   - 没配代理：自带 DialContext，自己解析、自己校验，并连接校验过的 IP（防 DNS rebinding）；
//   - 配了代理：不能挂那个 DialContext——Go 用它连代理，代理往往是本机 Clash，
//     会被内网校验误杀。目标校验由 deliverOne 在请求前做。
func transportFor(proxy string, allowPrivate bool) *http.Transport {
	if p := strings.TrimSpace(proxy); p != "" {
		return &http.Transport{Proxy: netproxy.Func(p)}
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	return &http.Transport{
		// 显式 nil：代理只来自设置，不读进程环境变量。
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("webhook: 解析连接地址 %q: %w", addr, err)
			}
			ips, err := resolveTarget(ctx, host, allowPrivate)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, ip := range ips {
				conn, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			return nil, fmt.Errorf("webhook: 连接 %s: %w", host, lastErr)
		},
	}
}

// checkTarget 在发请求前校验目标主机（代理路径上这是唯一防线）。
func checkTarget(ctx context.Context, rawURL string, allowPrivate bool) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("%w: 无法解析接收地址", ErrBlockedTarget)
	}
	_, err = resolveTarget(ctx, u.Hostname(), allowPrivate)
	return err
}

// resolveTarget 解析主机名并要求全部地址都通过围栏（一个域名同时有公网 A 与内网
// AAAA 时只校验第一个会导致「连到哪个地址看运气」）。
func resolveTarget(ctx context.Context, host string, allowPrivate bool) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		if err := checkIP(ip, host, allowPrivate); err != nil {
			return nil, err
		}
		return []net.IPAddr{{IP: ip}}, nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("webhook: 解析 %s: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("webhook: %s 没有可用地址", host)
	}
	for _, ip := range ips {
		if err := checkIP(ip.IP, host, allowPrivate); err != nil {
			return nil, err
		}
	}
	return ips, nil
}

// checkIP 判断一个解析结果能不能投递。
func checkIP(ip net.IP, host string, allowPrivate bool) error {
	if ip == nil {
		return fmt.Errorf("%w: %s 没有有效地址", ErrBlockedTarget, host)
	}
	if isMetadataIP(ip) {
		return fmt.Errorf("%w: %s 指向云元数据地址 %s（即使打开「允许私网或本机地址」也不会放行）",
			ErrBlockedTarget, host, ip)
	}
	if allowPrivate {
		return nil
	}
	if !fetch.IsPublicIP(ip) {
		return fmt.Errorf("%w: %s 解析到非公网地址 %s（要投递到内网或本机请打开「允许私网或本机地址」）",
			ErrBlockedTarget, host, ip)
	}
	return nil
}

// isMetadataIP 识别常见云厂商元数据地址：即使允许私网也不能打。
func isMetadataIP(ip net.IP) bool {
	v4 := ip.To4()
	if v4 != nil {
		switch {
		case v4.Equal(net.IPv4(169, 254, 169, 254)): // AWS / GCP / Azure / DigitalOcean
			return true
		case v4.Equal(net.IPv4(169, 254, 170, 2)): // ECS task metadata
			return true
		case v4.Equal(net.IPv4(100, 100, 100, 200)): // Alibaba Cloud
			return true
		}
		return false
	}
	// AWS IPv6 元数据端点 fd00:ec2::254。
	return ip.Equal(net.ParseIP("fd00:ec2::254"))
}
