package clitool

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWeComCLIInstallFromNpmAndSkillsArchive(t *testing.T) {
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	platPkg := "@wecom/cli-linux-" + arch
	platTgz := makeTarGz(t, map[string]string{
		"package/package.json":  `{"name":"` + platPkg + `"}`,
		"package/bin/wecom-cli": "#!/bin/sh\necho 'wecom-cli 1.3.6 (wecom 2026-12-14T07:47:51Z aaaaaaa)'\n",
	})
	ghClean := makeTarGz(t, map[string]string{
		"wecom-cli-abc/LICENSE":                         "mit",
		"wecom-cli-abc/skills/wecomcli-shared/SKILL.md": "---\ndescription: 共享\n---\n",
		"wecom-cli-abc/skills/wecomcli-email/SKILL.md":  "---\ndescription: 邮件\n---\n",
	})
	sum := sha256.Sum256(ghClean)
	wantSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/latest"):
			_, _ = w.Write([]byte(`{"version":"1.3.6"}`))
		case strings.HasSuffix(r.URL.Path, ".tgz"):
			_, _ = w.Write(platTgz)
		case strings.HasPrefix(r.URL.Path, "/tarball/"):
			_, _ = w.Write(ghClean)
		case strings.HasSuffix(r.URL.Path, "/feed.atom"):
			_, _ = w.Write([]byte(`<?xml version="1.0"?><feed><entry><id>tag:github.com,2008:Grit::Commit/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa</id><link href="https://github.com/WecomTeam/wecom-cli/commit/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"/><title>feat: test</title></entry></feed>`))
		default:
			// registry 元数据，tarball 指回测试 server 自己的 .tgz
			b, _ := json.Marshal(map[string]any{
				"version": "1.3.6",
				"dist": map[string]string{
					"tarball":   "http://" + r.Host + "/pkg/-/pkg-1.3.6.tgz",
					"integrity": npmIntegritySHA512(platTgz),
				},
			})
			_, _ = w.Write(b)
		}
	}))
	defer srv.Close()

	origReg := npmRegistrySource
	npmRegistrySource = func() string { return srv.URL }
	defer func() { npmRegistrySource = origReg }()

	// wecomSkillsURL 默认指向 codeload；通过 HTTP 重写 transport 把外部 URL 导到测试 server
	origBase, origAtom := wecomTarballBase, wecomAtomFeedURL
	origKnown := knownWeComSkillCommits
	wecomTarballBase = func() string { return srv.URL + "/tarball" }
	wecomAtomFeedURL = func() string { return srv.URL + "/feed.atom" }
	knownWeComSkillCommits = map[string]struct {
		Commit string
		SHA256 string
	}{}
	_ = wantSum
	defer func() {
		wecomTarballBase, wecomAtomFeedURL = origBase, origAtom
		knownWeComSkillCommits = origKnown
	}()

	m := New(ToolWeCom, t.TempDir())
	if err := m.StartInstall("", false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !m.Status().Job.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := m.Status()
	if !st.Installed || st.Version != "1.3.6" || st.Job.Error != "" {

		t.Fatalf("wecom install failed: %+v", st)
	}
	fi, err := os.Stat(m.StableBinaryPath())
	if err != nil || fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("stable binary missing: %v", err)
	}
	skDir := m.StableSkillsDir()
	if _, err := os.Stat(filepath.Join(skDir, "wecomcli-email", "SKILL.md")); err != nil {
		t.Fatalf("wecomcli-email skill missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skDir, "wecomcli-shared", "SKILL.md")); err != nil {
		t.Fatalf("wecomcli-shared skill missing: %v", err)
	}
}

func npmIntegritySHA512(b []byte) string {
	h := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(h[:])
}

func TestParseWeComVersionOutputAndKnownCommit(t *testing.T) {
	ver, h := parseWeComVersionOutput("wecom-cli 1.3.6 (wecom 2026-12-14T07:47:51Z e65c6a0)")
	if ver != "1.3.6" || h != "e65c6a0" {
		t.Fatalf("parsed ver=%q hash=%q", ver, h)
	}
	m := New(ToolWeCom, t.TempDir())
	bin := filepath.Join(t.TempDir(), "wecom-cli")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\necho 'wecom-cli 1.3.6 (wecom 2026-12-14T07:47:51Z e65c6a0)'\n"), 0o755)
	commit, sha := m.resolveWeComSkillRelease(t.Context(), bin)
	if commit != knownWeComSkillCommits["1.3.6"].Commit || sha != knownWeComSkillCommits["1.3.6"].SHA256 {
		t.Fatalf("known commit mismatch: %s %s", commit, sha)
	}
}
