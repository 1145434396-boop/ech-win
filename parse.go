package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

// 一个会话整理成的样子：和 Mac 版 EchoTranscript 同一套规则（消息显示规则）

type Block struct {
	Kind    string // text | thinking | tool
	Text    string
	Name    string
	Input   any
	Result  *string
	IsError bool
	Line    int
}

type Turn struct {
	Role   string // user | assistant | system | summary | command | recap
	TS     string
	Text   string
	Blocks []Block
	Line   int
}

type Meta struct {
	ID, Title, AITitle, CWD, Start, End string
	Empty                               bool
}

// DayStat：一个会话一天的我的消息条数、Token
type DayStat struct {
	M   int
	Tok float64
}

type Transcript struct {
	Meta  Meta
	Turns []Turn
	Days  map[string]*DayStat
	Lines int
}

var systemPrefixes = []string{
	"<system-reminder>", "<command-name>", "<command-message>", "<local-command-stdout>",
	"<local-command-stderr>", "<task-notification>", "<user-prompt-submit-hook>",
	"[Image:", "Caveat:", "[Request interrupted",
}

var claudeNeedles = [][]byte{
	[]byte(`"type":"user"`), []byte(`"type":"assistant"`), []byte(`"type":"custom-title"`), []byte(`"type":"ai-title"`),
	[]byte(`"compact_boundary"`), []byte(`"away_summary"`), []byte(`"queued_command"`),
}

func decodeLine(b []byte) map[string]any {
	var d map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&d) != nil {
		return nil
	}
	return d
}

func textOf(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	var parts []string
	for _, x := range asList(content) {
		if b, ok := x.(map[string]any); ok && str(b, "type") == "text" {
			parts = append(parts, str(b, "text"))
		}
	}
	return strings.Join(parts, "\n")
}

func asList(v any) []any { a, _ := v.([]any); return a }

func toolResultText(b map[string]any) string {
	if s, ok := b["content"].(string); ok {
		return s
	}
	var out []string
	for _, x := range arr(b, "content") {
		c, _ := x.(map[string]any)
		switch str(c, "type") {
		case "text":
			out = append(out, str(c, "text"))
		case "image":
			out = append(out, "[图片]")
		}
	}
	return strings.Join(out, "\n")
}

func grabTag(text, tag string) (string, bool) {
	open, close := "<"+tag+">", "</"+tag+">"
	i := strings.Index(text, open)
	if i < 0 {
		return "", false
	}
	rest := text[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return "", false
	}
	return trim(rest[:j]), true
}

func commandLabel(text string) (string, bool) {
	name, ok := grabTag(text, "command-name")
	if !ok {
		return "", false
	}
	args, _ := grabTag(text, "command-args")
	return trim(name + " " + args), true
}

// userRole：用户记录显示成什么，ok 为 false 时挂到工具调用下或不显示
func userRole(d map[string]any) (role, text string, ok bool) {
	content := obj(d, "message")["content"]
	for _, x := range asList(content) {
		if b, _ := x.(map[string]any); str(b, "type") == "tool_result" {
			return "", "", false
		}
	}
	text = trim(textOf(content))
	if text == "" {
		return "", "", false
	}
	if truthy(d["isCompactSummary"]) {
		return "summary", text, true
	}
	if c, ok := commandLabel(text); ok {
		return "command", c, true
	}
	human := str(obj(d, "origin"), "kind") == "human"
	sys := truthy(d["isMeta"]) || (!human && strings.HasPrefix(text, "<"))
	for _, p := range systemPrefixes {
		if strings.HasPrefix(text, p) {
			sys = true
		}
	}
	if sys {
		return "system", text, true
	}
	return "user", text, true
}

var queuedRendered = regexp.MustCompile(`The user sent a new message while you were working:\n([\s\S]*?)\n\nThis is how Claude Code surfaces`)

// queuedPrompt：AI 干活时插进来的消息
func queuedPrompt(d map[string]any) (string, bool) {
	if str(d, "type") != "attachment" {
		return "", false
	}
	a := obj(d, "attachment")
	if str(a, "type") != "queued_command" {
		return "", false
	}
	if o, ok := a["origin"].(map[string]any); ok {
		if str(o, "kind") != "human" {
			return "", false
		}
		p := str(a, "prompt")
		if list := arr(a, "prompt"); list != nil {
			var parts []string
			for _, x := range list {
				if b, _ := x.(map[string]any); str(b, "type") == "text" {
					parts = append(parts, str(b, "text"))
				}
			}
			p = strings.Join(parts, "\n")
		}
		p = trim(p)
		return p, p != ""
	}
	if a["origin"] != nil {
		return "", false
	}
	for _, x := range arr(d, "rendered") {
		r, _ := x.(map[string]any)
		if m := queuedRendered.FindStringSubmatch(str(r, "content")); m != nil {
			s := trim(m[1])
			return s, s != ""
		}
	}
	return "", false
}

var recapTail = regexp.MustCompile(`\s*\(disable recaps in /config\)\s*$`)

func (t *Transcript) addDay(ts string, m int, tok float64) {
	day := bjDay(ts)
	if day == "" {
		return
	}
	if t.Days[day] == nil {
		t.Days[day] = &DayStat{}
	}
	t.Days[day].M += m
	t.Days[day].Tok += tok
}

// isCodexFile：第一行是 session_meta 的是 Codex 的会话
func isCodexFile(path string) bool {
	codex := false
	eachLine(path, func(b []byte, _ int) error {
		if len(b) == 0 {
			return nil
		}
		codex = str(decodeLine(b), "type") == "session_meta"
		return errStop
	})
	return codex
}

func conversation(path string) (*Transcript, error) {
	if isAntigravityFile(path) {
		return antigravityConversation(path)
	}
	if isCodexFile(path) {
		return codexConversation(path)
	}
	t := &Transcript{Days: map[string]*DayStat{}}
	t.Meta.ID = strings.TrimSuffix(filepath.Base(path), ".jsonl")
	var msgIDs []string
	type at struct{ turn, block int }
	tools := map[string]at{}
	seen := map[string]bool{}
	seenNil := false
	reqs := map[string]bool{}
	custom := ""
	first := func(d map[string]any) bool {
		if uid, ok := d["uuid"].(string); ok {
			if seen[uid] {
				return false
			}
			seen[uid] = true
			return true
		}
		if seenNil {
			return false
		}
		seenNil = true
		return true
	}
	add := func(x Turn, id string) { t.Turns = append(t.Turns, x); msgIDs = append(msgIDs, id) }
	err := eachLine(path, func(b []byte, ln int) error {
		t.Lines = ln
		hit := false
		for _, n := range claudeNeedles {
			if bytes.Contains(b, n) {
				hit = true
				break
			}
		}
		if !hit {
			return nil
		}
		d := decodeLine(b)
		if d == nil {
			return nil
		}
		typ := str(d, "type")
		if typ == "system" && str(d, "subtype") == "compact_boundary" {
			return nil
		}
		if q, ok := queuedPrompt(d); ok {
			if first(d) {
				ts := str(d, "timestamp")
				add(Turn{Role: "user", TS: ts, Text: q, Line: ln}, "")
				t.addDay(ts, 1, 0)
			}
			return nil
		}
		if typ == "system" && str(d, "subtype") == "away_summary" {
			text := trim(recapTail.ReplaceAllString(str(d, "content"), ""))
			if text != "" && first(d) {
				add(Turn{Role: "recap", TS: str(d, "timestamp"), Text: text, Line: ln}, "")
			}
			return nil
		}
		if typ == "custom-title" {
			custom = str(d, "customTitle")
		} else if typ == "ai-title" {
			t.Meta.AITitle = str(d, "aiTitle")
		}
		if typ != "user" && typ != "assistant" || !first(d) {
			return nil
		}
		ts := str(d, "timestamp")
		if t.Meta.Start == "" {
			t.Meta.Start = ts
		}
		if ts != "" {
			t.Meta.End = ts
		}
		if t.Meta.CWD == "" {
			t.Meta.CWD = str(d, "cwd")
		}
		msg := obj(d, "message")
		if typ == "assistant" {
			id := str(msg, "id")
			if !(len(t.Turns) > 0 && t.Turns[len(t.Turns)-1].Role == "assistant" && msgIDs[len(msgIDs)-1] == id) {
				add(Turn{Role: "assistant", TS: ts, Line: ln}, id)
			}
			ti := len(t.Turns) - 1
			for _, x := range arr(msg, "content") {
				c, _ := x.(map[string]any)
				switch str(c, "type") {
				case "text":
					if s := str(c, "text"); thinkingCleaned(s) {
						t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "thinking", Text: s, Line: ln})
					} else if trim(s) != "" {
						t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "text", Text: s, Line: ln})
					}
				case "thinking":
					if s := str(c, "thinking"); trim(s) != "" {
						t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "thinking", Text: s, Line: ln})
					}
				case "tool_use":
					if id, ok := c["id"].(string); ok {
						tools[id] = at{ti, len(t.Turns[ti].Blocks)}
					}
					in := c["input"]
					if in == nil {
						in = map[string]any{}
					}
					t.Turns[ti].Blocks = append(t.Turns[ti].Blocks, Block{Kind: "tool", Name: str(c, "name"), Input: in, Line: ln})
				}
			}
			// Token：同一个请求拆成几行写入，按 requestId（没有时按 message.id）只算一次
			if u := obj(msg, "usage"); u != nil {
				key := str(d, "requestId")
				if key == "" {
					key = id
				}
				if key == "" || !reqs[key] {
					reqs[key] = true
					tok := num(u["input_tokens"]) + num(u["output_tokens"]) + num(u["cache_read_input_tokens"]) + num(u["cache_creation_input_tokens"])
					t.addDay(ts, 0, tok)
				}
			}
			return nil
		}
		// user：工具结果挂到对应的工具调用下面
		hasResult := false
		for _, x := range arr(msg, "content") {
			c, _ := x.(map[string]any)
			if str(c, "type") != "tool_result" {
				continue
			}
			hasResult = true
			if p, ok := tools[str(c, "tool_use_id")]; ok {
				r := toolResultText(c)
				t.Turns[p.turn].Blocks[p.block].Result = &r
				t.Turns[p.turn].Blocks[p.block].IsError = truthy(c["is_error"])
			}
		}
		if hasResult {
			return nil
		}
		role, text, ok := userRole(d)
		if !ok {
			return nil
		}
		add(Turn{Role: role, TS: ts, Text: text, Line: ln}, "")
		if role == "user" {
			t.addDay(ts, 1, 0)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	t.dropEmpty()
	t.Meta.Title = custom
	if t.Meta.Title == "" {
		t.Meta.Title = t.Meta.AITitle
	}
	if t.Meta.Title == "" {
		t.Meta.Title = t.firstUser()
	}
	if t.Meta.Title == "" {
		t.Meta.Title = t.Meta.ID
	}
	return t, nil
}

// thinkingCleaned：Mac 版回响瘦身备份时，思考过程换成的占位「[已清理：思考过程，原 3.4 KB]」
func thinkingCleaned(s string) bool {
	return strings.HasPrefix(s, "[已清理：思考过程，原 ") && strings.HasSuffix(s, "]") && !strings.Contains(s, "\n")
}

func (t *Transcript) dropEmpty() {
	out := t.Turns[:0]
	hasUser, hasAI := false, false
	for _, x := range t.Turns {
		if x.Role == "assistant" && len(x.Blocks) == 0 {
			continue
		}
		if x.Role == "user" {
			hasUser = true
		}
		if x.Role == "assistant" {
			hasAI = true
		}
		out = append(out, x)
	}
	t.Turns = out
	t.Meta.Empty = !hasUser && !hasAI
}

func (t *Transcript) firstUser() string {
	for _, x := range t.Turns {
		if x.Role == "user" {
			return prefixRunes(x.Text, 40)
		}
	}
	return ""
}

// MARK: Codex

var codexSystemPrefixes = []string{"<", "# AGENTS.md", "Host notice:"}
var codexRequest = regexp.MustCompile(`\n## My request[^\n]*:\n`)
var cleanedText = regexp.MustCompile(`^\[已清理：(.+)\]$`)

func codexUserParts(p map[string]any) (human, system string) {
	kinds := asList(obj(p, "internal_chat_message_metadata_passthrough")["content_item_kinds"])
	var hs, ss []string
	for i, x := range arr(p, "content") {
		c, _ := x.(map[string]any)
		if str(c, "type") != "input_text" {
			continue
		}
		text := str(c, "text")
		kind := ""
		if i < len(kinds) {
			kind, _ = kinds[i].(string)
		}
		isUser := false
		if kind != "" {
			isUser = kind == "user.text"
		} else {
			isUser = true
			l := strings.TrimLeft(text, " \t\r\n")
			for _, pre := range codexSystemPrefixes {
				if strings.HasPrefix(l, pre) {
					isUser = false
				}
			}
		}
		if isUser {
			if loc := codexRequest.FindStringIndex(text); loc != nil {
				ss = append(ss, trim(text[:loc[0]]))
				text = text[loc[1]:]
			}
			hs = append(hs, trim(text))
		} else {
			ss = append(ss, trim(text))
		}
	}
	return joinNonEmpty(hs, "\n"), joinNonEmpty(ss, "\n\n")
}

func joinNonEmpty(xs []string, sep string) string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return strings.Join(out, sep)
}

func codexInput(v any) any {
	if s, ok := v.(string); ok {
		if m := cleanedText.FindStringSubmatch(s); m != nil {
			return map[string]any{"已清理": m[1]}
		}
		var o map[string]any
		if json.Unmarshal([]byte(s), &o) == nil && o != nil {
			return o
		}
		return map[string]any{"input": s}
	}
	if d, ok := v.(map[string]any); ok {
		return d
	}
	return map[string]any{"input": v}
}

func codexOutput(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	var out []string
	for _, x := range asList(v) {
		b, _ := x.(map[string]any)
		switch str(b, "type") {
		case "input_text", "output_text":
			out = append(out, str(b, "text"))
		case "input_image":
			out = append(out, "[图片]")
		}
	}
	return strings.Join(out, "\n")
}

var codexNeedles = [][]byte{[]byte(`"type":"response_item"`), []byte(`"type":"session_meta"`), []byte(`"type":"compacted"`), []byte(`"type":"event_msg"`)}

func codexConversation(path string) (*Transcript, error) {
	t := &Transcript{Days: map[string]*DayStat{}}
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
	err := eachLine(path, func(b []byte, ln int) error {
		t.Lines = ln
		hit := false
		for _, n := range codexNeedles {
			if bytes.Contains(b, n) {
				hit = true
				break
			}
		}
		if !hit {
			return nil
		}
		d := decodeLine(b)
		p := obj(d, "payload")
		if p == nil {
			return nil
		}
		typ, ts := str(d, "type"), str(d, "timestamp")
		switch typ {
		case "session_meta":
			if t.Meta.ID == "" {
				t.Meta.ID = str(p, "id")
			}
			if t.Meta.CWD == "" {
				t.Meta.CWD = str(p, "cwd")
			}
			return nil
		case "compacted":
			if m := trim(str(p, "message")); m != "" {
				t.Turns = append(t.Turns, Turn{Role: "summary", TS: ts, Text: m, Line: ln})
				cur = -1
			}
			return nil
		case "event_msg":
			// Token：每次请求的 last_token_usage
			if str(p, "type") == "token_count" {
				if u := obj(obj(p, "info"), "last_token_usage"); u != nil {
					t.addDay(ts, 0, num(u["input_tokens"])+num(u["output_tokens"]))
				}
			}
			return nil
		case "response_item":
		default:
			return nil
		}
		pt := str(p, "type")
		if pt == "message" && str(p, "role") == "user" {
			human, system := codexUserParts(p)
			if system != "" {
				t.Turns = append(t.Turns, Turn{Role: "system", TS: ts, Text: system, Line: ln})
			}
			if human != "" {
				t.Turns = append(t.Turns, Turn{Role: "user", TS: ts, Text: human, Line: ln})
				t.addDay(ts, 1, 0)
			}
			if human != "" || system != "" {
				if t.Meta.Start == "" {
					t.Meta.Start = ts
				}
				t.Meta.End = ts
				cur = -1
			}
			return nil
		}
		switch pt {
		case "message":
			if str(p, "role") != "assistant" {
				return nil
			}
			for _, x := range arr(p, "content") {
				c, _ := x.(map[string]any)
				if s := str(c, "text"); str(c, "type") == "output_text" && trim(s) != "" {
					i := reply(ts, ln)
					t.Turns[i].Blocks = append(t.Turns[i].Blocks, Block{Kind: "text", Text: s, Line: ln})
				}
			}
			if ts != "" {
				t.Meta.End = ts
			}
		case "reasoning":
			var parts []string
			for _, x := range arr(p, "summary") {
				c, _ := x.(map[string]any)
				parts = append(parts, str(c, "text"))
			}
			if s := strings.Join(parts, "\n\n"); trim(s) != "" {
				i := reply(ts, ln)
				t.Turns[i].Blocks = append(t.Turns[i].Blocks, Block{Kind: "thinking", Text: s, Line: ln})
			}
		case "function_call", "custom_tool_call", "web_search_call", "tool_search_call":
			blk := Block{Kind: "tool", Line: ln}
			switch pt {
			case "function_call":
				blk.Name, blk.Input = str(p, "name"), codexInput(p["arguments"])
			case "custom_tool_call":
				blk.Name, blk.Input = str(p, "name"), codexInput(p["input"])
			default:
				blk.Name = strings.TrimSuffix(pt, "_call")
				if truthy(p["action"]) {
					blk.Input = p["action"]
				} else {
					blk.Input = map[string]any{}
				}
			}
			i := reply(ts, ln)
			if id := str(p, "call_id"); id != "" {
				tools[id] = at{i, len(t.Turns[i].Blocks)}
			}
			t.Turns[i].Blocks = append(t.Turns[i].Blocks, blk)
		case "function_call_output", "custom_tool_call_output":
			if a, ok := tools[str(p, "call_id")]; ok {
				r := codexOutput(p["output"])
				t.Turns[a.turn].Blocks[a.block].Result = &r
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	t.dropEmpty()
	t.Meta.Title = t.firstUser()
	if t.Meta.Title == "" {
		t.Meta.Title = t.Meta.ID
	}
	return t, nil
}

// firstUserText：会话里我的第一条消息（只读到它为止）：Claude 的斜杠命令写成「/ech context …」，Codex 去掉系统注入的段落
func firstUserText(path string) string {
	var text string
	_ = eachLine(path, func(b []byte, _ int) error {
		if len(b) == 0 {
			return nil
		}
		d := decodeLine(b)
		if d == nil {
			return nil
		}
		switch str(d, "type") {
		case "user":
			if role, txt, ok := userRole(d); ok && (role == "user" || role == "command") {
				text = txt
			}
		case "USER_INPUT":
			if txt := agExtractUserRequest(str(d, "content")); txt != "" {
				text = txt
			}
		case "response_item":
			p := obj(d, "payload")
			if str(p, "type") == "message" && str(p, "role") == "user" {
				if h, _ := codexUserParts(p); h != "" {
					text = h
				}
			}
		}
		if text != "" {
			return errStop
		}
		return nil
	})
	return text
}
