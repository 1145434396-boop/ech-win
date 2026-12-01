package main

import (
	"reflect"
	"testing"
)

func keys(label string) []string {
	var out []string
	for _, v := range versionsOf(label) {
		out = append(out, v.Key())
	}
	return out
}

func TestVersions(t *testing.T) {
	cases := map[string][]string{
		"公共层 v0.13.5、文件管理 v0.17.6：图标一张表":  {"公共层 0.13.5", "文件管理 0.17.6"},
		"伙伴画布 v0.3.1、v0.4.0":              {"伙伴画布 0.3.1", "伙伴画布 0.4.0"},
		"v0.8.1 左栏日期筛选":                   {"0.8.1"},
		"主页版本号改成 0.12.2":                  {"主页版本号 0.12.2"},
		"增加2.5.0全量":                       {"2.5.0"},
		"Merge branch 'x' v1.2.3":         nil,
		"修一下按钮颜色":                         nil,
		"后台接口 0.14.2，和伙伴画布那次的 v0.14.6 重号": {"后台接口 0.14.2"},
	}
	for label, want := range cases {
		if got := keys(label); !reflect.DeepEqual(got, want) {
			t.Errorf("%q：得到 %v，应为 %v", label, got, want)
		}
	}
	if v, _ := headVersion("增加2.5.0全量"); !v.Junk {
		t.Errorf("「增加2.5.0全量」应算作说明里提到的号码")
	}
}

func TestCommitMatches(t *testing.T) {
	cases := map[string][]string{
		`git add . && git commit -m "后台接口 v0.14.2：修登录"`:                  {"后台接口 v0.14.2：修登录"},
		"git commit -m \"$(cat <<'EOF'\n公共层 v0.13.5 改图标\n\n细节\nEOF\n)\"": {"公共层 v0.13.5 改图标\n\n细节"},
		"cat > a.sh <<'EOF'\ngit commit -m \"脚本里的\"\nEOF\nbash a.sh":     nil,
		`git -C /Users/a/code/x commit -qm 'v1.0.0 首版'`:                  {"v1.0.0 首版"},
		`git commit -m "$MSG"`: nil,
	}
	for cmd, want := range cases {
		if got := commitTexts(cmd); !reflect.DeepEqual(got, want) {
			t.Errorf("%q：得到 %q，应为 %q", cmd, got, want)
		}
	}
}

func TestCommitsDir(t *testing.T) {
	res := "[main abc1234] 首版 v1.0.0\n 1 file changed"
	turns := []Turn{{Role: "assistant", TS: "2026-11-30T01:00:00Z", Blocks: []Block{{Kind: "tool", Name: "Bash", Line: 5,
		Input: map[string]any{"command": `cd ~/code/demo && git commit -m "首版 v1.0.0"`}, Result: &res}}}}
	got := commitsOf(turns, "/Users/alice/Desktop")
	if len(got) != 1 || got[0].Hash != "abc1234" || got[0].Dir != "/Users/alice/code/demo" || got[0].Subject != "首版 v1.0.0" {
		t.Errorf("得到 %+v", got)
	}
}

func TestProjectPath(t *testing.T) {
	cases := map[string]string{
		"/Users/alice/Desktop/work/上下文共享":          "work/上下文共享",
		"/Users/alice/Desktop/work":                "work",
		"C:/Users/Administrator/code/demo/app/.git": "demo/app",
		"/Users/alice/code/回响/.worktrees/整理":       "回响",
		"E:/work/客户/需求":                            "客户/需求",
	}
	for p, want := range cases {
		if got := projectPath(p); got != want {
			t.Errorf("%q：得到 %q，应为 %q", p, got, want)
		}
	}
}

func TestSegments(t *testing.T) {
	turns := []Turn{
		{Role: "user", TS: "2026-11-29T02:00:00Z", Text: "先做这个吧", Line: 1},
		{Role: "assistant", TS: "2026-11-29T02:01:00Z", Line: 2, Blocks: []Block{{Kind: "text", Text: "好的，开始改登录页。", Line: 2},
			{Kind: "tool", Name: "Bash", Line: 3, Input: map[string]any{"command": `git commit -m "登录页 v0.2.0：换样式"`}}}},
		{Role: "user", TS: "2026-11-29T03:00:00Z", Text: "接着把列表也改了", Line: 4},
		{Role: "user", TS: "2026-11-30T02:00:00Z", Text: "第二天继续", Line: 5},
	}
	s := segments(turns)
	if len(s) != 3 || s[0].Kind != "开头" || s[1].Kind != "版本后" || s[2].Kind != "跨天" {
		t.Fatalf("分段不对：%+v", s)
	}
	if s[0].Head != "好的，开始改登录页。" { // 第一句不到 6 个字，取这一段最后一句回复
		t.Errorf("第一段的第一句：%q", s[0].Head)
	}
}
