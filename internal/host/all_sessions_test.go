package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 「全部对话」= CLI 的 /resume --all：跨项目列出所有会话，按时间倒序，
// 跳过空会话（Pi 里「开了没说话」只有一行 session_info），并标出
// 「项目目录已经不在了」的那些。

func writeSessionFile(t *testing.T, dir, name, cwd, text string, atMs int64) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(map[string]any{
		"type":      "session_info",
		"cwd":       cwd,
		"timestamp": atMs,
	})
	if err != nil {
		t.Fatal(err)
	}
	body := string(header) + "\n"
	if text != "" {
		// 首条用户消息的行格式和 Pi 写出来的一致
		message, err := json.Marshal(map[string]any{"role": "user", "content": text})
		if err != nil {
			t.Fatal(err)
		}
		body += string(message) + "\n"
	}
	file := filepath.Join(dir, name)
	writeFile(t, file, body)
	// 列表按 mtime 倒序，测试里得能控制「谁更新」
	stamp := atMs / 1000
	if err := os.Chtimes(file, unixSeconds(stamp), unixSeconds(stamp)); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestAllSessionsAcrossProjects(t *testing.T) {
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	forgetAllSessionsCache()

	alpha := t.TempDir()
	beta := t.TempDir()
	older := writeSessionFile(t, sessionDir(alpha), "a-old.jsonl", alpha, "旧的对话", 1_700_000_000_000)
	newer := writeSessionFile(t, sessionDir(beta), "b-new.jsonl", beta, "新的对话", 1_700_100_000_000)
	// 空会话（开了没说话）不该出现在列表里
	writeSessionFile(t, sessionDir(beta), "b-empty.jsonl", beta, "", 1_700_200_000_000)

	items := listAllSessions(0)
	if len(items) != 2 {
		t.Fatalf("应只返回 2 条非空会话，实际 %d：%+v", len(items), items)
	}
	// 扫描是从会话根目录（normPathKey 小写）出发的，比较要按路径语义而不是字符串
	if !samePath(items[0].Path, newer) || !samePath(items[1].Path, older) {
		t.Fatalf("应按时间倒序：%v", []string{items[0].Path, items[1].Path})
	}
	if items[0].Title != "新的对话" || items[1].Title != "旧的对话" {
		t.Fatalf("标题取自首条用户消息，实际 %q / %q", items[0].Title, items[1].Title)
	}
	if items[0].Project != filepath.Base(beta) || items[1].Project != filepath.Base(alpha) {
		t.Fatalf("项目名应来自会话头里的 cwd：%q / %q", items[0].Project, items[1].Project)
	}
	if items[0].Cwd != beta || items[1].Cwd != alpha {
		t.Fatalf("cwd 要如实带出来（界面靠它切项目）：%q / %q", items[0].Cwd, items[1].Cwd)
	}
	if items[0].Missing || items[1].Missing {
		t.Fatal("项目目录还在，不该标记 missing")
	}

	// limit 要真的截断
	if limited := listAllSessions(1); len(limited) != 1 || !samePath(limited[0].Path, newer) {
		t.Fatalf("limit 应只留最新的一条，实际 %+v", limited)
	}
	// 超过上限的请求按上限处理，不能变成「不限制」
	if huge := listAllSessions(99_999); len(huge) != 2 {
		t.Fatalf("超过上限时仍返回全部（2 条），实际 %d", len(huge))
	}
}

func TestAllSessionsMarksMissingProject(t *testing.T) {
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	forgetAllSessionsCache()

	// 指向一个已经删掉的目录：会话文件还在，但已经切不过去了
	gone := filepath.Join(t.TempDir(), "removed-project")
	writeSessionFile(t, sessionDir(gone), "s.jsonl", gone, "删掉项目的对话", 1_700_000_000_000)

	items := listAllSessions(0)
	if len(items) != 1 {
		t.Fatalf("应有 1 条会话，实际 %d", len(items))
	}
	if !items[0].Missing {
		t.Fatalf("项目目录不存在时应标 missing：%+v", items[0])
	}
}

func TestAllSessionsEmptyRoot(t *testing.T) {
	t.Setenv("PI_CODING_AGENT_DIR", t.TempDir())
	forgetAllSessionsCache()
	// 没装过 / 还没跑过任何会话：返回空列表而不是报错
	if items := listAllSessions(0); len(items) != 0 {
		t.Fatalf("没有任何会话时应返回空列表，实际 %+v", items)
	}
}

func unixSeconds(sec int64) time.Time { return time.Unix(sec, 0) }
