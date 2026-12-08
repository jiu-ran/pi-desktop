package host

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// PATH 合并：已有的目录不重复、系统目录不被顶掉、顺序保持。
func TestMergePathListAppendsMissingOnly(t *testing.T) {
	sep := string(os.PathListSeparator)
	current := strings.Join([]string{"/usr/bin", "/bin"}, sep)
	extra := strings.Join([]string{"/opt/homebrew/bin", "/usr/bin", "/Users/x/.nvm/versions/node/v22.19.0/bin"}, sep)

	merged, added := mergePathList(current, extra)
	wantMerged := strings.Join([]string{"/usr/bin", "/bin", "/opt/homebrew/bin", "/Users/x/.nvm/versions/node/v22.19.0/bin"}, sep)
	if merged != wantMerged {
		t.Fatalf("合并结果不对：%q", merged)
	}
	wantAdded := []string{"/opt/homebrew/bin", "/Users/x/.nvm/versions/node/v22.19.0/bin"}
	if strings.Join(added, "|") != strings.Join(wantAdded, "|") {
		t.Fatalf("新增目录不对：%v", added)
	}
}

// 重复调用是幂等的：第二次没有任何新增。
func TestMergePathListIsIdempotent(t *testing.T) {
	sep := string(os.PathListSeparator)
	first, _ := mergePathList(strings.Join([]string{"/usr/bin"}, sep), strings.Join([]string{"/opt/homebrew/bin"}, sep))
	second, added := mergePathList(first, strings.Join([]string{"/opt/homebrew/bin"}, sep))
	if second != first {
		t.Fatalf("第二次合并改动了 PATH：%q -> %q", first, second)
	}
	if len(added) != 0 {
		t.Fatalf("第二次不该有新增：%v", added)
	}
}

// shell 启动脚本可能往 stdout 打横幅，只能取最后一行像 PATH 的内容。
func TestLastPathLineIgnoresBanner(t *testing.T) {
	out := "Last login: Mon Dec  8 19:00:00 on ttys001\n" +
		"welcome to zsh\n" +
		"/usr/local/bin:/usr/bin:/bin:/Users/x/.volta/bin\n"
	if got := lastPathLine(out); got != "/usr/local/bin:/usr/bin:/bin:/Users/x/.volta/bin" {
		t.Fatalf("取到的内容不对：%q", got)
	}
	if got := lastPathLine("nothing here\n"); got != "" {
		t.Fatalf("没有 PATH 时应返回空，得到 %q", got)
	}
}

// macOS / Linux 的候选目录必须覆盖常见版本管理器：只靠 PATH 是不够的，
// 从 Finder / 桌面菜单启动的进程拿不到用户 shell 的 PATH。
func TestPiUnixCandidateDirsCoverVersionManagers(t *testing.T) {
	home := t.TempDir()
	dirs := piUnixCandidateDirs(home)
	has := map[string]string{}
	for _, dir := range dirs {
		has[filepath.ToSlash(dir.Dir)] = dir.Source
	}
	for _, want := range []string{
		filepath.ToSlash(filepath.Join(home, ".local", "bin")),
		filepath.ToSlash(filepath.Join(home, "Library", "pnpm")),
		filepath.ToSlash(filepath.Join(home, ".local", "share", "pnpm")),
		filepath.ToSlash(filepath.Join(home, ".npm-global", "bin")),
		filepath.ToSlash(filepath.Join(home, ".volta", "bin")),
		filepath.ToSlash(filepath.Join(home, ".asdf", "shims")),
		filepath.ToSlash(filepath.Join(home, ".bun", "bin")),
		filepath.ToSlash(filepath.Join(home, ".nix-profile", "bin")),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	} {
		if _, ok := has[want]; !ok {
			t.Fatalf("候选目录缺少 %s（当前 %v）", want, has)
		}
	}
}

// nvm 下的版本目录按版本号从新到旧排，取到的第一个就是最新的 node。
func TestNvmNodeBinsNewestFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("nvm 目录布局只在 Unix 上验证")
	}
	home := t.TempDir()
	root := filepath.Join(home, ".nvm", "versions", "node")
	for _, version := range []string{"v18.20.4", "v22.19.0", "v20.18.1"} {
		if err := os.MkdirAll(filepath.Join(root, version, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 没有 bin 的目录（装了一半）要跳过。
	if err := os.MkdirAll(filepath.Join(root, "v23.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	bins := nvmNodeBins(home)
	if len(bins) != 3 {
		t.Fatalf("应只列出 3 个有效版本，得到 %v", bins)
	}
	if !strings.HasSuffix(filepath.ToSlash(bins[0]), "/v22.19.0/bin") {
		t.Fatalf("最新的应排第一，得到 %v", bins)
	}
}

// node 不在 PATH 里时，要能到版本管理器的默认目录找到它：
// npm 装的 pi 是 `#!/usr/bin/env node` 脚本，找不到 node 就整条链路都起不来。
func TestFindNodeBinaryFallsBackToVolta(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("用 Unix 可执行文件造桩")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", "")
	bin := filepath.Join(home, ".volta", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := findNodeBinary(); got != filepath.Join(bin, "node") {
		t.Fatalf("应从 Volta 目录找到 node，得到 %q", got)
	}
}
