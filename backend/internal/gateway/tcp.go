package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"ccweb/backend/internal/authz"
	"ccweb/backend/internal/settings"
)

// tcpState 是 TCP 直连通道的监听状态。
//
// 端口来自设置（默认 3141），可以在运行期改：新端口先 bind 成功，才切换过去，
// 所以「端口被占用 / 权限不足」不会把已经在用的入口弄丢。
type tcpState struct {
	mu sync.Mutex
	// ln 是当前正在接受的 listener；nil 表示没有在监听。
	ln net.Listener
	// srv 是当前 listener 对应的 http.Server；关闭端口访问时要连活动连接一起断开。
	srv *http.Server
	// retired 是换端口时留下的旧 http.Server：旧连接还挂在上面，
	// 关闭端口访问时要一并 Close（只关 listener 的话这些页面会继续可用）。
	retired []*http.Server
	// port 是当前正在监听的端口（不是设置里的目标端口）。
	port int
	// lastErr 是最近一次 bind 失败的原因；成功后清空。
	lastErr string

	// conns 按 http.Server 记录已 hijack 的 TCP WebSocket 底层连接：
	// http.Server.Close() 不会关闭 StateHijacked 连接，关闭端口访问时必须显式关掉它们，
	// 且只关属于旧 srv 的连接，避免 StopTCPGracefully 延迟期间重开的新连接被误杀。
	conns   map[*http.Server]map[net.Conn]struct{}
	connsMu sync.Mutex
}

// configuredTCPPort 返回设置里要求的 TCP 端口。
func (s *Server) configuredTCPPort() int {
	port := settings.DefaultTCPPort
	if s.d.Settings != nil {
		if v := s.d.Settings.Get().TCPPort; v > 0 {
			port = v
		}
	}
	return port
}

// TCPStatus 返回正在监听的端口、是否在监听，以及最近一次绑定失败的原因。
// 供 /api/info 给「设置 → 访问」展示真实状态。
func (s *Server) TCPStatus() (port int, listening bool, errText string) {
	s.tcp.mu.Lock()
	defer s.tcp.mu.Unlock()
	return s.tcp.port, s.tcp.ln != nil, s.tcp.lastErr
}

// ListenTCP 在指定端口上（重新）监听 HTTP 服务。
//
// 关键取舍：先 bind 新端口，成功后才关掉旧 listener。端口冲突或权限不足时
// 旧入口继续可用，用户还能从设置页改回去；失败原因记进 TCPStatus。
// 只关 listener、不关旧 http.Server：已经打开的页面与 WebSocket 不因为换端口
// 被踢下线（旧连接自然结束），旧 server 记进 retired 等关闭端口访问时统一清理。
func (s *Server) ListenTCP(port int) error {
	if !settings.ValidTCPPort(port) {
		return fmt.Errorf("gateway: TCP 端口 %d 越界（%d–%d）", port, settings.MinTCPPort, settings.MaxTCPPort)
	}
	addr := net.JoinHostPort(s.d.Cfg.TCPHost, strconv.Itoa(port))
	// 只监听 IPv4：Go 的 "tcp" 在双栈宿主上会绑 [::] 并接受 IPv6 连接
	// （连 CCWEB_TCP_HOST=0.0.0.0 都会以 IPV6_V6ONLY=0 双栈监听），
	// 端口访问是明文 HTTP，不应意外暴露到公网 IPv6。
	// 显式给了 IPv6 主机时才用 "tcp"，否则一律强制 "tcp4"。
	network := "tcp4"
	if strings.Contains(s.d.Cfg.TCPHost, ":") {
		network = "tcp"
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		s.tcp.mu.Lock()
		s.tcp.lastErr = err.Error()
		s.tcp.mu.Unlock()
		return fmt.Errorf("gateway: 监听 TCP %s: %w", addr, err)
	}
	var srv *http.Server
	srv = &http.Server{
		Handler:           s.TCPHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, _ net.Conn) context.Context {
			// 记录连接所属的 *http.Server，关闭旧 server 时只断它的 WS 连接。
			return context.WithValue(ctx, tcpServerKey{}, srv)
		},
	}

	s.tcp.mu.Lock()
	oldLn, oldSrv := s.tcp.ln, s.tcp.srv
	s.tcp.ln = ln
	s.tcp.srv = srv
	s.tcp.port = port
	s.tcp.lastErr = ""
	if oldSrv != nil {
		s.tcp.retired = append(s.tcp.retired, oldSrv)
	}
	s.tcp.mu.Unlock()

	go func() {
		err := srv.Serve(ln)
		// 换端口时我们会主动关掉旧 listener，那属于正常路径，不要刷日志。
		if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
			s.log.Printf("TCP 访问端口 %d 退出: %v", port, err)
		}
	}()
	if oldLn != nil {
		_ = oldLn.Close()
	}
	return nil
}

// detachTCP 把当前监听状态整体摘下，交给调用方关闭。
//
// 先把状态清空再关：调用方拿到的是一份快照，之后即使有人立刻重新开启端口，
// 也不会被这次关闭误伤（旧 http.Server 与新 server 是两个对象）。
func (s *Server) detachTCP() (net.Listener, []*http.Server) {
	s.tcp.mu.Lock()
	defer s.tcp.mu.Unlock()
	ln := s.tcp.ln
	srvs := append([]*http.Server(nil), s.tcp.retired...)
	if s.tcp.srv != nil {
		srvs = append(srvs, s.tcp.srv)
	}
	s.tcp.ln = nil
	s.tcp.srv = nil
	s.tcp.retired = nil
	s.tcp.port = 0
	s.tcp.lastErr = ""
	return ln, srvs
}

// CloseTCP 立即停止端口访问：关闭监听并断开全部已建立的 TCP 连接（含 WebSocket）。
//
// 关闭端口访问是安全动作，不能只停 listener：那样已经打开的页面会继续可用，
// 直到自己断开为止。换端口走的是 ListenTCP（只关旧 listener），不要混用。
func (s *Server) CloseTCP() {
	ln, srvs := s.detachTCP()
	if ln != nil {
		_ = ln.Close()
	}
	// 先关 tracked hijacked WS（含会话与终端通道），再关普通连接。
	s.closeTrackedTCPConns(srvs)
	for _, srv := range srvs {
		// Close 会关闭 listener 与普通活动连接，正好是「关掉端口访问」的语义。
		_ = srv.Close()
	}
}

// StopTCPGracefully 立即停止接受新连接（释放端口），延迟断开已有连接。
//
// 关闭端口访问时用：先把 listener 关掉、端口立刻可再次绑定，已有连接再活
// delay 这段时间——足够让「保存成功」的响应送出去，也避免立刻重开端口时
// 旧的延迟关闭把新 listener 一起带走。会话在调用方清理。
func (s *Server) StopTCPGracefully(delay time.Duration) {
	ln, srvs := s.detachTCP()
	if ln != nil {
		_ = ln.Close()
	}
	if len(srvs) == 0 {
		return
	}
	go func() {
		time.Sleep(delay)
		// 只关属于旧 srvs 的 tracked 连接：delay 期间若用户重开了端口，
		// 新 server 的新连接不在列表里，不会被这次延迟关闭误伤。
		s.closeTrackedTCPConns(srvs)
		for _, srv := range srvs {
			_ = srv.Close()
		}
	}()
}

// trackTCPConn 把一条 TCP 通道上的 hijacked WebSocket 连接登记到它所属的 http.Server 名下。
func (s *Server) trackTCPConn(r *http.Request, srv *http.Server, conn net.Conn) {
	if channelOf(r) != authz.ChannelTCP || conn == nil {
		return
	}
	if v, ok := r.Context().Value(tcpServerKey{}).(*http.Server); ok {
		srv = v
	}
	if srv == nil {
		return
	}
	s.tcp.connsMu.Lock()
	defer s.tcp.connsMu.Unlock()
	if s.tcp.conns == nil {
		s.tcp.conns = make(map[*http.Server]map[net.Conn]struct{})
	}
	m := s.tcp.conns[srv]
	if m == nil {
		m = make(map[net.Conn]struct{})
		s.tcp.conns[srv] = m
	}
	m[conn] = struct{}{}
}

type tcpServerKey struct{}

func (s *Server) untrackTCPConn(conn net.Conn) {
	s.tcp.connsMu.Lock()
	defer s.tcp.connsMu.Unlock()
	for srv, m := range s.tcp.conns {
		delete(m, conn)
		if len(m) == 0 {
			delete(s.tcp.conns, srv)
		}
	}
}

func (s *Server) closeTrackedTCPConns(srvs []*http.Server) {
	targets := make(map[*http.Server]bool, len(srvs))
	for _, srv := range srvs {
		targets[srv] = true
	}
	s.tcp.connsMu.Lock()
	var conns []net.Conn
	for srv, m := range s.tcp.conns {
		if !targets[srv] {
			continue
		}
		for c := range m {
			conns = append(conns, c)
		}
		delete(s.tcp.conns, srv)
	}
	s.tcp.connsMu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}
