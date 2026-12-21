package fsapi

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"../x", "a/../../x", "/etc/passwd", "a\\..\\..\\x"} {
		if _, _, _, err := r.Resolve(rel); !errors.Is(err, ErrOutside) {
			t.Fatalf("Resolve(%q) err = %v, 期望 ErrOutside", rel, err)
		}
	}
}

func TestResolveRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("当前环境不支持符号链接: %v", err)
	}
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := r.Resolve("link/secret.txt"); !errors.Is(err, ErrOutside) {
		t.Fatalf("符号链接逃逸应拒绝，err = %v", err)
	}
	// 目录树里仍要能看到这一行，但不能标记成可进入的目录。
	listing, err := r.List("", false, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 1 || listing.Entries[0].Type != "other" {
		t.Fatalf("entries = %+v", listing.Entries)
	}
}

func TestListSortsDirsFirstAndHidesDotfiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"b.txt", "A.txt", "sub", ".hidden"} {
		path := filepath.Join(root, name)
		if name == "sub" {
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := r.List("", false, 10)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(listing.Entries))
	for _, e := range listing.Entries {
		got = append(got, e.Type+":"+e.Name)
	}
	want := []string{"dir:sub", "file:A.txt", "file:b.txt"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("entries = %v, want %v", got, want)
	}

	// 打开「显示隐藏文件」后，.git 也要出现：仓库就在工作区里，看不见只会让人以为
	// 面板读的不是这个目录。
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	listing, err = r.List("", true, 10)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, e := range listing.Entries {
		got = append(got, e.Type+":"+e.Name)
	}
	want = []string{"dir:.git", "dir:sub", "file:.hidden", "file:A.txt", "file:b.txt"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("hidden entries = %v, want %v", got, want)
	}
}

func TestListTruncates(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 5; i++ {
		if err := os.WriteFile(filepath.Join(root, string(rune('a'+i))+".txt"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := OpenRoot(root)
	listing, err := r.List("", false, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(listing.Entries) != 2 || !listing.Truncated {
		t.Fatalf("entries=%d truncated=%v", len(listing.Entries), listing.Truncated)
	}
}

func TestReadPreservesSpaceInName(t *testing.T) {
	root := t.TempDir()
	name := " leading and trailing .txt "
	if err := os.WriteFile(filepath.Join(root, name), []byte("space"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := OpenRoot(root)
	file, err := r.Read(name, 1024)
	if err != nil {
		t.Fatalf("Read(%q): %v", name, err)
	}
	if file.Content != "space" {
		t.Fatalf("content = %q", file.Content)
	}
}

func TestReadBinaryAndTruncated(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0x00, 0x01, 0x02}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "text.txt"), []byte("你好世界"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := OpenRoot(root)

	bin, err := r.Read("bin.dat", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !bin.Binary || bin.Content != "" {
		t.Fatalf("binary = %+v", bin)
	}

	text, err := r.Read("text.txt", 1024)
	if err != nil {
		t.Fatal(err)
	}
	if text.Binary || text.Content != "你好世界" {
		t.Fatalf("text = %+v", text)
	}

	// 截断到 4 字节会把「世」切开：必须回退到完整字符。
	cut, err := r.Read("text.txt", 4)
	if err != nil {
		t.Fatal(err)
	}
	if !cut.Truncated || cut.Binary || cut.Content != "你" {
		t.Fatalf("cut = %+v", cut)
	}
}

func TestOpenRawRejectsLargeAndNonRegular(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "big.bin"), make([]byte, MaxRawBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	r, _ := OpenRoot(root)
	if _, _, _, err := r.OpenRaw("big.bin"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, 期望 ErrTooLarge", err)
	}
	if _, _, _, err := r.OpenRaw("."); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("目录应返回 ErrNotRegular，err = %v", err)
	}
}

// ReadFile 是 Root.Read 的「无围栏」版本：给工作区外只读预览用。
// 口径必须与 Root.Read 逐条一致（截断 / 二进制 / 非普通文件），差别只有不做围栏。
func TestReadFileOutsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(txt, []byte("你好世界"), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(bin, []byte{0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := ReadFile(txt, 1024)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if file.Binary || file.Content != "你好世界" || file.Path != txt {
		t.Fatalf("file = %+v", file)
	}
	// 截断回退到完整字符（与 Root.Read 同一份逻辑）。
	cut, err := ReadFile(txt, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !cut.Truncated || cut.Content != "你" {
		t.Fatalf("cut = %+v", cut)
	}
	// 二进制只回元数据，不把正文塞进 JSON。
	blob, err := ReadFile(bin, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if !blob.Binary || blob.Content != "" {
		t.Fatalf("blob = %+v", blob)
	}
	// 目录不是普通文件。
	if _, err := ReadFile(dir, 1024); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("目录应 ErrNotRegular，err = %v", err)
	}
}

func TestWriteAtomicallyKeepsModeAndMtime(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := r.Read("a.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mtime <= 0 {
		t.Fatalf("Read 应带毫秒 mtime，实际 %d", before.Mtime)
	}
	out, err := r.Write("a.txt", []byte("new"), before.Mtime)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if out.Size != 3 || out.Mtime < before.Mtime {
		t.Fatalf("Write 返回 = %+v", out)
	}
	got, err := os.ReadFile(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("内容 = %q", got)
	}
	info, err := os.Stat(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("权限位应沿用原文件 0640，实际 %o", info.Mode().Perm())
	}
	// 临时文件不能留在目录里。
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ccweb-write-") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

func TestWriteRejectsConflictAndNonText(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte{0, 1, 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := r.Read("a.txt", 0)
	// 过期 mtime：别人先改过。
	if _, err := r.Write("a.txt", []byte("mine"), before.Mtime-1000); !errors.Is(err, ErrConflict) {
		t.Fatalf("过期 mtime 应 ErrConflict，实际 %v", err)
	}
	// 二进制目标。
	if _, err := r.Write("bin.dat", []byte("text"), 0); !errors.Is(err, ErrNotText) {
		t.Fatalf("二进制目标应 ErrNotText，实际 %v", err)
	}
	// 往文本里塞 NUL。
	if _, err := r.Write("a.txt", []byte("a\x00b"), 0); !errors.Is(err, ErrNotText) {
		t.Fatalf("含 NUL 的内容应 ErrNotText，实际 %v", err)
	}
	// 目录、越界、超限。
	if _, err := r.Write("dir", []byte("x"), 0); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("目录应 ErrNotRegular，实际 %v", err)
	}
	if _, err := r.Write("../x.txt", []byte("x"), 0); !errors.Is(err, ErrOutside) {
		t.Fatalf("越界应 ErrOutside，实际 %v", err)
	}
	if _, err := r.Write("a.txt", make([]byte, MaxWriteBytes+1), 0); !errors.Is(err, ErrTooBig) {
		t.Fatalf("超限应 ErrTooBig，实际 %v", err)
	}
}

func TestWriteFollowsSymlinkInsteadOfReplacingIt(t *testing.T) {
	root := t.TempDir()
	// 链接目标必须仍在工作区内：指向外面的软链在 Resolve 就已经被拒（另一条边界）。
	shared := filepath.Join(root, "shared")
	if err := os.Mkdir(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(shared, "x.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("当前环境不支持符号链接: %v", err)
	}
	r, err := OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Write("link.txt", []byte("new"), 0); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if fi, err := os.Lstat(filepath.Join(root, "link.txt")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("符号链接被替换成普通文件（Lstat err=%v）", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("链接目标内容 = %q", got)
	}
}
