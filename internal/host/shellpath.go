package host

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 从 Finder / Dock / 桌面启动的 macOS 应用拿到的是 launchd 的默认 PATH
// （`/usr/bin:/bin:/usr/sbin:/sbin`），Linux 从桌面菜单启动也常常只有
// `/usr/local/bin:/usr/bin:/bin`。用户在自己的 shell 里配好的 PATH
// （nvm、pnpm、volta、`~/.local/bin` …）一条都不在里面，于是
// 「终端里 pi 好好的、桌面端说找不到」，npm 装的 pi 还会因为找不到 node 而跑不起来。
//
// 这里在启动早期问一次登录 shell 要 PATH，把它并进进程环境；之后
// 找 pi、找 node、启动 pi 子进程、终端都跟着用同一份 PATH。

const loginShellPathTimeout = 5 * time.Second

var enrichPathOnce sync.Once

// EnrichPATHFromLoginShell 把登录 shell 里的 PATH 并进当前进程（幂等，只会跑一次）。
// Windows 不需要：那里 GUI 进程继承的是用户环境变量，本来就和终端一致。
func EnrichPATHFromLoginShell() string {
	enriched := ""
	enrichPathOnce.Do(func() {
		if runtime.GOOS == "windows" {
			return
		}
		extra := loginShellPath(firstNonEmpty(os.Getenv("SHELL"), defaultLoginShell()), loginShellPathTimeout)
		if extra == "" {
			return
		}
		before := os.Getenv("PATH")
		after, added := mergePathList(before, extra)
		if after != before {
			_ = os.Setenv("PATH", after)
		}
		enriched = strings.Join(added, string(os.PathListSeparator))
		if len(added) > 0 {
			logPi("info", "entry", "PATH 补上登录 shell 里的目录："+enriched)
		}
	})
	return enriched
}

func defaultLoginShell() string {
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

// loginShellPath 问登录 shell 要 PATH。用交互式（-i）是必要的：macOS 上
// 大多数人把 PATH 写在 .zshrc，只有交互式 shell 才会读它。
// shell 启动脚本可能往 stdout 打横幅，所以只取最后一行像 PATH 的输出。
func loginShellPath(shell string, timeout time.Duration) string {
	if strings.TrimSpace(shell) == "" || !fileExists(shell) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-ilc", `printf "%s\\n" "$PATH"`)
	hideWindow(cmd)
	prepareProcessGroup(cmd)
	cmd.WaitDelay = processWaitDelay
	cmd.Cancel = func() error {
		killProcess(cmd)
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	// 只收 stdout：启动脚本的提示一般走 stderr，混进来会污染 PATH。
	var out strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = nil
	cmd.Stdin = nil
	_ = cmd.Run()
	if ctx.Err() != nil {
		return ""
	}
	return lastPathLine(out.String())
}

// lastPathLine 从输出里挑出最后一行像 PATH 的内容。
// 只可能来自 macOS / Linux 的 shell，所以分隔符固定看 `:`（不看 os.PathListSeparator，
// 那个在 Windows 上是 `;`，测试里要能用 unix 的样子喂它）。
func lastPathLine(output string) string {
	lines := strings.Split(output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || !strings.Contains(line, "/") {
			continue
		}
		if !strings.Contains(line, ":") {
			continue
		}
		return line
	}
	return ""
}

// mergePathList 把 extra 里当前还没有的目录并到 current 后面：
// 已经在 PATH 里的目录不重复加，系统目录也不会被用户的同名目录顶掉。
func mergePathList(current, extra string) (string, []string) {
	seen := map[string]bool{}
	parts := []string{}
	for _, dir := range filepath.SplitList(current) {
		if dir = strings.TrimSpace(dir); dir == "" {
			continue
		}
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(filepath.Clean(dir))
		} else {
			key = filepath.Clean(dir)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		parts = append(parts, dir)
	}
	added := []string{}
	for _, dir := range filepath.SplitList(extra) {
		if dir = strings.TrimSpace(dir); dir == "" {
			continue
		}
		key := dir
		if runtime.GOOS == "windows" {
			key = strings.ToLower(filepath.Clean(dir))
		} else {
			key = filepath.Clean(dir)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		parts = append(parts, dir)
		added = append(added, dir)
	}
	return strings.Join(parts, string(os.PathListSeparator)), added
}
