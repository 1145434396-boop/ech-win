package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed skill/SKILL.md
var bundledSkillTemplate string

func bundledSkillContent() string {
	return strings.ReplaceAll(bundledSkillTemplate, "{{VERSION}}", version)
}

func skillVersionInDir(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) > 20 {
		lines = lines[:20]
	}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "version:") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "version:"))
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// skillTargetDirs：默认安装 ech skill 的目标目录列表：
// 1) ~/.claude/skills/ech（总是安装）
// 2) CLAUDE_CONFIG_DIR 或配置中 claude source 对应的自定义配置目录（若与 ~/.claude 不同）
// 3) ~/.codex/skills/ech（存在 ~/.codex 时）
// 4) 已存在的 Antigravity / T3 Code skills 目录
func skillTargetDirs(extraDir string) []string {
	if extraDir != "" {
		p, err := filepath.Abs(extraDir)
		if err != nil {
			p = extraDir
		}
		if !strings.EqualFold(filepath.Base(p), "ech") {
			p = filepath.Join(p, "ech")
		}
		return []string{p}
	}
	var out []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" {
			return
		}
		c := filepath.Clean(d)
		k := strings.ToLower(c)
		if !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}

	// Claude Code 默认目录
	add(filepath.Join(home, ".claude", "skills", "ech"))

	// 自定义 Claude 配置目录（环境变量或 sources 里配置了纯净版等）
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" && isDir(d) {
		add(filepath.Join(d, "skills", "ech"))
	}
	for _, s := range cfg.Sources {
		if s.Kind == "claude" && s.Dir != "" {
			parent := filepath.Dir(filepath.Clean(s.Dir))
			if isDir(parent) {
				add(filepath.Join(parent, "skills", "ech"))
			}
		}
	}

	// Codex
	if codex := filepath.Join(home, ".codex"); isDir(codex) {
		add(filepath.Join(codex, "skills", "ech"))
	}

	// Antigravity / T3 Code 已有的 skills 目录
	for _, s := range cfg.Sources {
		if s.Kind == "antigravity" && s.Dir != "" {
			for _, cand := range []string{
				filepath.Join(s.Dir, "skills"),
				filepath.Join(filepath.Dir(filepath.Clean(s.Dir)), "config", "skills"),
			} {
				if isDir(cand) {
					add(filepath.Join(cand, "ech"))
				}
			}
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(home, ".t3", "userdata", "providers", "antigravity", "*", "config", "skills")); len(matches) > 0 {
		for _, m := range matches {
			if isDir(m) {
				add(filepath.Join(m, "ech"))
			}
		}
	}
	if agSkills := filepath.Join(home, ".gemini", "antigravity", "skills"); isDir(agSkills) {
		add(filepath.Join(agSkills, "ech"))
	}

	return out
}

func cmdInstallSkill(a Args) (string, error) {
	dirs := skillTargetDirs(a.opt["dir"])
	content := []byte(bundledSkillContent())
	var installed []string
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return "", failf("创建 skill 目录失败（" + d + "）：" + err.Error())
		}
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), content, 0o644); err != nil {
			return "", failf("写入 SKILL.md 失败（" + d + "）：" + err.Error())
		}
		installed = append(installed, d)
	}
	return fmt.Sprintf("已安装 ech skill %s：%s", version, strings.Join(installed, "、")), nil
}

// skillNotice：本机装的 ech skill 比当前 ech.exe 旧时温和提醒一句
func skillNotice(cmd string) string {
	if !contains([]string{"find", "list", "segs", "read", "context"}, cmd) {
		return ""
	}
	cur := skillVersionInDir(filepath.Join(home, ".claude", "skills", "ech"))
	if cur == version {
		return ""
	}
	if cur == "" {
		return "（还没装 ech skill：运行 ech install-skill）"
	}
	return fmt.Sprintf("（ech skill 是 %s，当前 ech 是 %s：运行 ech install-skill 更新）", cur, version)
}
