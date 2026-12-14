package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const pageChars = 8000

type Args struct {
	cmd   string
	pos   []string
	opt   map[string]string
	flags map[string]bool
}

func parseArgs(a []string) Args {
	x := Args{opt: map[string]string{}, flags: map[string]bool{}}
	fl := flagNames()
	for i := 0; i < len(a); i++ {
		s := a[i]
		switch {
		case strings.HasPrefix(s, "--"):
			k := s[2:]
			if eq := strings.Index(k, "="); eq >= 0 {
				x.opt[k[:eq]] = k[eq+1:]
			} else if fl[k] {
				x.flags[k] = true
			} else if i+1 < len(a) {
				x.opt[k] = a[i+1]
				i++
			}
		case s == "-h":
			x.flags["help"] = true
		case x.cmd == "":
			x.cmd = s
		default:
			x.pos = append(x.pos, s)
		}
	}
	return x
}

func (a Args) page() int {
	n, err := strconv.Atoi(a.opt["page"])
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// paged：超过一页的按行切开，最后一行写还剩多少、下一页怎么看
func paged(text string, a Args, again []string) string {
	var pages []string
	cur, curLen := "", 0
	for _, line := range strings.Split(text, "\n") {
		l := runeLen(line)
		if curLen+l+1 > pageChars && cur != "" {
			pages = append(pages, cur)
			cur, curLen = "", 0
		}
		if cur != "" {
			cur += "\n"
			curLen++
		}
		cur += line
		curLen += l
	}
	pages = append(pages, cur)
	p := min(a.page(), len(pages))
	out := pages[p-1]
	if p < len(pages) {
		rest := 0
		for _, x := range pages[p:] {
			rest += runeLen(x)
		}
		out += fmt.Sprintf("\n\n（第 %d/%d 页，还有 %d 字：%s --page %d）", p, len(pages), rest, shellJoin(again), p+1)
	}
	return out
}

// MARK: 日期

func parseDay(s string, now time.Time) (time.Time, bool) {
	sep := func(r rune) bool { return r == '-' || r == '/' || r == '.' }
	var p []int
	for _, x := range strings.FieldsFunc(s, sep) {
		n, err := strconv.Atoi(x)
		if err != nil {
			return time.Time{}, false
		}
		p = append(p, n)
	}
	if len(p) == 1 && len(s) == 8 {
		n := p[0]
		p = []int{n / 10000, n / 100 % 100, n % 100}
	}
	noYear := len(p) == 2
	if noYear {
		p = append([]int{now.Year()}, p...)
	}
	if len(p) != 3 || p[1] < 1 || p[1] > 12 || p[2] < 1 || p[2] > 31 {
		return time.Time{}, false
	}
	d := time.Date(p[0], time.Month(p[1]), p[2], 0, 0, 0, 0, bjZone)
	if noYear && d.After(now) {
		d = time.Date(p[0]-1, time.Month(p[1]), p[2], 0, 0, 0, 0, bjZone)
	}
	return d, true
}

// dayRange：--since、--until → 北京时间的日期范围（含两头）；不写 --since 是最近 7 天，不写 --until 到今天
func dayRange(since, until string) (string, string, error) {
	now := time.Now().In(bjZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, bjZone)
	day := func(s, name string) (time.Time, error) {
		if strings.HasSuffix(s, "d") {
			if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n > 0 {
				return today.AddDate(0, 0, 1-n), nil
			}
		}
		if d, ok := parseDay(s, now); ok {
			return d, nil
		}
		return time.Time{}, failf(name + " 看不懂「" + s + "」：写 2026-11-16、2026/11/16、11-16，或 7d（最近 7 天）")
	}
	from, to := today.AddDate(0, 0, -6), today
	var err error
	if since != "" {
		if from, err = day(since, "--since"); err != nil {
			return "", "", err
		}
	}
	if until != "" {
		if to, err = day(until, "--until"); err != nil {
			return "", "", err
		}
	}
	if from.After(to) {
		return "", "", failf("--since 晚于 --until")
	}
	return from.Format("2006-01-02"), to.Format("2006-01-02"), nil
}

// utcBound：北京时间某一天的开头（nextDay 时是第二天的开头）写成 UTC，和索引里各行的时间按字符串比
func utcBound(day string, nextDay bool) string {
	d, _ := time.ParseInLocation("2006-01-02", day, bjZone)
	if nextDay {
		d = d.AddDate(0, 0, 1)
	}
	return d.UTC().Format("2006-01-02T15:04:05")
}

// MARK: find

func modules(db *sql.DB) map[string]bool {
	n := map[string]int{}
	rows, err := db.Query("SELECT DISTINCT subject FROM commits")
	if err == nil {
		for rows.Next() {
			var s string
			rows.Scan(&s)
			seen := map[string]bool{}
			for _, v := range versionsOf(s) {
				if !v.Junk && !seen[v.Mod] {
					seen[v.Mod] = true
					n[v.Mod]++
				}
			}
		}
		rows.Close()
	}
	out := map[string]bool{}
	for k, c := range n {
		if c >= 2 {
			out[k] = true
		}
	}
	return out
}

func segVersions(db *sql.DB, fid int64, l0, l1 int, mods map[string]bool) []string {
	var cs []subjRepo
	rows, err := db.Query("SELECT subject, dir FROM commits WHERE fid=? AND line BETWEEN ? AND ? ORDER BY line", fid, l0, l1)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var s, d string
		rows.Scan(&s, &d)
		cs = append(cs, subjRepo{s, repoProject(d)})
	}
	rows.Close()
	return versionNames(cs, mods)
}

func appTitle(app string) string {
	switch app {
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "antigravity":
		return "Antigravity"
	}
	return app
}

func cmdSearch(a Args) (string, error) {
	q := trim(strings.Join(a.pos, " "))
	if q == "" {
		return "", failf("用法：ech search <关键词>")
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	limit := 20
	if n, err := strconv.Atoi(a.opt["limit"]); err == nil && n > 0 {
		limit = n
	}
	var from, until string
	if s := a.opt["since"]; s != "" {
		d, _, err := dayRange(s, s)
		if err != nil {
			return "", err
		}
		from = utcBound(d, false)
	}
	if s := a.opt["until"]; s != "" {
		d, _, err := dayRange(s, s)
		if err != nil {
			return "", err
		}
		until = utcBound(d, true)
	}
	var files map[int64]bool
	if p := a.opt["project"]; p != "" {
		files = map[int64]bool{}
		rows, _ := db.Query("SELECT id, cwd FROM files")
		for rows.Next() {
			var id int64
			var cwd string
			rows.Scan(&id, &cwd)
			if projectMatches(cwd, p) {
				files[id] = true
			}
		}
		rows.Close()
	}
	if k := a.opt["session"]; k != "" {
		f, err := resolve(db, k)
		if err != nil {
			return "", err
		}
		if files == nil {
			files = map[int64]bool{f.fid: true}
		} else {
			keep := files[f.fid]
			files = map[int64]bool{}
			if keep {
				files[f.fid] = true
			}
		}
	}
	roles := []string{"我", "回顾", "总结", "AI"}
	if a.flags["tools"] {
		roles = nil
	}
	hits, err := search(db, q, limit, a.opt["agent"], files, from, until, roles)
	if err != nil {
		return "", err
	}
	// 从这里分出来的会话：原会话分支那一轮之后的不出现
	cut := len(hits)
	if cut > 0 {
		var kept []Hit
		for _, h := range hits {
			if lim, ok := branchLimit(db, h.SID); ok && h.Line > lim {
				continue
			}
			kept = append(kept, h)
		}
		hits = kept
	}
	hidden := cut - len(hits)
	anchor := anchorOf(q)
	mods := modules(db)
	seg := func(h Hit) (int, []string) {
		var n, l0, l1 int
		if db.QueryRow("SELECT n, l0, l1 FROM segs WHERE fid=? AND l0<=? ORDER BY n DESC LIMIT 1", h.Fid, h.Line).Scan(&n, &l0, &l1) != nil {
			return 1, nil
		}
		return n, segVersions(db, h.Fid, l0, l1, mods)
	}
	around := func(sqlText string, h Hit) string {
		var role, text string
		if db.QueryRow(sqlText, h.Fid, h.Line).Scan(&role, &text) != nil {
			return ""
		}
		return role + "：" + snippet(text, "", 30, 30)
	}
	cutText := func(h Hit) string { return snippet(h.Text, anchor, 60, 60) }
	if a.flags["json"] {
		var out []map[string]any
		for _, h := range hits {
			n, v := seg(h)
			out = append(out, map[string]any{"ref": fmt.Sprintf("%s#%d", shortID(h.SID), n), "session": h.SID, "title": h.Title, "computer": h.Computer,
				"app": h.App, "seg": n, "versions": nonNil(v), "line": h.Line, "role": h.Role, "ts": isoBJ(h.TS), "text": cutText(h)})
		}
		if out == nil {
			out = []map[string]any{}
		}
		return toJSON(out), nil
	}
	if len(hits) == 0 {
		msg := indexHead(db) + "\n没有找到「" + q + "」。今天刚聊的内容要先运行 ech backup。"
		if hidden > 0 {
			msg += "（分支之后的内容不显示）"
		}
		return msg, nil
	}
	head := fmt.Sprintf("%s，找到 %d 处", indexHead(db), len(hits))
	if len(hits) == limit {
		head += fmt.Sprintf("（只列最近 %d 处，加 --limit 看更多）", limit)
	}
	out := []string{head}
	var order []int64
	groups := map[int64][]Hit{}
	for _, h := range hits {
		if _, ok := groups[h.Fid]; !ok {
			order = append(order, h.Fid)
		}
		groups[h.Fid] = append(groups[h.Fid], h)
	}
	for _, fid := range order {
		g := groups[fid]
		f := g[0]
		out = append(out, fmt.Sprintf("\n■ %s · %s · %s · %s", f.Title, f.Computer, appTitle(f.App), shortID(f.SID)))
		for _, h := range g {
			n, v := seg(h)
			vt := ""
			if len(v) > 0 {
				vt = "（" + versText(v) + "）"
			}
			out = append(out, fmt.Sprintf("  %s#%d%s %s 第 %d 行", shortID(h.SID), n, vt, hm(h.TS), h.Line))
			if b := around("SELECT role, text FROM lines WHERE fid=? AND line<? ORDER BY line DESC LIMIT 1", h); b != "" {
				out = append(out, "    · "+b)
			}
			out = append(out, "    ▶ "+h.Role+"："+cutText(h))
			if b := around("SELECT role, text FROM lines WHERE fid=? AND line>? ORDER BY line LIMIT 1", h); b != "" {
				out = append(out, "    · "+b)
			}
		}
	}
	if hidden > 0 {
		out = append(out, "\n（分支之后的内容不显示）")
	}
	n0, _ := seg(hits[0])
	out = append(out, fmt.Sprintf("\n读某一段：ech read <会话>#<段号>，比如 ech read %s#%d", shortID(hits[0].SID), n0))
	again := append([]string{"ech", "search"}, a.pos...)
	for _, k := range []string{"agent", "since", "until", "project", "session", "limit"} {
		if v := a.opt[k]; v != "" {
			again = append(again, "--"+k, v)
		}
	}
	if a.flags["tools"] {
		again = append(again, "--tools")
	}
	return paged(strings.Join(out, "\n"), a, again), nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// MARK: 会话

type fileRef struct {
	fid                                  int64
	path, title, sid, computer, app, cwd string
	rawcwd                               string
}

func splitRef(ref string) (string, string, bool) {
	i := strings.LastIndex(ref, "#")
	if i < 0 {
		return ref, "", false
	}
	return ref[:i], ref[i+1:], true
}

var resolved *fileRef

// resolve：会话 ID 前缀（可带 @电脑名）或备份文件路径 → 索引里的文件
func resolve(db *sql.DB, key string) (*fileRef, error) {
	k, _, _ := splitRef(key)
	computer := ""
	if !isAbs(k) && !strings.HasPrefix(k, "~") {
		if at := strings.LastIndex(k, "@"); at >= 0 {
			computer, k = k[at+1:], k[:at]
		}
	}
	p := k
	if strings.HasPrefix(p, "~") {
		p = filepath.Join(home, p[1:])
	}
	rows, err := db.Query("SELECT id, path, title, sid, computer, app, cwd, rawcwd FROM files WHERE sid LIKE ? OR path = ? LIMIT 10", k+"%", filepath.Clean(p))
	if err != nil {
		return nil, err
	}
	var found []fileRef
	for rows.Next() {
		var f fileRef
		rows.Scan(&f.fid, &f.path, &f.title, &f.sid, &f.computer, &f.app, &f.cwd, &f.rawcwd)
		if computer == "" || f.computer == computer {
			found = append(found, f)
		}
	}
	rows.Close()
	if len(found) == 0 {
		return nil, failf("没找到会话「" + key + "」：写会话 ID（前 8 位就够）或备份文件路径；今天新开的会话要先 ech backup")
	}
	if len(found) > 1 {
		same := true
		for _, f := range found {
			if f.sid != found[0].sid {
				same = false
			}
		}
		var lines []string
		for _, f := range found {
			if same {
				lines = append(lines, fmt.Sprintf("  %s@%s  %s", shortID(f.sid), f.computer, f.title))
			} else {
				lines = append(lines, fmt.Sprintf("  %s  %s", f.sid, f.title))
			}
		}
		if same {
			return nil, failf("「" + key + "」在几台电脑上都有，写成 会话@电脑名：\n" + strings.Join(lines, "\n"))
		}
		return nil, failf("「" + key + "」对上了几个会话，写长一点：\n" + strings.Join(lines, "\n"))
	}
	resolved = &found[0]
	return &found[0], nil
}

func loadSegs(db *sql.DB, fid int64, mods map[string]bool) []Seg {
	var out []Seg
	rows, err := db.Query("SELECT n, l0, l1, t0, t1, kind, head FROM segs WHERE fid=? ORDER BY n", fid)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var s Seg
		rows.Scan(&s.N, &s.L0, &s.L1, &s.T0, &s.T1, &s.Kind, &s.Head)
		out = append(out, s)
	}
	rows.Close()
	for i := range out {
		out[i].Versions = segVersions(db, fid, out[i].L0, out[i].L1, mods)
	}
	return out
}

func segText(s Seg, sid, indent string) []string {
	line := fmt.Sprintf("%s%s#%d  第 %d–%d 行  %s 至 %s  %s", indent, shortID(sid), s.N, s.L0, s.L1, hm(s.T0), hm(s.T1), s.Kind)
	if len(s.Versions) > 0 {
		line += "  版本 " + versText(s.Versions)
	}
	out := []string{line}
	if s.Head != "" {
		out = append(out, indent+"  "+s.Head)
	}
	return out
}

func segJSON(s Seg, sid string) map[string]any {
	return map[string]any{"n": s.N, "ref": fmt.Sprintf("%s#%d", shortID(sid), s.N), "l0": s.L0, "l1": s.L1, "t0": isoBJ(s.T0), "t1": isoBJ(s.T1),
		"kind": s.Kind, "head": s.Head, "versions": nonNil(s.Versions)}
}

func cmdSegments(a Args) (string, error) {
	if len(a.pos) == 0 {
		return "", failf("用法：ech segments <会话>")
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	f, err := resolve(db, a.pos[0])
	if err != nil {
		return "", err
	}
	list := loadSegs(db, f.fid, modules(db))
	lim, limited := branchLimit(db, f.sid)
	if limited {
		var kept []Seg
		for _, s := range list {
			if s.L0 <= lim {
				if s.L1 > lim {
					s.L1 = lim
				}
				kept = append(kept, s)
			}
		}
		list = kept
	}
	if a.flags["json"] {
		var ss []map[string]any
		for _, s := range list {
			ss = append(ss, segJSON(s, f.sid))
		}
		return toJSON(map[string]any{"session": f.sid, "title": f.title, "segs": ss}), nil
	}
	out := []string{fmt.Sprintf("%s · %s · %s，%d 段（%s）", f.title, f.computer, shortID(f.sid), len(list), indexHead(db))}
	for _, s := range list {
		out = append(out, segText(s, f.sid, "  ")...)
	}
	if limited {
		out = append(out, "  （分支之后的内容不显示）")
	}
	out = append(out, "\n读某一段：ech read "+shortID(f.sid)+"#<段号>")
	return paged(strings.Join(out, "\n"), a, []string{"ech", "segments", a.pos[0]}), nil
}

// MARK: read、context

func cmdRead(a Args) (string, error) {
	if len(a.pos) == 0 {
		return "", failf("用法：ech read <会话>[#段号 | #L起-止]")
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	key := a.pos[0]
	f, err := resolve(db, key)
	if err != nil {
		return "", err
	}
	_, which, has := splitRef(key)
	if !has && len(a.pos) > 1 {
		which, has = a.pos[1], true
	}
	which = strings.TrimPrefix(which, "L")
	lo, hi, label := 0, int(^uint(0)>>1), ""
	if has && strings.Contains(which, "-") {
		p := strings.SplitN(which, "-", 2)
		x, e1 := strconv.Atoi(p[0])
		y, e2 := strconv.Atoi(p[1])
		if e1 != nil || e2 != nil {
			return "", failf("行号写成 起-止，比如 1200-1500")
		}
		lo, hi, label = x, y, fmt.Sprintf("第 %d–%d 行", x, y)
	} else {
		var n, l0, l1 int
		var err error
		if !has {
			err = db.QueryRow("SELECT n, l0, l1 FROM segs WHERE fid=? ORDER BY n DESC LIMIT 1", f.fid).Scan(&n, &l0, &l1)
		} else {
			w, _ := strconv.Atoi(which)
			err = db.QueryRow("SELECT n, l0, l1 FROM segs WHERE fid=? AND n=?", f.fid, w).Scan(&n, &l0, &l1)
		}
		if err != nil {
			return "", failf("没有第 " + which + " 段：ech segments " + shortID(f.sid) + " 看有几段")
		}
		lo, label = l0, fmt.Sprintf("第 %d 段", n)
		var next int
		if db.QueryRow("SELECT l0 FROM segs WHERE fid=? AND n=?", f.fid, n+1).Scan(&next) == nil {
			hi = next - 1
		}
	}
	return render(db, f, lo, hi, label, a, append([]string{"ech", "read"}, a.pos...))
}

func cmdContext(a Args) (string, error) {
	if len(a.pos) == 0 {
		return "", failf("用法：ech context <会话> [<轮次>]")
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	f, err := resolve(db, a.pos[0])
	if err != nil {
		return "", err
	}
	if len(a.pos) > 1 {
		return branchContextCmd(db, f, a)
	}
	lim := int(^uint(0) >> 1)
	if l, ok := branchLimit(db, f.sid); ok {
		lim = l
	}
	lo, label := 0, "从头"
	var n, l0 int
	if db.QueryRow("SELECT n, l0 FROM segs WHERE fid=? AND kind='压缩' AND l0<=? ORDER BY n DESC LIMIT 1", f.fid, lim).Scan(&n, &l0) == nil {
		lo, label = l0, fmt.Sprintf("第 %d 段起（最近一次压缩之后）", n)
	}
	recap := ""
	var ts, text string
	if db.QueryRow("SELECT ts, text FROM lines WHERE fid=? AND role='回顾' AND line<=? ORDER BY line DESC LIMIT 1", f.fid, lim).Scan(&ts, &text) == nil {
		recap = "最近一次回顾（" + hm(ts) + "）：" + text
	}
	body, err := render(db, f, lo, int(^uint(0)>>1), label, a, append([]string{"ech", "context"}, a.pos...))
	if err != nil || recap == "" || a.flags["json"] || a.page() > 1 {
		return body, err
	}
	parts := strings.SplitN(body, "\n", 2)
	rest := ""
	if len(parts) > 1 {
		rest = parts[1]
	}
	return parts[0] + "\n" + recap + "\n" + rest, nil
}

// branchContextCmd：从这里分支：ech context <会话> <轮次>，只读到这一轮为止，写成压缩后摘要的样子
func branchContextCmd(db *sql.DB, f *fileRef, a Args) (string, error) {
	n, err := strconv.Atoi(a.pos[1])
	if err != nil || n <= 0 {
		return "", failf("轮次写数字：ech context <会话> <轮次>")
	}
	c, err := conversation(f.path)
	if err != nil {
		return "", err
	}
	total := userCount(c.Turns)
	if n > total {
		return "", failf(fmt.Sprintf("这个会话只有 %d 轮", total))
	}
	// 自己就是分出来的、原会话又被问到更后面的轮次：最多到分支那一轮
	if lim, ok := branchLimit(db, f.sid); ok {
		allowed := 0
		for _, t := range c.Turns {
			if t.Role == "user" && t.Line <= lim {
				allowed++
			}
		}
		if n > allowed {
			n = allowed
		}
	}
	_, end, ok := turnRange(c.Turns, n)
	if !ok {
		return "", failf(fmt.Sprintf("这个会话只有 %d 轮", total))
	}
	endLimit := end
	if endLimit > 1<<31-1 {
		endLimit = 1<<31 - 1
	}
	var commit *branchCommit
	var chash, cdir string
	if db.QueryRow("SELECT hash, dir FROM commits WHERE fid=? AND line<=? ORDER BY line DESC LIMIT 1", f.fid, endLimit).Scan(&chash, &cdir) == nil && chash != "" {
		commit = &branchCommit{hash: chash, dir: cdir}
	}
	text, _ := branchContextText(c.Turns, n, shortID(f.sid), f.cwd, commit, 15000, 20000)
	if a.flags["json"] {
		return toJSON(map[string]any{"session": f.sid, "title": f.title, "turn": n, "text": text}), nil
	}
	return text, nil
}

func render(db *sql.DB, f *fileRef, lo, hi int, label string, a Args, again []string) (string, error) {
	c, err := conversation(f.path)
	if err != nil {
		return "", err
	}
	tools := a.flags["tools"]
	lim, limited := branchLimit(db, f.sid)
	if limited && lim < hi {
		hi = lim
	}
	head := fmt.Sprintf("%s · %s · %s · %s", f.title, f.computer, shortID(f.sid), label)
	if lo > 0 {
		head += fmt.Sprintf("（第 %d 行起）", lo)
	}
	out := []string{head}
	var items []map[string]any
	in := func(l int) bool { return l >= lo && l <= hi }
	for _, t := range c.Turns {
		if t.Role == "assistant" {
			for _, b := range t.Blocks {
				if !in(b.Line) {
					continue
				}
				switch b.Kind {
				case "text":
					out = append(out, "\n["+hm(t.TS)+"] AI："+trim(b.Text))
					items = append(items, map[string]any{"line": b.Line, "ts": isoBJ(t.TS), "role": "AI", "text": b.Text})
				case "tool":
					one := toolLine(b.Name, b.Input)
					out = append(out, "  · 工具 "+prefixRunes(strings.ReplaceAll(one, "\n", " "), 300))
					it := map[string]any{"line": b.Line, "ts": isoBJ(t.TS), "role": "工具", "text": one}
					if tools && b.Result != nil && *b.Result != "" {
						r := *b.Result
						cut := prefixRunes(r, 2000)
						var ls []string
						for _, l := range strings.Split(cut, "\n") {
							ls = append(ls, "    │ "+l)
						}
						s := strings.Join(ls, "\n")
						if runeLen(r) > 2000 {
							s += fmt.Sprintf("\n    │ …（共 %d 字）", runeLen(r))
						}
						out = append(out, s)
						it["result"] = cut
					}
					items = append(items, it)
				}
			}
			continue
		}
		if !in(t.Line) {
			continue
		}
		text := trim(t.Text)
		switch t.Role {
		case "user":
			out = append(out, "\n["+hm(t.TS)+"] 我："+text)
			items = append(items, map[string]any{"line": t.Line, "ts": isoBJ(t.TS), "role": "我", "text": text})
		case "summary":
			out = append(out, "\n["+hm(t.TS)+"] 阶段总结："+text)
			items = append(items, map[string]any{"line": t.Line, "ts": isoBJ(t.TS), "role": "总结", "text": text})
		case "recap":
			out = append(out, "\n["+hm(t.TS)+"] 回顾："+text)
			items = append(items, map[string]any{"line": t.Line, "ts": isoBJ(t.TS), "role": "回顾", "text": text})
		case "command":
			out = append(out, "\n["+hm(t.TS)+"] 命令："+text)
		}
	}
	if a.flags["json"] {
		if items == nil {
			items = []map[string]any{}
		}
		return toJSON(map[string]any{"session": f.sid, "title": f.title, "range": label, "items": items}), nil
	}
	if len(out) == 1 {
		out = append(out, "（这一段没有对话）")
	}
	if limited {
		out = append(out, "\n（分支之后的内容不显示）")
	}
	if tools {
		again = append(again, "--tools")
	}
	return paged(strings.Join(out, "\n"), a, again), nil
}

// MARK: resume

// localSession：本机原会话文件（Claude Code 的 projects 里）和它现在所在的文件夹（ech mv 挪过的用新文件夹），找不到返回空
func localSession(sid string) (string, string) {
	for i := range cfg.Sources {
		s := &cfg.Sources[i]
		if s.Kind != "claude" {
			continue
		}
		ms, _ := filepath.Glob(filepath.Join(s.Dir, "*", sid+".jsonl"))
		for _, m := range ms {
			cwds, _ := sessionHead(m)
			return m, sessionCwd(m, cwds, s)
		}
	}
	return "", ""
}

func cmdResume(a Args) (string, error) {
	if len(a.pos) == 0 {
		return "", failf("用法：ech resume <会话>")
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	f, err := resolve(db, a.pos[0])
	if err != nil {
		return "", err
	}
	_, isLocal := localComputers()[f.computer]
	cmd, note := "", ""
	switch {
	case isLocal && f.app == "antigravity":
		cwd := unmapCwd(f.cwd)
		if cwd != "" {
			cmd = fmt.Sprintf(`cd "%s" && agy -r %s`, cwd, f.sid)
		} else {
			cmd = fmt.Sprintf("agy -r %s", f.sid)
		}
	case isLocal && f.app == "codex":
		cwd := unmapCwd(f.cwd)
		if cwd != "" {
			cmd = fmt.Sprintf(`cd "%s" && codex resume %s`, cwd, f.sid)
		} else {
			cmd = fmt.Sprintf("codex resume %s", f.sid)
		}
	case isLocal:
		file, cwd := localSession(f.sid)
		if cwd == "" {
			cwd = unmapCwd(f.cwd)
		}
		launcher := cfg.Launcher
		if strings.Contains(launcher, " ") {
			launcher = `"` + launcher + `"`
		}
		cmd = fmt.Sprintf(`cd "%s" && %s --resume %s`, cwd, launcher, f.sid)
		if file == "" {
			note = "本机的原会话已经没有了，只剩回响的备份：Claude Code 接不上，用 ech context " + shortID(f.sid) + " 把内容交给新会话"
		}
	default:
		resumeCmd := "claude --resume"
		switch f.app {
		case "codex":
			resumeCmd = "codex resume"
		case "antigravity":
			resumeCmd = "agy -r"
		}
		cmd = fmt.Sprintf("cd '%s' && %s %s", strings.ReplaceAll(f.cwd, "'", `'\''`), resumeCmd, f.sid)
		note = "这个会话在 " + f.computer + " 上：在那台电脑上运行，或在回响里右键这个会话「恢复会话…」"
	}
	if a.flags["json"] {
		return toJSON(map[string]any{"session": f.sid, "title": f.title, "computer": f.computer, "cwd": f.cwd, "command": cmd, "ready": note == "", "note": note}), nil
	}
	var out []string
	for _, s := range []string{f.title + " · " + f.computer + " · " + shortID(f.sid), cmd, note} {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, "\n"), nil
}

// MARK: list

type listRow struct {
	fid                                                    int64
	last, start, end, proj, title, sid, app, computer, cwd string
	m                                                      int
	tok                                                    float64
	commits                                                []CommitRow
	repos                                                  []string
}

func fmtTok(t float64) string {
	if t >= 1e6 {
		return fmt.Sprintf("%.1fM", t/1e6)
	}
	return fmt.Sprintf("%.0fK", t/1e3)
}

func cmdList(a Args) (string, error) {
	from, to, err := dayRange(a.opt["since"], a.opt["until"])
	if err != nil {
		return "", err
	}
	db, err := openIndex()
	if err != nil {
		return "", err
	}
	defer db.Close()
	detail := a.flags["detail"]
	mods := modules(db)
	rows, err := db.Query(`SELECT f.id, f.sid, f.app, f.computer, f.title, f.cwd, f.start, f.end, MAX(d.day), SUM(d.m), SUM(d.tok),
		(SELECT SUM(tok) FROM days x WHERE x.fid = f.id)
		FROM days d JOIN files f ON f.id = d.fid WHERE f.hidden = 0 AND d.day BETWEEN ? AND ? GROUP BY f.id`, from, to)
	if err != nil {
		return "", err
	}
	byID := map[int64]*listRow{}
	totalTok := map[int64]float64{}
	for rows.Next() {
		r := &listRow{}
		var all float64
		rows.Scan(&r.fid, &r.sid, &r.app, &r.computer, &r.title, &r.cwd, &r.start, &r.end, &r.last, &r.m, &r.tok, &all)
		byID[r.fid] = r
		totalTok[r.fid] = all
	}
	rows.Close()
	// 提交：按北京时间的日期落在范围里的
	lo, hi := utcBound(from, false), utcBound(to, true)
	crow, err := db.Query(`SELECT c.fid, c.line, c.ts, c.hash, c.subject, c.dir, f.sid, f.app, f.computer, f.title, f.cwd, f.start, f.end FROM commits c JOIN files f ON f.id = c.fid
		WHERE f.hidden = 0 AND c.ts >= ? AND c.ts < ? ORDER BY c.ts`, lo, hi)
	if err == nil {
		for crow.Next() {
			var c CommitRow
			var fid int64
			r := &listRow{}
			crow.Scan(&fid, &c.Line, &c.TS, &c.Hash, &c.Subject, &c.Dir, &r.sid, &r.app, &r.computer, &r.title, &r.cwd, &r.start, &r.end)
			if byID[fid] == nil {
				r.fid, r.last = fid, bjDay(c.TS)
				byID[fid] = r
			}
			x := byID[fid]
			x.commits = append(x.commits, c)
			if d := bjDay(c.TS); d > x.last {
				x.last = d
			}
		}
		crow.Close()
	}
	// 合并各台电脑备份的 git/*.json 提交记录，并去重分叉/复制会话的重复提交
	mergeGitLogsIntoList(byID, cfg.Root, from, to)
	var list []*listRow
	for fid, r := range byID {
		if app := a.opt["agent"]; app != "" && r.app != app {
			continue
		}
		if p := a.opt["project"]; p != "" && !projectMatches(r.cwd, p) {
			continue
		}
		if r.m == 0 && r.tok == 0 && len(r.commits) == 0 {
			continue
		}
		// AI 一次都没回复的 Claude 会话（测试、开了就关）不列；Antigravity 导出的没有 Token，不按这条筛
		if r.app == "claude" && totalTok[fid] == 0 && len(r.commits) == 0 && !strings.Contains(r.computer, "Antigravity") && r.m == 0 {
			continue
		}
		r.proj = projectPath(r.cwd)
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].last != list[j].last {
			return list[i].last > list[j].last
		}
		return list[i].tok > list[j].tok
	})
	vers := func(cs []CommitRow) []string {
		var x []subjRepo
		for _, c := range cs {
			x = append(x, subjRepo{c.Subject, repoProject(c.Dir)})
		}
		return versionNames(x, mods)
	}
	segsOf := func(r *listRow) []Seg {
		if !detail {
			return nil
		}
		var out []Seg
		for _, s := range loadSegs(db, r.fid, mods) {
			d0, d1 := bjDay(s.T0), bjDay(s.T1)
			if d1 == "" {
				d1 = d0
			}
			if d1 >= from && d0 <= to && !(s.Head == "" && len(s.Versions) == 0) {
				out = append(out, s)
			}
		}
		return out
	}
	if a.flags["json"] {
		var ss []map[string]any
		for _, r := range list {
			var cs []map[string]any
			for _, c := range r.commits {
				cs = append(cs, map[string]any{"hash": c.Hash, "time": isoBJ(c.TS), "subject": c.Subject, "repo": repoProject(c.Dir)})
			}
			if cs == nil {
				cs = []map[string]any{}
			}
			one := map[string]any{"last": r.last, "project": r.proj, "title": r.title, "messages": r.m, "tokens": int(r.tok), "session": r.sid, "app": r.app,
				"computer": r.computer, "versions": nonNil(vers(r.commits)), "commits": cs}
			if detail {
				var sj []map[string]any
				for _, s := range segsOf(r) {
					sj = append(sj, segJSON(s, r.sid))
				}
				one["segs"] = sj
			}
			ss = append(ss, one)
		}
		if ss == nil {
			ss = []map[string]any{}
		}
		return toJSON(map[string]any{"from": from, "to": to, "sessions": ss}), nil
	}
	tm, tc := 0, 0
	tt := 0.0
	for _, r := range list {
		tm += r.m
		tt += r.tok
		tc += len(r.commits)
	}
	out := []string{fmt.Sprintf("%s 至 %s：%d 个会话，我的消息 %d 条，Token %s，提交 %d 次。%s", from, to, len(list), tm, fmtTok(tt), tc, indexHead(db))}
	for _, r := range list {
		line := fmt.Sprintf("%s %s · %s · %d 条 · %s", r.last[5:], r.proj, r.title, r.m, fmtTok(r.tok))
		if len(r.commits) > 0 {
			var order []string
			n := map[string]int{}
			for _, c := range r.commits {
				p := repoProject(c.Dir)
				if n[p] == 0 {
					order = append(order, p)
				}
				n[p]++
			}
			sort.SliceStable(order, func(i, j int) bool { return n[order[i]] > n[order[j]] })
			var ps []string
			for _, p := range order {
				if len(order) == 1 {
					ps = append(ps, p)
				} else {
					ps = append(ps, fmt.Sprintf("%s %d", p, n[p]))
				}
			}
			line += fmt.Sprintf(" · 提交 %d（%s）", len(r.commits), strings.Join(ps, "、"))
			if v := vers(r.commits); len(v) > 0 {
				line += " · 版本 " + versText(v)
			}
		}
		line += " · " + shortID(r.sid)
		out = append(out, line)
		for _, s := range segsOf(r) {
			out = append(out, segText(s, r.sid, "    ")...)
		}
	}
	if len(list) == 0 {
		out = append(out, "这段时间没有会话")
	} else if detail {
		out = append(out, "\n读某一段：ech read <会话>#<段号>；接着某个会话的最新进展：ech context <会话>")
	}
	again := []string{"ech", "list"}
	keys := make([]string, 0, len(a.opt))
	for k := range a.opt {
		if k != "page" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		again = append(again, "--"+k, a.opt[k])
	}
	if detail {
		again = append(again, "--detail")
	}
	return paged(strings.Join(out, "\n"), a, again), nil
}

// MARK: backup、index

func cmdBackup() (string, error) {
	var out []string
	if len(cfg.Sources) == 0 {
		out = append(out, "本机没有要导出的会话（没找到 Claude Code、Codex、Antigravity 的会话目录）")
	}
	for _, s := range cfg.Sources {
		r, err := exportSource(s)
		if err != nil {
			return "", err
		}
		out = append(out, r.text())
	}
	ix, err := updateIndex(cfg.Root)
	if err != nil {
		return "", err
	}
	out = append(out, fmt.Sprintf("索引：%d 个会话，更新 %d 个，删掉 %d 个，%.1f 秒", ix.total, ix.changed, ix.removed, ix.seconds))
	if gn, gs := syncGitLogs(); findGit() != "" {
		out = append(out, fmt.Sprintf("提交记录：写了 %d 个仓库，%.1f 秒", gn, gs))
	}
	return strings.Join(out, "\n"), nil
}

func cmdIndex() (string, error) {
	ix, err := updateIndex(cfg.Root)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("索引：%d 个会话，更新 %d 个，删掉 %d 个，%.1f 秒", ix.total, ix.changed, ix.removed, ix.seconds), nil
}

// staleNotice：本机的会话在上次导出之后又有新内容时提醒一句
func staleNotice(cmd string) string {
	if !contains([]string{"search", "list", "segments", "read", "context"}, cmd) {
		return ""
	}
	p := pending()
	if len(p) == 0 {
		return ""
	}
	if cmd == "search" || cmd == "list" {
		latest := p[0].Changed
		for _, x := range p {
			if x.Changed.After(latest) {
				latest = x.Changed
			}
		}
		return fmt.Sprintf("（本机有 %d 个会话在上次备份之后又有新内容，最近写到 %s，这里查不到：先运行 ech backup）", len(p), cnTime(latest))
	}
	if resolved == nil {
		return ""
	}
	for _, x := range p {
		if x.SID == resolved.sid && x.Computer == resolved.computer {
			return "（这个会话在上次备份之后又有新内容，写到 " + cnTime(x.Changed) + "，这里读到的是旧的：先运行 ech backup）"
		}
	}
	return ""
}

// applyConfigOpts：把 --root / --name 写进设置文件并重新加载配置；root 不存在时自动创建文件夹
func applyConfigOpts(root, name string) (createdRoot string, err error) {
	if root == "" && name == "" {
		return "", nil
	}
	file, _ := readConfigFile()
	if root != "" {
		abs, absErr := filepath.Abs(root)
		if absErr != nil {
			return "", absErr
		}
		if !isDir(abs) {
			if exists(abs) {
				return "", failf("不是文件夹：" + abs)
			}
			if mkErr := os.MkdirAll(abs, 0o755); mkErr != nil {
				return "", failf("创建文件夹失败：" + mkErr.Error())
			}
			createdRoot = abs
		}
		file.Root = abs
	}
	if name != "" {
		// 电脑名改了，各来源跟着改：Antigravity 的仍旧单放一个「<电脑名>-Antigravity」
		if file.Sources == nil {
			file.Sources = cfg.Sources
		}
		for i := range file.Sources {
			file.Sources[i].Computer = name
			if file.Sources[i].Kind == "antigravity" {
				file.Sources[i].Computer = name + "-Antigravity"
			}
		}
	}
	if err := saveConfig(file); err != nil {
		return "", err
	}
	setup(home)
	return createdRoot, nil
}

// cmdConfig：看现在用的设置；--root、--name 改备份位置、本机在备份里的电脑名（记进设置文件）
func cmdConfig(a Args) (string, error) {
	if root, name := a.opt["root"], a.opt["name"]; root != "" || name != "" {
		if _, err := applyConfigOpts(root, name); err != nil {
			return "", err
		}
	}
	if a.flags["json"] {
		return toJSON(cfg), nil
	}
	note := ""
	if !exists(configPath()) {
		note = "（还没有，现在用的都是自动找到的）"
	}
	root := cfg.Root
	if root == "" {
		root = "没找到：运行 ech config --root <回响备份文件夹>"
	}
	out := []string{
		"设置文件：" + configPath() + note,
		"索引：" + indexPath(),
		"回响备份：" + root,
		"恢复命令用：" + cfg.Launcher,
		"本机导出：",
	}
	if len(cfg.Sources) == 0 {
		out = append(out, "  （没找到 Claude Code、Codex、Antigravity 的会话）")
	}
	for _, s := range cfg.Sources {
		out = append(out, fmt.Sprintf("  %s %s → %s", appTitle(s.Kind), s.Dir, s.Computer))
	}
	out = append(out, "路径映射（本机文件夹 → Mac 上的文件夹）：")
	if len(cfg.PathMap) == 0 {
		out = append(out, "  （没有：工作目录照本机的路径写）")
	}
	for _, m := range cfg.PathMap {
		out = append(out, "  "+m.Win+" → "+m.Mac)
	}
	out = append(out, "改备份位置：ech config --root <文件夹>；改电脑名：ech config --name <名字>；其余的写进设置文件（JSON，字段同 ech config --json）")
	return strings.Join(out, "\n"), nil
}
