package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeAntigravityExportAndSearch(t *testing.T) {
	tmp := t.TempDir()
	origHome, origCfg := home, cfg
	defer func() { home, cfg = origHome, origCfg }()

	home = tmp
	root := filepath.Join(tmp, "backup")
	os.MkdirAll(root, 0o755)

	// 构造 CLI 与 桌面版 两个 Antigravity 根目录（CLI 优先）
	cliDir := filepath.Join(tmp, ".gemini", "antigravity-cli")
	deskDir := filepath.Join(tmp, ".gemini", "antigravity")
	sid := "11223344-5566-7788-99aa-bbccddeeff00"

	cliLogDir := filepath.Join(cliDir, "brain", sid, ".system_generated", "logs")
	os.MkdirAll(cliLogDir, 0o755)
	os.MkdirAll(filepath.Join(cliDir, "annotations"), 0o755)
	os.MkdirAll(filepath.Join(deskDir, "brain"), 0o755)

	agLines := strings.Join([]string{
		`{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-12T10:00:00Z","content":"<USER_REQUEST>\n检查原生 Antigravity 备份\n</USER_REQUEST>\n<ADDITIONAL_METADATA>meta</ADDITIONAL_METADATA>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-12T10:00:05Z","thinking":"思考中","content":"收到，开始检查原生格式。","input_tokens":1200,"output_tokens":300,"tool_calls":[{"name":"run_command","args":{"CommandLine":"echo ok"}}]}`,
		`{"step_index":2,"type":"GENERIC","created_at":"2026-12-12T10:00:06Z","status":"DONE","content":"Created At: 2026-12-12\nDuration: 1s\nok"}`,
		// 模拟 /rewind 撤回：step_index 1 重新出现应覆盖前面的 1 和 2
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-12T10:01:00Z","content":"最终确认：原生 Antigravity 格式对齐 v0.21.1！","input_tokens":2000,"output_tokens":400}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(cliLogDir, "transcript_full.jsonl"), []byte(agLines), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "annotations", sid+".pbtxt"), []byte("title: \"原生AG会话标题\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliDir, "history.jsonl"), []byte(`{"conversationId":"`+sid+`","workspace":"D:/iCloudDrive/Desktop/huoban/demo"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg = Config{
		Root: root,
		Sources: []Source{
			{Kind: "antigravity", Dir: "", Computer: "WinPC", Tag: "antigravity"},
		},
		PathMap: []PathMap{
			{Win: "D:/iCloudDrive/Desktop/huoban", Mac: "/Users/zhandafu/Desktop/huoban"},
		},
	}

	res, err := exportSource(cfg.Sources[0])
	if err != nil {
		t.Fatalf("exportAG failed: %v", err)
	}
	if res.Written != 1 {
		t.Fatalf("expected 1 written, got %d", res.Written)
	}
	// 验证输出在原生 antigravity/sessions/<sid>.jsonl 与 session_index.jsonl
	outFile := filepath.Join(root, "WinPC", "antigravity", "sessions", sid+".jsonl")
	if !exists(outFile) {
		t.Fatalf("missing native backup file: %s", outFile)
	}
	idxFile := filepath.Join(root, "WinPC", "antigravity", "session_index.jsonl")
	b, err := os.ReadFile(idxFile)
	if err != nil {
		t.Fatalf("missing session_index.jsonl: %v", err)
	}
	if !strings.Contains(string(b), "原生AG会话标题") || !strings.Contains(string(b), "/Users/zhandafu/Desktop/huoban/demo") {
		t.Fatalf("unexpected session_index.jsonl:\n%s", string(b))
	}

	// 更新索引并用 ech search --agent antigravity、ech segments、ech resume 验证
	if _, err := updateIndex(root); err != nil {
		t.Fatalf("updateIndex failed: %v", err)
	}
	searchOut, err := cmdSearch(Args{cmd: "search", pos: []string{"v0.21.1"}, opt: map[string]string{"agent": "antigravity"}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdSearch failed: %v", err)
	}
	if !strings.Contains(searchOut, "原生AG会话标题") || !strings.Contains(searchOut, "Antigravity") {
		t.Fatalf("unexpected search output:\n%s", searchOut)
	}
	// 被 /rewind 覆盖掉的旧步骤不应出现在搜索结果中
	rewoundOut, err := cmdSearch(Args{cmd: "search", pos: []string{"开始检查原生格式"}, opt: map[string]string{"agent": "antigravity"}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdSearch rewound failed: %v", err)
	}
	if !strings.Contains(rewoundOut, "没有找到") {
		t.Fatalf("rewound step should be filtered out:\n%s", rewoundOut)
	}

	resumeOut, err := cmdResume(Args{cmd: "resume", pos: []string{"11223344"}, opt: map[string]string{}, flags: map[string]bool{}})
	if err != nil {
		t.Fatalf("cmdResume failed: %v", err)
	}
	if !strings.Contains(resumeOut, "agy -r "+sid) {
		t.Fatalf("expected agy -r command, got:\n%s", resumeOut)
	}
}
