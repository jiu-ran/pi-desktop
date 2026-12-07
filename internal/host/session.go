package host

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sessionTitleMax      = 48
	historyAlignWindow   = 60
	historyMaxPage       = 240
	historyPageSize      = 8
	sessionNameColdScan  = 2 * 1024 * 1024
	sessionNameChunkSize = 64 * 1024
	sessionDigestPerMsg  = 700
	sessionDigestMax     = 12000
	sessionDigestHead    = 2
)

var historyRoles = map[string]bool{"user": true, "assistant": true, "toolResult": true, "bashExecution": true}

// ---------- 标题 ----------

var attachmentMarkerRe = regexp.MustCompile(`(?s)<(file|directory) name="([^"]*)"[^>]*>.*?</(?:file|directory)>`)

// 引用会话时，首条消息以 `<session name="<文件>" title="<标题>" messages="N">` 开头。
// 直接拿原文当标题会显示成一串路径（Pi CLI 就是这样），所以改成「被引用会话的名字（引用）」。
var (
	sessionQuoteHeaderRe = regexp.MustCompile(`^<session\s[^>]*>`)
	sessionQuoteNameRe   = regexp.MustCompile(`name="([^"]*)"`)
	sessionQuoteTitleRe  = regexp.MustCompile(`title="([^"]*)"`)
)

const quotedTitleSuffix = "（引用）"

// parseQuotedSessionHeader 拆出引用头里的会话文件与当时记录的标题。
func parseQuotedSessionHeader(text string) (path, title string, ok bool) {
	header := sessionQuoteHeaderRe.FindString(strings.TrimSpace(text))
	if header == "" {
		return "", "", false
	}
	if sub := sessionQuoteNameRe.FindStringSubmatch(header); len(sub) >= 2 {
		path = unescapeXML(sub[1])
	}
	if sub := sessionQuoteTitleRe.FindStringSubmatch(header); len(sub) >= 2 {
		title = strings.TrimSpace(unescapeXML(sub[1]))
	}
	return path, title, true
}

// quotedTitleText 统一成「X（引用）」并限制长度。
func quotedTitleText(title string) string {
	title = strings.TrimSpace(strings.TrimSuffix(title, quotedTitleSuffix))
	if title == "" {
		return ""
	}
	limit := sessionTitleMax - len([]rune(quotedTitleSuffix)) - 1 // 还要留一位给省略号
	if runes := []rune(title); limit > 0 && len(runes) > limit {
		title = string(runes[:limit]) + "…"
	}
	return title + quotedTitleSuffix
}

// quotedSessionName 取被引用会话「当前」的名字：改过名也能跟上，读不到就用引用时记下的标题。
func quotedSessionName(text string) (string, bool) {
	path, embedded, ok := parseQuotedSessionHeader(text)
	if !ok {
		return "", false
	}
	name := liveSessionTitle(path)
	if name == "" {
		name = embedded
	}
	return strings.TrimSpace(name), name != ""
}

// quotedMessageBody 取引用块之后用户自己写的内容（引用消息形如 <session …>…</session> 后跟正文）。
func quotedMessageBody(text string) string {
	end := strings.LastIndex(text, "</session>")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(text[end+len("</session>"):])
}

// resolveQuotedMessage 处理「引用会话」的首条消息：
// 用户自己写的正文优先当标题，没有正文才用「被引用会话的名字（引用）」。
// 第二个返回值是被引用会话的名字，用于列表上的「引用」标记。
func resolveQuotedMessage(text string) (title, quoted string, ok bool) {
	quoted, hasQuote := quotedSessionName(text)
	if !hasQuote {
		return "", "", false
	}
	if body := quotedMessageBody(text); body != "" {
		if title := sessionTitleFromText(body); title != "" {
			return title, quoted, true
		}
	}
	if title := quotedTitleText(quoted); title != "" {
		return title, quoted, true
	}
	return "", quoted, false
}

// liveSessionTitle 读被引用会话文件里存的会话名（不再递归解析它自己的首条消息）。
// 路径来自会话内容里的引用头（用户消息可以随便写），只认 agent 会话目录下的 .jsonl：
// 否则一句 @ 引用就能让宿主去读任意本地文件、把里面的 name 字段显示在界面上。
func liveSessionTitle(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || isNetworkPath(trimmed) {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(trimmed), ".jsonl") {
		return ""
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return ""
	}
	if !strings.HasPrefix(normPathKey(abs)+string(os.PathSeparator), agentSessionsRoot()) {
		return ""
	}
	info, err := os.Stat(abs)
	if err != nil || info.IsDir() {
		return ""
	}
	return readSessionName(abs, info.Size(), nil)
}

func attachmentNameFromPath(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '\\' || r == '/' })
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}

func sessionTitleFromText(text string) string {
	if _, title, ok := parseQuotedSessionHeader(text); ok {
		// 引用消息：用户自己写的内容优先，其次才是「被引用的会话名（引用）」
		if body := quotedMessageBody(text); body != "" {
			return compactTitleText(body)
		}
		if title != "" {
			return quotedTitleText(title)
		}
	}
	return compactTitleText(text)
}

// compactTitleText 压成单行标题并截断：附件标记换成文件名，其余空白折叠。
func compactTitleText(text string) string {
	fallback := ""
	stripped := attachmentMarkerRe.ReplaceAllStringFunc(text, func(match string) string {
		sub := attachmentMarkerRe.FindStringSubmatch(match)
		if len(sub) >= 3 && fallback == "" {
			fallback = attachmentNameFromPath(unescapeXML(sub[2]))
		}
		return " "
	})
	compact := strings.Join(strings.Fields(stripped), " ")
	source := compact
	if source == "" {
		source = fallback
	}
	if source == "" {
		return ""
	}
	runes := []rune(source)
	if len(runes) > sessionTitleMax {
		return string(runes[:sessionTitleMax]) + "…"
	}
	return source
}

// userTextTitle 给「用户消息 → 标题」用：引用会话要现读被引用会话的名字，其余走纯文本规则。
func userTextTitle(text string) string {
	if title, _, ok := resolveQuotedMessage(text); ok {
		return title
	}
	return sessionTitleFromText(text)
}
func unescapeXML(value string) string {
	replacer := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&amp;", "&")
	return replacer.Replace(value)
}

// firstUserTitle 只取标题，给不需要「引用」信息的调用方用。
func firstUserTitle(lines []string, truncated bool) string {
	title, _ := firstUserTitleWithQuote(lines, truncated)
	return title
}

// firstUserTitleWithQuote 返回首条用户消息的标题，以及它引用的是哪个会话（没有引用时为空）。
// 引用消息里用户自己写的内容优先；只有引用块没有正文时才退成「原会话名（引用）」。
func firstUserTitleWithQuote(lines []string, truncated bool) (string, string) {
	for index, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			// 只有最后一行可能是「被截断的半条 JSON」；里面恰好是首条用户消息时，
			// 用容错方式把文本块捞出来，否则这条会话会被当成空会话藏起来。
			if truncated && index == len(lines)-1 {
				if title, quoted, ok := titleFromPartialUserLine(line); ok {
					return title, quoted
				}
			}
			continue
		}
		message := asMap(entry["message"])
		if len(message) == 0 {
			message = entry
		}
		if role, _ := message["role"].(string); role != "user" {
			continue
		}
		content := message["content"]
		if text, ok := content.(string); ok && text != "" {
			if title, quoted, ok := resolveQuotedMessage(text); ok {
				return title, quoted
			}
			if title := sessionTitleFromText(text); title != "" {
				return title, ""
			}
		}
		if parts, ok := content.([]any); ok {
			for _, part := range parts {
				partMap := asMap(part)
				if partMap["type"] == "text" {
					if text, ok := partMap["text"].(string); ok {
						if title, quoted, ok := resolveQuotedMessage(text); ok {
							return title, quoted
						}
						if title := sessionTitleFromText(text); title != "" {
							return title, ""
						}
					}
				}
			}
			for _, part := range parts {
				if asMap(part)["type"] == "image" {
					return "图片消息", ""
				}
			}
		}
		return "新会话", ""
	}
	return "", ""
}

var (
	partialUserRoleRe      = regexp.MustCompile(`"role"\s*:\s*"user"`)
	partialAssistantRoleRe = regexp.MustCompile(`"role"\s*:\s*"assistant"`)
	partialTextRe          = regexp.MustCompile(`"text"\s*:\s*("(?:[^"\\]|\\.)*")`)
)

// titleFromPartialUserLine 从「被截断的半条用户消息」里捞标题。
//
// readHeadText 只读文件开头，而首条用户消息可能整行带图片 base64（实测 137 KB），
// 这一行被截断后不是合法 JSON：直接跳过的话，会话会被当成空会话从列表里消失。
// 这里按字段退一步抽取：先取文本块（附件标记由 sessionTitleFromText 处理），
// 再退到「图片消息」。role 字段也可能被截断在长图片之后，此时只要没有明确的
// assistant 标记、又带着 content 数组，就按用户消息处理。
func titleFromPartialUserLine(line string) (string, string, bool) {
	if !strings.Contains(line, `"content"`) {
		return "", "", false
	}
	if !partialUserRoleRe.MatchString(line) && partialAssistantRoleRe.MatchString(line) {
		return "", "", false
	}
	for _, match := range partialTextRe.FindAllStringSubmatch(line, -1) {
		var text string
		if json.Unmarshal([]byte(match[1]), &text) != nil || text == "" {
			continue
		}
		if title, quoted, ok := resolveQuotedMessage(text); ok {
			return title, quoted, true
		}
		if title := sessionTitleFromText(text); title != "" {
			return title, "", true
		}
	}
	if strings.Contains(line, `"image"`) {
		return "图片消息", "", true
	}
	return "", "", false
}

func firstUserTitleFromMessages(messages []map[string]any) string {
	for _, message := range messages {
		if asString(message["role"]) != "user" {
			continue
		}
		content := message["content"]
		var text string
		switch value := content.(type) {
		case string:
			text = value
		case []any:
			var parts []string
			for _, part := range value {
				p := asMap(part)
				if p["type"] == "text" {
					parts = append(parts, asString(p["text"]))
				}
			}
			text = strings.Join(parts, " ")
		}
		if title, _, ok := resolveQuotedMessage(text); ok {
			return title
		}
		text = regexp.MustCompile(`(?s)<[^>]*>.*?</[^>]*>`).ReplaceAllString(text, " ")
		text = strings.Join(strings.Fields(text), " ")
		if text != "" {
			runes := []rune(text)
			if len(runes) > 40 {
				text = string(runes[:40])
			}
			return text
		}
	}
	return ""
}

// ---------- 会话名称（session_info） ----------

// 会话名称是 Pi 写进 JSONL 的一条 `session_info` 记录（后写的覆盖前面的，空名字表示清除）。
// 改名不会挪动文件里的位置，所以「最近一次改名」可能离文件末尾很远：这个长会话在 10 月
// 改过名，之后又追加了 100 多 MB，只看尾部就找不到了（CLI 从文件头扫，所以两边不一致）。
//
// 文件只追加，于是记住「已经扫到第几个字节」，下次只看新追加的部分；第一次碰到老文件
// 才从尾部 2MB 开始试，找不到再从头完整扫一遍。
type sessionNameCache struct {
	scanned int64 // 已经扫到的字节偏移
	mtimeMs int64
	hasName bool
	name    string
}

var (
	sessionNameMu       sync.Mutex
	sessionNameCacheMap = map[string]sessionNameCache{}
)

func readSessionName(file string, size int64, legacy any) string {
	legacyName := ""
	if text, ok := legacy.(string); ok {
		legacyName = sessionTitleFromText(text)
	}
	info, err := os.Stat(file)
	actualSize := size
	mtimeMs := int64(0)
	if err == nil {
		actualSize = info.Size()
		mtimeMs = info.ModTime().UnixMilli()
	}
	key := normPathKey(file)
	sessionNameMu.Lock()
	cached, hasCached := sessionNameCacheMap[key]
	sessionNameMu.Unlock()
	if hasCached && cached.scanned == actualSize && cached.mtimeMs == mtimeMs {
		if cached.hasName {
			return cached.name
		}
		return legacyName
	}

	state := sessionNameCache{}
	if hasCached && actualSize >= cached.scanned {
		state = cached
	}
	if actualSize > state.scanned {
		if state.scanned > 0 {
			// 只扫新追加的字节：改名总是追加在末尾
			if name, found, err := scanSessionNameRange(file, state.scanned, actualSize); err == nil && found {
				state.hasName, state.name = true, name
			}
		} else {
			tailStart := actualSize - sessionNameColdScan
			if tailStart < 0 {
				tailStart = 0
			}
			found := false
			if name, ok, err := scanSessionNameRange(file, tailStart, actualSize); err == nil && ok {
				state.hasName, state.name, found = true, name, true
			}
			if !found && tailStart > 0 {
				if name, ok, err := scanSessionNameRange(file, 0, actualSize); err == nil && ok {
					state.hasName, state.name = true, name
				}
			}
		}
	}
	state.scanned = actualSize
	state.mtimeMs = mtimeMs

	sessionNameMu.Lock()
	sessionNameCacheMap[key] = state
	if len(sessionNameCacheMap) > 200 {
		for old := range sessionNameCacheMap {
			if old != key {
				delete(sessionNameCacheMap, old)
				break
			}
		}
	}
	sessionNameMu.Unlock()
	if state.hasName {
		return state.name
	}
	return legacyName
}

// scanSessionNameRange 扫 [start,end) 这段，返回最后一条 session_info 的名字。
// start 落在某一行中间时，那半行解析失败会被跳过。
func scanSessionNameRange(file string, start, end int64) (string, bool, error) {
	if end <= start {
		return "", false, nil
	}
	f, err := os.Open(file)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return "", false, err
	}
	reader := bufio.NewReaderSize(io.LimitReader(f, end-start), sessionNameChunkSize)
	name := ""
	found := false
	for {
		line, readErr := reader.ReadString('\n')
		if trimmed := strings.TrimSpace(line); trimmed != "" && strings.Contains(trimmed, `"session_info"`) {
			var entry map[string]any
			if json.Unmarshal([]byte(trimmed), &entry) == nil && entry["type"] == "session_info" {
				name = sessionTitleFromText(asString(entry["name"]))
				found = true
			}
		}
		if readErr != nil {
			break
		}
	}
	return name, found, nil
}

// ---------- 历史解析 ----------

func parseSessionEntries(text string) []map[string]any {
	entries := []map[string]any{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry map[string]any
		if json.Unmarshal([]byte(line), &entry) != nil {
			continue
		}
		if entry != nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func messagesFromEntries(entries []map[string]any) []map[string]any {
	messages := []map[string]any{}
	if len(entries) == 0 {
		return messages
	}
	linked := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if entry["type"] == "session" {
			continue
		}
		if _, ok := entry["id"].(string); ok {
			linked = append(linked, entry)
		}
	}
	branch := entries
	hasParent := false
	for _, entry := range linked {
		if _, ok := entry["parentId"]; ok {
			hasParent = true
			break
		}
	}
	if len(linked) > 0 && hasParent {
		index := map[string]map[string]any{}
		for _, entry := range linked {
			index[asString(entry["id"])] = entry
		}
		visited := map[string]bool{}
		selected := []map[string]any{}
		var entry map[string]any
		if len(linked) > 0 {
			entry = linked[len(linked)-1]
		}
		for entry != nil {
			id := asString(entry["id"])
			if id == "" || visited[id] {
				break
			}
			visited[id] = true
			selected = append(selected, entry)
			parentID := asString(entry["parentId"])
			if parentID == "" {
				break
			}
			entry = index[parentID]
		}
		for left, right := 0, len(selected)-1; left < right; left, right = left+1, right-1 {
			selected[left], selected[right] = selected[right], selected[left]
		}
		branch = selected
	}
	for _, entry := range branch {
		var payload map[string]any
		if entry["type"] == "message" {
			payload = asMap(entry["message"])
		} else if _, ok := entry["role"]; ok {
			payload = entry
		}
		if payload == nil {
			continue
		}
		role := asString(payload["role"])
		if role == "" || !historyRoles[role] {
			continue
		}
		messages = append(messages, payload)
	}
	return messages
}

func countBlocks(message map[string]any) int {
	switch asString(message["role"]) {
	case "user", "bashExecution":
		return 1
	case "assistant":
		count := 0
		if parts, ok := message["content"].([]any); ok {
			for _, part := range parts {
				p := asMap(part)
				switch asString(p["type"]) {
				case "thinking":
					if strings.TrimSpace(asString(p["thinking"])) != "" {
						count++
					}
				case "text":
					if strings.TrimSpace(asString(p["text"])) != "" {
						count++
					}
				case "toolCall":
					count++
				}
			}
		}
		if asString(message["stopReason"]) == "error" && asString(message["errorMessage"]) != "" {
			count++
		}
		return count
	}
	return 0
}

func sliceHistoryPage(history []map[string]any, endIndex, limit, minTurns, minBlocks int) map[string]any {
	total := len(history)
	size := limit
	if size <= 0 {
		size = historyPageSize
	}
	if size > historyMaxPage {
		size = historyMaxPage
	}
	requested := endIndex
	if requested <= 0 {
		requested = total
	}
	end := requested
	if end < 0 {
		end = 0
	}
	if end > total {
		end = total
	}
	start := end - size
	if start < 0 {
		start = 0
	}
	if start > 0 {
		floor := end - historyMaxPage
		if floor < 0 {
			floor = 0
		}
		probe := start
		for probe > floor && asString(history[probe]["role"]) != "user" {
			probe--
		}
		if probe > 0 && asString(history[probe]["role"]) == "user" && start-probe <= historyAlignWindow {
			start = probe
		}
	}
	if minTurns > 0 && start > 0 {
		users := 0
		for i := start; i < end; i++ {
			if asString(history[i]["role"]) == "user" {
				users++
			}
		}
		probe := start
		for users < minTurns && probe > 0 && end-probe < historyMaxPage {
			probe--
			if asString(history[probe]["role"]) == "user" {
				users++
			}
		}
		start = probe
	}
	if minBlocks > 0 && start > 0 {
		blocks := 0
		for i := start; i < end; i++ {
			blocks += countBlocks(history[i])
		}
		probe := start
		for blocks < minBlocks && probe > 0 && end-probe < historyMaxPage {
			probe--
			blocks += countBlocks(history[probe])
		}
		start = probe
	}
	page := make([]map[string]any, end-start)
	copy(page, history[start:end])
	return map[string]any{"messages": page, "startIndex": start, "endIndex": end, "total": total}
}

type historyCache struct {
	mu      sync.Mutex
	mtimeMs int64
	size    int64
	offset  int64
	entries []map[string]any
	history []map[string]any
	// usedAt 是最近一次命中 / 写入的时间（纳秒）：淘汰时先丢最久没用的那条。
	// 用原子量而不是 mu 保护，避免和读缓存的路径争同一把锁。
	usedAt atomic.Int64
}

var (
	historyCacheMu sync.Mutex
	historyCaches  = map[string]*historyCache{}
)

func cloneHistorySlice(items []map[string]any) []map[string]any {
	out := make([]map[string]any, len(items))
	copy(out, items)
	return out
}

func readSessionHistory(file string) []map[string]any {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return []map[string]any{}
	}
	key := normPathKey(file)
	mtime := info.ModTime().UnixMilli()
	size := info.Size()

	historyCacheMu.Lock()
	hit := historyCaches[key]
	historyCacheMu.Unlock()
	if hit != nil {
		hit.usedAt.Store(time.Now().UnixNano())
	}

	if hit != nil {
		hit.mu.Lock()
		if hit.mtimeMs == mtime && hit.size == size {
			out := cloneHistorySlice(hit.history)
			hit.mu.Unlock()
			return out
		}
		if size > hit.offset {
			// 只解析新追加的完整行。
			f, err := os.Open(file)
			if err == nil {
				_, _ = f.Seek(hit.offset, 0)
				buf := make([]byte, size-hit.offset)
				// 单次 Read 不保证读满（大块追加时尤其），读不满会漏掉后半截新消息
				n, _ := io.ReadFull(f, buf)
				_ = f.Close()
				chunk := buf[:n]
				if lastBreak := lastIndexByte(chunk, '\n'); lastBreak >= 0 {
					hit.entries = append(hit.entries, parseSessionEntries(string(chunk[:lastBreak+1]))...)
					hit.offset += int64(lastBreak + 1)
				}
				hit.history = messagesFromEntries(hit.entries)
				hit.size = size
				hit.mtimeMs = mtime
				out := cloneHistorySlice(hit.history)
				hit.mu.Unlock()
				return out
			}
		}
		hit.mu.Unlock()
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return []map[string]any{}
	}
	entries := parseSessionEntries(string(data))
	history := messagesFromEntries(entries)
	historyCacheMu.Lock()
	cache := &historyCache{mtimeMs: mtime, size: size, offset: size, entries: entries, history: history}
	cache.usedAt.Store(time.Now().UnixNano())
	historyCaches[key] = cache
	evictHistoryCachesLocked(key)
	historyCacheMu.Unlock()
	return cloneHistorySlice(history)
}

// 会话历史缓存同时按条数和总字节数（会话文件大小，近似内存占用）限制。
// 带 4K 截图的会话单个就上百 MB，只按 24 条限制最坏会占掉几个 GB。
const (
	historyCacheMaxEntries = 24
	historyCacheMaxBytes   = 256 * 1024 * 1024
)

// evictHistoryCachesLocked 淘汰缓存直到两项限制都满足，keep（刚读的这条）始终保留。
// 按 usedAt 从最久没用的开始丢，避免 map 随机顺序把用户正在来回切的会话删掉又重读。
// 调用方需持有 historyCacheMu（加锁顺序：historyCacheMu → historyCache.mu）。
func evictHistoryCachesLocked(keep string) {
	total := int64(0)
	for _, item := range historyCaches {
		total += item.cachedBytes()
	}
	for len(historyCaches) > historyCacheMaxEntries || total > historyCacheMaxBytes {
		oldestKey := ""
		var oldestAt int64
		for key, item := range historyCaches {
			if key == keep {
				continue
			}
			at := item.usedAt.Load()
			if oldestKey == "" || at < oldestAt {
				oldestKey, oldestAt = key, at
			}
		}
		if oldestKey == "" {
			return
		}
		total -= historyCaches[oldestKey].cachedBytes()
		delete(historyCaches, oldestKey)
	}
}

func (c *historyCache) cachedBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.size
}

func lastIndexByte(data []byte, b byte) int {
	for i := len(data) - 1; i >= 0; i-- {
		if data[i] == b {
			return i
		}
	}
	return -1
}

func readSessionHistoryPage(file string, endIndex, limit, minTurns, minBlocks int) map[string]any {
	return sliceHistoryPage(historyForPage(readSessionHistory(file), file), endIndex, limit, minTurns, minBlocks)
}

// historyInlineImageLimit 是历史分页里图片可以直接内联的上限（base64 长度）。
// 超过就只传引用，界面渲染时再按需向后端要：带 4K 截图的会话一条消息就能有几十 MB，
// 整页塞给 WebView 会让打开会话卡好几秒。
const historyInlineImageLimit = 32 * 1024

// historyForPage 复制一份历史，把大图替换成 {mimeType, bytes, ref}，不修改缓存里的原数据。
func historyForPage(history []map[string]any, file string) []map[string]any {
	out := make([]map[string]any, len(history))
	copy(out, history)
	for index, message := range out {
		parts, ok := message["content"].([]any)
		if !ok || !hasLargeInlineImage(parts) {
			continue
		}
		clone := make(map[string]any, len(message))
		for key, value := range message {
			clone[key] = value
		}
		next := make([]any, len(parts))
		for partIndex, part := range parts {
			partMap := asMap(part)
			data := asString(partMap["data"])
			if asString(partMap["type"]) != "image" || len(data) <= historyInlineImageLimit {
				next[partIndex] = part
				continue
			}
			next[partIndex] = map[string]any{
				"type":     "image",
				"mimeType": asString(partMap["mimeType"]),
				"bytes":    len(data) * 3 / 4,
				"ref":      imageRef(file, index, partIndex),
			}
		}
		clone["content"] = next
		out[index] = clone
	}
	return out
}

func hasLargeInlineImage(parts []any) bool {
	for _, part := range parts {
		partMap := asMap(part)
		if asString(partMap["type"]) == "image" && len(asString(partMap["data"])) > historyInlineImageLimit {
			return true
		}
	}
	return false
}

// imageRef 编码「哪份会话的哪条消息的第几张图」：file|messageIndex:partIndex
func imageRef(file string, messageIndex, partIndex int) string {
	return file + "|" + strconv.Itoa(messageIndex) + ":" + strconv.Itoa(partIndex)
}

func parseImageRef(ref string) (file string, messageIndex, partIndex int, ok bool) {
	bar := strings.LastIndex(ref, "|")
	if bar <= 0 {
		return "", 0, 0, false
	}
	file = ref[:bar]
	rest := ref[bar+1:]
	colon := strings.Index(rest, ":")
	if colon <= 0 {
		return "", 0, 0, false
	}
	messageIndex, err1 := strconv.Atoi(rest[:colon])
	partIndex, err2 := strconv.Atoi(rest[colon+1:])
	if err1 != nil || err2 != nil || messageIndex < 0 || partIndex < 0 {
		return "", 0, 0, false
	}
	return file, messageIndex, partIndex, true
}

func clearSessionHistoryCache(file string) {
	historyCacheMu.Lock()
	defer historyCacheMu.Unlock()
	if file == "" {
		historyCaches = map[string]*historyCache{}
		return
	}
	delete(historyCaches, normPathKey(file))
}

// ---------- 会话摘要 / 列表 ----------

type sessionSummary struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Title string `json:"title"`
	Empty bool   `json:"empty"`
	// Quoted 非空表示这个会话是引用另一个会话开的，值是那次引用时的会话名（列表上显示「引用」标记）
	Quoted    string `json:"quoted,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Cwd       string `json:"cwd,omitempty"`
	Project   string `json:"project,omitempty"`
	// Missing 只在「全部对话」里出现：会话所属的项目目录已经不在了，只能看、不能打开。
	Missing bool `json:"missing,omitempty"`
}

type sessionMetaCached struct {
	mtimeMs int64
	size    int64
	summary sessionSummary
}

var (
	sessionMetaMu    sync.Mutex
	sessionMetaCache = map[string]sessionMetaCached{}
)

func sessionTimestamp(header any, mtimeMs int64) int64 {
	headerMs := int64(0)
	if text, ok := header.(string); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
			headerMs = parsed.UnixMilli()
		}
	}
	if mtimeMs > headerMs {
		return mtimeMs
	}
	return headerMs
}

func summarizeSessionFile(file string) (sessionSummary, bool) {
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return sessionSummary{}, false
	}
	key := normPathKey(file)
	sessionMetaMu.Lock()
	cached, hasCache := sessionMetaCache[key]
	sessionMetaMu.Unlock()

	// 先看缓存再读盘：以前命中之前也会读 512 KB，会话一多列表就明显变慢。
	if hasCache && cached.mtimeMs == info.ModTime().UnixMilli() && cached.size == info.Size() {
		return cached.summary, true
	}
	head, truncated := readHeadText(file, info.Size(), sessionHeadLimit)
	lines := strings.Split(head, "\n")
	header := map[string]any{}
	if len(lines) > 0 {
		_ = json.Unmarshal([]byte(strings.TrimSpace(lines[0])), &header)
	}
	cwd := asString(header["cwd"])
	project := ""
	if cwd != "" {
		project = filepath.Base(cwd)
	}
	title, quoted := firstUserTitleWithQuote(lines, truncated)
	customTitle := readSessionName(file, info.Size(), header["name"])
	summary := sessionSummary{
		ID:        file,
		Path:      file,
		Title:     firstNonEmpty(customTitle, title, "新会话"),
		Quoted:    quoted,
		Empty:     customTitle == "" && title == "",
		Timestamp: sessionTimestamp(header["timestamp"], info.ModTime().UnixMilli()),
		Cwd:       cwd,
		Project:   project,
	}
	sessionMetaMu.Lock()
	// Cwd / Project 也一起缓存：命中时要能直接返回，不必再读一遍文件头。
	sessionMetaCache[key] = sessionMetaCached{mtimeMs: info.ModTime().UnixMilli(), size: info.Size(), summary: summary}
	sessionMetaMu.Unlock()
	return summary, true
}

// sessionHeadLimit 是摘要时读多少字节。第一条用户消息可能带整张图片的 base64
// （实测有 137 KB 的一行），窗口太小会把那一行截断、JSON 解析失败，会话就被当成
// 「新会话」隐藏掉。
const sessionHeadLimit = 512 * 1024

// readHeadText 读文件开头，并告知是否被截断（截断时最后一行可能不完整）。
func readHeadText(file string, size, maxBytes int64) (string, bool) {
	if size <= maxBytes {
		data, _ := os.ReadFile(file)
		return string(data), false
	}
	f, err := os.Open(file)
	if err != nil {
		return "", true
	}
	defer f.Close()
	buf := make([]byte, maxBytes)
	// 单次 Read 不保证读满（大文件尤其），读不满会让首条消息少半截
	n, _ := io.ReadFull(f, buf)
	return string(buf[:n]), true
}

func listSessions(cwd string, keep ...string) []sessionSummary {
	dir := sessionDir(cwd)
	names := readDirNames(dir)
	keepSet := map[string]bool{}
	for _, item := range keep {
		if item != "" {
			keepSet[normPathKey(item)] = true
		}
	}
	items := []sessionSummary{}
	for _, name := range names {
		if !strings.HasSuffix(strings.ToLower(name), ".jsonl") {
			continue
		}
		summary, ok := summarizeSessionFile(filepath.Join(dir, name))
		if !ok {
			continue
		}
		if summary.Empty && !keepSet[normPathKey(summary.Path)] {
			continue
		}
		items = append(items, summary)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Timestamp > items[j].Timestamp })
	return items
}

var (
	crossProjectMu    sync.Mutex
	crossProjectCache = map[string]struct {
		at    time.Time
		items []sessionSummary
	}{}
)

func listCrossProjectSessions(limit int) []sessionSummary {
	root := agentSessionsRoot()
	crossProjectMu.Lock()
	cached, ok := crossProjectCache[root]
	crossProjectMu.Unlock()
	if ok && time.Since(cached.at) < 3*time.Second {
		if len(cached.items) > limit {
			return cached.items[:limit]
		}
		return cached.items
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return []sessionSummary{}
	}
	type picked struct {
		file string
		at   int64
	}
	var picks []picked
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		files := readDirNames(filepath.Join(root, entry.Name()))
		var recent []picked
		for _, name := range files {
			if !strings.HasSuffix(strings.ToLower(name), ".jsonl") {
				continue
			}
			file := filepath.Join(root, entry.Name(), name)
			info, err := os.Stat(file)
			if err != nil || info.IsDir() {
				continue
			}
			recent = append(recent, picked{file, info.ModTime().UnixMilli()})
		}
		sort.Slice(recent, func(i, j int) bool { return recent[i].at > recent[j].at })
		if len(recent) > 4 {
			recent = recent[:4]
		}
		picks = append(picks, recent...)
	}
	sort.Slice(picks, func(i, j int) bool { return picks[i].at > picks[j].at })
	items := []sessionSummary{}
	for index, candidate := range picks {
		if len(items) >= limit || index >= limit {
			break
		}
		if summary, ok := summarizeSessionFile(candidate.file); ok && !summary.Empty {
			items = append(items, summary)
		}
		if index%3 == 2 {
			runtime.Gosched()
		}
	}
	crossProjectMu.Lock()
	crossProjectCache[root] = struct {
		at    time.Time
		items []sessionSummary
	}{time.Now(), items}
	crossProjectMu.Unlock()
	if len(items) > limit {
		return items[:limit]
	}
	return items
}

func isKnownEmptySession(file string) bool {
	key := normPathKey(file)
	sessionMetaMu.Lock()
	cached, ok := sessionMetaCache[key]
	sessionMetaMu.Unlock()
	if !ok || !cached.summary.Empty {
		return false
	}
	info, err := os.Stat(file)
	return err == nil && info.ModTime().UnixMilli() == cached.mtimeMs && info.Size() == cached.size
}

// cloneSessionToWorkspace 复制会话到另一个工作区，并更新首行的 cwd/id/timestamp。
func cloneSessionToWorkspace(srcFile, targetCwd string) (string, error) {
	data, err := os.ReadFile(srcFile)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	now := time.Now().UTC()
	nowISO := now.Format("2006-01-02T15:04:05.000Z")
	newID := randomUUID()
	if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
		var head map[string]any
		if json.Unmarshal([]byte(lines[0]), &head) == nil && head["type"] == "session" {
			head["cwd"] = targetCwd
			head["id"] = newID
			head["timestamp"] = nowISO
			if encoded, err := json.Marshal(head); err == nil {
				lines[0] = string(encoded)
			}
		}
	}
	destDir := sessionDir(targetCwd)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s_%s.jsonl", strings.NewReplacer(":", "-", ".", "-").Replace(nowISO), newID)
	dest := filepath.Join(destDir, name)
	content := strings.Join(lines, "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if err := atomicWriteText(dest, content); err != nil {
		return "", err
	}
	return dest, nil
}

// ---------- 会话上下文（@ 引用对话） ----------

var sessionBlockMarkerRe = regexp.MustCompile(`(?s)<(file|directory|session) name="([^"]*)"[^>]*>.*?</(?:file|directory|session)>`)

func stripAttachmentMarkers(input string) string {
	return sessionBlockMarkerRe.ReplaceAllStringFunc(input, func(match string) string {
		sub := sessionBlockMarkerRe.FindStringSubmatch(match)
		label := "文件"
		if len(sub) >= 2 {
			switch sub[1] {
			case "directory":
				label = "目录"
			case "session":
				label = "对话"
			}
		}
		name := ""
		if len(sub) >= 3 {
			name = sub[2]
		}
		return "[" + label + ": " + name + "]"
	})
}

func messageText(message map[string]any) string {
	role := asString(message["role"])
	if role == "toolResult" {
		return ""
	}
	content := message["content"]
	if text, ok := content.(string); ok {
		return stripAttachmentMarkers(text)
	}
	parts, ok := content.([]any)
	if !ok {
		return ""
	}
	var out []string
	for _, part := range parts {
		p := asMap(part)
		switch asString(p["type"]) {
		case "text":
			out = append(out, stripAttachmentMarkers(asString(p["text"])))
		case "image":
			out = append(out, "[图片]")
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func clipText(value string, limit int) string {
	text := strings.TrimSpace(strings.ReplaceAll(value, "\r\n", "\n"))
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + fmt.Sprintf("…（其后省略 %d 字）", len(runes)-limit)
}

type digestResult struct {
	text    string
	total   int
	kept    int
	omitted int
}

func formatSessionDigest(messages []map[string]any) digestResult {
	type row struct {
		role string
		text string
	}
	rows := []row{}
	for _, message := range messages {
		text := messageText(message)
		if text == "" {
			continue
		}
		role := "用户"
		if asString(message["role"]) == "assistant" {
			role = "助手"
		}
		rows = append(rows, row{role, clipText(text, sessionDigestPerMsg)})
	}
	if len(rows) == 0 {
		return digestResult{text: "（这个会话还没有可读的文字内容）"}
	}
	headCount := sessionDigestHead
	if headCount > len(rows) {
		headCount = len(rows)
	}
	head := rows[:headCount]
	used := 0
	for _, item := range head {
		used += len([]rune(item.text)) + len([]rune(item.role)) + 2
	}
	var tail []row
	index := len(rows)
	for index > headCount {
		item := rows[index-1]
		cost := len([]rune(item.text)) + len([]rune(item.role)) + 2
		if used+cost > sessionDigestMax {
			break
		}
		tail = append([]row{item}, tail...)
		used += cost
		index--
	}
	omitted := len(rows) - headCount - len(tail)
	if omitted < 0 {
		omitted = 0
	}
	lines := []string{}
	for _, item := range head {
		lines = append(lines, item.role+"："+item.text)
	}
	if omitted > 0 {
		lines = append(lines, fmt.Sprintf("…（省略中间 %d 条消息）…", omitted))
	}
	for _, item := range tail {
		lines = append(lines, item.role+"："+item.text)
	}
	return digestResult{text: strings.Join(lines, "\n\n"), total: len(rows), kept: len(head) + len(tail), omitted: omitted}
}

func sessionContextBlock(file, title string, messages []map[string]any) string {
	digest := formatSessionDigest(messages)
	if strings.TrimSpace(title) == "" {
		title = "未命名会话"
	}
	total := len(messages)
	scope := ""
	if digest.total > 0 && digest.total != total {
		scope = fmt.Sprintf("（其中 %d 条有文字）", digest.total)
	}
	head := []string{
		fmt.Sprintf("下面是用户通过 @ 引用的另一个会话「%s」，只保留关键片段：", title),
		fmt.Sprintf("共 %d 条消息%s，这里保留 %d 条%s。", total, scope, digest.kept, map[bool]string{true: fmt.Sprintf("（省略 %d 条）", digest.omitted), false: ""}[digest.omitted > 0]),
	}
	headText := strings.Join(head, "\n")
	// 正文是另一个会话里的原文，里面可能带着 `</session>`：不转义就会提前闭合引用块，
	// 界面解析（session-block.ts / queue-prompt.ts / attachments.ts 的非贪婪匹配）和
	// 卡片渲染都会把后面的内容当成本条消息的一部分。
	body := strings.ReplaceAll(digest.text, "</session", "&lt;/session")
	return strings.Join([]string{
		fmt.Sprintf(`<session name="%s" title="%s" messages="%d">`, escapeXML(file), escapeXML(title), total),
		headText,
		"",
		body,
		"</session>",
		"",
	}, "\n")
}

// ---------- 全部对话（跨项目，相当于 CLI 的 /resume --all） ----------

var (
	allSessionsMu    sync.Mutex
	allSessionsCache = map[string]struct {
		at    time.Time
		items []sessionSummary
	}{}
)

// allSessionsLimit 是「全部对话」一次最多给多少条。
// 会话再多也不该把上万条摘要一次塞进界面：够搜、够翻就行，其余靠搜索范围收窄。
const allSessionsLimit = 500

// allSessionsScanFactor 限制「为了凑够 limit 条非空会话，最多看一眼多少个文件」。
// 会话目录里空会话（开了没说话）不少，只看 limit 个的话列表会稀稀拉拉。
const allSessionsScanFactor = 4

// listAllSessions 扫 ~/.pi/agent/sessions 下所有项目目录，按时间倒序返回全部会话。
//
// 和 listCrossProjectSessions 的区别：那个是给「@ 引用」用的，每个项目只取最近 4 条；
// 这里是完整列表（上限 500），并且标出「项目目录已经不在了」的会话。
func listAllSessions(limit int) []sessionSummary {
	if limit <= 0 || limit > allSessionsLimit {
		limit = allSessionsLimit
	}
	root := agentSessionsRoot()
	allSessionsMu.Lock()
	cached, ok := allSessionsCache[root]
	allSessionsMu.Unlock()
	if ok && time.Since(cached.at) < 3*time.Second {
		return sliceSessions(cached.items, limit)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return []sessionSummary{}
	}
	type candidate struct {
		file string
		at   int64
	}
	var picks []candidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		for _, name := range readDirNames(dir) {
			if !strings.HasSuffix(strings.ToLower(name), ".jsonl") {
				continue
			}
			file := filepath.Join(dir, name)
			info, err := os.Stat(file)
			if err != nil || info.IsDir() {
				continue
			}
			picks = append(picks, candidate{file, info.ModTime().UnixMilli()})
		}
	}
	sort.Slice(picks, func(i, j int) bool { return picks[i].at > picks[j].at })

	items := []sessionSummary{}
	scanned := 0
	maxScan := limit * allSessionsScanFactor
	for _, pick := range picks {
		if len(items) >= limit || scanned >= maxScan {
			break
		}
		scanned++
		summary, ok := summarizeSessionFile(pick.file)
		if !ok || summary.Empty {
			continue
		}
		// 项目目录被删 / 挪走了：会话本身还能读，但不能切过去开会话。
		// 这里只在拷贝上标，不写回缓存 —— 目录随时可能被恢复。
		if summary.Cwd != "" && !dirExists(summary.Cwd) {
			summary.Missing = true
		}
		items = append(items, summary)
		if scanned%3 == 0 {
			runtime.Gosched()
		}
	}

	allSessionsMu.Lock()
	allSessionsCache[root] = struct {
		at    time.Time
		items []sessionSummary
	}{time.Now(), items}
	allSessionsMu.Unlock()
	return sliceSessions(items, limit)
}

func sliceSessions(items []sessionSummary, limit int) []sessionSummary {
	if limit <= 0 || len(items) <= limit {
		return items
	}
	return items[:limit]
}

// forgetAllSessionsCache 在会话被删 / 改名后调用，避免 3 秒内又看到一个已经没了的条目。
func forgetAllSessionsCache() {
	allSessionsMu.Lock()
	allSessionsCache = map[string]struct {
		at    time.Time
		items []sessionSummary
	}{}
	allSessionsMu.Unlock()
}
