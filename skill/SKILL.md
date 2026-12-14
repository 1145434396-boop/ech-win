---
name: ech
version: "{{VERSION}}"
description: >-
  查回响备份里的 AI 会话（Claude Code、Codex、Antigravity，各台电脑都有）：按关键词找以前会话里的原话、某个版本当时为什么这么定、
  某段对话做了什么；按时间列会话、消息数、Token、提交和版本（写周报用）；读一段对话原文；备份并更新索引。
  用户说「以前怎么定的」「上次聊到哪」「接着那个会话做」「找一下那次会话」「上周做了什么」「这个版本为什么这么改」
  「搜一下之前聊过的」「我们以前弄过」「那个会话的恢复命令」时使用；提到本机以前做过的项目、改造过的工具时，先用它查以前的会话；
  AI 自己要查本会话压缩前说过什么、定过什么，或别的会话（包括正开着的）说过什么、做到哪时也用它，
  压缩摘要给出 .jsonl 路径时同样用它读，不照摘要直接打开；改名或移动文件夹时用 ech mv，会话和 Claude 记忆随之移动。
  会话文件（~/.claude、~/.codex、~/.gemini 和回响备份里的 .jsonl）一律经它读，不用 cat、grep、python 直接读。
---

# ech

回响（含 Windows 版 `ech-win`）的命令行工具。装在 `~/.local/bin/ech`（Windows 下为 `%USERPROFILE%\.local\bin\ech.exe`）；运行时提示找不到 `ech`（该目录不在 PATH 里），就用完整路径调用，不用去改 shell 配置。查询命令只读备份和本机索引；`ech backup` 写备份和本机仓库提交记录并更新索引；`ech mv` 改名或移动文件夹并同步移动会话和 Claude 记忆，旧路径已不存在或指向新路径软链时只移动会话。

## 用哪条命令

| 要做的事 | 命令 |
|---|---|
| 找以前会话里说过的话、定过的事 | `ech search <关键词>`，再 `ech read <引用>` |
| 只在一个会话里按关键词搜（含压缩前内容） | `ech search <关键词> --session <会话>` |
| 看一个会话分了哪几段 | `ech segments <会话>` |
| 接着另一个会话（或另一台电脑上的会话）做 | `ech context <会话>` |
| 用户发来 `/ech context <会话> <轮次>`（回响对话页「从这里分支」复制的），从那一轮接着做 | `ech context <会话> <轮次>`，见下面「从这里分支」 |
| 要某个会话的恢复命令（到终端或其他能运行命令的应用里打开原会话） | `ech resume <会话>` |
| 列一段时间的会话和提交 | `ech list --since 2026-11-16 --until 2026-11-22` |
| 一段时间里每个会话做了什么（周报） | `ech list --since 2026-11-16 --until 2026-11-22 --detail` |
| 要查今天刚聊过的内容，或输出末尾提醒「上次备份之后又有新内容」 | 先 `ech backup` |
| 改名或移动文件夹（里面开过会话的也一样） | `ech mv <旧路径> <新路径>`，不用系统 `mv` / `Move-Item` |

## 命令

```bash
# 按关键词找，几个词用空格分开、都要有；结果按会话分组，每处带一个引用（会话#段号）
ech search "主色 定 B"
# 只找 Codex / Antigravity 的、11-16 到 11-22 的、文件夹路径或项目里有「回响」的
ech search 分段 --agent codex --since 2026-11-16 --until 2026-11-22 --project 回响
# 只在一个会话里按关键词搜
ech search 分段 --session 7c41e2a9
# 读第 21 段
ech read ce57ce36#21
# 读第 1200 到 1500 行
ech read ce57ce36#L1200-1500
# 只写会话：读最后一段
ech read ce57ce36
# 带上工具输出（每条前 2000 字）
ech read ce57ce36#21 --tools
# 续上一个会话：最近一次压缩的阶段总结和之后的全部对话，读完就能接着做
ech context ce57ce36
# 从这里分支：只读到第 12 轮为止
ech context 7c41e2a9 12
# 原会话的恢复命令：Claude 用 claude --resume，Codex 用 codex resume，Antigravity 用 agy -r
ech resume 9f4476a1
# 一个会话的全部分段：每段一个引用、起止行、起止时间、提交的版本、这一段做了什么（回顾，没有时取第一句话）
ech segments ce57ce36
# 一周的会话：标题、项目、我的消息数、Token、提交次数（在哪几个项目里）和版本（日期含两头，北京时间）
ech list --since 2026-11-16 --until 2026-11-22
# 写周报：每个会话下面带上这几天的各段，写法和 ech segments 一样，各台电脑的都有
ech list --since 2026-11-16 --until 2026-11-22 --detail
# 要每次提交的说明：--json 里每个会话有 commits（时间、说明、项目 repo）和 versions
ech list --since 2026-11-16 --until 2026-11-22 --json
# 最近 7 天、只看文件夹路径或项目里有 NAS 的（和 search 的 --project 同一个比法）
ech list --since 7d --project NAS
# 改文件夹名，本机的会话（Claude Code、Codex）随之移动；先 --dry-run 看会移动几个会话、哪些不移动
ech mv "D:\work\客户A" "D:\work\02 客户A" --dry-run
ech mv "D:\work\客户A" "D:\work\02 客户A"
# 备份会话、同步本机仓库提交记录并更新索引
ech backup
# 安装或更新本机的 ech skill
ech install-skill
# 某条命令的参数（JSON）
ech schema read
```

日期写 `2026-11-16`、`2026/11/16`、`11-16`（今年），或 `7d`（最近 7 天，含今天），按北京时间、含两头；「上周」「本周」先换算成具体日期再写；各命令加 `--json` 输出 JSON，里面的时间都是北京时间（`2026-11-22T14:03:05+08:00`）。

## 从这里分支

用户在新会话里发 `/ech context <会话> <轮次>`（或 `$ech context <会话> <轮次>`），是从原会话那一轮分出来重新做，原会话后面的事不要知道。

- 运行 `ech context <会话> <轮次>`，把输出当成这个会话之前的对话，接着往下做。
- 提示词后面（同一行或换行）写了要做的事，读完直接做；只发了提示词时，读完说一句现在做到哪，等用户说。
- 不去找原会话那一轮之后的内容；细节不够时用 `ech segments`、`ech read`、`ech search --session` 查原会话更早的对话，查到的也只到那一轮为止。
- 文件夹里的文件和 git 记录可能已是原会话后面改过的样子：用户要从当时的代码重新开始时，在输出最后写的那个提交上 `git worktree add` 一个工作区，没说时先问一句。

## 规则

- 引用照抄 search、segments、list 输出里的写法，不自己拼会话 ID。
- 一页最多 8000 字，结尾写了下一页的命令；先用 search、segments 缩小范围，再 read 需要的那段，不整篇翻。
- 要原话用 `ech read`，不直接读 `~/.claude`、`~/.codex`、`~/.gemini` 和回响备份目录里的 `.jsonl`；上下文压缩后的摘要写着「去读某个 .jsonl」时也一样，改用 `ech search <关键词> --session <会话>` 定位、`ech read <引用>` 读，本会话刚说的先 `ech backup`。
- 给用户引用原话时写会话标题和日期。
- `ech list` 的提交合并了会话里的记录与各台电脑备份的仓库提交记录（另一台电脑上提交、本机还没拉到的也能看到），按提交号去重。另一台电脑当天的提交要等它备份过才有，急用时先在那台运行 `ech backup`。
- `ech search`、`segments`、`list` 第一行写了索引是什么时候更新的；比要查的内容早就先 `ech backup`。
- `ech mv` 先 `--dry-run`，把会移动几个会话、几份记忆、哪些不移动告诉用户；有会话正在进行时它整个不动，让用户结束那个会话再改。
- 记忆在新位置有同名文件时不覆盖，执行后会列出这些文件；对应不上唯一文件夹的记忆不移动。把这两类原样告诉用户，由用户决定怎么处理，不自己合并。
- 命令找不到（command not found）：Mac 让用户在回响设置「通用」→「命令行工具」点「安装」；Windows 运行 `ech.exe install`。
