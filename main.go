// ech（Windows 版）：查回响备份里的 AI 会话，把本机的 Claude Code、Antigravity 会话导出进回响备份。
// 查询命令和 Mac 上回响带的 ech 同名同参数、输出同一种写法；导出写成 Mac 版回响能直接读的格式。
package main

import (
	"fmt"
	"os"
	"strings"
)

const version = "0.3.0"

type opt struct {
	Name    string `json:"name"`
	Arg     string `json:"arg,omitempty"`
	Flag    bool   `json:"flag,omitempty"`
	Desc    string `json:"desc,omitempty"`
	Default any    `json:"default,omitempty"`
	Values  string `json:"values,omitempty"`
}

type argSpec struct {
	Name     string `json:"name"`
	Required bool   `json:"required"`
	Desc     string `json:"desc,omitempty"`
}

type command struct {
	Command string    `json:"command"`
	Summary string    `json:"summary"`
	Args    []argSpec `json:"args,omitempty"`
	Options []opt     `json:"options,omitempty"`
}

// commands：各命令的用法只写在这一处，ech help、ech schema、哪些参数不带值都从它出
var commands = func() []command {
	page, js := opt{Name: "--page", Arg: "页码"}, opt{Name: "--json", Flag: true}
	day := "2026-11-16 | 2026/11/16 | 11-16 | 7d"
	project := opt{Name: "--project", Arg: "词", Desc: "会话文件夹的路径或项目（如 work/my-project）里有这个词，search 和 list 同一个比法"}
	return []command{
		{"search", "按关键词找会话和段（只读）。默认只找对话：我说的、回顾、阶段总结、AI 回的",
			[]argSpec{{"关键词", true, "空格分开的几个词都要有；3 个字以上走全文索引"}},
			[]opt{{Name: "--agent", Arg: "claude|codex|antigravity"}, {Name: "--since", Arg: "日期", Values: day}, {Name: "--until", Arg: "日期", Values: day}, project,
				{Name: "--session", Arg: "会话", Desc: "只在这个会话里搜"},
				{Name: "--limit", Arg: "20", Default: 20}, {Name: "--tools", Flag: true, Desc: "连工具调用和命令一起找"}, page, js}},
		{"list", "按时间列会话、我的消息、Token、提交和版本（只读，默认最近 7 天）。提交合并了会话记录与各台电脑备份的仓库提交记录",
			nil,
			[]opt{{Name: "--since", Arg: "日期", Default: "7d", Values: day}, {Name: "--until", Arg: "日期", Default: "今天", Values: day}, project, {Name: "--agent", Arg: "claude|codex|antigravity"},
				{Name: "--detail", Flag: true, Desc: "每个会话带上日期范围里的各段，写法和 ech segments 一样"}, page, js}},
		{"segments", "列一个会话的全部分段：引用（如 ce57ce36#3）、起止行、时间、版本、这一段做了什么（只读）。要一段时间里多个会话的分段用 ech list --detail",
			[]argSpec{{"会话", true, "会话 ID 前 8 位或备份文件路径"}}, []opt{page, js}},
		{"read", "把一段读成对话文字（只读）：ce57ce36#3 第 3 段，ce57ce36#L1200-1500 这几行；只写会话读最后一段，要接着这个会话做用 ech context",
			[]argSpec{{"引用", true, "会话#段号、会话#L起-止，或只写会话"}},
			[]opt{{Name: "--tools", Flag: true, Desc: "带上工具输出，每条前 2000 字"}, page, js}},
		{"context", "续上一个会话：最近一次压缩的阶段总结和之后的全部对话（只读）。带轮次时从那一轮分支：只读到那一轮为止，写成压缩后摘要的样子，调它的会话之后再查原会话不会出现那一轮之后的内容",
			[]argSpec{{"会话", true, ""}, {"轮次", false, "第几轮（我的第几条消息，和对话页「N 次提问」同一个数法）"}}, []opt{{Name: "--tools", Flag: true}, page, js}},
		{"resume", "会话的恢复命令（Claude 用 claude --resume，Codex 用 codex resume，Antigravity 用 agy -r），贴到终端里接着聊原会话（只读）",
			[]argSpec{{"会话", true, ""}}, []opt{js}},
		{"mv", "改名或移动文件夹，本机的会话和 Claude 记忆随之移动（会写：资源管理器里的文件夹、Claude Code 的会话和记忆位置、~/.codex/state_5.sqlite 的会话文件夹、备份）；旧路径已不存在时，或是指向新路径的软链时，只移动会话",
			[]argSpec{{"旧路径", true, ""}, {"新路径", true, "是已有的文件夹时移入其中，和 move 一样"}},
			[]opt{{Name: "--dry-run", Flag: true, Desc: "只说会做什么，不动文件"}, js}},
		{"backup", "把本机的 Claude Code、Codex、Antigravity 会话导出进回响备份，更新索引并同步本机 Git 仓库近半年提交记录", nil, nil},
		{"index", "只更新索引，不导出", nil, nil},
		{"watch", "常驻：本机会话有新内容、停笔 15 秒后自动导出并更新索引（开机自启由 ech install 设好）", nil,
			[]opt{{Name: "--home", Arg: "用户目录", Desc: "以 SYSTEM 等别的身份运行时，用哪个用户的会话、索引和设置"}}},
		{"install", "把 ech.exe 装到 ~/.local/bin 并加进 PATH，自动安装 ech skill，并设好开机自动备份（ech watch）；可用 --root 指定备份文件夹（不存在会自动创建）", nil,
			[]opt{{Name: "--root", Arg: "文件夹", Desc: "备份位置（本地文件夹或 iCloud 等同步盘，不存在会自动创建）"}, {Name: "--name", Arg: "电脑名", Desc: "本机在备份里的文件夹名，默认是 Windows 的计算机名"}}},
		{"install-skill", "安装或更新内置的 ech skill 到 Claude Code / Codex / Antigravity（可用 --dir 指定额外目录）", nil,
			[]opt{{Name: "--dir", Arg: "目录", Desc: "安装到指定的 skills 目录（不填则自动识别本机 AI 客户端目录）"}}},
		{"config", "看现在用的设置：备份位置、本机导出哪些会话、路径映射、索引位置；--root、--name 改备份位置和本机在备份里的电脑名", nil,
			[]opt{{Name: "--root", Arg: "文件夹", Desc: "备份位置：放各台电脑备份文件夹的那一级（不存在会自动创建）"}, {Name: "--name", Arg: "电脑名", Desc: "本机在备份里的文件夹名，默认是 Windows 的计算机名"}, js}},
		{"schema", "各命令的参数（JSON）", []argSpec{{"命令", false, ""}}, nil},
	}
}()

func flagNames() map[string]bool {
	out := map[string]bool{"help": true}
	for _, c := range commands {
		for _, o := range c.Options {
			if o.Flag {
				out[strings.TrimPrefix(o.Name, "--")] = true
			}
		}
	}
	return out
}

func helpText() string {
	out := []string{"ech（Windows 版 " + version + "）：查回响备份里的会话（只读），把本机会话导出进回响备份，改名或移动文件夹时会话跟过去"}
	for _, c := range commands {
		u := "  ech " + c.Command
		for _, x := range c.Args {
			if x.Required {
				u += " <" + x.Name + ">"
			} else {
				u += " [" + x.Name + "]"
			}
		}
		for _, o := range c.Options {
			if o.Name == "--page" || o.Name == "--json" {
				continue
			}
			if o.Flag {
				u += " [" + o.Name + "]"
			} else {
				a := o.Arg
				if a == "" {
					a = "值"
				}
				u += " [" + o.Name + " " + a + "]"
			}
		}
		out = append(out, u, "      "+c.Summary)
	}
	out = append(out, "日期写 2026-11-16、2026/11/16、11-16（今年），或 7d（最近 7 天，含今天），按北京时间、含两头。",
		fmt.Sprintf("<会话> 写会话 ID（前 8 位就够）或备份文件路径；search、segments、list 的每一条都带引用，复制给 read 就行。输出超过 %d 字时分页，加 --page 2 看下一页；加 --json 输出 JSON，里面的时间都是北京时间（+08:00）。", pageChars),
		"开过会话的文件夹要改名或挪位置时用 ech mv，先加 --dry-run 看会移动什么。")
	return strings.Join(out, "\n")
}

func cmdSchema(a Args) (string, error) {
	if len(a.pos) > 0 {
		for _, c := range commands {
			if c.Command == a.pos[0] {
				return toJSON(c), nil
			}
		}
		return "", failf("没有「" + a.pos[0] + "」这个命令")
	}
	return toJSON(map[string]any{"version": version, "commands": commands}), nil
}

func run(a Args) (string, error) {
	var out string
	var err error
	switch a.cmd {
	case "", "help":
		out = helpText()
	case "version", "-v":
		out = "ech " + version + "（Windows 版）"
	case "search":
		out, err = cmdSearch(a)
	case "list":
		out, err = cmdList(a)
	case "segments":
		out, err = cmdSegments(a)
	case "read":
		out, err = cmdRead(a)
	case "context":
		out, err = cmdContext(a)
	case "resume":
		out, err = cmdResume(a)
	case "backup":
		out, err = cmdBackup()
	case "index":
		out, err = cmdIndex()
	case "watch":
		err = cmdWatch()
	case "install":
		out, err = cmdInstall(a)
	case "install-skill":
		out, err = cmdInstallSkill(a)
	case "config":
		out, err = cmdConfig(a)
	case "schema":
		out, err = cmdSchema(a)
	case "mv":
		out, err = cmdMv(a)
	default:
		err = failf("没有「" + a.cmd + "」这个命令，运行 ech help 查看用法")
	}
	if err != nil {
		return "", err
	}
	if a.flags["help"] {
		return helpText(), nil
	}
	if !a.flags["json"] {
		if n := staleNotice(a.cmd); n != "" {
			out += "\n\n" + n
		}
		if n := skillNotice(a.cmd); n != "" {
			out += "\n" + n
		}
	}
	return out, nil
}

func main() {
	// 中文不乱码：控制台里按 UTF-8，被 PowerShell 接走时按它的编码（见 console.go）
	setupConsole()
	a := parseArgs(os.Args[1:])
	setup(a.opt["home"])
	out, err := run(a)
	if err != nil {
		writeOut(os.Stderr, err.Error()+"\n")
		restoreConsole()
		os.Exit(1)
	}
	if out != "" {
		writeOut(os.Stdout, out+"\n")
	}
	restoreConsole()
}
