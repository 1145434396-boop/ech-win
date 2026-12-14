package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 原生 Antigravity 适配器（对齐 Mac 版回响 v0.21.1 EchoAntigravity.swift）：
// - 默认合并 ~/.gemini/antigravity-cli（CLI 优先）与 ~/.gemini/antigravity（桌面/IDE）
// - 备份写入 <root>/<computer>/antigravity/：sessions/<uuid>.jsonl、session_index.jsonl、备份记录.json
// - 读取并解析原生 {"step_index":...} 格式，支持 /rewind 过滤、工具名归一化与 Token 统计

type agIndexEntry struct {
	Archived bool   `json:"archived"`
	CWD      string `json:"cwd"`
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
	Source   string `json:"source"`
	Title    string `json:"title"`
}

type agExternalMeta struct {
	Title string
	CWD   string
	Sub   bool
}

var (
	agLinePrefix = []byte(`{"step_index":`)
	agMetaTagsRe = regexp.MustCompile(`(?s)<(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(?:ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>`)
	agSubagentRe = regexp.MustCompile(`(?s)\[Message\][^\n]*?\bsender=([0-9a-zA-Z_-]{6,64})\s[^\n]*?\bcontent=(.+)$`)
	agGenericHdr = regexp.MustCompile(`^(?:(?:Created At|Completed At|Duration):[^\n]*(?:\n|$))+`)
)

// agRoots：Antigravity 来源目录列表（CLI 优先，桌面版次之）。
// Source.Dir 留空时默认自动探测 ~/.gemini/antigravity-cli 与 ~/.gemini/antigravity；
// 显式指定了目录时按指定目录（支持用分号分隔多个目录）。
func agRoots(dir string) []string {
	var raw []string
	if trim(dir) != "" {
		for _, p := range strings.Split(dir, ";") {
			if p = trim(p); p != "" {
				raw = append(raw, p)
			}
		}
	} else {
		raw = []string{
			filepath.Join(home, ".gemini", "antigravity-cli"),
			filepath.Join(home, ".gemini", "antigravity"),
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, r := range raw {
		c := filepath.Clean(r)
		k := strings.ToLower(c)
		if !seen[k] && isDir(filepath.Join(c, "brain")) {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

func isAntigravityLine(b []byte) bool {
	b = bytes.TrimSpace(b)
	return bytes.HasPrefix(b, agLinePrefix)
}

func isAntigravityFile(path string) bool {
	matched := false
	eachLine(path, func(b []byte, _ int) error {
		b = bytes.TrimSpace(b)
		if len(b) == 0 {
			return nil
		}
		matched = bytes.HasPrefix(b, agLinePrefix)
		return errStop
	})
	return matched
}

func agSessionIDFromPath(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if base == "transcript_full" || base == "transcript" {
		// brain/<UUID>/.system_generated/logs/transcript_full.jsonl
		p := filepath.Dir(filepath.Dir(filepath.Dir(path)))
		if name := filepath.Base(p); name != "" && name != "." {
			return name
		}
	}
	return base
}

func parseAGWorkspaceURIs(raw string) string {
	s := trim(raw)
	if s == "" {
		return ""
	}
	first := s
	if strings.HasPrefix(s, "[") {
		var list []string
		if json.Unmarshal([]byte(s), &list) == nil {
			for _, u := range list {
				if u = trim(u); u != "" {
					first = u
					break
				}
			}
		}
	}
	if strings.HasPrefix(first, "file://") {
		without := strings.TrimPrefix(first, "file://")
		if dec, err := url.PathUnescape(without); err == nil {
			without = dec
		}
		// Windows file:///C:/... → C:/...
		if len(without) >= 3 && without[0] == '/' && without[2] == ':' {
			without = without[1:]
		}
		first = without
	}
	first = strings.ReplaceAll(first, `\`, "/")
	for len(first) > 1 && strings.HasSuffix(first, "/") {
		first = first[:len(first)-1]
	}
	return first
}

// unescapePbtxtString：解码 Protobuf TextFormat 字符串（含 UTF-8 八进制转义 \345\233\236）
func unescapePbtxtString(raw string) string {
	b := []byte(raw)
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); {
		if b[i] == '\\' && i+1 < len(b) {
			next := b[i+1]
			switch {
			case next == 'n':
				out = append(out, '\n')
				i += 2
			case next == 'r':
				out = append(out, '\r')
				i += 2
			case next == 't':
				out = append(out, '\t')
				i += 2
			case next == '"', next == '\'', next == '\\':
				out = append(out, next)
				i += 2
			case next >= '0' && next <= '7':
				val, cnt, j := 0, 0, i+1
				for j < len(b) && cnt < 3 && b[j] >= '0' && b[j] <= '7' {
					val = val*8 + int(b[j]-'0')
					j++
					cnt++
				}
				out = append(out, byte(val&0xFF))
				i = j
			case next == 'x':
				val, cnt, j := 0, 0, i+2
				for j < len(b) && cnt < 2 {
					c := b[j]
					var d int
					switch {
					case c >= '0' && c <= '9':
						d = int(c - '0')
					case c >= 'A' && c <= 'F':
						d = int(c-'A') + 10
					case c >= 'a' && c <= 'f':
						d = int(c-'a') + 10
					default:
						d = -1
					}
					if d < 0 {
						break
					}
					val = val*16 + d
					j++
					cnt++
				}
				if cnt > 0 {
					out = append(out, byte(val&0xFF))
					i = j
				} else {
					out = append(out, b[i])
					i++
				}
			default:
				out = append(out, next)
				i += 2
			}
		} else {
			out = append(out, b[i])
			i++
		}
	}
	return string(out)
}

func parseAGPbtxt(text string) (title string, archived bool) {
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "title") {
			if idx := strings.IndexByte(line, ':'); idx >= 0 {
				rest := strings.TrimSpace(line[idx+1:])
				if len(rest) >= 2 && strings.HasPrefix(rest, `"`) && strings.HasSuffix(rest, `"`) {
					if dec := trim(unescapePbtxtString(rest[1 : len(rest)-1])); dec != "" {
						title = dec
					}
				}
			}
		} else if strings.HasPrefix(line, "archived") {
			if idx := strings.IndexByte(line, ':'); idx >= 0 {
				rest := strings.ToLower(strings.TrimSpace(line[idx+1:]))
				if rest == "true" || rest == "1" {
					archived = true
				}
			}
		}
	}
	return title, archived
}

// collectAGMetadata：聚合多个根目录的 brain、subagents、conversation_summaries.db、history.jsonl、annotations/*.pbtxt
// roots 按优先级排序（CLI 在前，桌面版在后）
func collectAGMetadata(roots []string) map[string]*agIndexEntry {
	m := map[string]*agIndexEntry{}
	hasAnnTitle := map[string]bool{}
	cliPresent := map[string]bool{}
	ensure := func(id, tag string) *agIndexEntry {
		if m[id] == nil {
			m[id] = &agIndexEntry{ID: id, Source: tag}
		}
		return m[id]
	}

	// 反序处理：低优先级先写，高优先级 CLI 后覆写非空字段
	for i := len(roots) - 1; i >= 0; i-- {
		root := roots[i]
		isPrimary := i == 0
		base := strings.ToLower(filepath.Base(root))
		defaultTag := "desktop"
		if strings.Contains(base, "cli") || isPrimary {
			defaultTag = "cli"
		}

		// 1. brain/<UUID> 与 subagents/*.json
		brain := filepath.Join(root, "brain")
		for _, e := range listDir(brain) {
			if !e.IsDir() {
				continue
			}
			cid := e.Name()
			cdir := filepath.Join(brain, cid)
			if agTranscript(cdir) != "" {
				en := ensure(cid, defaultTag)
				if defaultTag == "cli" {
					cliPresent[cid] = true
					en.Source = "cli"
				}
			}
			subDir := filepath.Join(cdir, ".system_generated", "subagents")
			for _, sf := range listDir(subDir) {
				if sf.IsDir() || !strings.HasSuffix(sf.Name(), ".json") {
					continue
				}
				subID := strings.TrimSuffix(sf.Name(), ".json")
				if subID == "" {
					continue
				}
				en := ensure(subID, defaultTag)
				if en.ParentID == "" {
					en.ParentID = cid
				}
			}
		}

		// 2. conversation_summaries.db（只读）
		dbPath := filepath.Join(root, "conversation_summaries.db")
		if exists(dbPath) {
			if db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?mode=ro&_pragma=busy_timeout(5000)"); err == nil {
				cols := map[string]bool{}
				if rows, err := db.Query("PRAGMA table_info(conversation_summaries)"); err == nil {
					for rows.Next() {
						var cid int
						var name, ctype string
						var notnull, pk int
						var dflt sql.NullString
						if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) == nil {
							cols[name] = true
						}
					}
					rows.Close()
				}
				if cols["conversation_id"] {
					sel := func(c, fallback string) string {
						if cols[c] {
							return "COALESCE(" + c + ", " + fallback + ")"
						}
						return fallback
					}
					q := fmt.Sprintf("SELECT conversation_id, %s, %s, %s, %s, %s FROM conversation_summaries",
						sel("title", "''"), sel("workspace_uris", "''"), sel("parent_conversation_id", "''"),
						sel("nesting_depth", "0"), sel("source", "''"))
					if rows, err := db.Query(q); err == nil {
						for rows.Next() {
							var id, title, uris, parent, srcStr string
							var depth int
							if rows.Scan(&id, &title, &uris, &parent, &depth, &srcStr) != nil {
								continue
							}
							id = trim(id)
							if id == "" {
								continue
							}
							title = trim(title)
							cwd := parseAGWorkspaceURIs(uris)
							parent = trim(parent)
							tag := defaultTag
							if strings.Contains(strings.ToUpper(srcStr), "CLI") {
								tag = "cli"
							}
							en := ensure(id, tag)
							if title != "" && !hasAnnTitle[id] {
								en.Title = title
							}
							if cwd != "" {
								en.CWD = mapCwd(cwd)
							}
							if parent != "" {
								en.ParentID = parent
							} else if depth > 0 && en.ParentID == "" {
								en.ParentID = "subagent"
							}
							if cliPresent[id] || tag == "cli" {
								en.Source = "cli"
							}
						}
						rows.Close()
					}
				}
				db.Close()
			}
		}

		// 3. history.jsonl 补全缺失 workspace
		histPath := filepath.Join(root, "history.jsonl")
		if exists(histPath) {
			histCwd := map[string]string{}
			eachLine(histPath, func(b []byte, _ int) error {
				d := decodeLine(b)
				if d == nil {
					return nil
				}
				id := trim(str(d, "conversationId"))
				if id == "" {
					id = trim(str(d, "conversation_id"))
				}
				ws := trim(str(d, "workspace"))
				if id != "" && ws != "" {
					ws = strings.ReplaceAll(ws, `\`, "/")
					for len(ws) > 1 && strings.HasSuffix(ws, "/") {
						ws = ws[:len(ws)-1]
					}
					histCwd[id] = ws
				}
				return nil
			})
			for id, cwd := range histCwd {
				en := ensure(id, defaultTag)
				if en.CWD == "" {
					en.CWD = mapCwd(cwd)
				}
			}
		}

		// 4. annotations/*.pbtxt（手动改名最高优先级）
		annDir := filepath.Join(root, "annotations")
		for _, f := range listDir(annDir) {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".pbtxt") {
				continue
			}
			id := strings.TrimSuffix(f.Name(), ".pbtxt")
			if id == "" {
				continue
			}
			b, err := os.ReadFile(filepath.Join(annDir, f.Name()))
			if err != nil {
				continue
			}
			t, arch := parseAGPbtxt(string(b))
			en := ensure(id, defaultTag)
			if t != "" {
				en.Title = t
				hasAnnTitle[id] = true
			}
			if arch {
				en.Archived = true
			}
		}
	}
	return m
}

// exportAGSessionIndex：导出 antigravity/session_index.jsonl（内容未变时不重写）
func exportAGSessionIndex(roots []string, appDir string) {
	meta := collectAGMetadata(roots)
	if len(meta) == 0 {
		return
	}
	ids := make([]string, 0, len(meta))
	for id := range meta {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var buf bytes.Buffer
	for _, id := range ids {
		e := meta[id]
		buf.Write(compactJSON(e))
		buf.WriteByte('\n')
	}
	dst := filepath.Join(appDir, "session_index.jsonl")
	if old, err := os.ReadFile(dst); err == nil && bytes.Equal(old, buf.Bytes()) {
		return
	}
	writeInPlace(dst, buf.Bytes())
}

// loadAGSessionIndex：读取备份目录下的 antigravity/session_index.jsonl
func loadAGSessionIndex(appDir string) map[string]agExternalMeta {
	out := map[string]agExternalMeta{}
	eachLine(filepath.Join(appDir, "session_index.jsonl"), func(b []byte, _ int) error {
		d := decodeLine(b)
		if d == nil {
			return nil
		}
		id := trim(str(d, "id"))
		if id == "" {
			return nil
		}
		parent := trim(str(d, "parent_id"))
		out[id] = agExternalMeta{
			Title: trim(str(d, "title")),
			CWD:   trim(str(d, "cwd")),
			Sub:   parent != "" || truthy(d["sub"]),
		}
		return nil
	})
	return out
}

func lookupAGSessionIndex(path, sid string) (agExternalMeta, bool) {
	d := filepath.Dir(path)
	for i := 0; i < 3; i++ {
		if exists(filepath.Join(d, "session_index.jsonl")) {
			m := loadAGSessionIndex(d)
			v, ok := m[sid]
			return v, ok
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	return agExternalMeta{}, false
}

// exportAG：原生格式备份 Antigravity 会话到 <root>/<computer>/antigravity/
func exportAG(s Source) (exportResult, error) {
	t0 := time.Now()
	r := exportResult{Source: s}
	roots := agRoots(s.Dir)
	if len(roots) == 0 {
		return r, nil
	}
	appDir := filepath.Join(cfg.Root, s.Computer, "antigravity")
	sessDir := filepath.Join(appDir, "sessions")
	os.MkdirAll(sessDir, 0o755)
	statePath := filepath.Join(appDir, "备份记录.json")
	state := loadState(statePath)

	exportAGSessionIndex(roots, appDir)

	var in int64
	seen := map[string]bool{}
	for _, root := range roots {
		brain := filepath.Join(root, "brain")
		for _, e := range listDir(brain) {
			if !e.IsDir() {
				continue
			}
			cid := e.Name()
			if seen[cid] {
				continue
			}
			src := agTranscript(filepath.Join(brain, cid))
			if src == "" {
				continue
			}
			seen[cid] = true
			r.Checked++
			info, err := os.Stat(src)
			if err != nil || info.Size() == 0 {
				continue
			}
			rel := "brain/" + cid + "/.system_generated/logs/transcript_full.jsonl"
			outPath := filepath.Join(sessDir, cid+".jsonl")
			if old, ok := state[rel]; ok && sameStamp(old, info) && exists(outPath) {
				continue
			}
			data, err := os.ReadFile(src)
			if err != nil {
				r.Failed = append(r.Failed, cid+"："+err.Error())
				continue
			}
			if len(data) == 0 {
				continue
			}
			if err := writeInPlace(outPath, data); err != nil {
				r.Failed = append(r.Failed, cid+"："+err.Error())
				continue
			}
			in += info.Size()
			r.OutBytes += int64(len(data))
			r.Written++
			state[rel] = stateEntry{Mtime: fileStamp(info), Size: info.Size()}
		}
	}
	if err := saveState(statePath, state); err != nil {
		return r, err
	}
	r.Seconds = time.Since(t0).Seconds()
	if r.Written > 0 {
		appendLog(s, r, in)
	}
	return r, nil
}

// MARK: Antigravity 原生格式解析（对齐 EchoAntigravity.swift）

type agStepLine struct {
	step int
	line int
	dict map[string]any
}

func agExtractUserRequest(raw string) string {
	if s := strings.Index(raw, "<USER_REQUEST>"); s >= 0 {
		rest := raw[s+len("<USER_REQUEST>"):]
		if e := strings.LastIndex(rest, "</USER_REQUEST>"); e >= 0 {
			return trim(rest[:e])
		}
	}
	return trim(agMetaTagsRe.ReplaceAllString(raw, ""))
}

func agParseSubagentMessage(raw string) (sender, body string, ok bool) {
	if !strings.Contains(raw, "[Message]") || !strings.Contains(raw, "sender=") || !strings.Contains(raw, "content=") {
		return "", "", false
	}
	text := trim(raw)
	text = trim(strings.TrimSuffix(text, "</SYSTEM_MESSAGE>"))
	m := agSubagentRe.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	sender, body = trim(m[1]), trim(m[2])
	if sender == "" || body == "" {
		return "", "", false
	}
	return sender, body, true
}

func agStripGenericHeader(raw string) string {
	return agGenericHdr.ReplaceAllString(raw, "")
}

func agDecodeArgs(raw any) any {
	switch v := raw.(type) {
	case string:
		if s := trim(v); s != "" {
			var o map[string]any
			if json.Unmarshal([]byte(s), &o) == nil && o != nil {
				return agDecodeNested(o)
			}
		}
		return map[string]any{"input": v}
	case map[string]any:
		return agDecodeNested(v)
	default:
		return map[string]any{}
	}
}

func agDecodeNested(d map[string]any) map[string]any {
	out := make(map[string]any, len(d))
	for k, v := range d {
		if s, ok := v.(string); ok {
			t := trim(s)
			if (strings.HasPrefix(t, "{") && strings.HasSuffix(t, "}")) || (strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]")) {
				var dec any
				if json.Unmarshal([]byte(t), &dec) == nil {
					if _, isObj := dec.(map[string]any); isObj {
						out[k] = dec
						continue
					}
					if _, isArr := dec.([]any); isArr {
						out[k] = dec
						continue
					}
				}
			}
		}
		out[k] = v
	}
	return out
}

func agNormalizeTool(rawName string, rawArgs any) (string, any) {
	dec := agDecodeArgs(rawArgs)
	d, ok := dec.(map[string]any)
	if !ok {
		return rawName, dec
	}
	switch rawName {
	case "run_command":
		if _, has := d["command"]; !has {
			if cmd := str(d, "CommandLine"); cmd != "" {
				d["command"] = cmd
			}
		}
		if _, has := d["description"]; !has {
			if desc := str(d, "toolSummary"); desc != "" {
				d["description"] = desc
			}
		}
		return "Bash", d
	case "write_file", "write_to_file":
		if _, has := d["file_path"]; !has {
			if p := str(d, "Path"); p != "" {
				d["file_path"] = p
			} else if p := str(d, "TargetFile"); p != "" {
				d["file_path"] = p
			}
		}
		return "Write", d
	case "edit_file", "replace_file_content":
		if _, has := d["file_path"]; !has {
			if p := str(d, "Path"); p != "" {
				d["file_path"] = p
			} else if p := str(d, "TargetFile"); p != "" {
				d["file_path"] = p
			}
		}
		if _, isMulti := d["Edits"].([]any); isMulti {
			return "MultiEdit", d
		}
		return "Edit", d
	case "read_file", "view_file":
		if _, has := d["file_path"]; !has {
			if p := str(d, "Path"); p != "" {
				d["file_path"] = p
			} else if p := str(d, "AbsolutePath"); p != "" {
				d["file_path"] = p
			}
		}
		return "Read", d
	case "grep_search":
		if _, has := d["pattern"]; !has {
			if q := str(d, "Query"); q != "" {
				d["pattern"] = q
			}
		}
		if _, has := d["path"]; !has {
			if p := str(d, "SearchPath"); p != "" {
				d["path"] = p
			}
		}
		return "Grep", d
	case "search_web":
		return "WebSearch", d
	case "read_url_content":
		if _, has := d["url"]; !has {
			if u := str(d, "Url"); u != "" {
				d["url"] = u
			}
		}
		return "WebFetch", d
	case "invoke_subagent":
		if _, has := d["prompt"]; !has {
			if p := str(d, "Prompt"); p != "" {
				d["prompt"] = p
			}
		}
		if _, has := d["description"]; !has {
			if r := str(d, "Role"); r != "" {
				d["description"] = r
			}
		}
		return "Agent", d
	case "ask_question":
		return "AskUserQuestion", d
	case "update_steps":
		if _, has := d["todos"]; !has {
			if steps := arr(d, "steps"); len(steps) > 0 {
				var todos []map[string]any
				for _, x := range steps {
					st, _ := x.(map[string]any)
					status := str(st, "status")
					if status == "" {
						status = "pending"
					}
					if status == "done" {
						status = "completed"
					}
					todos = append(todos, map[string]any{"content": str(st, "title"), "status": status})
				}
				d["todos"] = todos
			}
		}
		return "TodoWrite", d
	default:
		return rawName, d
	}
}

func loadAGSteps(path string) ([]agStepLine, int, error) {
	var raw []agStepLine
	lines := 0
	err := eachLine(path, func(b []byte, ln int) error {
		lines = ln
		b = bytes.TrimSpace(b)
		if !bytes.HasPrefix(b, agLinePrefix) {
			return nil
		}
		d := decodeLine(b)
		if d == nil {
			return nil
		}
		step, ok := agIntField(d["step_index"])
		if !ok {
			return nil
		}
		raw = append(raw, agStepLine{step: step, line: ln, dict: d})
		return nil
	})
	if err != nil {
		return nil, lines, err
	}
	// dropRewound：从后往前保留严格递减的 step_index（过滤 /rewind 撤回与中间 RUNNING 态）
	var kept []agStepLine
	minSeen := int(^uint(0) >> 1)
	for i := len(raw) - 1; i >= 0; i-- {
		if raw[i].step < minSeen {
			kept = append(kept, raw[i])
			minSeen = raw[i].step
		}
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept, lines, nil
}

func agIntField(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return int(n), err == nil
	case float64:
		return int(x), true
	case int:
		return x, true
	case string:
		n, err := strconv.Atoi(x)
		return n, err == nil
	}
	return 0, false
}

func antigravityConversation(path string) (*Transcript, error) {
	sid := agSessionIDFromPath(path)
	t := &Transcript{Days: map[string]*DayStat{}}
	t.Meta.ID = sid
	if ext, ok := lookupAGSessionIndex(path, sid); ok {
		if ext.Title != "" {
			t.Meta.Title = ext.Title
		}
		if ext.CWD != "" {
			t.Meta.CWD = ext.CWD
		}
	}
	steps, lines, err := loadAGSteps(path)
	if err != nil {
		return nil, err
	}
	t.Lines = lines
	type at struct{ turn, block int }
	tools := map[string]at{}
	cur := -1
	reply := func(ts string, ln int) int {
		if cur >= 0 {
			return cur
		}
		t.Turns = append(t.Turns, Turn{Role: "assistant", TS: ts, Line: ln})
		cur = len(t.Turns) - 1
		return cur
	}

	for _, s := range steps {
		d := s.dict
		typ := str(d, "type")
		ts := str(d, "created_at")
		if ts != "" {
			if t.Meta.Start == "" {
				t.Meta.Start = ts
			}
			t.Meta.End = ts
		}
		switch typ {
		case "USER_INPUT":
			text := agExtractUserRequest(str(d, "content"))
			media := arr(d, "media")
			if len(media) > 0 {
				note := "[附件]"
				if len(media) > 1 {
					note = fmt.Sprintf("[附件 ×%d]", len(media))
				}
				if text == "" {
					text = note
				} else {
					text += "\n" + note
				}
			}
			if text == "" {
				continue
			}
			t.Turns = append(t.Turns, Turn{Role: "user", TS: ts, Text: text, Line: s.line})
			t.addDay(ts, 1, 0)
			cur = -1

		case "PLANNER_RESPONSE":
			thinking := str(d, "thinking")
			content := str(d, "content")
			tcs := arr(d, "tool_calls")
			tok := num(d["input_tokens"]) + num(d["output_tokens"]) + num(d["cache_read_tokens"])
			if tok > 0 {
				t.addDay(ts, 0, tok)
			}
			if trim(thinking) == "" && trim(content) == "" && len(tcs) == 0 {
				continue
			}
			ti := reply(ts, s.line)
			if trim(thinking) != "" {
				t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "thinking", Text: thinking, Line: s.line})
			}
			if trim(content) != "" {
				t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "text", Text: content, Line: s.line})
			}
			for k, rawTC := range tcs {
				tc, _ := rawTC.(map[string]any)
				name, input := agNormalizeTool(str(tc, "name"), tc["args"])
				tools[fmt.Sprintf("s%d", s.step+1+k)] = at{ti, len(t.Turns[ti].Blocks)}
				t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "tool", Name: name, Input: input, Line: s.line})
			}

		case "GENERIC":
			pos, ok := tools[fmt.Sprintf("s%d", s.step)]
			if !ok {
				continue
			}
			status := strings.ToUpper(str(d, "status"))
			rawContent := str(d, "content")
			body := rawContent
			if !strings.HasPrefix(rawContent, "[已清理：") {
				body = agStripGenericHeader(rawContent)
			}
			switch status {
			case "ERROR":
				errTxt := trim(str(d, "error"))
				if errTxt == "" {
					errTxt = body
				}
				t.Turns[pos.turn].Blocks[pos.block].Result = &errTxt
				t.Turns[pos.turn].Blocks[pos.block].IsError = true
			case "CANCELED":
				res := body
				if trim(res) == "" {
					res = "已取消"
				}
				t.Turns[pos.turn].Blocks[pos.block].Result = &res
			case "RUNNING":
				if trim(body) != "" {
					t.Turns[pos.turn].Blocks[pos.block].Result = &body
				}
			default:
				t.Turns[pos.turn].Blocks[pos.block].Result = &body
			}

		case "CHECKPOINT":
			text := trim(str(d, "content"))
			if text == "" {
				continue
			}
			t.Turns = append(t.Turns, Turn{Role: "summary", TS: ts, Text: text, Line: s.line})
			cur = -1

		case "SYSTEM_MESSAGE":
			if sender, body, ok := agParseSubagentMessage(str(d, "content")); ok {
				t.Turns = append(t.Turns, Turn{Role: "system", TS: ts, Text: "[" + prefixRunes(sender, 8) + "] " + body, Line: s.line})
			}
		}
	}

	t.dropEmpty()
	if t.Meta.Title == "" {
		t.Meta.Title = t.firstUser()
		if t.Meta.Title == "" {
			t.Meta.Title = t.Meta.ID
		}
	}
	if len(t.Turns) == 0 {
		t.Meta.Empty = true
	}
	return t, nil
}
