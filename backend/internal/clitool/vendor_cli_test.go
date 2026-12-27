package clitool

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func makeNestedTarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	return makeTarGz(t, entries)
}

func makeSkillsZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"LICENSE":                            "apache",
		"NOTICE":                             "notice",
		"multi/dingtalk-shared/SKILL.md":     "---\ndescription: 共享契约\n---\nbody",
		"multi/dingtalk-doc/SKILL.md":        "---\ndescription: 文档\n---\nbody",
		"multi/dingtalk-doc/references/a.md": "ref body",
		// 路径穿越条目必须被拒绝
		"multi/../evil.txt": "evil",
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func tgzOfSingleEntry(t *testing.T, name string, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func npmPkgJSON(pkg, ver string, tgz []byte) string {
	h := sha512.Sum512(tgz)
	integ := "sha512-" + base64.StdEncoding.EncodeToString(h[:])
	m := map[string]any{
		"name":    pkg,
		"version": ver,
		"dist": map[string]any{
			"tarball":   "https://registry.npmjs.org/" + pkg + "/-/" + strings.TrimPrefix(pkg, "@") + "-" + ver + ".tgz",
			"integrity": integ,
		},
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestLarkCLIInstallUsesRegistryBinaryAndChecksums(t *testing.T) {
	arch := runtime.GOARCH
	asset := fmt.Sprintf("lark-cli-1.0.103-linux-%s.tar.gz", arch)
	binBody := []byte("#!/bin/sh\necho lark-cli version 1.0.103\n")
	archive := makeTarGz(t, map[string]string{"lark-cli": string(binBody)})
	sum := sha256.Sum256(archive)
	sums := hex.EncodeToString(sum[:]) + "  " + asset + "\n"

	mux := http.NewServeMux()
	mux.HandleFunc("/-/binary/lark-cli/v1.0.103/"+asset, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archive)
	})
	mux.HandleFunc("/-/binary/lark-cli/v1.0.103/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sums))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	origReg := npmRegistrySource
	npmRegistrySource = func() string { return srv.URL }
	defer func() { npmRegistrySource = origReg }()

	m := New(ToolLark, t.TempDir())
	// version 为空 → 查 latest（这里再挂一个 latest 路由）
	_ = mux
	// 直接测带版本路径（latest 查询在 StartInstall 测试里覆盖）
	if err := m.install(t.Context(), "1.0.103", false); err != nil {
		t.Fatalf("install failed: %v", err)
	}
	st := m.Status()
	if !st.Installed || st.Version != "1.0.103" {
		t.Fatalf("unexpected status: %+v", st)
	}
	p := m.InstalledPath()
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("binary missing or not executable: %v", err)
	}
	// 环境变量与共享目录必须自洽
	envStr := strings.Join(m.SharedConfigEnv(), "\n")
	if !strings.Contains(envStr, "LARKSUITE_CLI_CONFIG_DIR=") || !strings.Contains(envStr, "LARKSUITE_CLI_DATA_DIR=") {
		t.Fatalf("missing lark config env: %v", m.SharedConfigEnv())
	}
	if len(m.SharedWriteDirs()) != 1 {
		t.Fatalf("expected 1 sandbox write dir, got %v", m.SharedWriteDirs())
	}
	out, err := m.ProbeVersion(t.Context(), p)
	if err != nil || !strings.Contains(out, "1.0.103") {
		t.Fatalf("ProbeVersion: %q %v", out, err)
	}
}

func TestLarkCLIRejectsBadChecksum(t *testing.T) {
	arch := runtime.GOARCH
	asset := fmt.Sprintf("lark-cli-1.0.104-linux-%s.tar.gz", arch)
	archive := makeTarGz(t, map[string]string{"lark-cli": "#!/bin/sh\n"})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "checksums.txt") {
			_, _ = w.Write([]byte(strings.Repeat("0", 64) + "  " + asset + "\n"))
			return
		}
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	origReg := npmRegistrySource
	npmRegistrySource = func() string { return srv.URL }
	defer func() { npmRegistrySource = origReg }()

	m := New(ToolLark, t.TempDir())
	if err := m.install(t.Context(), "1.0.104", false); err == nil {
		t.Fatal("expected checksum mismatch failure")
	}
	if m.Status().Installed {
		t.Fatal("should not be installed on checksum mismatch")
	}
}

func TestDWSInstallFromNpmPackagesAndSkills(t *testing.T) {
	archSuffix := "amd64"
	archPkgSuffix := "x64"
	if runtime.GOARCH == "arm64" {
		archSuffix = "arm64"
		archPkgSuffix = "arm64"
	}
	dwsBin := "#!/bin/sh\necho dws version 1.0.75\n"
	innerTgz := tgzOfSingleEntry(t, "./dws", []byte(dwsBin))
	innerSum := sha256.Sum256(innerTgz)
	checksums := hex.EncodeToString(innerSum[:]) + "  dws-linux-" + archSuffix + ".tar.gz\n"

	archPkg := "dingtalk-workspace-cli-linux-" + archPkgSuffix
	platformTgz := makeNestedTarGz(t, map[string]string{
		"package/package.json":                               `{"name":"` + archPkg + `","version":"1.0.75"}`,
		"package/assets/checksums.txt":                       checksums,
		"package/assets/dws-linux-" + archSuffix + ".tar.gz": string(innerTgz),
	})
	// zip 包：里面不该含未拒绝的穿越文件，单独构造干净的 zip 以通过完整流程
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for name, body := range map[string]string{
		"LICENSE":                        "lic",
		"multi/dingtalk-shared/SKILL.md": "---\ndescription: 全局契约\n---\n",
		"multi/dingtalk-doc/SKILL.md":    "---\ndescription: 文档\n---\n",
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()

	skillsPkg := "dingtalk-workspace-cli-skills"
	skillsTgz := makeTarGz(t, map[string]string{
		"package/package.json":          `{"name":"` + skillsPkg + `"}`,
		"package/assets/dws-skills.zip": string(zbuf.Bytes()),
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/dingtalk-workspace-cli/latest":
			_, _ = w.Write([]byte(`{"version":"1.0.75"}`))
		case strings.HasPrefix(r.URL.Path, "/"+archPkg+"/-/"):
			_, _ = w.Write(platformTgz)
		case r.URL.Path == "/"+archPkg+"/"+"1.0.75":
			// 故意写死 registry.npmjs.org：测试要求下载时改写回当前 registry 源
			_, _ = w.Write([]byte(npmPkgJSON(archPkg, "1.0.75", platformTgz)))
		case strings.HasPrefix(r.URL.Path, "/"+skillsPkg+"/-/"):
			_, _ = w.Write(skillsTgz)
		case r.URL.Path == "/"+skillsPkg+"/1.0.75":
			_, _ = w.Write([]byte(npmPkgJSON(skillsPkg, "1.0.75", skillsTgz)))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origReg := npmRegistrySource
	npmRegistrySource = func() string { return srv.URL }
	defer func() { npmRegistrySource = origReg }()

	m := New(ToolDWS, t.TempDir())
	// 通过 StartInstall("") 验证「不钉版本、自动查 latest」
	if err := m.StartInstall("", false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := m.Status()
		if !st.Job.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := m.Status()
	if !st.Installed || st.Version != "1.0.75" || st.Job.Error != "" {
		t.Fatalf("dws install status: %+v", st)
	}
	skDir := m.SkillsDir()
	if skDir == "" {
		t.Fatal("expected SkillsDir to be published")
	}
	if _, err := os.Stat(filepath.Join(skDir, "dingtalk-doc", "SKILL.md")); err != nil {
		t.Fatalf("skill file missing: %v", err)
	}
}

func TestUnpackDWSSkillsZipRejectsTraversal(t *testing.T) {
	bad := makeSkillsZip(t) // 内含 multi/../evil.txt
	err := unpackDWSSkillsZip(bad, filepath.Join(t.TempDir(), "out"))
	if err == nil {
		t.Fatal("expected traversal rejection")
	}
}

func TestNpmIntegrityVerification(t *testing.T) {
	data := []byte("hello tarball")
	h := sha512.Sum512(data)
	integ := "sha512-" + base64.StdEncoding.EncodeToString(h[:])
	if err := verifyNpmIntegrity(data, integ, ""); err != nil {
		t.Fatalf("valid integrity rejected: %v", err)
	}
	if err := verifyNpmIntegrity(data, integ[:len(integ)-2]+"AA", ""); err == nil {
		t.Fatal("tampered integrity accepted")
	}
	if err := verifyNpmIntegrity(data, "", ""); err == nil {
		t.Fatal("missing integrity accepted")
	}
}

func TestCurrentSymlinkSurvivesUpgradeAndRemove(t *testing.T) {
	dir := t.TempDir()
	m := New(ToolLark, dir)
	// 伪造两个版本目录
	for _, v := range []string{"1.0.0", "1.1.0"} {
		bin := filepath.Join(dir, "versions", v, "bin", "lark-cli")
		_ = os.MkdirAll(filepath.Dir(bin), 0o755)
		_ = os.WriteFile(bin, []byte("#!/bin/sh\necho "+v+"\n"), 0o755)
	}
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.0.0"}`), 0o644)
	if err := m.updateCurrentSymlink("1.0.0"); err != nil {
		t.Fatal(err)
	}
	m.loadState()
	stable := m.StableBinaryPath()
	if stable != filepath.Join(dir, "current", "bin", "lark-cli") {
		t.Fatalf("StableBinaryPath not using current symlink: %s", stable)
	}
	// 升级后路径字符串不变（同步推进 state.json 生效版本，与 install() 的真实顺序一致）
	if err := m.updateCurrentSymlink("1.1.0"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"version":"1.1.0"}`), 0o644)
	m.loadState()
	if m.StableBinaryPath() != stable {
		t.Fatal("stable path changed after upgrade")
	}
	vOut, err := m.ProbeVersion(t.Context(), m.StableBinaryPath())
	if err != nil || !strings.Contains(vOut, "1.1.0") {
		t.Fatalf("expected 1.1.0 through stable symlink, got %q (%v)", vOut, err)
	}
}
