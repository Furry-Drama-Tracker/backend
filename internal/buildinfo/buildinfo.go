// Package buildinfo 提供构建期确定的版本信息：后端提交号、构建时间与来源。
//
// 前端页脚需要同时展示两个仓库的提交号（f:<前端> b:<后端>），后端这部分由
// GET /api/version 输出；提交号的取值有三条途径，按可信度从高到低回退：
//
//  1. 链接期注入（推荐）：go build -ldflags "-X <pkg>.Commit=<sha>"。发布流水线
//     显式注入，源码包解压构建（无 .git）、-buildvcs=false、-trimpath 均不受影响。
//  2. Go 自带的 VCS 戳记：go build 在 git 工作区内自动写入 vcs.revision/vcs.time，
//     但 go run 不写（go run 在临时目录构建，VCS 戳记被禁用）。
//  3. 工作区 .git 读取：开发期 go run 的兜底，只读 HEAD 与 packed-refs，不执行任何
//     外部命令，因此不会给生产进程带来子进程开销。
//
// 三者都拿不到时输出 "unknown"，调用方（前端）据此展示 b:unknown。
package buildinfo

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
)

// ShortLen 是提交号对外展示的长度。前端 SemVer 的 build metadata
// （0.0.1+<前 8 位>）与本端点的 commit 字段共用同一长度，避免两处不一致。
const ShortLen = 8

// Unknown 是探测失败时的占位值。
const Unknown = "unknown"

// Commit 可被链接期注入：-ldflags "-X github.com/Furry-Drama-Tracker/backend/internal/buildinfo.Commit=<sha>"。
// 非空时优先于 VCS 自动探测。
var Commit string

// Info 是 GET /api/version 的响应结构（字段直接序列化为 JSON）。
type Info struct {
	// Commit 是短提交号（前 ShortLen 位），未知时为 "unknown"。
	Commit string `json:"commit" example:"6e2d795e"`
	// FullCommit 是完整提交号，未知时为空串。
	FullCommit string `json:"fullCommit" example:"6e2d795e1c0e4d8a9b3f2a1c5d6e7f8091a2b3c4"`
	// Modified 表示工作区在构建时有未提交改动（仅 VCS 戳记来源可靠）。
	Modified bool `json:"modified"`
	// Source 是提交号来源：ldflags | vcs | gitdir | unknown。
	Source string `json:"source" example:"vcs"`
	// GoVersion 是编译该二进制的 Go 版本。
	GoVersion string `json:"goVersion" example:"go1.27.4"`
	// BuiltAt 是 VCS 记录的提交时间（RFC3339），其它来源为空。
	BuiltAt string `json:"builtAt" example:"2026-12-10T02:06:21Z"`
}

var (
	once sync.Once
	info Info
)

// Get 返回进程内缓存（只探测一次）的版本信息。
func Get() Info {
	once.Do(func() { info = resolve() })
	return info
}

// Short 把提交号截断到 ShortLen 位，短于该长度时原样返回。
func Short(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > ShortLen {
		return sha[:ShortLen]
	}
	return sha
}

func resolve() Info {
	i := Info{Commit: Unknown, Source: Unknown, GoVersion: runtime.Version()}

	if c := strings.TrimSpace(Commit); c != "" {
		i.FullCommit, i.Commit, i.Source = c, Short(c), "ldflags"
		return i
	}

	if rev, at, modified, ok := fromBuildInfo(); ok {
		i.FullCommit, i.Commit, i.BuiltAt, i.Modified, i.Source = rev, Short(rev), at, modified, "vcs"
		return i
	}

	if rev, ok := fromGitDir(); ok {
		i.FullCommit, i.Commit, i.Source = rev, Short(rev), "gitdir"
		return i
	}

	return i
}

// fromBuildInfo 读取 go build 写入的 VCS 戳记（go run 下为空）。
func fromBuildInfo() (rev, at string, modified, ok bool) {
	bi, hasInfo := debug.ReadBuildInfo()
	if !hasInfo || bi == nil {
		return "", "", false, false
	}
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.time":
			at = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if rev == "" {
		return "", "", false, false
	}
	return rev, at, modified, true
}

// maxGitWalkDepth 限制向上查找 .git 的层数：正常布局只需 0~2 层
// （仓库根，或 backend/ 这类子目录仓库）。
const maxGitWalkDepth = 6

// fromGitDir 从当前工作目录向上查找 .git 并解析 HEAD。
// 只读文件，不执行 git 命令；解析失败返回 false。
func fromGitDir() (string, bool) {
	dir, err := os.Getwd()
	if err != nil {
		return "", false
	}
	for depth := 0; depth <= maxGitWalkDepth; depth++ {
		gitDir, ok := resolveGitDir(filepath.Join(dir, ".git"))
		if ok {
			if rev, ok := readHead(gitDir); ok {
				return rev, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

// resolveGitDir 处理两种形态：普通仓库的 .git 目录，以及 worktree/submodule 的
// .git 文件（内容为 "gitdir: <path>"，相对路径以文件所在目录为基准）。
func resolveGitDir(path string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return path, true
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	target := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(content)), "gitdir:"))
	if target == "" {
		return "", false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	if st, err := os.Stat(target); err != nil || !st.IsDir() {
		return "", false
	}
	return target, true
}

// readHead 解析 HEAD：直接是提交号则返回，是 ref 则读对应 ref 文件，
// ref 文件缺失时回退 packed-refs（长期未检出的分支只存在于打包引用中）。
func readHead(gitDir string) (string, bool) {
	head, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(head))
	const refPrefix = "ref: "
	if !strings.HasPrefix(line, refPrefix) {
		return validSha(line)
	}
	ref := strings.TrimSpace(strings.TrimPrefix(line, refPrefix))
	if ref == "" || strings.Contains(ref, "..") {
		return "", false
	}
	if raw, err := os.ReadFile(filepath.Join(gitDir, filepath.FromSlash(ref))); err == nil {
		return validSha(strings.TrimSpace(string(raw)))
	}
	return fromPackedRefs(gitDir, ref)
}

func fromPackedRefs(gitDir, ref string) (string, bool) {
	packed, err := os.ReadFile(filepath.Join(gitDir, "packed-refs"))
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(packed), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		sha, name, ok := strings.Cut(line, " ")
		if !ok || strings.TrimSpace(name) != ref {
			continue
		}
		return validSha(sha)
	}
	return "", false
}

// validSha 只接受十六进制提交号，避免把引用名或垃圾内容当成提交号输出。
func validSha(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if len(s) < ShortLen {
		return "", false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return "", false
		}
	}
	return s, true
}
