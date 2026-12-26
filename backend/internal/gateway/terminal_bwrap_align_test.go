package gateway

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ccweb/backend/internal/terminal"
)

func TestBuildBwrapArgvMasksDataDirAfterWritableBinds(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	_ = os.MkdirAll(dataDir, 0o700)
	sockPath := filepath.Join(dataDir, "ccweb.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("sandbox forbids unix socket listen: %v", err)
	}
	defer ln.Close()

	work := filepath.Join(dir, "workspace")
	_ = os.MkdirAll(work, 0o755)
	argv := buildBwrapArgvForDataDir("/usr/bin/bwrap", "/bin/bash", work, terminal.SandboxWorkspaceWrite, sockPath, dataDir)
	joined := strings.Join(argv, " ")
	maskArg := "--tmpfs " + dataDir
	if !strings.Contains(joined, maskArg) {
		t.Fatalf("expected data dir tmpfs mask, got: %v", argv)
	}
	if strings.LastIndex(joined, maskArg) < strings.LastIndex(joined, "--bind /tmp /tmp") {
		t.Fatal("tmpfs mask must come after writable binds")
	}
	// tmpfs 已遮整个数据目录时不再重复绑单文件 socket。
	if strings.Contains(joined, "--ro-bind /dev/null "+sockPath) {
		t.Fatalf("redundant socket file mask alongside dataDir tmpfs: %v", argv)
	}
	if argv[len(argv)-1] != "/bin/bash" || argv[len(argv)-2] != "--" {
		t.Fatalf("argv tail must end with '-- <shell>', got %v", argv[len(argv)-2:])
	}

	// cwd 在数据目录内部时退回单文件 socket 遮蔽（不能把用户工作区遮没）。
	innerWork := filepath.Join(dataDir, "proj")
	_ = os.MkdirAll(innerWork, 0o755)
	argv2 := buildBwrapArgvForDataDir("/usr/bin/bwrap", "/bin/bash", innerWork, terminal.SandboxWorkspaceWrite, sockPath, dataDir)
	j2 := strings.Join(argv2, " ")
	if strings.Contains(j2, "--tmpfs "+dataDir) {
		t.Fatal("must NOT tmpfs-mask dataDir when workspace cwd is inside dataDir")
	}
	if !strings.Contains(j2, "--ro-bind /dev/null "+sockPath) {
		t.Fatalf("expected fallback single-file socket mask, got: %v", argv2)
	}

	// socket 不存在时（退回分支）不加 --ro-bind 避免 bwrap 报错。
	missing := filepath.Join(dir, "missing.sock")
	argv3 := buildBwrapArgvForDataDir("/usr/bin/bwrap", "/bin/bash", work, terminal.SandboxReadOnly, missing, "")
	if strings.Contains(strings.Join(argv3, " "), missing) {
		t.Fatalf("non-existent socket must not be bound: %v", argv3)
	}
}

func TestAgentBwrapMaskBlocksControlSocket(t *testing.T) {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		t.Skip("系统 PATH 中没有 bwrap，跳过真实 bwrap 验证")
	}
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	_ = os.MkdirAll(dataDir, 0o700)
	sockPath := filepath.Join(dataDir, "ccweb.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Skipf("cannot listen unix socket: %v", err)
	}
	defer ln.Close()
	work := filepath.Join(dir, "ws")
	_ = os.MkdirAll(work, 0o755)

	// 1) tmpfs 遮蔽数据目录后 connect 应报 FileNotFoundError。
	code := "import socket,sys; s=socket.socket(socket.AF_UNIX); s.connect(sys.argv[1])"
	argv := buildBwrapArgvForDataDir(bwrap, "python3", work, terminal.SandboxWorkspaceWrite, sockPath, dataDir)
	full := append(append([]string{}, argv...), "-c", code, sockPath)
	out, runErr := exec.Command(full[0], full[1:]...).CombinedOutput()
	if runErr == nil {
		t.Fatalf("expected unix socket connect to fail inside masked bwrap, succeeded (out=%s)", out)
	}
	if !strings.Contains(string(out), "FileNotFoundError") {
		t.Fatalf("expected FileNotFoundError, got: %s", string(out))
	}
}
