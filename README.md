# ech-win

Windows 下的 AI 编程会话备份与检索命令行工具（Go 单文件，约 8.5 MB，零依赖）。

自动把本机的 **Claude Code**、**Codex**、**Antigravity** 对话记录与本机 Git 仓库近半年提交记录增量导出到你指定的本地文件夹或任意同步盘（iCloud / OneDrive / 群晖 Drive 等），并提供本地 SQLite FTS5 全文索引，支持秒级检索、分段阅读、任意轮次分支续聊、按时间段出周报，以及文件夹改名不丢会话。

备份目录结构、消息解析规则、`git/*.json` 提交记录格式和命令行参数与 Mac 版 **[回响（Echo）](https://github.com/cyanext/Echo)**（已完整对齐至 `v0.21.1` + 最新 `ech` Skill）完全兼容：
- 备份路径指到本地文件夹（如 `D:\EchoBackup`），即可纯 Windows 独立使用；
- 备份路径指到同步盘，即可与多台 Windows 或 Mac 端的「回响」双向互通。

> 详细图文版安装与配置方案见仓库内的 [`ech-win使用说明.html`](./ech-win使用说明.html)（下载后直接用浏览器打开，适合直接发给同事照着配）。

---

## 核心特性

- **单文件零依赖，内置 Skill**：编译产物就是一个 `ech.exe`，不需要安装 Go、Python 或任何运行库；内置最新版 `ech` Skill，`ech install` 或 `ech install-skill` 一键装好。
- **后台无感自动备份**：`ech install` 注册计划任务 `EchoRealtimeSync`，开机后静默运行 `ech watch`，本机会话停笔 15 秒后自动增量导出、同步本机 Git 提交记录并更新索引。
- **秒级全文检索与单会话精查**：支持多词组合搜索、按日期/项目/客户端/单会话（`--session`）筛选，上下文压缩后回查历史不用再硬翻 `.jsonl`。
- **任意轮次分支到新聊天**：`ech context <会话> <轮次>` 只抽取到第 N 轮为止的摘要、改动文件、待办与当时提交，并在分支后的新会话里自动屏蔽原会话第 N 轮之后的内容，与 Mac 回响「分支到新聊天」按钮无缝对接。
- **跨电脑 Git 提交记录同步**：备份时只读扫描本机仓库近半年提交写入 `<备份路径>\<电脑名>\git\<仓库根>.json`（说明自动脱敏、不记远端地址），`ech list` 和 Mac 回响总览在哪台电脑看都一致。
- **改名、挪文件夹不丢会话**：`ech mv` 给开过会话的文件夹改名或挪位置，Claude Code、Codex 的会话和 Claude 记忆跟着过去，改完在新文件夹里 `--resume` 照样接得上。

---

## 快速安装与配置方案

前往 [Releases](https://github.com/1145434396-boop/ech-win/releases) 下载最新版本的 `ech-win-v*.zip`（或单独下载 `ech.exe`），解压后在 `ech.exe` 所在目录打开 PowerShell 执行：

### 方案 A：纯 Windows 单机本地备份（最简，1 行搞定）

```powershell
.\ech.exe install --root D:\EchoBackup
```

可选加上 `--name` 指定这台电脑在备份里的名称（默认取 Windows 计算机名）：

```powershell
.\ech.exe install --root D:\EchoBackup --name 办公室电脑
```

### 方案 B：多台 Windows 电脑互通（OneDrive / 群晖 Drive / 坚果云等）

把 `--root` 指到同步盘里的共享文件夹，两台电脑各自给一个不同的 `--name`：

```powershell
.\ech.exe install --root "D:\OneDrive\回响备份" --name 公司台式机
```

### 方案 C：Windows + Mac「回响」双端互通

```powershell
.\ech.exe install --root "D:\iCloudDrive\回响备份" --name 家里电脑
```

> 如果电脑上已通过 iCloud 同步了 Mac 版「回响」默认的「回响备份」目录，直接运行 `.\ech.exe install` 即可自动识别并生成 `pathMap` 路径映射。

### 验证安装（或升级旧版本）

`ech.exe install` 会自动完成：
1. 将 `ech.exe` 安装/更新到 `%USERPROFILE%\.local\bin\ech.exe` 并写入用户 `PATH`；
2. 将配置保存到 `%LOCALAPPDATA%\回响\设置.json`（升级时保留已有配置不覆盖）；
3. 自动安装/更新内置 `ech` Skill 到本机 Claude Code / Codex / Antigravity 目录；
4. 注册并启动后台自动备份计划任务 `EchoRealtimeSync`（启动时自动完成首次备份、同步提交记录和建索引）。

**新开一个终端窗口**验证：

```powershell
ech version
ech config
ech list --since 7d
```

---

## 常用命令

| 要做的事 | 命令示例 |
|---|---|
| 按关键词搜历史对话 | `ech search "部署 流程"`，再用 `ech read <引用>` 读原文 |
| 只在一个会话里按关键词搜 | `ech search 分段 --session 7c41e2a9` |
| 按日期/项目/工具筛选搜索 | `ech search 方案 --since 7d --project 官网 --agent antigravity` |
| 查看会话全部分段 | `ech segments ce57ce36` |
| 提取上下文给新会话续聊 | `ech context ce57ce36` |
| 从第 N 轮分支到新聊天 | `ech context 7c41e2a9 12`（自动屏蔽第 12 轮之后的内容） |
| 获取原会话恢复命令 | `ech resume ce57ce36`（支持 `claude --resume`、`codex resume`、`agy -r`） |
| 列出最近 7 天会话与提交总览 | `ech list --since 7d` |
| 按日期出周报（含分段详情） | `ech list --since 2026-11-16 --until 2026-11-22 --detail` |
| 给开过会话的文件夹改名或挪位置 | `ech mv <旧路径> <新路径> --dry-run` 先预览，去掉 `--dry-run` 执行 |
| 立刻手动备份、同步 Git 记录并更新索引 | `ech backup` |
| 安装或更新本机 AI 客户端的 `ech` Skill | `ech install-skill`（或 `ech install-skill --dir <自定义skills目录>`） |
| 查看或修改备份路径/电脑名 | `ech config` / `ech config --root <路径>` / `ech config --name <名字>` |
| 查看全部命令与参数 | `ech help`、`ech schema` |

- 日期支持 `2026-11-16`、`11-16`（今年）或 `7d`（最近 7 天，含今天），按北京时间统计。
- 所有查询命令均可加 `--json` 输出 JSON。

---

## 分支到新聊天：`ech context <会话> <轮次>`

聊到一半想换个方向试试，又不想污染原会话时，可以从原会话的第 N 轮（按「我的第 N 条消息」计数）分支出新聊天：

1. 在 Mac 版「回响」某条回复下方点「分支到新聊天」，或直接在新会话里输入：
   ```text
   /ech context 7c41e2a9 12 改用 SQLite 存目录
   ```
2. AI 会调用 `ech context 7c41e2a9 12`，按压缩摘要格式只读到第 12 轮为止（包含改过/读过的文件、待办、最近对话与当时的 Git 提交号）。
3. 之后这个新会话再用 `ech search / segments / read / context` 查原会话时，系统会自动识别分支关系并屏蔽第 12 轮之后的内容。

---

## 改名或移动文件夹：`ech mv`

Claude Code 按文件夹路径存会话（`<配置目录>\projects\<路径编码>\`），记忆也按同样的路径归类。在资源管理器里直接给文件夹改名，新文件夹里就找不到以前的会话，`--resume` 也接不上。`ech mv` 改名的同时把会话和记忆一起挪到新路径下：

```powershell
ech mv "D:\work\客户A" "D:\work\02 客户A" --dry-run   # 先看会挪几个会话、几份记忆、哪些不挪
ech mv "D:\work\客户A" "D:\work\02 客户A"             # 执行
```

- **会跟着挪的**：Claude Code 的会话（自定义配置目录和默认的 `~\.claude` 都算）、子代理记录、Claude 记忆；Codex 的会话只改 `~\.codex\state_5.sqlite` 里记的文件夹，改前先把整个库备份到 `%LOCALAPPDATA%\回响\Codex 数据库备份`（留最近 10 份）。会话文件内容一行不改。
- **备份跟着更新**：备份里的会话挪到新文件夹下，并写进 `<备份路径>\<电脑名>\claude\移动记录.json`，Mac 版回响和 `ech list`、`ech resume` 都按新文件夹显示。
- **新路径是已有的文件夹**时挪进它里面；**旧路径已经不在**（在资源管理器里改过了）时只挪会话。
- **不挪的情况**：2 分钟内还在写、或正在 Claude 里开着的会话（挪文件夹时有这样的会话就整个不动）；记忆在新位置有同名文件时不覆盖，列出来由你处理；对不上唯一文件夹的记忆不动。
- **不能挪的文件夹**：用户目录、盘符根目录和它们上面的；Claude Code、Codex、Antigravity 和回响备份放数据的地方（包括包着它们的文件夹）。跨盘挪文件夹要先在资源管理器里挪好，再用 `ech mv` 只挪会话。

---

## 自动采集的会话与提交来源

| 内容 | 本机读取位置 | 备份写入位置 |
|---|---|---|
| **Claude Code** | `%USERPROFILE%\.claude\projects`（设置 `CLAUDE_CONFIG_DIR` 时优先用其下的 `projects`） | `<备份路径>\<电脑名>\claude\projects\` |
| **Codex** | `%USERPROFILE%\.codex` 下的 `sessions`、`archived_sessions` | `<备份路径>\<电脑名>\codex\sessions\` |
| **Antigravity** | 自动合并 `%USERPROFILE%\.gemini\antigravity-cli`（CLI 优先）与 `%USERPROFILE%\.gemini\antigravity`（桌面/IDE） | `<备份路径>\<电脑名>\antigravity\sessions\` + `session_index.jsonl`（原生格式，与 Mac 回响 `v0.21.1` 完全一致） |
| **Git 提交记录** | 本机会话涉及的 Git 仓库近半年非合并提交（只读，说明自动脱敏） | `<备份路径>\<电脑名>\git\<仓库根前12位>.json` |

---

## 配置文件说明

配置文件位于 `%LOCALAPPDATA%\回响\设置.json`（本地索引 `索引.sqlite`、提交缓存 `提交记录缓存.json` 与后台日志 `同步日志.log` 也在同一目录下，不放同步盘）：

```json
{
  "root": "D:\\EchoBackup",
  "sources": [
    {"kind": "claude", "dir": "C:\\Users\\me\\.claude\\projects", "computer": "办公室电脑", "source": "claude-win"},
    {"kind": "codex", "dir": "C:\\Users\\me\\.codex", "computer": "办公室电脑", "source": "codex-win"},
    {"kind": "antigravity", "dir": "", "computer": "办公室电脑", "source": "antigravity"}
  ],
  "pathMap": [
    {"win": "D:/iCloudDrive/Desktop", "mac": "/Users/me/Desktop"}
  ],
  "launcher": "claude",
  "defaultCwd": "C:\\Users\\me"
}
```

- `root`：备份根目录（放各台电脑备份文件夹的那一级），也可通过环境变量 `ECH_ROOT` 临时覆盖。
- `sources`：本机要导出的会话来源与对应电脑目录名（支持配置多套 Claude 或 Antigravity 目录）。
- `pathMap`：Windows 与 Mac 跨设备同步时的工作目录映射（纯 Windows 使用时可留空）。
- `launcher`：`ech resume` 生成的 Claude Code 启动命令。
- `defaultCwd`：未选择工作区的 Antigravity 对话默认归属目录。

---

## 从源码编译

需要 Go 1.24+（见 `go.mod`），无需 C 编译器（SQLite 使用纯 Go 实现 `modernc.org/sqlite`）：

```powershell
go test ./...
go build -ldflags "-s -w" -o ech.exe .
```

### 源码结构

| 文件 | 职责 |
|---|---|
| `main.go` | 命令注册表、帮助文本、程序入口 |
| `config.go` | 配置读写、备份路径探测、跨平台路径映射 |
| `parse.go` | Claude Code / Codex 会话解析（与原版回响显示规则一致） |
| `antigravity.go` | Antigravity 原生格式备份、元数据聚合（`session_index.jsonl`）与会话解析（对齐 Echo v0.21.1） |
| `logic.go` | 索引文本抽取、会话分段、Git 提交与版本号提取、项目名归类 |
| `index.go` | 备份目录扫描、本地 SQLite FTS5 全文索引与查询 |
| `branch.go` | 分支续聊（`ech context <会话> <轮次>`）与分支会话后续内容屏蔽 |
| `gitlog.go` | 本机 Git 仓库近半年提交记录导出（`git/*.json`）与跨端提交合并 |
| `skill.go` + `skill/SKILL.md` | 内置最新版 `ech` Skill 与 `ech install-skill` 一键安装/版本提醒 |
| `cli.go` | `search`、`list`、`segments`、`read`、`context`、`resume`、`backup`、`config` 实现 |
| `export.go` | 增量导出 Claude Code、Codex、Antigravity 会话 |
| `mv.go` | `ech mv`：改名或移动文件夹，会话、记忆、备份和移动记录跟着更新 |
| `watch.go` | `ech watch` 后台监听与 `ech install` 安装/计划任务注册 |
| `console.go` | Windows 终端 UTF-8 / PowerShell 管道编码适配 |

---

## 致谢

本项目由衷致谢原版 **[回响（Echo）](https://github.com/cyanext/Echo)** 及其自带的 `ech` 命令行工具：

- `ech-win` 是原版 `ech` 在 Windows 平台下的 Go 语言移植与扩展实现；
- 备份目录规范、会话解析与分段逻辑、`git/*.json` 提交记录格式、分支续聊机制及命令行参数设计均源自原版 [Echo](https://github.com/cyanext/Echo)，使得 Windows 与 Mac 端的历史会话能够无缝共享与检索。

感谢原作者打造了如此克制而实用的工具！
