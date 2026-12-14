package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseBranchPrompt(t *testing.T) {
	cases := []struct {
		in   string
		sid  string
		turn int
		ok   bool
	}{
		{"/ech context 7c41e2a9 12", "7c41e2a9", 12, true},
		{"$ech context 7c41e2a9 3 改用 SQLite", "7c41e2a9", 3, true},
		{"/ech context abcd1234 2加 1\n继续处理", "abcd1234", 2, true},
		{"/ech context abc 1", "", 0, false},
		{"/ech context 7c41e2a9 0", "", 0, false},
		{"普通消息", "", 0, false},
	}
	for _, tc := range cases {
		b, ok := parseBranchPrompt(tc.in)
		if ok != tc.ok || b.sid != tc.sid || b.turn != tc.turn {
			t.Errorf("parseBranchPrompt(%q) = (%+v, %v), want (%s, %d, %v)", tc.in, b, ok, tc.sid, tc.turn, tc.ok)
		}
	}
}

func TestBranchContextText(t *testing.T) {
	turns := []Turn{
		{Role: "summary", TS: "2026-12-01T01:00:00Z", Text: "This session is being continued\nSummary:\n之前完成了目录重构", Line: 5},
		{Role: "user", TS: "2026-12-01T01:05:00Z", Text: "先读一下 main.go 并修改 cli.go", Line: 10},
		{Role: "assistant", TS: "2026-12-01T01:06:00Z", Blocks: []Block{
			{Kind: "tool", Name: "Read", Input: map[string]any{"file_path": "/work/proj/main.go"}, Line: 11},
			{Kind: "tool", Name: "Edit", Input: map[string]any{"file_path": "/work/proj/cli.go"}, Line: 12},
			{Kind: "tool", Name: "TodoWrite", Input: map[string]any{"todos": []any{
				map[string]any{"status": "completed", "content": "读取代码"},
				map[string]any{"status": "in_progress", "content": "补充测试"},
			}}, Line: 13},
			{Kind: "text", Text: "已经修改完 cli.go", Line: 14},
		}, Line: 11},
		{Role: "user", TS: "2026-12-01T01:10:00Z", Text: "第二轮：加单会话搜索", Line: 20},
		{Role: "assistant", TS: "2026-12-01T01:11:00Z", Blocks: []Block{
			{Kind: "text", Text: "好的，已加入 --session 参数", Line: 21},
		}, Line: 21},
		{Role: "user", TS: "2026-12-01T01:20:00Z", Text: "第三轮绝密内容不应出现", Line: 30},
		{Role: "assistant", TS: "2026-12-01T01:21:00Z", Blocks: []Block{
			{Kind: "text", Text: "第三轮绝密回复", Line: 31},
		}, Line: 31},
	}
	txt, ok := branchContextText(turns, 2, "7c41e2a9", "/work/proj", &branchCommit{hash: "abcdef1234567", dir: "/work/proj"}, 15000, 20000)
	if !ok {
		t.Fatal("branchContextText returned false")
	}
	for _, want := range []string{
		"之前完成了目录重构",
		"main.go（读过）",
		"cli.go（改过）",
		"[完成] 读取代码",
		"[进行中] 补充测试",
		"第二轮：加单会话搜索",
		"好的，已加入 --session 参数",
		"仓库当时在提交 abcdef1（proj）。",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("missing %q in:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "第三轮绝密") {
		t.Errorf("should not contain turn 3 content:\n%s", txt)
	}
}

func TestFindSessionAndBranchIsolation(t *testing.T) {
	tmp := t.TempDir()
	origHome := home
	origCfg := cfg
	origEnv := os.Getenv("CLAUDE_CODE_SESSION_ID")
	defer func() {
		home = origHome
		cfg = origCfg
		os.Setenv("CLAUDE_CODE_SESSION_ID", origEnv)
		resetBranchCache()
	}()

	home = tmp
	backupRoot := filepath.Join(tmp, "backup")
	projDir := filepath.Join(backupRoot, "PC1", "claude", "projects", "-work-demo")
	os.MkdirAll(projDir, 0o755)

	origSID := "7c41e2a9-1111-2222-3333-444444444444"
	origFile := filepath.Join(projDir, origSID+".jsonl")
	lines := []string{
		`{"type":"user","uuid":"u1","timestamp":"2026-12-01T01:00:00Z","cwd":"/work/demo","message":{"role":"user","content":"第一轮问题：架构选型定稿"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T01:01:00Z","message":{"id":"m1","role":"assistant","content":[{"type":"text","text":"第一轮回复：确认使用方案A"}],"usage":{"input_tokens":100,"output_tokens":50}}}`,
		`{"type":"user","uuid":"u2","timestamp":"2026-12-01T01:05:00Z","cwd":"/work/demo","message":{"role":"user","content":"第二轮问题：接口字段讨论"}}`,
		`{"type":"assistant","uuid":"a2","timestamp":"2026-12-01T01:06:00Z","message":{"id":"m2","role":"assistant","content":[{"type":"text","text":"第二轮回复：采用JSON结构"}],"usage":{"input_tokens":100,"output_tokens":50}}}`,
		`{"type":"user","uuid":"u3","timestamp":"2026-12-01T01:15:00Z","cwd":"/work/demo","message":{"role":"user","content":"第三轮问题：隐藏尾巴关键词XYZ999"}}`,
		`{"type":"assistant","uuid":"a3","timestamp":"2026-12-01T01:16:00Z","message":{"id":"m3","role":"assistant","content":[{"type":"text","text":"第三轮回复：隐藏尾巴回复XYZ999"}],"usage":{"input_tokens":100,"output_tokens":50}}}`,
	}
	os.WriteFile(origFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)

	// 第二个会话，用于测 --session 过滤
	otherSID := "99998888-1111-2222-3333-444444444444"
	otherFile := filepath.Join(projDir, otherSID+".jsonl")
	os.WriteFile(otherFile, []byte(`{"type":"user","uuid":"u9","timestamp":"2026-12-01T02:00:00Z","cwd":"/work/demo","message":{"role":"user","content":"另一个会话的架构选型定稿"}}`+"\n"), 0o644)

	// 模拟分支会话（在本机 .claude/projects 下）
	localClaude := filepath.Join(tmp, ".claude", "projects", "-work-demo")
	os.MkdirAll(localClaude, 0o755)
	branchSID := "bbbb1111-1111-2222-3333-444444444444"
	branchFile := filepath.Join(localClaude, branchSID+".jsonl")
	os.WriteFile(branchFile, []byte(`{"type":"user","uuid":"bu1","timestamp":"2026-12-01T03:00:00Z","cwd":"/work/demo","message":{"role":"user","content":"<command-name>/ech</command-name><command-args>context 7c41e2a9 2</command-args>"}}`+"\n"), 0o644)

	cfg = Config{
		Root: backupRoot,
		Sources: []Source{
			{Kind: "claude", Dir: filepath.Join(tmp, ".claude", "projects"), Computer: "PC1", Tag: "claude-win"},
		},
	}

	if _, err := updateIndex(backupRoot); err != nil {
		t.Fatalf("updateIndex failed: %v", err)
	}

	// 1. 不在分支里时：--session 只搜指定会话
	os.Setenv("CLAUDE_CODE_SESSION_ID", "")
	resetBranchCache()
	out, err := cmdSearch(Args{cmd: "search", pos: []string{"架构选型"}, opt: map[string]string{"session": "7c41e2a9"}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdSearch --session failed: %v", err)
	}
	if !strings.Contains(out, "7c41e2a9") || strings.Contains(out, "99998888") {
		t.Errorf("--session filter unexpected output:\n%s", out)
	}

	// 2. 分支上下文命令
	ctxOut, err := cmdContext(Args{cmd: "context", pos: []string{"7c41e2a9", "2"}, opt: map[string]string{}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdContext branch failed: %v", err)
	}
	if !strings.Contains(ctxOut, "接口字段讨论") || strings.Contains(ctxOut, "XYZ999") {
		t.Errorf("branch context unexpected:\n%s", ctxOut)
	}

	// 3. 在分支会话中查原会话：第 3 轮内容应被屏蔽
	os.Setenv("CLAUDE_CODE_SESSION_ID", branchSID)
	resetBranchCache()

	findOut, err := cmdSearch(Args{cmd: "search", pos: []string{"XYZ999"}, opt: map[string]string{"session": "7c41e2a9"}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("isolated search failed: %v", err)
	}
	if strings.Contains(findOut, "隐藏尾巴") || !strings.Contains(findOut, "分支之后的内容不显示") {
		t.Errorf("expected turn 3 hidden in find:\n%s", findOut)
	}

	readOut, err := cmdRead(Args{cmd: "read", pos: []string{"7c41e2a9"}, opt: map[string]string{}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("isolated read failed: %v", err)
	}
	if strings.Contains(readOut, "XYZ999") || !strings.Contains(readOut, "分支之后的内容不显示") {
		t.Errorf("expected turn 3 hidden in read:\n%s", readOut)
	}
}

func TestGitLogWriteAndMerge(t *testing.T) {
	if findGit() == "" {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	origHome := home
	origCfg := cfg
	defer func() {
		home = origHome
		cfg = origCfg
	}()
	home = tmp
	cfg = Config{Root: filepath.Join(tmp, "backup")}

	// 初始化临时 git 仓库
	repo := filepath.Join(tmp, "myrepo")
	os.MkdirAll(repo, 0o755)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Tester")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\nworld\n"), 0o644)
	run("add", ".")
	run("commit", "-m", "v0.1.0 初始提交 sk-1234567890abcdef1234567890")

	compDir := filepath.Join(cfg.Root, "WinPC")
	now := time.Now()
	wrote := writeGitLogs([]string{repo}, compDir, now, true)
	if wrote != 1 {
		t.Fatalf("expected wrote=1, got %d", wrote)
	}
	// 第二次调用应命中缓存，返回 0
	if wrote2 := writeGitLogs([]string{repo}, compDir, now, true); wrote2 != 0 {
		t.Fatalf("expected cached wrote=0, got %d", wrote2)
	}

	entries := loadAllGitLogs(cfg.Root)
	if len(entries) != 1 {
		t.Fatalf("expected 1 git log record, got %d", len(entries))
	}
	rec := entries[0].Record
	if len(rec.Commits) != 1 {
		t.Fatalf("expected 1 commit, got %d", len(rec.Commits))
	}
	c := rec.Commits[0]
	if c.A != 2 || c.R != 0 || len(c.F) != 1 || c.F[0] != "a.txt" {
		t.Errorf("unexpected commit stats: %+v", c)
	}
	if strings.Contains(c.S, "sk-123456") || !strings.Contains(c.S, "[已脱敏]") {
		t.Errorf("expected masked secret in subject, got %q", c.S)
	}

	// 验证 JSON 字段名和 Mac 端完全一致
	files, _ := filepath.Glob(filepath.Join(compDir, "git", "*.json"))
	if len(files) != 1 {
		t.Fatalf("expected 1 json file, got %v", files)
	}
	raw, _ := os.ReadFile(files[0])
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	for _, k := range []string{"root", "project", "path", "updated", "commits"} {
		if _, ok := obj[k]; !ok {
			t.Errorf("missing key %q in git log json", k)
		}
	}

	// 测试 mergeGitLogsIntoList：能把 git/*.json 里的提交归到同项目同天会话
	today := now.In(bjZone).Format("2006-01-02")
	byID := map[int64]*listRow{
		1: {
			fid:   1,
			last:  today,
			start: now.Add(-10 * time.Minute).UTC().Format(time.RFC3339),
			end:   now.Add(10 * time.Minute).UTC().Format(time.RFC3339),
			cwd:   repo,
			m:     3,
		},
	}
	mergeGitLogsIntoList(byID, cfg.Root, today, today)
	if len(byID[1].commits) != 1 || byID[1].commits[0].Hash != c.H[:7] {
		t.Errorf("expected merged commit in listRow, got %+v", byID[1].commits)
	}
}

func TestInstallSkill(t *testing.T) {
	tmp := t.TempDir()
	out, err := cmdInstallSkill(Args{cmd: "install-skill", opt: map[string]string{"dir": tmp}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdInstallSkill failed: %v", err)
	}
	if !strings.Contains(out, version) {
		t.Errorf("expected version %s in output: %s", version, out)
	}
	b, err := os.ReadFile(filepath.Join(tmp, "ech", "SKILL.md"))
	if err != nil {
		t.Fatalf("read installed SKILL.md failed: %v", err)
	}
	txt := string(b)
	for _, want := range []string{
		`version: "` + version + `"`,
		"## 从这里分支",
		"ech search <关键词> --session <会话>",
		"压缩摘要给出 .jsonl 路径时同样用它读",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("SKILL.md missing %q", want)
		}
	}
}
