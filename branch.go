package main

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// 从这里分支：对话页某一轮回答下面点分支，复制 /ech context <会话> <轮次>；新会话运行它，只读到这一轮为止，
// 写成 Claude Code 压缩后摘要的样子，看不出被截过。之后这个会话再用 ech 查原会话，这一轮之后的内容不出现
// （按它自己的第一条消息认，见 callerBranch）

type branchRef struct {
	sid  string
	turn int
}

type branchCommit struct {
	hash string
	dir  string
}

type touchedFile struct {
	path    string
	changed bool
}

// parseBranchPrompt：会话第一条消息是分支提示词时：原会话 ID（前缀）和轮次。后面接着写的要求不管
func parseBranchPrompt(text string) (branchRef, bool) {
	t := trim(text)
	var rest string
	switch {
	case strings.HasPrefix(t, "/ech context "):
		rest = t[len("/ech context "):]
	case strings.HasPrefix(t, "$ech context "):
		rest = t[len("$ech context "):]
	default:
		return branchRef{}, false
	}
	parts := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '\n' || r == '\r' || r == '\t' })
	if len(parts) < 2 || len(parts[0]) < 4 {
		return branchRef{}, false
	}
	// 「2加 1」：轮次后面紧接着打字
	numStr := ""
	for _, r := range parts[1] {
		if r >= '0' && r <= '9' {
			numStr += string(r)
		} else {
			break
		}
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return branchRef{}, false
	}
	return branchRef{sid: parts[0], turn: n}, true
}

// turnRange：第 n 轮（从 1 起）：我的第 n 条消息到下一条之前，和对话页标题栏「N 次提问」同一个数法。
// 返回这一轮我的消息在第几行、这一轮到第几行为止（最后一轮到文件末尾）
func turnRange(turns []Turn, n int) (int, int, bool) {
	var users []Turn
	for _, t := range turns {
		if t.Role == "user" {
			users = append(users, t)
		}
	}
	if n < 1 || n > len(users) {
		return 0, 0, false
	}
	start := users[n-1].Line
	end := math.MaxInt
	if n < len(users) {
		end = users[n].Line - 1
	}
	return start, end, true
}

func userCount(turns []Turn) int {
	n := 0
	for _, t := range turns {
		if t.Role == "user" {
			n++
		}
	}
	return n
}

// branchContextText：写给新会话读的内容：照 Claude Code 压缩后摘要的格式分节，不写电脑、会话 ID，也不写「截到第几轮」。
// sid8 用在「查更早的对话」那一行；commit 是这一轮时会话里最近一次提交（提交号、仓库），没有就不写
func branchContextText(turns []Turn, n int, sid8, cwd string, commit *branchCommit, recentBudget, lastBudget int) (string, bool) {
	if recentBudget <= 0 {
		recentBudget = 15000
	}
	if lastBudget <= 0 {
		lastBudget = 20000
	}
	start, end, ok := turnRange(turns, n)
	if !ok {
		return "", false
	}
	// 这一轮为止的：回复按块的行号截
	var kept []Turn
	for _, t := range turns {
		if t.Role == "assistant" {
			var bs []Block
			for _, b := range t.Blocks {
				if b.Line <= end {
					bs = append(bs, b)
				}
			}
			if len(bs) > 0 {
				cp := t
				cp.Blocks = bs
				kept = append(kept, cp)
			}
		} else if t.Line <= end {
			kept = append(kept, t)
		}
	}
	// 这一轮之前最近一次压缩：之前的只在它的摘要里（这一轮当中压缩的不算，这一轮要写全文）
	var summary *Turn
	for i := len(kept) - 1; i >= 0; i-- {
		if kept[i].Role == "summary" && kept[i].Line < start {
			t := kept[i]
			summary = &t
			break
		}
	}
	lo := 0
	if summary != nil {
		lo = summary.Line
	}
	var since []Turn
	for _, t := range kept {
		line := t.Line
		if t.Role == "assistant" && len(t.Blocks) > 0 {
			line = t.Blocks[0].Line
		}
		if line > lo {
			since = append(since, t)
		}
	}

	// 一轮一组：我的消息加后面的回复；压缩之后、第一条我的消息之前的回复也算一组
	var groups [][]Turn
	for _, t := range since {
		if t.Role != "user" && t.Role != "assistant" {
			continue
		}
		if t.Role == "user" || len(groups) == 0 {
			groups = append(groups, []Turn{t})
		} else {
			groups[len(groups)-1] = append(groups[len(groups)-1], t)
		}
	}
	var current []Turn
	earlier := groups
	if len(groups) > 0 && len(groups[len(groups)-1]) > 0 && groups[len(groups)-1][0].Role == "user" {
		current = groups[len(groups)-1]
		earlier = groups[:len(groups)-1]
	}

	out := []string{"本会话接着之前的对话继续。下面是之前对话的摘要。", "", "摘要："}
	no := 0
	section := func(title string, body []string) {
		if len(body) == 0 {
			return
		}
		no++
		out = append(out, fmt.Sprintf("%d. %s：", no, title))
		out = append(out, body...)
		out = append(out, "")
	}
	if summary != nil {
		section("之前的摘要（上一次压缩时写的）", branchIndent(branchSummaryBody(summary.Text)))
	}
	var fileLines []string
	for _, f := range branchTouched(since, cwd) {
		tag := "读过"
		if f.changed {
			tag = "改过"
		}
		fileLines = append(fileLines, fmt.Sprintf("   - %s（%s）", f.path, tag))
	}
	section("文件", fileLines)

	// 压缩之后的对话：放得下（约 1.5 万字）就全给，会话不长时等于完整的对话；放不下时从最近的往前取，末尾写怎么查更早的
	var recent []string
	used, taken := 0, 0
	for i := len(earlier) - 1; i >= 0; i-- {
		chunk := branchRenderGroup(earlier[i])
		size := 0
		for _, s := range chunk {
			size += runeLen(s)
		}
		if taken > 0 && used+size > recentBudget {
			break
		}
		recent = append(chunk, recent...)
		used += size
		taken++
	}
	all := taken == len(earlier)
	if !all {
		recent = append(recent, fmt.Sprintf("   （更早的对话：ech segments %s 列出各段，ech read %s#<段号> 读一段，ech search <关键词> --session %s 按关键词搜）", sid8, sid8, sid8))
	}
	// 用户的消息：对话没给全时才列（给全了对话里都有）
	if !all {
		var msgs []string
		for _, t := range since {
			if t.Role == "user" {
				msgs = append(msgs, "   - "+branchOneLine(t.Text, 200))
			}
		}
		section("用户的消息", msgs)
	}
	section("待办", branchTodos(kept))
	if all {
		section("之前的对话", recent)
	} else {
		section("最近的对话", recent)
	}

	var work []string
	if len(current) > 0 {
		ask := trim(current[0].Text)
		var answers []string
		minLine, maxLine := 0, 0
		for _, t := range current[1:] {
			for _, b := range t.Blocks {
				if minLine == 0 || b.Line < minLine {
					minLine = b.Line
				}
				if b.Line > maxLine {
					maxLine = b.Line
				}
				if b.Kind == "text" {
					if s := trim(b.Text); s != "" {
						answers = append(answers, s)
					}
				}
			}
		}
		work = append(work, "   用户最后说：")
		work = append(work, branchIndent(ask)...)
		if len(answers) > 0 {
			work = append(work, "   回答是：")
			ans := strings.Join(answers, "\n\n")
			if nRunes := runeLen(ans); nRunes > lastBudget {
				half := lastBudget / 2
				ans = prefixRunes(ans, half) + fmt.Sprintf("\n……（中间 %d 字略去：ech read %s#L%d-%d）\n", nRunes-lastBudget, sid8, minLine, maxLine) + suffixRunes(ans, half)
			}
			work = append(work, branchIndent(ans)...)
		}
	}
	if commit != nil && commit.hash != "" {
		base := filepath.Base(filepath.FromSlash(commit.dir))
		if base == "." || base == string(filepath.Separator) {
			base = commit.dir
		}
		work = append(work, fmt.Sprintf("   仓库当时在提交 %s（%s）。", prefixRunes(commit.hash, 7), base))
	}
	section("当前工作", work)

	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n"), true
}

func branchSummaryBody(t string) string {
	if i := strings.Index(t, "\nSummary:"); i >= 0 {
		return trim(t[i+len("\nSummary:"):])
	}
	return trim(t)
}

func branchIndent(s string) []string {
	lines := strings.Split(s, "\n")
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = "   " + l
	}
	return out
}

func branchOneLine(s string, limit int) string {
	t := strings.ReplaceAll(trim(s), "\n", " ")
	if runeLen(t) > limit {
		return prefixRunes(t, limit) + "……"
	}
	return t
}

func branchRenderGroup(g []Turn) []string {
	var out []string
	for _, t := range g {
		if t.Role == "user" {
			out = append(out, fmt.Sprintf("   [%s] 用户：%s", hm(t.TS), branchOneLine(t.Text, 600)))
			continue
		}
		for _, b := range t.Blocks {
			switch b.Kind {
			case "text":
				out = append(out, fmt.Sprintf("   [%s] 回答：%s", hm(t.TS), branchOneLine(b.Text, 800)))
			case "tool":
				out = append(out, "     · 工具 "+branchOneLine(toolLine(b.Name, b.Input), 200))
			}
		}
	}
	return out
}

func branchTouched(turns []Turn, cwd string) []touchedFile {
	var order []string
	changed := map[string]bool{}
	normCwd := strings.TrimRight(strings.ReplaceAll(cwd, `\`, "/"), "/")
	normCwdLow := strings.ToLower(normCwd)
	add := func(p string, c bool) {
		if p == "" {
			return
		}
		rel := strings.ReplaceAll(p, `\`, "/")
		if normCwd != "" && strings.HasPrefix(strings.ToLower(rel), normCwdLow+"/") {
			rel = rel[len(normCwd)+1:]
		}
		if _, ok := changed[rel]; !ok {
			order = append(order, rel)
		}
		changed[rel] = changed[rel] || c
	}
	for _, t := range turns {
		if t.Role != "assistant" {
			continue
		}
		for _, b := range t.Blocks {
			if b.Kind != "tool" {
				continue
			}
			d, _ := b.Input.(map[string]any)
			switch b.Name {
			case "Edit", "Write", "MultiEdit":
				add(str(d, "file_path"), true)
			case "NotebookEdit":
				add(str(d, "notebook_path"), true)
			case "Read":
				add(str(d, "file_path"), false)
			case "apply_patch":
				patch, _ := b.Input.(string)
				if patch == "" {
					patch = str(d, "input")
				}
				if patch == "" {
					patch = str(d, "patch")
				}
				for _, l := range strings.Split(patch, "\n") {
					for _, h := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: "} {
						if strings.HasPrefix(l, h) {
							add(trim(strings.TrimPrefix(l, h)), true)
						}
					}
				}
			}
		}
	}
	out := make([]touchedFile, 0, len(order))
	for _, p := range order {
		out = append(out, touchedFile{path: p, changed: changed[p]})
	}
	return out
}

func branchTodos(turns []Turn) []string {
	state := map[string]string{"completed": "完成", "in_progress": "进行中", "pending": "未开始"}
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		if t.Role != "assistant" {
			continue
		}
		for j := len(t.Blocks) - 1; j >= 0; j-- {
			b := t.Blocks[j]
			if b.Kind != "tool" || (b.Name != "TodoWrite" && b.Name != "update_plan") {
				continue
			}
			d, _ := b.Input.(map[string]any)
			list := arr(d, "todos")
			if list == nil {
				list = arr(d, "plan")
			}
			var out []string
			for _, x := range list {
				item, _ := x.(map[string]any)
				st := state[str(item, "status")]
				if st == "" {
					st = "未开始"
				}
				text := str(item, "content")
				if text == "" {
					text = str(item, "step")
				}
				out = append(out, fmt.Sprintf("   - [%s] %s", st, branchOneLine(text, 200)))
			}
			return out
		}
	}
	return nil
}

// MARK: 分支关系：新会话之后再查原会话，这一轮之后的不出现

var (
	callerBranchMu     sync.Mutex
	callerBranchLoaded bool
	callerBranchVal    *branchRef
	branchLimits       = map[string]int{}
)

// resetBranchCache：测试时重置环境变量和缓存用
func resetBranchCache() {
	callerBranchMu.Lock()
	callerBranchLoaded = false
	callerBranchVal = nil
	branchLimits = map[string]int{}
	callerBranchMu.Unlock()
}

func branchCallers() []string {
	var out []string
	for _, k := range []string{"CODEX_THREAD_ID", "CLAUDE_CODE_SESSION_ID"} {
		if v := trim(os.Getenv(k)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// localSessionFileForBranch：本机的会话文件（Claude projects 或 Codex sessions）
func localSessionFileForBranch(id string) string {
	seenDirs := map[string]bool{}
	var claudeDirs, codexDirs []string
	addClaude := func(d string) {
		if d == "" {
			return
		}
		k := strings.ToLower(filepath.Clean(d))
		if !seenDirs["cl:"+k] && isDir(d) {
			seenDirs["cl:"+k] = true
			claudeDirs = append(claudeDirs, d)
		}
	}
	addCodex := func(d string) {
		if d == "" {
			return
		}
		k := strings.ToLower(filepath.Clean(d))
		if !seenDirs["cx:"+k] && isDir(d) {
			seenDirs["cx:"+k] = true
			codexDirs = append(codexDirs, d)
		}
	}
	for _, s := range cfg.Sources {
		switch s.Kind {
		case "claude":
			addClaude(s.Dir)
		case "codex":
			addCodex(s.Dir)
		}
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		addClaude(filepath.Join(d, "projects"))
	}
	addClaude(filepath.Join(home, ".claude", "projects"))
	addCodex(filepath.Join(home, ".codex"))

	for _, dir := range claudeDirs {
		if ms, _ := filepath.Glob(filepath.Join(dir, "*", id+".jsonl")); len(ms) > 0 {
			return ms[0]
		}
	}
	suffix := id + ".jsonl"
	for _, dir := range codexDirs {
		var found string
		for _, sub := range []string{"sessions", "archived_sessions"} {
			root := filepath.Join(dir, sub)
			if !isDir(root) {
				continue
			}
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if strings.HasSuffix(d.Name(), suffix) {
					found = p
					return errStop
				}
				return nil
			})
			if found != "" {
				return found
			}
		}
	}
	return ""
}

func getCallerBranch() *branchRef {
	callerBranchMu.Lock()
	defer callerBranchMu.Unlock()
	if callerBranchLoaded {
		return callerBranchVal
	}
	callerBranchLoaded = true
	for _, id := range branchCallers() {
		f := localSessionFileForBranch(id)
		if f == "" {
			continue
		}
		if b, ok := parseBranchPrompt(firstUserText(f)); ok {
			callerBranchVal = &b
			break
		}
	}
	return callerBranchVal
}

// branchLimit：正在调 ech 的会话是 sid 分出来的时：原会话只能看到第几行为止（分支那一轮的最后一行，最后一轮是 MaxInt）
func branchLimit(db *sql.DB, sid string) (int, bool) {
	b := getCallerBranch()
	if b == nil || !strings.HasPrefix(sid, b.sid) {
		return 0, false
	}
	for _, c := range branchCallers() {
		if strings.HasPrefix(sid, c) {
			return 0, false
		}
	}
	callerBranchMu.Lock()
	if l, ok := branchLimits[sid]; ok {
		callerBranchMu.Unlock()
		return l, true
	}
	callerBranchMu.Unlock()

	lim := math.MaxInt
	if db != nil {
		var next int
		if db.QueryRow("SELECT l.line FROM lines l JOIN files f ON f.id = l.fid WHERE f.sid = ? AND l.role='我' ORDER BY l.line LIMIT 1 OFFSET ?", sid, b.turn).Scan(&next) == nil {
			lim = next - 1
		}
	}
	callerBranchMu.Lock()
	branchLimits[sid] = lim
	callerBranchMu.Unlock()
	return lim, true
}
