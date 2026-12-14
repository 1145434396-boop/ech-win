package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// 本机索引：%LOCALAPPDATA%\回响\索引.sqlite。每个会话的行（全文索引）、分段、提交、按天的消息和 Token

const schemaVersion = "win-3"

func indexPath() string { return filepath.Join(supportDir(), "索引.sqlite") }

func openDB() (*sql.DB, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(indexPath())+"?_pragma=busy_timeout(60000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT)"); err != nil {
		return nil, err
	}
	var ver string
	db.QueryRow("SELECT v FROM meta WHERE k='schema'").Scan(&ver)
	if ver != schemaVersion {
		if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
			return nil, err
		}
		ver = ""
		db.QueryRow("SELECT v FROM meta WHERE k='schema'").Scan(&ver)
		if ver != schemaVersion {
			_, err := db.Exec(`
			DROP TABLE IF EXISTS files; DROP TABLE IF EXISTS segs; DROP TABLE IF EXISTS lines; DROP TABLE IF EXISTS fts; DROP TABLE IF EXISTS commits; DROP TABLE IF EXISTS days;
			DROP TRIGGER IF EXISTS lines_ai; DROP TRIGGER IF EXISTS lines_ad;
			CREATE TABLE files(id INTEGER PRIMARY KEY, path TEXT UNIQUE, size INTEGER, mtime REAL, sid TEXT, app TEXT, computer TEXT,
			                   title TEXT, cwd TEXT, start TEXT, end TEXT, hidden INTEGER, rawcwd TEXT);
			CREATE INDEX files_sid ON files(sid);
			CREATE TABLE segs(fid INTEGER, n INTEGER, l0 INTEGER, l1 INTEGER, t0 TEXT, t1 TEXT, head TEXT, kind TEXT);
			CREATE INDEX segs_fid ON segs(fid, n);
			CREATE TABLE commits(fid INTEGER, line INTEGER, ts TEXT, hash TEXT, subject TEXT, dir TEXT);
			CREATE INDEX commits_fid ON commits(fid, line);
			CREATE TABLE days(fid INTEGER, day TEXT, m INTEGER, tok REAL);
			CREATE INDEX days_day ON days(day);
			CREATE TABLE lines(id INTEGER PRIMARY KEY, fid INTEGER, line INTEGER, role TEXT, ts TEXT, text TEXT);
			CREATE INDEX lines_fid ON lines(fid, line);
			CREATE INDEX lines_role ON lines(role, ts);
			CREATE VIRTUAL TABLE fts USING fts5(text, content='lines', content_rowid='id', tokenize='trigram');
			CREATE TRIGGER lines_ai AFTER INSERT ON lines WHEN new.role <> '工具' BEGIN INSERT INTO fts(rowid, text) VALUES (new.id, new.text); END;
			CREATE TRIGGER lines_ad AFTER DELETE ON lines WHEN old.role <> '工具' BEGIN INSERT INTO fts(fts, rowid, text) VALUES('delete', old.id, old.text); END;
			INSERT OR REPLACE INTO meta VALUES('schema', '` + schemaVersion + `');`)
			if err != nil {
				db.Exec("ROLLBACK")
				return nil, err
			}
		}
		if _, err := db.Exec("COMMIT"); err != nil {
			db.Exec("ROLLBACK")
			return nil, err
		}
	}
	return db, nil
}

// openIndex：查询命令用，还没建过时提示先 ech backup
func openIndex() (*sql.DB, error) {
	if !exists(indexPath()) {
		return nil, failf("还没有索引：先运行 ech backup（或 ech index）")
	}
	return openDB()
}

func indexUpdated(db *sql.DB) (time.Time, bool) {
	var v string
	if db.QueryRow("SELECT v FROM meta WHERE k='updated'").Scan(&v) != nil {
		return time.Time{}, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

func indexHead(db *sql.DB) string {
	if t, ok := indexUpdated(db); ok {
		return "索引更新于 " + cnTime(t)
	}
	return "索引还没建好"
}

// MARK: 扫备份

type SessionFile struct {
	Path, Computer, App string
	Size                int64
	Mtime               float64
	Moved               string // 移动记录里的新文件夹
	CodexTitle          string // 外部索引里的标题（Codex / Antigravity）
	ExtCwd              string // 外部索引里的工作目录（Antigravity）
}

func listDir(p string) []os.DirEntry {
	es, _ := os.ReadDir(p)
	var out []os.DirEntry
	for _, e := range es {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e)
		}
	}
	return out
}

var conflictCopy = regexp.MustCompile(` \d+\.jsonl$`)

func loadMoved(p string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

func codexTitles(dir string) map[string]string {
	out := map[string]string{}
	eachLine(filepath.Join(dir, "session_index.jsonl"), func(b []byte, _ int) error {
		d := decodeLine(b)
		if id, n := str(d, "id"), str(d, "thread_name"); id != "" && n != "" {
			out[id] = n
		}
		return nil
	})
	return out
}

// scanBackup：备份目录下各台电脑的会话文件。Claude：<电脑>/claude/projects/<文件夹>/<会话>.jsonl（同名的只留最后写过的）；Codex：<电脑>/codex/sessions/**
func scanBackup(root string) []SessionFile {
	var out []SessionFile
	for _, c := range listDir(root) {
		if !c.IsDir() {
			continue
		}
		cdir := filepath.Join(root, c.Name())
		newest := map[string]SessionFile{}
		proj := filepath.Join(cdir, "claude", "projects")
		moved := loadMoved(filepath.Join(cdir, "claude", "移动记录.json"))
		for _, p := range listDir(proj) {
			if !p.IsDir() {
				continue
			}
			for _, f := range listDir(filepath.Join(proj, p.Name())) {
				name := f.Name()
				// 子代理记录、iCloud 同步冲突留下的副本（「<会话> 2.jsonl」）不算会话
				if f.IsDir() || !strings.HasSuffix(name, ".jsonl") || strings.HasPrefix(name, "agent-") || conflictCopy.MatchString(name) {
					continue
				}
				info, err := f.Info()
				if err != nil {
					continue
				}
				sf := SessionFile{Path: filepath.Join(proj, p.Name(), name), Computer: c.Name(), App: "claude", Size: info.Size(),
					Mtime: float64(info.ModTime().UnixNano()) / 1e9, Moved: moved[strings.TrimSuffix(name, ".jsonl")]}
				if o, ok := newest[name]; ok && o.Mtime >= sf.Mtime {
					continue
				}
				newest[name] = sf
			}
		}
		keys := make([]string, 0, len(newest))
		for k := range newest {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			out = append(out, newest[k])
		}
		codexDir := filepath.Join(cdir, "codex")
		if exists(filepath.Join(codexDir, "sessions")) {
			titles := codexTitles(codexDir)
			cmoved := loadMoved(filepath.Join(codexDir, "移动记录.json"))
			filepath.WalkDir(filepath.Join(codexDir, "sessions"), func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
					return nil
				}
				info, err := d.Info()
				if err != nil {
					return nil
				}
				sid := sessionIDOf(p)
				out = append(out, SessionFile{Path: p, Computer: c.Name(), App: "codex", Size: info.Size(), Mtime: float64(info.ModTime().UnixNano()) / 1e9,
					Moved: cmoved[sid], CodexTitle: titles[sid]})
				return nil
			})
		}
		agDir := filepath.Join(cdir, "antigravity")
		if exists(filepath.Join(agDir, "sessions")) {
			agMeta := loadAGSessionIndex(agDir)
			amoved := loadMoved(filepath.Join(agDir, "移动记录.json"))
			for _, f := range listDir(filepath.Join(agDir, "sessions")) {
				name := f.Name()
				if f.IsDir() || !strings.HasSuffix(name, ".jsonl") || conflictCopy.MatchString(name) {
					continue
				}
				info, err := f.Info()
				if err != nil {
					continue
				}
				sid := strings.TrimSuffix(name, ".jsonl")
				meta := agMeta[sid]
				if meta.Sub {
					continue
				}
				out = append(out, SessionFile{
					Path:       filepath.Join(agDir, "sessions", name),
					Computer:   c.Name(),
					App:        "antigravity",
					Size:       info.Size(),
					Mtime:      float64(info.ModTime().UnixNano()) / 1e9,
					Moved:      amoved[sid],
					CodexTitle: meta.Title,
					ExtCwd:     meta.CWD,
				})
			}
		}
	}
	return out
}

// sessionIDOf：备份文件路径 → 会话 ID（Codex 的文件名是 rollout-时间-会话ID）
func sessionIDOf(p string) string {
	name := strings.TrimSuffix(filepath.Base(p), ".jsonl")
	if strings.HasPrefix(name, "rollout-") && len(name) >= 36 {
		return name[len(name)-36:]
	}
	return name
}

// shortID：Claude Code 的取前 8 位；Codex 的是按时间排的 UUIDv7，取前 13 位
func shortID(sid string) string {
	r := []rune(sid)
	if len(r) >= 36 && r[14] == '7' {
		return string(r[:13])
	}
	if len(r) > 8 {
		return string(r[:8])
	}
	return sid
}

func displayTitle(title, id string) string {
	if title == "" || title == id {
		return "未命名会话"
	}
	return title
}

// MARK: 更新

type built struct {
	f       SessionFile
	sid     string
	title   string
	cwd     string
	rawcwd  string
	meta    Meta
	rows    []Row
	segs    []Seg
	commits []CommitRow
	days    map[string]*DayStat
}

type updateResult struct {
	total, changed, removed int
	seconds                 float64
}

// updateIndex：大小、修改时间变了的备份文件重新整理，备份里没有了的删掉
func updateIndex(root string) (updateResult, error) {
	t0 := time.Now()
	var r updateResult
	if root == "" || !exists(root) {
		return r, failf("找不到回响备份文件夹：在 " + configPath() + " 里写上 root，或设置环境变量 ECH_ROOT")
	}
	db, err := openDB()
	if err != nil {
		return r, err
	}
	defer db.Close()
	type old struct {
		id         int64
		size       int64
		mtime      float64
		title, cwd string
	}
	olds := map[string]old{}
	rs, err := db.Query("SELECT id, path, size, mtime, title, cwd FROM files")
	if err != nil {
		return r, err
	}
	for rs.Next() {
		var o old
		var p string
		rs.Scan(&o.id, &p, &o.size, &o.mtime, &o.title, &o.cwd)
		olds[p] = o
	}
	rs.Close()
	files := scanBackup(root)
	r.total = len(files)
	keep := map[string]bool{}
	var todo []SessionFile
	type retitle struct{ path, title, cwd string }
	var renamed []retitle
	for _, f := range files {
		keep[f.Path] = true
		if o, ok := olds[f.Path]; ok && o.size == f.Size && o.mtime == f.Mtime {
			// 文件没变：只看移动记录、外部索引标题/工作目录有没有变
			nt, nc := o.title, o.cwd
			if f.Moved != "" {
				nc = f.Moved
			} else if f.ExtCwd != "" && o.cwd != f.ExtCwd {
				nc = f.ExtCwd
			}
			if f.CodexTitle != "" && o.title != f.CodexTitle {
				nt = f.CodexTitle
			}
			if nt != o.title || nc != o.cwd {
				renamed = append(renamed, retitle{f.Path, nt, nc})
			}
			continue
		}
		todo = append(todo, f)
	}
	// 并发整理
	results := make([]*built, len(todo))
	var wg sync.WaitGroup
	ch := make(chan int)
	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				results[i] = build(todo[i])
			}
		}()
	}
	for i := range todo {
		ch <- i
	}
	close(ch)
	wg.Wait()

	tx, err := db.Begin()
	if err != nil {
		return r, err
	}
	drop := func(id int64) {
		for _, t := range []string{"lines", "segs", "commits", "days"} {
			tx.Exec("DELETE FROM "+t+" WHERE fid=?", id)
		}
		tx.Exec("DELETE FROM files WHERE id=?", id)
	}
	for p, o := range olds {
		if !keep[p] {
			drop(o.id)
			r.removed++
		}
	}
	for _, x := range renamed {
		tx.Exec("UPDATE files SET title=?, cwd=? WHERE path=?", x.title, x.cwd, x.path)
	}
	insFile, _ := tx.Prepare("INSERT INTO files(path, size, mtime, sid, app, computer, title, cwd, start, end, hidden, rawcwd) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)")
	insLine, _ := tx.Prepare("INSERT INTO lines(fid, line, role, ts, text) VALUES(?,?,?,?,?)")
	insSeg, _ := tx.Prepare("INSERT INTO segs(fid, n, l0, l1, t0, t1, head, kind) VALUES(?,?,?,?,?,?,?,?)")
	insCommit, _ := tx.Prepare("INSERT INTO commits(fid, line, ts, hash, subject, dir) VALUES(?,?,?,?,?,?)")
	insDay, _ := tx.Prepare("INSERT INTO days(fid, day, m, tok) VALUES(?,?,?,?)")
	for _, b := range results {
		if b == nil {
			continue
		}
		if o, ok := olds[b.f.Path]; ok {
			drop(o.id)
		}
		hidden := 0
		if b.meta.Start == "" || b.meta.Empty {
			hidden = 1
		}
		res, err := insFile.Exec(b.f.Path, b.f.Size, b.f.Mtime, b.sid, b.f.App, b.f.Computer, b.title, b.cwd, b.meta.Start, b.meta.End, hidden, b.rawcwd)
		if err != nil {
			tx.Rollback()
			return r, err
		}
		fid, _ := res.LastInsertId()
		if hidden == 0 {
			for _, x := range b.rows {
				insLine.Exec(fid, x.Line, x.Role, x.TS, x.Text)
			}
			for _, s := range b.segs {
				insSeg.Exec(fid, s.N, s.L0, s.L1, s.T0, s.T1, s.Head, s.Kind)
			}
			for _, c := range b.commits {
				insCommit.Exec(fid, c.Line, c.TS, c.Hash, c.Subject, c.Dir)
			}
			for d, s := range b.days {
				insDay.Exec(fid, d, s.M, s.Tok)
			}
		}
		r.changed++
	}
	tx.Exec("INSERT OR REPLACE INTO meta VALUES('updated', ?)", fmt.Sprintf("%d", time.Now().Unix()))
	if err := tx.Commit(); err != nil {
		return r, err
	}
	if r.changed >= 100 {
		db.Exec("INSERT INTO fts(fts) VALUES('optimize')")
	}
	r.seconds = time.Since(t0).Seconds()
	return r, nil
}

func build(f SessionFile) *built {
	t, err := conversation(f.Path)
	if err != nil {
		return nil
	}
	b := &built{f: f, meta: t.Meta, days: t.Days, rawcwd: t.Meta.CWD}
	b.sid = t.Meta.ID
	if f.App == "claude" || b.sid == "" {
		b.sid = sessionIDOf(f.Path)
	}
	b.title = t.Meta.Title
	if f.CodexTitle != "" {
		b.title = f.CodexTitle
	}
	b.title = displayTitle(b.title, b.sid)
	b.cwd = t.Meta.CWD
	if b.cwd == "" && f.ExtCwd != "" {
		b.cwd = f.ExtCwd
	}
	if b.cwd == "" && f.App != "antigravity" {
		b.cwd = filepath.Base(filepath.Dir(f.Path))
	}
	if f.Moved != "" {
		b.cwd = f.Moved
	}
	b.rows = rowsOf(t.Turns)
	b.segs = segments(t.Turns)
	b.commits = commitsOf(t.Turns, t.Meta.CWD)
	return b
}

// MARK: 按关键词找

type Hit struct {
	Fid                             int64
	Line                            int
	Role, TS, Text                  string
	Title, Computer, App, SID, Path string
}

func terms(q string) []string {
	return strings.FieldsFunc(q, func(r rune) bool { return r == ' ' || r == '　' })
}

func anchorOf(q string) string {
	t := terms(q)
	for _, x := range t {
		if runeLen(x) >= 3 {
			return x
		}
	}
	if len(t) > 0 {
		return t[0]
	}
	return q
}

// snippet：关键词附近的一截，前面留 before 个字、后面留 after 个字，换行换成空格
func snippet(text, q string, before, after int) string {
	flat := []rune(strings.ReplaceAll(text, "\n", " "))
	i := -1
	if q != "" {
		i = indexFold(flat, []rune(q))
	}
	if i < 0 {
		if len(flat) > before+after {
			return string(flat[:before+after])
		}
		return string(flat)
	}
	s := max(0, i-before)
	e := min(len(flat), i+runeLen(q)+after)
	out := string(flat[s:e])
	if s > 0 {
		out = "…" + out
	}
	if e < len(flat) {
		out += "…"
	}
	return out
}

func search(db *sql.DB, q string, limit int, app string, files map[int64]bool, from, until string, roles []string) ([]Hit, error) {
	ts := terms(q)
	var long, short []string
	for _, t := range ts {
		if runeLen(t) >= 3 {
			long = append(long, t)
		} else {
			short = append(short, t)
		}
	}
	if len(ts) == 0 || (files != nil && len(files) == 0) {
		return nil, nil
	}
	cond := " AND f.hidden = 0"
	var condArgs []any
	for _, t := range short {
		cond += " AND l.text LIKE ?"
		condArgs = append(condArgs, "%"+t+"%")
	}
	if app != "" {
		cond += " AND f.app = ?"
		condArgs = append(condArgs, app)
	}
	if files != nil {
		var ids []string
		for id := range files {
			ids = append(ids, strconv.FormatInt(id, 10))
		}
		cond += " AND l.fid IN (" + strings.Join(ids, ",") + ")"
	}
	if from != "" {
		cond += " AND l.ts >= ?"
		condArgs = append(condArgs, from)
	}
	if until != "" {
		cond += " AND l.ts < ?"
		condArgs = append(condArgs, until)
	}
	if len(roles) > 0 {
		cond += " AND l.role IN (" + strings.TrimSuffix(strings.Repeat("?,", len(roles)), ",") + ")"
		for _, r := range roles {
			condArgs = append(condArgs, r)
		}
	}
	cols := "SELECT l.fid, l.line, l.role, l.ts, l.text, f.title, f.computer, f.app, f.sid, f.path FROM "
	var parts []string
	var args []any
	if len(long) == 0 {
		parts = append(parts, cols+"lines l JOIN files f ON f.id = l.fid WHERE 1"+cond)
		args = append(args, condArgs...)
	} else {
		tools, talk := roles == nil, roles == nil
		for _, r := range roles {
			if r == "工具" {
				tools = true
			} else {
				talk = true
			}
		}
		if talk {
			parts = append(parts, cols+"fts JOIN lines l ON l.id = fts.rowid JOIN files f ON f.id = l.fid WHERE fts MATCH ?"+cond)
			var qs []string
			for _, t := range long {
				qs = append(qs, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
			}
			args = append(args, strings.Join(qs, " "))
			args = append(args, condArgs...)
		}
		if tools {
			p := cols + "lines l JOIN files f ON f.id = l.fid WHERE l.role = '工具'"
			for _, t := range long {
				p += " AND l.text LIKE ?"
				args = append(args, "%"+t+"%")
			}
			parts = append(parts, p+cond)
			args = append(args, condArgs...)
		}
	}
	sqlText := "SELECT * FROM (" + strings.Join(parts, " UNION ALL ") + ") ORDER BY ts DESC LIMIT ?"
	args = append(args, limit)
	rows, err := db.Query(sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		rows.Scan(&h.Fid, &h.Line, &h.Role, &h.TS, &h.Text, &h.Title, &h.Computer, &h.App, &h.SID, &h.Path)
		hits = append(hits, h)
	}
	return hits, nil
}

func itoa(n int) string { return strconv.Itoa(n) }
