package main

// ech mv：改文件夹名或挪位置，本机的会话和 Claude 记忆跟过去（和 Mac 上回响的 ech mv 同一套规则）。
// Claude Code 按工作目录把会话放在 <配置目录>\projects\<文件夹编码>\ 下，--resume 只找当前文件夹的，所以要挪文件：
// 会话和同名目录挪到新文件夹的编码下，备份跟着挪、备份记录改键、写移动记录；会话文件内容一行不动。
// Codex 的会话按日期存，只改 ~/.codex/state_5.sqlite 里 threads.cwd（改前整份备份）。
// 2 分钟内还在写的、正在 Claude 里开着的不挪；挪文件夹时有这样的会话就整个不动。

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// MARK: 路径

// projectDirName：Claude Code 的项目文件夹名。路径里字母、数字以外的字符都换成「-」，按 UTF-16 算（和 Claude Code 一样，表情这类占两个）
func projectDirName(p string) string {
	units := utf16.Encode([]rune(p))
	out := make([]byte, len(units))
	for i, c := range units {
		if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			out[i] = byte(c)
		} else {
			out[i] = '-'
		}
	}
	return string(out)
}

// plainPath：去掉 \\?\ 前缀，斜杠统一成反斜杠，去掉末尾的分隔符（盘符根目录保留）
func plainPath(p string) string {
	p = strings.TrimPrefix(strings.TrimPrefix(p, `\\?\`), `//?/`)
	if p == "" {
		return ""
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// pathKey：比较用。换成真实的长路径（ADMINI~1 这种短文件名、软链都解析掉），Windows 路径不分大小写
func pathKey(p string) string { return strings.ToLower(truePath(p)) }

// truePath：真实的长路径。存在的部分解析软链、短文件名（8.3）换成长文件名；不存在的部分照写的接在后面
func truePath(p string) string {
	p = plainPath(p)
	if p == "" {
		return p
	}
	var rest []string
	cur := p
	for !exists(cur) {
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
	if r, err := filepath.EvalSymlinks(cur); err == nil {
		cur = r
	}
	if a, err := filepath.Abs(cur); err == nil {
		cur = a
	}
	cur = longPath(plainPath(cur))
	return filepath.Join(append([]string{cur}, rest...)...)
}

// longPath：短文件名（8.3）换成长文件名，失败时照原样
func longPath(p string) string {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetLongPathName(u, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return p
	}
	if int(n) > len(buf) {
		buf = make([]uint16, n)
		if n, err = windows.GetLongPathName(u, &buf[0], uint32(len(buf))); err != nil || n == 0 {
			return p
		}
	}
	return windows.UTF16ToString(buf[:n])
}

// shortPath：长路径的短文件名写法（Claude Code 记下的工作目录可能是这种），没有时照原样
func shortPath(p string) string {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 1024)
	n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || int(n) > len(buf) {
		return p
	}
	return windows.UTF16ToString(buf[:n])
}

func samePath(a, b string) bool { return pathKey(a) == pathKey(b) }

// within：p 是 base 本身或在它里面
func within(p, base string) bool {
	k, b := pathKey(p), pathKey(base)
	if k == b {
		return true
	}
	if !strings.HasSuffix(b, `\`) {
		b += `\`
	}
	return strings.HasPrefix(k, b)
}

// realPath：解析软链、目录联接（junction）和短文件名后的路径；不存在的部分照写的
func realPath(p string) string { return truePath(p) }

// absArg：命令行里的路径换成绝对路径，~ 是用户目录
func absArg(s string) string {
	if s == "~" || strings.HasPrefix(s, `~\`) || strings.HasPrefix(s, "~/") {
		s = filepath.Join(home, s[1:])
	}
	a, err := filepath.Abs(s)
	if err != nil {
		return plainPath(s)
	}
	return plainPath(a)
}

func isLink(p string) bool {
	st, err := os.Lstat(plainPath(p))
	if err != nil || st.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		return false
	}
	t, err := filepath.EvalSymlinks(plainPath(p))
	return err == nil && !strings.EqualFold(longPath(plainPath(t)), longPath(plainPath(p)))
}

// subDirs：文件夹下的子文件夹名（带点开头的也算，Claude Code 编码时它们一样有）
func subDirs(p string) []string {
	es, _ := os.ReadDir(p)
	var out []string
	for _, e := range es {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

// MARK: 计划

// claudeProjects：本机 Claude Code 的 projects 目录。设置里导出的（纯净版的配置目录）和默认的 ~/.claude/projects 都算
type claudeProjects struct {
	dir string
	src *Source // 导出进备份的来源；没导出的是 nil
}

func localClaudeProjects() []claudeProjects {
	var out []claudeProjects
	seen := map[string]bool{}
	add := func(dir string, src *Source) {
		if !isDir(dir) || seen[pathKey(dir)] {
			return
		}
		seen[pathKey(dir)] = true
		out = append(out, claudeProjects{dir, src})
	}
	for i := range cfg.Sources {
		if s := &cfg.Sources[i]; s.Kind == "claude" {
			add(s.Dir, s)
		}
	}
	add(filepath.Join(home, ".claude", "projects"), nil)
	return out
}

type mvSession struct {
	sid, title string
	file       string // projects\<编码>\<会话>.jsonl
	proj       claudeProjects
	cwd        string // 会话里记的文件夹
	dest       string // 挪到的文件夹
	busy       string // 正在用的原因
}

func (s *mvSession) name() string { return displayTitle(s.title, s.sid) }

type mvCodex struct {
	sid, title, cwd, dest, rollout string
	busy                           string
}

// mvMemory：一份 Claude 记忆（projects\<编码>\memory\）移到新路径对应的编码下。内容一行不改
type mvMemory struct {
	from, to  string
	whole     bool     // 新位置还没有 memory\：整个移过去
	files     []string // 新位置已有 memory\ 时，只移这些（对方没有的）
	conflicts []string // 两边都有的同名文件（含 MEMORY.md），不覆盖、不合并，留给用户处理
}

type mvPlan struct {
	from, to     string
	moveFolder   bool
	sessions     []*mvSession
	codex        []*mvCodex
	missing      int    // 只挪会话时，新位置没有对应子文件夹的
	busy         string // 正在用的会话（挪文件夹时有它就整个不动）
	refuse       string // 不能做的原因
	memories     []mvMemory
	memoryUnsure []string // 对不上唯一文件夹的记忆（完整路径），不移动
}

func (p *mvPlan) count() int { return len(p.sessions) + len(p.codex) }

// mvRefusal：不能改名、移动的文件夹：用户目录和它上面的；Claude Code、Codex、Antigravity、回响放数据的地方，
// 它们里面的和包着它们的都算；AppData。能动时返回空
func mvRefusal(from, to string) string {
	keep := []string{filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), filepath.Join(home, ".gemini"), filepath.Join(home, "AppData")}
	for _, pr := range localClaudeProjects() {
		keep = append(keep, filepath.Dir(pr.dir))
	}
	if cfg.Root != "" {
		keep = append(keep, cfg.Root)
	}
	for _, p := range []string{from, to} {
		if pathKey(p) == pathKey(filepath.VolumeName(p)+`\`) || within(home, p) {
			return "不能改名或移动用户目录、盘符根目录和它们上面的文件夹"
		}
		for _, k := range keep {
			if within(p, k) || within(k, p) {
				return "「" + plainPath(k) + "」是 Claude Code、Codex、Antigravity 或回响放数据的地方，它里面的和包着它的文件夹都不能在这里改名或移动"
			}
		}
	}
	if !samePath(from, to) && within(to, from) {
		return "不能把文件夹挪到它自己里面"
	}
	return ""
}

// sessionCwd：本机会话现在所在的文件夹。会话文件里记的工作目录挪过之后不改，所以按这个顺序找：
// 移动记录里记的、目录名对得上的 → 会话里记的、目录名对得上的（最后一个，挪过以后续聊过的）→ 移动记录里记的 → 会话里记的第一个
func sessionCwd(file string, cwds []string, src *Source) string {
	enc := filepath.Base(filepath.Dir(file))
	sid := strings.TrimSuffix(filepath.Base(file), ".jsonl")
	// 本机的移动记录（所有挪过的都有）在前，备份里的（导出进备份的才有）在后
	var moved []string
	if m := loadMoved(localMovedPath())[sid]; m != "" {
		moved = append(moved, plainPath(m))
	}
	if src != nil && cfg.Root != "" {
		if m := loadMoved(filepath.Join(cfg.Root, src.Computer, "claude", "移动记录.json"))[sid]; m != "" {
			moved = append(moved, plainPath(unmapCwd(m)))
		}
	}
	for _, m := range moved {
		if strings.EqualFold(projectDirName(m), enc) {
			return m
		}
	}
	for i := len(cwds) - 1; i >= 0; i-- {
		if strings.EqualFold(projectDirName(cwds[i]), enc) {
			return cwds[i]
		}
	}
	if len(moved) > 0 {
		return moved[0]
	}
	if len(cwds) > 0 {
		return cwds[0]
	}
	return ""
}

// sessionHead：会话文件里记的各个工作目录（按出现的先后，不重复）和标题（custom-title、summary；都没有时取我说的第一句话）
func sessionHead(path string) (cwds []string, title string) {
	first := ""
	seen := map[string]bool{}
	defer func() {
		if title == "" {
			title = first
		}
	}()
	eachLine(path, func(b []byte, _ int) error {
		if !strings.Contains(string(b), `"cwd"`) && !strings.Contains(string(b), `"custom-title"`) && !strings.Contains(string(b), `"summary"`) {
			return nil
		}
		d := decodeLine(b)
		if d == nil {
			return nil
		}
		if c := str(d, "cwd"); c != "" && !seen[c] {
			seen[c] = true
			cwds = append(cwds, c)
		}
		if first == "" && str(d, "type") == "user" {
			if c := str(obj(d, "message"), "content"); c != "" && !strings.HasPrefix(c, "<") {
				first = prefixRunes(strings.Join(strings.Fields(c), " "), 30)
			}
		}
		switch str(d, "type") {
		case "custom-title":
			if t := str(d, "customTitle"); t != "" {
				title = t
			}
		case "summary":
			if t := str(d, "summary"); t != "" && title == "" {
				title = t
			}
		}
		return nil
	})
	return
}

// recentlyWritten：2 分钟内还在写（会话正在进行）
func recentlyWritten(p string) bool {
	st, err := os.Stat(p)
	return err == nil && time.Since(st.ModTime()) < 2*time.Minute
}

// sessionOpen：正在 Claude 里开着的会话。<配置目录>\sessions\<进程号>.json 里记着会话 ID，进程还在运行、
// 启动时间和登记的一致（进程号被别的进程复用的不算）
func sessionOpen(sid, configDir string) bool {
	for _, e := range listDir(filepath.Join(configDir, "sessions")) {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(configDir, "sessions", e.Name()))
		if err != nil {
			continue
		}
		var o struct {
			PID       uint32  `json:"pid"`
			SessionID string  `json:"sessionId"`
			ProcStart string  `json:"procStart"`
			StartedAt float64 `json:"startedAt"`
		}
		if json.Unmarshal(b, &o) != nil || o.SessionID != sid || o.PID <= 4 {
			continue
		}
		created, ok := processCreated(o.PID)
		if !ok {
			continue
		}
		if o.ProcStart != "" {
			if want, err := strconv.ParseInt(o.ProcStart, 10, 64); err == nil && want != created {
				continue
			}
		} else if o.StartedAt > 0 {
			// FILETIME（1601 年起的 100 纳秒）换成 Unix 毫秒
			ms := float64(created-116444736000000000) / 1e4
			if ms > o.StartedAt+60000 {
				continue
			}
		}
		return true
	}
	return false
}

// processCreated：还在运行的进程的创建时间（FILETIME）；进程不在、已退出时 ok 为 false
func processCreated(pid uint32) (int64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil || code != 259 { // 259：STILL_ACTIVE
		return 0, false
	}
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) != nil {
		return 0, false
	}
	return int64(c.HighDateTime)<<32 | int64(c.LowDateTime), true
}

// mvTarget：新路径是已有的文件夹时挪进去（和 move 一样）；旧路径已不存在、或是指向新路径的软链时只挪会话。
// 只改大小写（新旧是同一个文件夹）时照常改名
func mvTarget(from, to string) (target string, moveFolder, link, gone bool) {
	if isLink(from) && samePath(realPath(from), realPath(to)) {
		return to, false, true, false
	}
	fromExists := isDir(from)
	if fromExists && isDir(to) {
		if a, err1 := os.Stat(from); err1 == nil {
			if b, err2 := os.Stat(to); err2 == nil && os.SameFile(a, b) {
				return to, true, false, false
			}
		}
		return filepath.Join(to, filepath.Base(from)), true, false, false
	}
	return to, fromExists, false, !fromExists && !exists(to)
}

// planMove：from、to 是资源管理器里的路径。新旧路径都按真实路径算（解析软链）：Claude Code 按进程的真实工作目录给会话目录起名
func planMove(given, toArg string, moveFolder bool) *mvPlan {
	from := realPath(given)
	raws := []string{given, from, shortPath(from)}
	// 新名字照写的（只改大小写时要的就是写的那样），上一级按真实路径算
	to := filepath.Join(realPath(filepath.Dir(toArg)), filepath.Base(toArg))
	if !moveFolder || isLink(given) {
		to = realPath(toArg)
	}
	p := &mvPlan{from: from, to: to, moveFolder: moveFolder}
	if moveFolder && isLink(given) {
		p.refuse = given + " 是指向 " + from + " 的软链，改它会把真实的文件夹挪走：要改名请直接写真实的路径"
	}
	if p.refuse == "" && moveFolder && exists(to) {
		a, _ := os.Stat(from)
		b, _ := os.Stat(to)
		if a == nil || b == nil || !os.SameFile(a, b) {
			p.refuse = "「" + to + "」已存在"
		}
	}
	if p.refuse == "" {
		p.refuse = mvRefusal(from, to)
	}
	if p.refuse == "" && moveFolder && !strings.EqualFold(filepath.VolumeName(from), filepath.VolumeName(to)) {
		p.refuse = "不能跨盘挪文件夹（" + filepath.VolumeName(from) + " → " + filepath.VolumeName(to) + "）：先在资源管理器里把文件夹挪过去，再运行 ech mv " + from + " " + to + " 只挪会话"
	}
	// 会话记的文件夹按真实路径比（可能是短文件名写的）；挪完的新路径是 to 加上它在旧路径下的那段
	destOf := func(cwd string) (string, bool) {
		c := truePath(cwd)
		if !within(c, from) {
			return "", false
		}
		return to + c[len(from):], true
	}
	// Claude Code：projects 下名字以旧路径的编码开头的文件夹，再读会话里记的文件夹核对（编码会丢信息，a\b-c 和 a\b\c 编出来一样）
	encs := map[string]bool{}
	for _, r := range raws {
		encs[strings.ToLower(projectDirName(r))] = true
	}
	for _, pr := range localClaudeProjects() {
		for _, d := range subDirs(pr.dir) {
			ld := strings.ToLower(d)
			hit := false
			for e := range encs {
				if ld == e || strings.HasPrefix(ld, e+"-") {
					hit = true
				}
			}
			if !hit {
				continue
			}
			for _, f := range listDir(filepath.Join(pr.dir, d)) {
				if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
					continue
				}
				file := filepath.Join(pr.dir, d, f.Name())
				cwds, title := sessionHead(file)
				cwd := sessionCwd(file, cwds, pr.src)
				// 新旧名字编出来一样（汉字都编成「-」，「进行中」改「改名后」）的也算：文件不用挪，但正在用时一样不能改名，移动记录也要写
				dest, ok := destOf(cwd)
				if !ok {
					continue
				}
				s := &mvSession{sid: strings.TrimSuffix(f.Name(), ".jsonl"), title: title, file: file, proj: pr, cwd: plainPath(cwd), dest: dest}
				if !moveFolder && !isDir(dest) {
					p.missing++
					continue
				}
				if recentlyWritten(file) {
					s.busy = "会话仍在进行"
				} else if sessionOpen(s.sid, filepath.Dir(pr.dir)) {
					s.busy = "会话正在 Claude 中打开"
				}
				if s.busy != "" && p.busy == "" {
					p.busy = s.name()
				}
				p.sessions = append(p.sessions, s)
			}
		}
	}
	sort.Slice(p.sessions, func(i, j int) bool { return p.sessions[i].file < p.sessions[j].file })
	// Codex：threads.cwd 在旧路径（和下面）的
	for _, c := range codexThreads() {
		dest, ok := destOf(c.cwd)
		if !ok {
			continue
		}
		if !moveFolder && !isDir(dest) {
			p.missing++
			continue
		}
		c.dest = dest
		if c.rollout != "" && recentlyWritten(plainPath(c.rollout)) {
			c.busy = "会话仍在进行"
			if p.busy == "" {
				p.busy = displayTitle(c.title, c.sid)
			}
		}
		p.codex = append(p.codex, c)
	}
	// 记忆：移动前看旧路径下的子文件夹，只挪会话时看新路径下的
	base := from
	if !moveFolder {
		base = to
	}
	for _, pr := range localClaudeProjects() {
		m, u := mvMemories(raws, from, to, base, pr.dir)
		p.memories = append(p.memories, m...)
		p.memoryUnsure = append(p.memoryUnsure, u...)
	}
	return p
}

// mvMemories：旧路径（及子文件夹）在 projects 下对应的记忆。编码会丢信息，所以每份都要在 base 下对回唯一一个真实的子文件夹，
// 旧路径旁边也没有编码撞上的兄弟文件夹，才移；对不上的放进 unsure
func mvMemories(raws []string, real, to, base, projects string) (moves []mvMemory, unsure []string) {
	encs := map[string]bool{}
	for _, r := range raws {
		encs[strings.ToLower(projectDirName(r))] = true
	}
	delete(encs, strings.ToLower(projectDirName(to)))
	// suffix 是编码里旧路径之后那段（「-子-孙」），找出 base 下哪些子路径编出来正好是它
	var rels func(dir, suffix string, depth int) []string
	rels = func(dir, suffix string, depth int) []string {
		if suffix == "" {
			return []string{""}
		}
		if depth <= 0 {
			return nil
		}
		var out []string
		for _, c := range subDirs(dir) {
			e := strings.ToLower(projectDirName(`\` + c))
			if !strings.HasPrefix(suffix, e) {
				continue
			}
			rest := suffix[len(e):]
			if rest != "" && !strings.HasPrefix(rest, "-") {
				continue
			}
			for _, r := range rels(filepath.Join(dir, c), rest, depth-1) {
				out = append(out, `\`+c+r)
			}
		}
		return out
	}
	// 旧路径旁边编码撞上的兄弟文件夹（旧路径叫 b，旁边有 b-c 时，「…-b-c」也可能是 b-c 的）
	siblingClash := func(name string) bool {
		for _, p := range raws {
			parent, me := filepath.Dir(p), filepath.Base(p)
			for _, c := range subDirs(parent) {
				full := filepath.Join(parent, c)
				if strings.EqualFold(c, me) || samePath(realPath(full), real) {
					continue
				}
				e := strings.ToLower(projectDirName(full))
				if name == e || strings.HasPrefix(name, e+"-") {
					return true
				}
			}
		}
		return false
	}
	names := subDirs(projects)
	sort.Strings(names)
	for _, n := range names {
		ln := strings.ToLower(n)
		e := ""
		for k := range encs {
			if (ln == k || strings.HasPrefix(ln, k+"-")) && len(k) > len(e) {
				e = k
			}
		}
		if e == "" {
			continue
		}
		src := filepath.Join(projects, n, "memory")
		if !isDir(src) {
			continue
		}
		var entries []string
		for _, x := range listDirAll(src) {
			entries = append(entries, x)
		}
		if len(entries) == 0 {
			continue
		}
		found := map[string]bool{}
		for _, r := range rels(base, ln[len(e):], 8) {
			found[strings.ToLower(r)] = true
		}
		clash := siblingClash(ln)
		if len(found) == 0 && clash {
			continue // 旧路径下对不上、旁边的文件夹对得上：是旁边那个文件夹的记忆，和这次无关
		}
		if len(found) != 1 || clash {
			unsure = append(unsure, src)
			continue
		}
		var rel string
		for _, r := range rels(base, ln[len(e):], 8) {
			rel = r
		}
		dest := filepath.Join(projects, projectDirName(to+rel), "memory")
		if samePath(dest, src) {
			continue
		}
		if !isDir(dest) {
			moves = append(moves, mvMemory{from: src, to: dest, whole: true, files: entries})
			continue
		}
		there := map[string]bool{}
		for _, x := range listDirAll(dest) {
			there[strings.ToLower(x)] = true
		}
		m := mvMemory{from: src, to: dest}
		for _, x := range entries {
			if there[strings.ToLower(x)] {
				m.conflicts = append(m.conflicts, x)
			} else {
				m.files = append(m.files, x)
			}
		}
		moves = append(moves, m)
	}
	return
}

// listDirAll：文件夹里的全部条目名（不跳过点开头的），排好序
func listDirAll(p string) []string {
	es, _ := os.ReadDir(p)
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// MARK: Codex

func codexDBPath() string { return filepath.Join(home, ".codex", "state_5.sqlite") }

func codexBackupDir() string { return filepath.Join(supportDir(), "Codex 数据库备份") }

// codexThreads：Codex 记录里的会话和它们的文件夹
func codexThreads() []*mvCodex {
	p := codexDBPath()
	if !exists(p) {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(p)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, cwd, COALESCE(rollout_path, ''), COALESCE(title, '') FROM threads")
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*mvCodex
	for rows.Next() {
		c := &mvCodex{}
		if rows.Scan(&c.sid, &c.cwd, &c.rollout, &c.title) == nil && c.cwd != "" {
			out = append(out, c)
		}
	}
	return out
}

// codexCwd：写回 Codex 的文件夹，原来带 \\?\ 前缀的照样带
func codexCwd(old, dest string) string {
	if strings.HasPrefix(old, `\\?\`) {
		return `\\?\` + dest
	}
	return dest
}

// moveCodex：改之前整份备份（VACUUM INTO，留最近 10 份），一个事务里改 threads.cwd
func moveCodex(list []*mvCodex) (done []*mvCodex, err error) {
	if len(list) == 0 {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(codexDBPath())+"?_pragma=busy_timeout(10000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	dir := codexBackupDir()
	os.MkdirAll(dir, 0o755)
	stamp := time.Now().Format("20060102-150405")
	out := filepath.Join(dir, "state_5-"+stamp+".sqlite")
	for n := 2; exists(out); n++ {
		out = filepath.Join(dir, fmt.Sprintf("state_5-%s-%d.sqlite", stamp, n))
	}
	if _, err := db.Exec("VACUUM INTO ?", out); err != nil {
		return nil, fmt.Errorf("备份 Codex 的会话记录失败，没有改：%w", err)
	}
	olds := listDirAll(dir)
	sort.Sort(sort.Reverse(sort.StringSlice(olds)))
	kept := 0
	for _, f := range olds {
		if strings.HasSuffix(f, ".sqlite") {
			if kept++; kept > 10 {
				os.Remove(filepath.Join(dir, f))
			}
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	for _, c := range list {
		res, err := tx.Exec("UPDATE threads SET cwd = ? WHERE id = ?", codexCwd(c.cwd, c.dest), c.sid)
		if err != nil {
			tx.Rollback()
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			done = append(done, c)
		}
	}
	return done, tx.Commit()
}

// MARK: 执行

// localMovedPath：本机的移动记录（会话 ID → 挪到的文件夹，Windows 路径）。没导出进备份的会话（~/.claude）也记，再挪一次时按它认
func localMovedPath() string { return filepath.Join(supportDir(), "移动记录.json") }

// addMoved：移动记录（<备份>\<电脑>\claude\移动记录.json，会话 ID → 挪到的文件夹，写成备份里的写法）。回响和 ech 按它显示新文件夹
func addMoved(path string, moves map[string]string) error {
	if len(moves) == 0 {
		return nil
	}
	all := loadMoved(path)
	for k, v := range moves {
		all[k] = v
	}
	b, _ := json.MarshalIndent(all, "", "  ")
	return writeInPlace(path, append(b, '\n'))
}

// moveBackup：备份里的这个会话（和子代理记录）挪到新文件夹的编码下，备份记录改键，下次备份不会再拷一遍
func moveBackup(s *mvSession, newEnc string) {
	src := s.proj.src
	if src == nil || cfg.Root == "" {
		return
	}
	state := loadState(src.stateFile())
	oldEnc := filepath.Base(filepath.Dir(s.file))
	oldRel, newRel := oldEnc+"/"+s.sid+".jsonl", newEnc+"/"+s.sid+".jsonl"
	oldPre, newPre := oldEnc+"/"+s.sid+"/", newEnc+"/"+s.sid+"/"
	out := src.outProjects()
	newSlug := slugOf(mapCwd(s.dest))
	type pair struct{ from, to string }
	var outs []pair
	files := map[string]stateEntry{}
	for k, v := range state {
		nk := k
		switch {
		case k == oldRel:
			nk = newRel
		case strings.HasPrefix(k, oldPre):
			nk = newPre + strings.TrimPrefix(k, oldPre)
		default:
			files[k] = v
			continue
		}
		// 会话和它的子代理记录在备份里都放到新文件夹下（新位置已有的不盖）
		if v.OutPath != "" && within(v.OutPath, out) {
			to := filepath.Join(out, newSlug, filepath.FromSlash(strings.TrimPrefix(k, oldEnc+"/")))
			if !samePath(v.OutPath, to) {
				outs = append(outs, pair{v.OutPath, to})
				v.OutPath = to
			}
		}
		files[nk] = v
	}
	for _, x := range outs {
		if exists(x.from) && !exists(x.to) {
			os.MkdirAll(filepath.Dir(x.to), 0o755)
			os.Rename(x.from, x.to)
		}
		// 挪空了的文件夹删掉，往上到备份的 projects 为止（不空时删不掉）
		for d := filepath.Dir(x.from); within(d, out) && !samePath(d, out); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	saveState(src.stateFile(), files)
}

// removeEmptyProject：挪空了的项目文件夹删掉。Claude Code 开会话时会建一个空的 memory\，只剩它（且是空的）时一起删；
// 还有别的会话、记忆文件时都不动
func removeEmptyProject(dir string) {
	if left := listDirAll(dir); len(left) == 1 && left[0] == "memory" {
		os.Remove(filepath.Join(dir, "memory"))
	}
	os.Remove(dir)
}

// moveSession：会话文件和同名目录挪到新文件夹的编码下；挪到一半出错就挪回去
func moveSession(s *mvSession) error {
	if s.busy != "" {
		return errors.New("「" + s.name() + "」" + s.busy + "，请结束后再移动")
	}
	newEnc := projectDirName(s.dest)
	if len(newEnc) > 200 {
		return errors.New("「" + s.name() + "」：文件夹路径过长，Claude Code 无法识别")
	}
	dir := filepath.Join(s.proj.dir, newEnc)
	// 新旧编码一样：会话文件不用挪，备份按新文件夹放
	if strings.EqualFold(filepath.Base(filepath.Dir(s.file)), newEnc) {
		moveBackup(s, filepath.Base(filepath.Dir(s.file)))
		return nil
	}
	newFile := filepath.Join(dir, s.sid+".jsonl")
	oldSub, newSub := strings.TrimSuffix(s.file, ".jsonl"), strings.TrimSuffix(newFile, ".jsonl")
	if exists(newFile) || exists(newSub) {
		return errors.New("「" + s.name() + "」在新位置已有")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Rename(s.file, newFile); err != nil {
		return fmt.Errorf("「%s」挪不动：%w", s.name(), err)
	}
	if isDir(oldSub) {
		if err := os.Rename(oldSub, newSub); err != nil {
			os.Rename(newFile, s.file)
			return fmt.Errorf("「%s」挪不动：%w", s.name(), err)
		}
	}
	removeEmptyProject(filepath.Dir(s.file))
	moveBackup(s, newEnc)
	return nil
}

type memResult struct {
	moved     int
	conflicts []string
	err       error
}

// moveMemories：新位置没有 memory\ 的整个挪过去；已有的只挪对方没有的文件，同名的留在原处。旧的 memory\ 挪空了就删掉
func moveMemories(list []mvMemory) memResult {
	var r memResult
	for _, m := range list {
		if m.whole && !exists(m.to) {
			os.MkdirAll(filepath.Dir(m.to), 0o755)
			if err := os.Rename(m.from, m.to); err != nil {
				if r.err == nil {
					r.err = err
				}
				continue
			}
			r.moved++
			continue
		}
		// 计划之后新位置才有了 memory\：按现在的情况重新分
		os.MkdirAll(m.to, 0o755)
		there := map[string]bool{}
		for _, x := range listDirAll(m.to) {
			there[strings.ToLower(x)] = true
		}
		moved := false
		for _, f := range append(append([]string{}, m.files...), m.conflicts...) {
			src := filepath.Join(m.from, f)
			if there[strings.ToLower(f)] {
				r.conflicts = append(r.conflicts, src)
				continue
			}
			if err := os.Rename(src, filepath.Join(m.to, f)); err != nil {
				if r.err == nil {
					r.err = err
				}
				continue
			}
			moved = true
		}
		if moved {
			r.moved++
		}
		os.Remove(m.from) // 只删空文件夹
	}
	return r
}

type mvResult struct {
	done   int
	errs   []string
	memory memResult
}

func runMove(p *mvPlan) (mvResult, error) {
	var r mvResult
	if p.refuse != "" {
		return r, failf(p.refuse)
	}
	if p.moveFolder {
		if p.busy != "" {
			return r, failf("「" + p.busy + "」正在使用，请结束后重试（文件夹和会话都没动）")
		}
		if exists(p.to) {
			a, _ := os.Stat(p.from)
			b, _ := os.Stat(p.to)
			if a == nil || b == nil || !os.SameFile(a, b) {
				return r, failf("「" + p.to + "」已存在")
			}
		}
		os.MkdirAll(filepath.Dir(p.to), 0o755)
		if err := os.Rename(p.from, p.to); err != nil {
			return r, failf("文件夹改不了名：" + err.Error() + "\n多半是资源管理器、编辑器、终端或同步盘正开着它（或它里面的文件），关掉后再试。文件夹和会话都没动")
		}
	}
	moved := map[string]map[string]string{} // 移动记录.json 的路径 → 会话 ID → 新文件夹
	local := map[string]string{}
	for _, s := range p.sessions {
		if err := moveSession(s); err != nil {
			r.errs = append(r.errs, err.Error())
			continue
		}
		r.done++
		local[s.sid] = s.dest
		if s.proj.src != nil && cfg.Root != "" {
			mp := filepath.Join(cfg.Root, s.proj.src.Computer, "claude", "移动记录.json")
			if moved[mp] == nil {
				moved[mp] = map[string]string{}
			}
			moved[mp][s.sid] = mapCwd(s.dest)
		}
	}
	var codexOK []*mvCodex
	for _, c := range p.codex {
		if c.busy != "" {
			r.errs = append(r.errs, "「"+displayTitle(c.title, c.sid)+"」"+c.busy+"，请结束后再移动")
		} else {
			codexOK = append(codexOK, c)
		}
	}
	done, err := moveCodex(codexOK)
	if err != nil {
		r.errs = append(r.errs, "Codex："+err.Error())
	}
	r.done += len(done)
	for _, s := range cfg.Sources {
		if s.Kind != "codex" || cfg.Root == "" {
			continue
		}
		mp := filepath.Join(cfg.Root, s.Computer, "codex", "移动记录.json")
		for _, c := range done {
			if moved[mp] == nil {
				moved[mp] = map[string]string{}
			}
			moved[mp][c.sid] = mapCwd(c.dest)
		}
	}
	if err := addMoved(localMovedPath(), local); err != nil {
		r.errs = append(r.errs, "本机的移动记录没写成（再挪一次这些会话时可能认不出）："+err.Error())
	}
	for mp, m := range moved {
		if err := addMoved(mp, m); err != nil {
			r.errs = append(r.errs, "移动记录没写成（回响里暂时还显示旧文件夹）："+err.Error())
		}
	}
	// 有会话正在用时记忆不动（它随时可能写记忆）
	if p.busy == "" {
		r.memory = moveMemories(p.memories)
	}
	return r, nil
}

// MARK: 命令

func (p *mvPlan) describe() string {
	var out []string
	if n := p.count(); n > 0 {
		out = append(out, fmt.Sprintf("%d 个会话将移到新位置", n))
	}
	if p.missing > 0 {
		out = append(out, fmt.Sprintf("%d 个会话在新位置没有对应的子文件夹，不移动", p.missing))
	}
	if len(p.memories) > 0 {
		if p.busy != "" {
			out = append(out, fmt.Sprintf("有会话正在使用，%d 份 Claude 记忆暂不移动", len(p.memories)))
		} else {
			clash := 0
			for _, m := range p.memories {
				if len(m.conflicts) > 0 {
					clash++
				}
			}
			s := fmt.Sprintf("%d 份 Claude 记忆将移到新位置", len(p.memories))
			if clash > 0 {
				s += fmt.Sprintf("，其中 %d 份在新位置有同名文件，同名的不覆盖", clash)
			}
			out = append(out, s)
		}
	}
	if len(p.memoryUnsure) > 0 {
		out = append(out, fmt.Sprintf("%d 份 Claude 记忆对应不上唯一的文件夹，不移动", len(p.memoryUnsure)))
	}
	if len(out) == 0 {
		return "此文件夹中没有会话"
	}
	return strings.Join(out, "；")
}

func cmdMv(a Args) (string, error) {
	if len(a.pos) != 2 {
		return "", failf("用法：ech mv <旧路径> <新路径> [--dry-run]")
	}
	from := absArg(a.pos[0])
	to, moveFolder, link, gone := mvTarget(from, absArg(a.pos[1]))
	if gone {
		return "", failf(from + " 和 " + to + " 都不存在")
	}
	p := planMove(from, to, moveFolder)
	if p.refuse != "" {
		return "", failf(p.refuse)
	}
	what := "把 " + p.from + " 改成 " + p.to
	if !moveFolder {
		if link {
			what = from + " 是指向 " + p.to + " 的软链，只把会话移到 " + p.to
		} else {
			what = from + " 已不存在，只把会话移到 " + p.to
		}
	}
	dry := a.flags["dry-run"]
	if dry && a.flags["json"] {
		var mems []map[string]any
		for _, m := range p.memories {
			mems = append(mems, map[string]any{"from": m.from, "to": m.to, "whole": m.whole, "conflicts": nonNil(m.conflicts)})
		}
		var ss []map[string]any
		for _, s := range p.sessions {
			ss = append(ss, map[string]any{"session": s.sid, "title": s.name(), "app": "claude", "from": s.cwd, "to": s.dest, "busy": s.busy})
		}
		for _, c := range p.codex {
			ss = append(ss, map[string]any{"session": c.sid, "title": displayTitle(c.title, c.sid), "app": "codex", "from": plainPath(c.cwd), "to": c.dest, "busy": c.busy})
		}
		return toJSON(map[string]any{"from": p.from, "to": p.to, "moveFolder": moveFolder, "sessions": p.count(), "list": nonNilMaps(ss),
			"missing": p.missing, "busy": p.busy, "memories": nonNilMaps(mems), "memoryUnsure": nonNil(p.memoryUnsure)}), nil
	}
	if dry {
		out := "预览：" + what + "；" + p.describe() + "。"
		for _, s := range p.sessions {
			out += "\n  " + s.name() + " · " + shortID(s.sid)
			if s.busy != "" {
				out += "（" + s.busy + "）"
			}
		}
		for _, c := range p.codex {
			out += "\n  " + displayTitle(c.title, c.sid) + " · Codex · " + shortID(c.sid)
		}
		if p.busy != "" {
			if moveFolder {
				out += "\n「" + p.busy + "」正在使用，现在执行会整个不动。"
			} else {
				out += "\n「" + p.busy + "」正在使用，现在执行会跳过它，记忆也不移动。"
			}
		}
		for _, m := range p.memories {
			if len(m.conflicts) > 0 {
				out += "\n记忆 " + m.to + " 已有同名文件，这些不覆盖：" + strings.Join(m.conflicts, "、")
			}
		}
		if len(p.memoryUnsure) > 0 {
			out += "\n对应不上唯一文件夹、不移动的记忆：" + strings.Join(p.memoryUnsure, "、")
		}
		return out + "\n去掉 --dry-run 执行。", nil
	}
	r, err := runMove(p)
	if err != nil {
		return "", err
	}
	if cfg.Root != "" && exists(cfg.Root) {
		updateIndex(cfg.Root)
	}
	out := "已把会话移到 " + p.to
	if moveFolder {
		out = "已把 " + p.from + " 改成 " + p.to
	}
	out += fmt.Sprintf("；移动了 %d 个会话。", r.done)
	if len(r.errs) > 0 {
		out += "\n没有移动的：\n  " + strings.Join(r.errs, "\n  ")
	}
	if r.memory.moved > 0 {
		out += fmt.Sprintf("\n移动了 %d 份 Claude 记忆。", r.memory.moved)
	}
	if len(r.memory.conflicts) > 0 {
		out += "\n这些记忆文件在新位置有同名的，没有移动，请自己处理：\n  " + strings.Join(r.memory.conflicts, "\n  ")
	}
	if r.memory.err != nil {
		out += "\n记忆没有全部移动：" + r.memory.err.Error()
	}
	if p.busy != "" && len(p.memories) > 0 {
		out += "\n有会话正在使用，记忆没有移动，结束后再运行一次。"
	}
	if p.missing > 0 {
		out += fmt.Sprintf("\n%d 个会话在新位置没有对应的子文件夹，没有移动。", p.missing)
	}
	return out, nil
}

func nonNilMaps(x []map[string]any) []map[string]any {
	if x == nil {
		return []map[string]any{}
	}
	return x
}
