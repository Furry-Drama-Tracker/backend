package buildinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testSha = "6e2d795e1c0e4d8a9b3f2a1c5d6e7f8091a2b3c4"

func TestShort(t *testing.T) {
	cases := map[string]string{
		testSha:               "6e2d795e",
		"6e2d795e":            "6e2d795e",
		"abc":                 "abc",
		"  " + testSha + "  ": "6e2d795e",
		"":                    "",
	}
	for in, want := range cases {
		if got := Short(in); got != want {
			t.Fatalf("Short(%q)=%q want %q", in, got, want)
		}
	}
}

// TestResolvePrefersInjectedCommit 锁定链接期注入优先于任何自动探测。
func TestResolvePrefersInjectedCommit(t *testing.T) {
	old := Commit
	t.Cleanup(func() { Commit = old })

	Commit = testSha
	got := resolve()
	if got.Commit != "6e2d795e" || got.FullCommit != testSha || got.Source != "ldflags" {
		t.Fatalf("resolve()=%+v", got)
	}
}

// TestFromGitDirReadsLooseRef 覆盖 go run 场景：.git/HEAD 指向 refs 文件。
func TestFromGitDirReadsLooseRef(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(gitDir, "refs", "heads", "main"), testSha+"\n")
	t.Chdir(dir)

	rev, ok := fromGitDir()
	if !ok || rev != testSha {
		t.Fatalf("fromGitDir()=(%q,%v)", rev, ok)
	}
}

// TestFromGitDirPackedRefs 覆盖 ref 只存在于 packed-refs 的仓库。
func TestFromGitDirPackedRefs(t *testing.T) {
	dir := t.TempDir()
	gitDir := filepath.Join(dir, ".git")
	writeFile(t, filepath.Join(gitDir, "HEAD"), "ref: refs/heads/main\n")
	writeFile(t, filepath.Join(gitDir, "packed-refs"),
		"# pack-refs with: peeled fully-peeled sorted\n"+testSha+" refs/heads/main\n")
	t.Chdir(dir)

	rev, ok := fromGitDir()
	if !ok || rev != testSha {
		t.Fatalf("fromGitDir()=(%q,%v)", rev, ok)
	}
}

// TestFromGitDirDetachedHead 覆盖 HEAD 直接存提交号（CI checkout 常见形态）。
func TestFromGitDirDetachedHead(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "HEAD"), testSha+"\n")
	t.Chdir(dir)

	rev, ok := fromGitDir()
	if !ok || rev != testSha {
		t.Fatalf("fromGitDir()=(%q,%v)", rev, ok)
	}
}

// TestFromGitDirWorktreeFile 覆盖 worktree/submodule 的 ".git 文件 + gitdir 指针"。
func TestFromGitDirWorktreeFile(t *testing.T) {
	realDir := t.TempDir()
	writeFile(t, filepath.Join(realDir, "HEAD"), testSha+"\n")

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git"), "gitdir: "+realDir+"\n")
	t.Chdir(dir)

	rev, ok := fromGitDir()
	if !ok || rev != testSha {
		t.Fatalf("fromGitDir()=(%q,%v)", rev, ok)
	}
}

// TestFromGitDirMissingReturnsFalse 保证非仓库目录不产生假提交号。
func TestFromGitDirMissingReturnsFalse(t *testing.T) {
	t.Chdir(t.TempDir())
	if rev, ok := fromGitDir(); ok {
		t.Fatalf("fromGitDir()=%q, ok=true; want false", rev)
	}
}

// TestFromGitDirRejectsGarbage 防止把非法 HEAD 内容当提交号输出。
func TestFromGitDirRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: ../../etc/passwd\n")
	t.Chdir(dir)
	if rev, ok := fromGitDir(); ok {
		t.Fatalf("fromGitDir()=%q, ok=true; want false", rev)
	}
}

func TestValidSha(t *testing.T) {
	if _, ok := validSha("zzzzzzzz"); ok {
		t.Fatal("非十六进制应被拒绝")
	}
	if _, ok := validSha("6e2d795"); ok {
		t.Fatal("短于 ShortLen 应被拒绝")
	}
	got, ok := validSha(strings.ToUpper(testSha))
	if ok || got != "" {
		t.Fatalf("大写提交号应被拒绝（git 恒为小写），得到 %q", got)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
