package gateway

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"testing"
	"time"
)

func TestCloseTCPDisconnectsEstablishedHijackedWebSocket(t *testing.T) {
	srv, _ := newTestServer(t, "") // 空 token：unix 通道免密；TCP 通道密码未设时 Guard 不要求密码
	srv.d.Cfg.TCPHost = "127.0.0.1"
	if err := srv.ListenTCP(0); err == nil {
		t.Skip("port 0 not in valid TCP range")
	}
	// 用 13141 或随机高位端口（ListenTCP 校验 1025-65535），选一个空闲端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot listen tcp: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	if err := srv.ListenTCP(port); err != nil {
		t.Fatalf("ListenTCP(%d): %v", port, err)
	}
	defer srv.CloseTCP()

	dialWS := func(port int) net.Conn {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
		if err != nil {
			t.Fatalf("dial tcp: %v", err)
		}
		key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
		req := fmt.Sprintf("GET /ws HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", port, key)
		_, _ = conn.Write([]byte(req))
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
		if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
			_ = conn.Close()
			t.Fatalf("WS upgrade failed: resp=%v err=%v", resp, err)
		}
		return conn
	}
	c1 := dialWS(port)
	defer c1.Close()
	// 换一个端口让旧连接进入 retired，再验证 CloseTCP 仍关闭所有 tracked conns。
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port2 := ln2.Addr().(*net.TCPAddr).Port
	_ = ln2.Close()
	if err := srv.ListenTCP(port2); err != nil {
		t.Fatal(err)
	}
	c2 := dialWS(port2)
	defer c2.Close()

	srv.CloseTCP()

	for i, c := range []net.Conn{c1, c2} {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 16)
		if _, err := c.Read(buf); err == nil {
			t.Fatalf("conn %d still alive after CloseTCP (read succeeded)", i)
		}
	}
}
