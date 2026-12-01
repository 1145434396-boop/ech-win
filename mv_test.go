package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 测试都在临时文件夹里：临时的用户目录、Claude 配置目录、回响备份，不碰本机真实数据

type mvEnv struct {
	base, proj, work string
	src              Source
}

func newMvEnv(t *testing.T) *mvEnv {
	t.Helper()
	base := longPath(t.TempDir()) // 临时目录是 ADMINI~1 这种短文件名写的，换成长的；短文件名的情况另有测试
	home = filepath.Join(base, "home")
	proj := filepath.Join(home, ".claude-pure", "config", "projects")
	os.MkdirAll(proj, 0o755)
	src := Source{Kind: "claude", Dir: proj, Computer: "PC-Claude", Tag: "test"}
	cfg = Config{Root: filepath.Join(base, "backup"), Sources: []Source{src}, DefaultCwd: home}
	os.MkdirAll(cfg.Root, 0o755)
	work := filepath.Join(base, "work")
	os.MkdirAll(work, 0o755)
	return &mvEnv{base, proj, work, src}
}

// session：在 cwd 下开过的一个 Claude Code 会话（old 为真时改成一小时前写的，不算正在进行）
func (e *mvEnv) session(t *testing.T, cwd, sid string, old bool) string {
	t.Helper()
	dir := filepath.Join(e.proj, projectDirName(cwd))
	os.MkdirAll(dir, 0o755)
	l1, _ := json.Marshal(map[string]any{"type": "user", "cwd": cwd, "sessionId": sid, "timestamp": "2026-11-01T00:00:00Z",
		"message": map[string]any{"role": "user", "content": "你好"}})
	l2, _ := json.Marshal(map[string]any{"type": "custom-title", "customTitle": "测试会话 " + sid[:4], "sessionId": sid})
	f := filepath.Join(dir, sid+".jsonl")
	os.WriteFile(f, append(append(append(l1, '\n'), l2...), '\n'), 0o644)
	if old {
		ago := time.Now().Add(-time.Hour)
		os.Chtimes(f, ago, ago)
	}
	return f
}

func (e *mvEnv) memory(t *testing.T, cwd string, files map[string]string) string {
	t.Helper()
	d := filepath.Join(e.proj, projectDirName(cwd), "memory")
	os.MkdirAll(d, 0o755)
	for n, c := range files {
		os.WriteFile(filepath.Join(d, n), []byte(c), 0o644)
	}
	return d
}

func mvArgs(flags map[string]bool, pos ...string) Args {
	if flags == nil {
		flags = map[string]bool{}
	}
	return Args{cmd: "mv", pos: pos, opt: map[string]string{}, flags: flags}
}

func TestProjectDirName(t *testing.T) {
	cases := map[string]string{
		`C:\Users\Administrator\.t3\scratch`: "C--Users-Administrator--t3-scratch",
		`D:\huoban\客户项目`:                     "D--huoban-----",
		`D:\a\😀`:                             "D--a---", // 表情按 UTF-16 占两个
	}
	for p, want := range cases {
		if got := projectDirName(p); got != want {
			t.Errorf("%q：得到 %q，应为 %q", p, got, want)
		}
	}
}

func TestMvRenameFolder(t *testing.T) {
	e := newMvEnv(t)
	from := filepath.Join(e.work, "客户A")
	sub := filepath.Join(from, "需求")
	os.MkdirAll(sub, 0o755)
	f1 := e.session(t, from, "11111111-aaaa-4aaa-8aaa-000000000001", true)
	f2 := e.session(t, sub, "22222222-bbbb-4bbb-8bbb-000000000002", true)
	// 子代理记录放在会话同名的文件夹里
	agent := filepath.Join(strings.TrimSuffix(f1, ".jsonl"), "subagents", "agent-x.jsonl")
	os.MkdirAll(filepath.Dir(agent), 0o755)
	os.WriteFile(agent, []byte(`{"type":"user","cwd":"x"}`+"\n"), 0o644)
	ago := time.Now().Add(-time.Hour)
	os.Chtimes(agent, ago, ago)
	e.memory(t, from, map[string]string{"MEMORY.md": "- 记忆", "a.md": "a"})
	e.memory(t, sub, map[string]string{"b.md": "b"})
	orig, _ := os.ReadFile(f1)
	if _, err := exportClaude(e.src); err != nil {
		t.Fatal(err)
	}

	to := filepath.Join(e.work, "02 客户A")
	out, err := cmdMv(mvArgs(map[string]bool{"dry-run": true}, from, to))
	if err != nil || !strings.Contains(out, "2 个会话将移到新位置") || !strings.Contains(out, "2 份 Claude 记忆将移到新位置") {
		t.Fatalf("预览不对：%v\n%s", err, out)
	}
	if !isDir(from) {
		t.Fatal("预览不该动文件夹")
	}
	out, err = cmdMv(mvArgs(nil, from, to))
	if err != nil || !strings.Contains(out, "移动了 2 个会话") {
		t.Fatalf("执行不对：%v\n%s", err, out)
	}
	if isDir(from) || !isDir(filepath.Join(to, "需求")) {
		t.Fatal("文件夹没改名")
	}
	nf1 := filepath.Join(e.proj, projectDirName(to), "11111111-aaaa-4aaa-8aaa-000000000001.jsonl")
	if b, _ := os.ReadFile(nf1); !bytes.Equal(b, orig) {
		t.Fatal("会话没挪到新编码下，或内容被改了")
	}
	if exists(f1) || exists(f2) {
		t.Fatal("旧位置还有会话")
	}
	if !exists(filepath.Join(e.proj, projectDirName(filepath.Join(to, "需求")), "22222222-bbbb-4bbb-8bbb-000000000002.jsonl")) {
		t.Fatal("子文件夹的会话没挪")
	}
	if !exists(filepath.Join(strings.TrimSuffix(nf1, ".jsonl"), "subagents", "agent-x.jsonl")) {
		t.Fatal("子代理记录没跟过去")
	}
	if !exists(filepath.Join(e.proj, projectDirName(to), "memory", "MEMORY.md")) || !exists(filepath.Join(e.proj, projectDirName(filepath.Join(to, "需求")), "memory", "b.md")) {
		t.Fatal("记忆没挪")
	}
	// 备份：挪到新文件夹下、备份记录改了键、写了移动记录；再备份一次不会重新导出
	newOut := filepath.Join(e.src.outProjects(), slugOf(mapCwd(to)), "11111111-aaaa-4aaa-8aaa-000000000001.jsonl")
	if !exists(newOut) || exists(filepath.Join(e.src.outProjects(), slugOf(mapCwd(from)), "11111111-aaaa-4aaa-8aaa-000000000001.jsonl")) {
		t.Fatal("备份文件没挪到新文件夹下")
	}
	moved := loadMoved(filepath.Join(cfg.Root, "PC-Claude", "claude", "移动记录.json"))
	if moved["11111111-aaaa-4aaa-8aaa-000000000001"] != mapCwd(to) {
		t.Fatalf("移动记录不对：%v", moved)
	}
	r, err := exportClaude(e.src)
	if err != nil || r.Written != 0 {
		t.Fatalf("挪完再备份不该重新导出：写了 %d 个，%v", r.Written, err)
	}
	// 会话有新内容后再备份，还写在新文件夹下
	os.WriteFile(nf1, append(orig, []byte(`{"type":"user","cwd":"x","message":{"role":"user","content":"继续"}}`+"\n")...), 0o644)
	if r, _ := exportClaude(e.src); r.Written != 1 || !exists(newOut) {
		t.Fatal("续写后的备份没写在新文件夹下")
	}
	if names := listDirAll(e.src.outProjects()); len(names) != 2 {
		t.Fatalf("备份里多出了文件夹：%v", names)
	}
}

func TestMvBusySession(t *testing.T) {
	e := newMvEnv(t)
	from := filepath.Join(e.work, "进行中")
	os.MkdirAll(from, 0o755)
	f := e.session(t, from, "33333333-cccc-4ccc-8ccc-000000000003", false) // 刚写过
	_, err := cmdMv(mvArgs(nil, from, filepath.Join(e.work, "改名后")))
	if err == nil || !strings.Contains(err.Error(), "正在使用") {
		t.Fatalf("有会话正在进行时应拒绝：%v", err)
	}
	if !isDir(from) || !exists(f) {
		t.Fatal("拒绝时不该动任何东西")
	}
}

func TestMvMemoryConflict(t *testing.T) {
	e := newMvEnv(t)
	from, to := filepath.Join(e.work, "old"), filepath.Join(e.work, "new-name")
	os.MkdirAll(from, 0o755)
	e.memory(t, from, map[string]string{"MEMORY.md": "旧的", "only.md": "x"})
	e.memory(t, to, map[string]string{"MEMORY.md": "新的"})
	out, err := cmdMv(mvArgs(nil, from, to))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(e.proj, projectDirName(to), "memory", "MEMORY.md")); string(b) != "新的" {
		t.Fatal("同名的记忆被覆盖了")
	}
	if !exists(filepath.Join(e.proj, projectDirName(to), "memory", "only.md")) || !strings.Contains(out, "同名的") {
		t.Fatalf("没同名的该挪过去，同名的要报出来：\n%s", out)
	}
	if !exists(filepath.Join(e.proj, projectDirName(from), "memory", "MEMORY.md")) {
		t.Fatal("同名的旧记忆应留在原处")
	}
}

func TestMvSessionsOnly(t *testing.T) {
	e := newMvEnv(t)
	from, to := filepath.Join(e.work, "已经改过名"), filepath.Join(e.work, "新名字")
	os.MkdirAll(to, 0o755) // 资源管理器里已经改过名：旧路径没有了
	e.session(t, from, "44444444-dddd-4ddd-8ddd-000000000004", true)
	out, err := cmdMv(mvArgs(nil, from, to))
	if err != nil || !strings.Contains(out, "已把会话移到") || !strings.Contains(out, "移动了 1 个会话") {
		t.Fatalf("只挪会话不对：%v\n%s", err, out)
	}
	if !exists(filepath.Join(e.proj, projectDirName(to), "44444444-dddd-4ddd-8ddd-000000000004.jsonl")) {
		t.Fatal("会话没挪")
	}
}

func TestMvIntoExistingFolder(t *testing.T) {
	e := newMvEnv(t)
	from, parent := filepath.Join(e.work, "项目"), filepath.Join(e.work, "归档")
	os.MkdirAll(from, 0o755)
	os.MkdirAll(parent, 0o755)
	e.session(t, from, "55555555-eeee-4eee-8eee-000000000005", true)
	os.MkdirAll(filepath.Join(e.proj, projectDirName(from), "memory"), 0o755) // Claude Code 开会话时建的空 memory\
	if _, err := cmdMv(mvArgs(nil, from, parent)); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(e.proj, projectDirName(from))) {
		t.Fatal("挪空了的旧项目文件夹（只剩空的 memory\\）应删掉")
	}
	to := filepath.Join(parent, "项目")
	if !isDir(to) || !exists(filepath.Join(e.proj, projectDirName(to), "55555555-eeee-4eee-8eee-000000000005.jsonl")) {
		t.Fatal("新路径是已有的文件夹时应挪进去")
	}
}

func TestMvRefusal(t *testing.T) {
	e := newMvEnv(t)
	inBackup := filepath.Join(cfg.Root, "子")
	os.MkdirAll(inBackup, 0o755)
	for _, c := range [][2]string{
		{home, filepath.Join(e.work, "x")},
		{inBackup, filepath.Join(e.work, "y")},
		{filepath.Dir(cfg.Root), filepath.Join(e.work, "z")}, // 包着备份位置的
		{filepath.Join(home, ".claude-pure"), filepath.Join(e.work, "w")},
	} {
		os.MkdirAll(c[0], 0o755)
		if _, err := cmdMv(mvArgs(nil, c[0], c[1])); err == nil {
			t.Errorf("%s 不该能挪", c[0])
		}
	}
	from := filepath.Join(e.work, "a")
	os.MkdirAll(from, 0o755)
	if _, err := cmdMv(mvArgs(nil, from, filepath.Join(from, "b"))); err == nil {
		t.Error("不该能挪进自己里面")
	}
}

func TestMvMemorySiblingClash(t *testing.T) {
	e := newMvEnv(t)
	// 旧路径叫 b，旁边有 b-c：「…-b-c」的记忆可能是 b-c 的，不移动
	from := filepath.Join(e.work, "b")
	os.MkdirAll(filepath.Join(from, "c"), 0o755)
	os.MkdirAll(filepath.Join(e.work, "b-c"), 0o755)
	e.memory(t, filepath.Join(from, "c"), map[string]string{"m.md": "x"})
	p := planMove(from, filepath.Join(e.work, "bb"), true)
	if len(p.memoryUnsure) != 1 || len(p.memories) != 0 {
		t.Fatalf("编码撞上时应算对不上：%+v", p)
	}
}

// Codex：只改 state_5.sqlite 里 threads.cwd，带 \\?\ 前缀的照样带；改前整份备份；别的文件夹的不动
func TestMvCodex(t *testing.T) {
	e := newMvEnv(t)
	from, to := filepath.Join(e.work, "codex-proj"), filepath.Join(e.work, "codex-renamed")
	os.MkdirAll(filepath.Join(from, "sub"), 0o755)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(codexDBPath()))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec("CREATE TABLE threads(id TEXT PRIMARY KEY, cwd TEXT, rollout_path TEXT, title TEXT)")
	db.Exec("INSERT INTO threads VALUES('t1', ?, '', 'A'), ('t2', ?, '', 'B'), ('t3', ?, '', 'C')",
		`\\?\`+from, filepath.Join(from, "sub"), e.work)
	db.Close()
	out, err := cmdMv(mvArgs(nil, from, to))
	if err != nil || !strings.Contains(out, "移动了 2 个会话") {
		t.Fatalf("%v\n%s", err, out)
	}
	db, _ = sql.Open("sqlite", "file:"+filepath.ToSlash(codexDBPath())+"?mode=ro")
	defer db.Close()
	got := map[string]string{}
	rows, _ := db.Query("SELECT id, cwd FROM threads")
	for rows.Next() {
		var id, cwd string
		rows.Scan(&id, &cwd)
		got[id] = cwd
	}
	rows.Close()
	if got["t1"] != `\\?\`+to || got["t2"] != filepath.Join(to, "sub") || got["t3"] != e.work {
		t.Fatalf("Codex 的文件夹没改对：%v", got)
	}
	if len(listDirAll(codexBackupDir())) != 1 {
		t.Fatal("改之前应先备份一份 Codex 的会话记录")
	}
}

// 挪过的再挪一次：会话文件里记的还是最早的文件夹，按移动记录认；没导出进备份的（~/.claude）一样认得出；恢复命令用新文件夹
func TestMvTwice(t *testing.T) {
	e := newMvEnv(t)
	plain := filepath.Join(home, ".claude", "projects") // 没导出进备份的普通版 Claude Code
	os.MkdirAll(plain, 0o755)
	a, b, c := filepath.Join(e.work, "aaa"), filepath.Join(e.work, "bbbb"), filepath.Join(e.work, "ccccc")
	os.MkdirAll(a, 0o755)
	e.session(t, a, "99999999-aaaa-4aaa-8aaa-000000000009", true)
	e2 := &mvEnv{e.base, plain, e.work, Source{}}
	e2.session(t, a, "99999999-bbbb-4bbb-8bbb-000000000010", true)
	for _, step := range [][2]string{{a, b}, {b, c}} {
		out, err := cmdMv(mvArgs(nil, step[0], step[1]))
		if err != nil || !strings.Contains(out, "移动了 2 个会话") {
			t.Fatalf("%s → %s：%v\n%s", step[0], step[1], err, out)
		}
	}
	if !exists(filepath.Join(e.proj, projectDirName(c), "99999999-aaaa-4aaa-8aaa-000000000009.jsonl")) ||
		!exists(filepath.Join(plain, projectDirName(c), "99999999-bbbb-4bbb-8bbb-000000000010.jsonl")) {
		t.Fatal("第二次没挪到")
	}
	if _, cwd := localSession("99999999-aaaa-4aaa-8aaa-000000000009"); !samePath(cwd, c) {
		t.Fatalf("恢复命令该用新文件夹，得到 %q", cwd)
	}
}

// 新旧名字编出来一样（「客户甲」改「客户乙」都编成「----」）：会话文件不动，移动记录照写，回响里显示新文件夹
func TestMvSameEncoding(t *testing.T) {
	e := newMvEnv(t)
	from, to := filepath.Join(e.work, "客户甲"), filepath.Join(e.work, "客户乙")
	os.MkdirAll(from, 0o755)
	f := e.session(t, from, "88888888-aaaa-4aaa-8aaa-000000000008", true)
	exportClaude(e.src)
	out, err := cmdMv(mvArgs(nil, from, to))
	if err != nil || !strings.Contains(out, "移动了 1 个会话") {
		t.Fatalf("%v\n%s", err, out)
	}
	if !exists(f) || !isDir(to) {
		t.Fatal("会话文件应留在原编码下，文件夹应改名")
	}
	if loadMoved(filepath.Join(cfg.Root, "PC-Claude", "claude", "移动记录.json"))["88888888-aaaa-4aaa-8aaa-000000000008"] != mapCwd(to) {
		t.Fatal("移动记录没写")
	}
}

// Claude Code 记下的工作目录是短文件名写的（C:\Users\ADMINI~1\…）：一样认得出、挪得走
func TestMvShortNameCwd(t *testing.T) {
	e := newMvEnv(t)
	from := filepath.Join(e.work, "LongFolderName")
	os.MkdirAll(from, 0o755)
	short := shortPath(from)
	if short == from {
		t.Skip("这块盘没开短文件名")
	}
	e.session(t, short, "77777777-aaaa-4aaa-8aaa-000000000007", true)
	to := filepath.Join(e.work, "Renamed")
	out, err := cmdMv(mvArgs(nil, from, to))
	if err != nil || !strings.Contains(out, "移动了 1 个会话") {
		t.Fatalf("%v\n%s", err, out)
	}
	if !exists(filepath.Join(e.proj, projectDirName(to), "77777777-aaaa-4aaa-8aaa-000000000007.jsonl")) {
		t.Fatal("短文件名记的会话没挪到新文件夹的编码下")
	}
}

func TestMvCaseOnlyRename(t *testing.T) {
	e := newMvEnv(t)
	from := filepath.Join(e.work, "Demo")
	os.MkdirAll(from, 0o755)
	e.session(t, from, "66666666-ffff-4fff-8fff-000000000006", true)
	to := filepath.Join(e.work, "demo")
	if _, err := cmdMv(mvArgs(nil, from, to)); err != nil {
		t.Fatal(err)
	}
	names := listDirAll(e.work)
	if len(names) != 1 || names[0] != "demo" {
		t.Fatalf("只改大小写没改成：%v", names)
	}
}
