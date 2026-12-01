package main

import (
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/dlclark/regexp2"
)

// 进索引的行、分段、会话里做的提交、版本号的写法：和 Mac 版 EchoIndex、EchoStats、EchoCLI 同一套规则

const maxText = 8000

type Row struct {
	Line int
	Role string
	TS   string
	Text string
}

type Seg struct {
	N            int
	L0, L1       int
	T0, T1       string
	Vers         []string
	Head, Kind   string
	recap, reply string
	Versions     []string // 显示用：从提交表算
}

type CommitRow struct {
	Line                   int
	TS, Hash, Subject, Dir string
}

// rows：要进索引的行。我的消息、阶段总结、回顾、斜杠命令、回复文字、工具调用一行概述
func rowsOf(turns []Turn) []Row {
	var out []Row
	add := func(line int, role, ts, text string) {
		t := trim(text)
		if t == "" {
			return
		}
		out = append(out, Row{line, role, ts, prefixRunes(t, maxText)})
	}
	for _, t := range turns {
		switch t.Role {
		case "user":
			add(t.Line, "我", t.TS, t.Text)
		case "summary":
			add(t.Line, "总结", t.TS, t.Text)
		case "recap":
			add(t.Line, "回顾", t.TS, t.Text)
		case "command":
			add(t.Line, "命令", t.TS, t.Text)
		case "assistant":
			for _, b := range t.Blocks {
				switch b.Kind {
				case "text":
					add(b.Line, "AI", t.TS, b.Text)
				case "tool":
					add(b.Line, "工具", t.TS, toolLine(b.Name, b.Input))
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

// toolLine：工具名加最能说明在干什么的那个参数
func toolLine(name string, input any) string {
	if c := commandOf(input); c != "" {
		return name + " " + c
	}
	d, _ := input.(map[string]any)
	for _, k := range []string{"description", "file_path", "path", "pattern", "query", "url", "prompt", "skill"} {
		if v, ok := d[k].(string); ok && v != "" {
			return name + " " + prefixRunes(v, 400)
		}
	}
	return name
}

func commandOf(input any) string {
	d, _ := input.(map[string]any)
	for _, k := range []string{"command", "cmd"} {
		if s, ok := d[k].(string); ok {
			return s
		}
		if a, ok := d[k].([]any); ok {
			var parts []string
			for _, x := range a {
				s, ok := x.(string)
				if !ok {
					parts = nil
					break
				}
				parts = append(parts, s)
			}
			if parts != nil {
				return strings.Join(parts, " ")
			}
		}
	}
	return ""
}

// MARK: 版本号

var headVer = regexp2.MustCompile(`^\s*(?:(?!v?\d)([^\s:：]{1,6})[:：]\s*)?([\p{L}\p{N}_ -]{0,12}?)\s*(?:(v?)(\d+\.\d+\.\d+)|v(\d+\.\d+))(?![\d.])`, regexp2.IgnoreCase)

var verbs = []string{"改记", "改指", "改为", "改成", "改叫", "改号", "换成", "挪到", "升为", "升到", "增加", "新增", "记录", "补记", "撤回", "更新", "发布", "上线", "补", "改",
	"record", "update", "release", "bump", "add"}

type Ver struct {
	Prefix, Mod, Num string
	Bare, Junk       bool
	Said, End        int // End：在说明里到哪结束（rune 下标）
}

func (v Ver) Key() string { return trim(v.Mod + " " + v.Num) }

func trimSet(s, set string) string {
	for s != "" && strings.ContainsRune(set, []rune(s)[len([]rune(s))-1]) {
		r := []rune(s)
		s = string(r[:len(r)-1])
	}
	return s
}

func headVersion(label string) (Ver, bool) {
	m, err := headVer.FindStringMatch(label)
	if err != nil || m == nil {
		return Ver{}, false
	}
	g := func(i int) (string, bool) {
		gr := m.GroupByNumber(i)
		if gr == nil || len(gr.Captures) == 0 {
			return "", false
		}
		return gr.String(), true
	}
	said2, _ := g(2)
	said := trim(said2)
	mod := trimSet(said, " _-")
	if strings.HasSuffix(strings.ToLower(mod), "v") {
		mod = mod[:len(mod)-1]
	}
	mod = trim(mod)
	bare := mod == ""
	junk := false
	if v3, ok := g(3); ok && v3 == "" {
		rs := []rune(label)
		g4 := m.GroupByNumber(4)
		letter := func(i int) bool { return i >= 0 && i < len(rs) && unicode.IsLetter(rs[i]) }
		if !bare && (letter(g4.Index-1) || letter(g4.Index+g4.Length)) {
			mod, junk = "", true
		}
	}
	for cut := true; cut; {
		cut = false
		for _, v := range verbs {
			if strings.HasSuffix(strings.ToLower(mod), v) {
				mod = trim(string([]rune(mod)[:runeLen(mod)-runeLen(v)]))
				cut, junk = true, true
				break
			}
		}
	}
	prefix, _ := g(1)
	n4, ok4 := g(4)
	if !ok4 {
		n4, _ = g(5)
	}
	return Ver{Prefix: prefix, Mod: mod, Num: n4, Bare: bare, Junk: junk, Said: runeLen(said), End: m.Index + m.Length}, true
}

// versions：说明开头并列写的几个版本
func versionsOf(label string) []Ver {
	if strings.HasPrefix(label, "Merge") || strings.HasPrefix(label, "合并") {
		return nil
	}
	cur, ok := headVersion(label)
	if !ok {
		return nil
	}
	out := []Ver{cur}
	rest := []rune(label)[cur.End:]
	for len(rest) > 0 && strings.ContainsRune("、,，", rest[0]) {
		sep := rest[0]
		next := string(rest[1:])
		v, ok := headVersion(next)
		if !ok || v.Prefix != "" || (strings.ContainsRune("，,", sep) && v.Said > 6) {
			break
		}
		if v.Bare {
			v.Mod, v.Prefix, v.Bare, v.Junk = cur.Mod, cur.Prefix, cur.Bare, cur.Junk
		}
		dup := false
		for _, o := range out {
			if o.Key() == v.Key() {
				dup = true
			}
		}
		if !dup {
			out = append(out, v)
		}
		rest = []rune(next)[v.End:]
		cur = v
	}
	return out
}

func versionKey(label string) string {
	if v := versionsOf(label); len(v) > 0 {
		return v[0].Key()
	}
	return ""
}

// 一行工具调用里提交的版本
func rowVersions(r Row) []string {
	if r.Role != "工具" {
		return nil
	}
	sp := strings.Index(r.Text, " ")
	if sp < 0 {
		return nil
	}
	var out []string
	for _, t := range commitTexts(r.Text[sp+1:]) {
		if k := versionKey(t); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// MARK: 分段

func firstSentence(s string, limit int) string {
	line := s
	if i := strings.Index(s, "\n"); i >= 0 {
		line = s[:i]
	}
	var out []rune
	for _, ch := range line {
		out = append(out, ch)
		if strings.ContainsRune("。！？!?", ch) || len(out) >= limit {
			break
		}
	}
	return trim(string(out))
}

// segments：阶段总结开始新的一段；一个版本最后一次提交结束这一段；北京时间跨天后我的第一句话开始新的一段
func segments(turns []Turn) []Seg {
	rs := rowsOf(turns)
	lastOf := map[string]int{}
	for _, r := range rs {
		for _, v := range rowVersions(r) {
			lastOf[v] = r.Line
		}
	}
	ends := map[int]bool{}
	for _, l := range lastOf {
		ends[l] = true
	}
	var segs []Seg
	var cur *Seg
	closeNext := false
	closeSeg := func(c Seg) Seg {
		if c.recap != "" {
			c.Head = firstSentence(c.recap, 120)
		} else if runeLen(c.Head) < 6 && c.reply != "" {
			c.Head = firstSentence(c.reply, 120)
		}
		return c
	}
	start := func(r Row, kind string) {
		if cur != nil {
			segs = append(segs, closeSeg(*cur))
		}
		cur = &Seg{N: len(segs) + 1, L0: r.Line, L1: r.Line, T0: r.TS, T1: r.TS, Kind: kind}
	}
	for _, r := range rs {
		switch {
		case cur == nil:
			start(r, "开头")
		case r.Role == "总结":
			start(r, "压缩")
		case closeNext:
			start(r, "版本后")
		case r.Role == "我" && r.TS != "" && cur.T1 != "" && bjDay(r.TS) != bjDay(cur.T1):
			start(r, "跨天")
		}
		closeNext = false
		cur.L1 = r.Line
		if r.TS != "" {
			cur.T1 = r.TS
			if cur.T0 == "" {
				cur.T0 = r.TS
			}
		}
		if cur.Head == "" && (r.Role == "我" || (r.Role == "总结" && !strings.HasPrefix(r.Text, "This session is being continued"))) {
			cur.Head = firstSentence(r.Text, 60)
		}
		if r.Role == "回顾" {
			cur.recap = r.Text
		}
		if r.Role == "AI" && !strings.HasPrefix(r.Text, "No response requested") {
			cur.reply = r.Text
		}
		for _, v := range rowVersions(r) {
			if !contains(cur.Vers, v) {
				cur.Vers = append(cur.Vers, v)
			}
		}
		if ends[r.Line] {
			closeNext = true
		}
	}
	if cur != nil {
		segs = append(segs, closeSeg(*cur))
	}
	return segs
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// MARK: 会话里做的提交

var heredocRe = regexp2.MustCompile(`<<-?\s*['"]?(\w+)['"]?[^\n]*\n([\s\S]*?)\n\s*\1(?=\s|\)|"|$)`, regexp2.None)
var commitCmd = regexp.MustCompile(`(?:^|&&|\|\||;|\||\n|\\n|["'` + "`" + `(])\s*git\b(?:\s+-[cC]\s+(?:"[^"\n]*"|'[^'\n]*'|\S+))*\s+commit\b`)
var cmdEnd = regexp.MustCompile(`&&|\|\||;|\n`)
var msgArg = regexp.MustCompile(`\s-[a-zA-Z]*m\s*(?:"((?:[^"\\]|\\.)*)"|'([^']*)')`)
var commitLineRe = regexp.MustCompile(`(?m)^\[[^\]\n]{1,120} ([0-9a-f]{7,40})\] (.*)$`)
var logLineRe = regexp.MustCompile(`(?m)^([0-9a-f]{7,40}) (.+)$`)
var dirChange = regexp.MustCompile(`(?:^|&&|;|\n|\|)\s*(\(\s*)?cd\s+("[^"\n]+"|'[^'\n]+'|[^\s;&|()]+)|\bgit\s+-C\s+("[^"\n]+"|'[^'\n]+'|[^\s;&|()]+)`)

func commitKey(msg string) string {
	first := msg
	if i := strings.Index(msg, "\n"); i >= 0 {
		first = msg[:i]
	}
	return prefixRunes(trim(first), 30)
}

type commitMatch struct {
	At   int // 字节下标
	Text string
}

func commitTexts(cmd string) []string {
	var out []string
	for _, m := range commitMatches(cmd) {
		out = append(out, m.Text)
	}
	return out
}

// commitMatches：一条命令里每次 git commit 的说明和位置（说明结束的地方，字节下标）
func commitMatches(cmd string) []commitMatch {
	if !strings.Contains(cmd, "commit") {
		return nil
	}
	// rune 下标 → 字节下标
	runes := []rune(cmd)
	byteAt := make([]int, len(runes)+1)
	o := 0
	for i, r := range runes {
		byteAt[i] = o
		o += len(string(r))
	}
	byteAt[len(runes)] = o
	type doc struct {
		s, e int
		text string
	}
	var docs []doc
	for m, _ := heredocRe.FindStringMatch(cmd); m != nil; m, _ = heredocRe.FindNextMatch(m) {
		g := m.GroupByNumber(2)
		docs = append(docs, doc{byteAt[g.Index], byteAt[g.Index+g.Length], g.String()})
	}
	bare := []byte(cmd)
	for _, d := range docs {
		for i := d.s; i < d.e; i++ {
			bare[i] = ' '
		}
	}
	b := string(bare)
	var out []commitMatch
	for _, c := range commitCmd.FindAllStringIndex(b, -1) {
		from := c[1]
		end := len(b)
		if e := cmdEnd.FindStringIndex(b[from:]); e != nil {
			end = from + e[0]
		}
		var dc *doc
		for i := range docs {
			if docs[i].s >= from {
				dc = &docs[i]
				break
			}
		}
		if m := msgArg.FindStringSubmatchIndex(b[from:]); m != nil && from+m[0] < end {
			var raw string
			dq := m[2] >= 0
			if dq {
				raw = cmd[from+m[2] : from+m[3]]
			} else {
				raw = cmd[from+m[4] : from+m[5]]
			}
			if strings.HasPrefix(raw, "$(cat") && dc != nil {
				out = append(out, commitMatch{dc.e, dc.text})
				continue
			}
			if strings.HasPrefix(raw, "$") {
				continue
			}
			if dq {
				raw = strings.ReplaceAll(raw, `\"`, `"`)
			}
			out = append(out, commitMatch{from + m[1], raw})
			continue
		}
		if strings.Contains(b[from:end], "<<") && dc != nil {
			out = append(out, commitMatch{dc.e, dc.text})
		}
	}
	return out
}

// homeOf：路径所在的家目录（/Users/名字）
func homeOf(p string) string {
	c := strings.Split(strings.Trim(p, "/"), "/")
	if len(c) >= 2 && c[0] == "Users" {
		return "/Users/" + c[1]
	}
	return "/Users"
}

func isAbs(p string) bool {
	return strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':')
}

// commitsOf：会话里做的提交，从工具调用里取
func commitsOf(turns []Turn, cwd string) []CommitRow {
	var out []CommitRow
	dir := cwd
	for _, t := range turns {
		if t.Role != "assistant" {
			continue
		}
		for _, b := range t.Blocks {
			if b.Kind != "tool" {
				continue
			}
			cmd := commandOf(b.Input)
			if cmd == "" {
				continue
			}
			made := commitMatches(cmd)
			type ev struct {
				at, kind int
				text     string
			}
			var events []ev
			for _, m := range made {
				events = append(events, ev{m.At, 3, m.Text})
			}
			for _, m := range dirChange.FindAllStringSubmatchIndex(cmd, -1) {
				isCd := m[4] >= 0
				var raw string
				if isCd {
					raw = cmd[m[4]:m[5]]
				} else {
					raw = cmd[m[6]:m[7]]
				}
				raw = strings.Trim(raw, `"'`)
				if strings.ContainsAny(raw, "$`") {
					continue
				}
				k := 2
				if isCd {
					k = 0
					if m[2] >= 0 {
						k = 1
					}
				}
				events = append(events, ev{m[0], k, raw})
			}
			sort.SliceStable(events, func(i, j int) bool {
				if events[i].at != events[j].at {
					return events[i].at < events[j].at
				}
				return events[i].kind < events[j].kind
			})
			resolve := func(p, base string) string {
				p = strings.ReplaceAll(p, `\`, "/")
				if strings.HasPrefix(p, "~") {
					p = homeOf(cwd) + p[1:]
				}
				if !isAbs(p) {
					p = base + "/" + p
				}
				if len(p) >= 2 && p[1] == ':' {
					return p[:2] + path.Clean(p[2:])
				}
				return path.Clean(p)
			}
			var sub, once string
			var dirs []string
			for _, e := range events {
				switch e.kind {
				case 0:
					dir, sub = resolve(e.text, dir), ""
				case 1:
					sub = resolve(e.text, dir)
				case 2:
					base := dir
					if sub != "" {
						base = sub
					}
					once = resolve(e.text, base)
				default:
					d := dir
					if sub != "" {
						d = sub
					}
					if once != "" {
						d = once
					}
					dirs = append(dirs, d)
					once = ""
				}
			}
			if len(made) == 0 {
				continue
			}
			result := ""
			if b.Result != nil {
				result = *b.Result
			}
			hits := commitLineRe.FindAllStringSubmatch(result, -1)
			if len(hits) > 0 {
				for i, h := range hits {
					out = append(out, CommitRow{b.Line, t.TS, prefixRunes(h[1], 7), trim(h[2]), dirs[min(i, len(dirs)-1)]})
				}
				continue
			}
			bad := b.IsError
			for _, s := range []string{"nothing to commit", "nothing added to commit", "no changes added to commit", "fatal:", "error:"} {
				if strings.Contains(result, s) {
					bad = true
				}
			}
			if bad {
				continue
			}
			logged := map[string]string{}
			for _, m := range logLineRe.FindAllStringSubmatch(result, -1) {
				logged[commitKey(m[2])] = prefixRunes(m[1], 7)
			}
			for i, x := range made {
				subject := trim(strings.SplitN(x.Text, "\n", 2)[0])
				if subject != "" {
					out = append(out, CommitRow{b.Line, t.TS, logged[commitKey(subject)], subject, dirs[i]})
				}
			}
		}
	}
	return out
}

// MARK: 项目的写法

// pathParts：路径拆成各级名字。家目录下（/Users/名字、C:/Users/名字）的去掉家目录；以「.」开头的目录算进上一级
func pathParts(p string) (bool, []string) {
	p = strings.ReplaceAll(p, `\`, "/")
	if g := pathGroup(p); g != "" {
		return false, []string{g}
	}
	var comps []string
	for _, c := range strings.Split(p, "/") {
		if c != "" {
			comps = append(comps, c)
		}
	}
	under := false
	if len(comps) >= 2 && comps[0] == "Users" {
		comps, under = comps[2:], true
	} else if len(comps) >= 1 && len(comps[0]) == 2 && comps[0][1] == ':' {
		// Windows：iCloud 云盘里的按家目录看（和 Mac 上 ~/Desktop/… 一样分级），用户目录下的去掉用户目录，别处的去掉盘符
		low := strings.ToLower(strings.Join(comps, "/"))
		cut := 1
		for _, r := range icloudRootsCached() {
			rc := strings.Split(strings.ToLower(normWin(r)), "/")
			if strings.HasPrefix(low+"/", strings.Join(rc, "/")+"/") {
				cut, under = len(rc), true
				break
			}
		}
		if !under && len(comps) >= 3 && strings.EqualFold(comps[1], "Users") {
			cut, under = 3, true
		}
		comps = comps[min(cut, len(comps)):]
	}
	for i, c := range comps {
		if strings.HasPrefix(c, ".") && i >= 2 {
			comps = comps[:i]
			break
		}
	}
	return under, comps
}

func pathGroup(p string) string {
	if strings.Contains(p, "/.claude/jobs/") {
		return "Codex 后台任务"
	}
	if strings.Contains(p, "/Documents/Codex/") {
		return "Codex 临时对话"
	}
	for _, x := range []string{"/private/tmp/", "/tmp/", "/private/var/folders/", "/var/folders/"} {
		if strings.HasPrefix(p, x) {
			return "临时文件夹"
		}
	}
	if p == "/private/tmp" || strings.Contains(strings.ToLower(p), "/appdata/local/temp") {
		return "临时文件夹"
	}
	return ""
}

func projectName(p string) string {
	_, c := pathParts(p)
	if len(c) >= 3 {
		return c[2]
	}
	if len(c) > 0 {
		return c[len(c)-1]
	}
	return "~"
}

// projectPath：大目录加项目（~/Desktop/huoban/上下文共享 → huoban/上下文共享）
func projectPath(p string) string {
	_, c := pathParts(p)
	if len(c) >= 3 {
		return c[1] + "/" + c[2]
	}
	if len(c) > 0 {
		return c[len(c)-1]
	}
	return "~"
}

func repoProject(dir string) string {
	if i := strings.Index(dir, "/.worktrees/"); i >= 0 {
		dir = dir[:i]
	}
	return projectName(dir)
}

func projectMatches(cwd, word string) bool {
	return strings.Contains(cwd, word) || strings.Contains(projectPath(cwd), word)
}

// MARK: 版本名的归并（ech list、segs、find 共用）

func moduleOf(key string) string {
	i := strings.LastIndex(key, " ")
	if i < 0 {
		return ""
	}
	return key[:i]
}

func canonical(key string, mods map[string]bool) string {
	m := moduleOf(key)
	if m == "" {
		return key
	}
	num := key[len(m):]
	for k := 0; k < 3; k++ {
		var cand []string
		for x := range mods {
			if runeLen(x) >= 2 && x != m && strings.Contains(m, x) {
				cand = append(cand, x)
			}
		}
		best := func(ok func(string) bool) string {
			b := ""
			for _, x := range cand {
				if !ok(x) {
					continue
				}
				if b == "" || runeLen(x) > runeLen(b) || (runeLen(x) == runeLen(b) && x < b) {
					b = x
				}
			}
			return b
		}
		hit := best(func(x string) bool { return strings.HasSuffix(m, x) })
		if hit == "" {
			hit = best(func(x string) bool { return strings.HasPrefix(m, x) })
		}
		if hit == "" {
			hit = best(func(string) bool { return true })
		}
		if hit == "" {
			break
		}
		m = hit
	}
	return m + num
}

type subjRepo struct{ Subject, Repo string }

func versionNames(cs []subjRepo, mods map[string]bool) []string {
	var out []string
	for _, c := range cs {
		for _, v := range versionsOf(c.Subject) {
			k := v.Key()
			lost := v.Mod == "" || (!mods[v.Mod] && canonical(k, mods) == k)
			if lost && (v.Junk || v.Prefix != "") {
				p := canonical(v.Prefix+" "+v.Num, mods)
				if v.Prefix != "" && mods[moduleOf(p)] {
					k = p
				} else if v.Junk {
					k = v.Num
				}
			}
			var x string
			if moduleOf(k) == "" && c.Repo != "" {
				x = c.Repo + " " + k
			} else {
				x = canonical(k, mods)
			}
			if !contains(out, x) {
				out = append(out, x)
			}
		}
	}
	return out
}

func versText(v []string) string {
	var order []string
	nums := map[string][]string{}
	for _, k := range v {
		m := moduleOf(k)
		if _, ok := nums[m]; !ok {
			order = append(order, m)
		}
		if m == "" {
			nums[m] = append(nums[m], k)
		} else {
			nums[m] = append(nums[m], k[len(m)+1:])
		}
	}
	var parts []string
	for _, m := range order {
		n := nums[m]
		s := ""
		if m != "" {
			s = m + " "
		}
		if len(n) <= 3 {
			s += strings.Join(n, "、")
		} else {
			s += n[0] + " 至 " + n[len(n)-1] + "（" + itoa(len(n)) + " 个）"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, "、")
}
