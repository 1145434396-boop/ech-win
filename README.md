# ech-win

Windows 下的 AI 编程会话备份与检索命令行工具（Go 单文件，约 8 MB，零依赖）。

自动把本机的 **Claude Code**、**Codex**、**Antigravity** 对话记录增量导出到你指定的本地文件夹或任意同步盘（iCloud / OneDrive / 群晖 Drive 等），并提供本地 SQLite 全文索引，支持秒级检索、分段阅读、跨会话续聊和按时间段出周报。

备份目录结构、消息解析规则和命令行参数与 Mac 版 **[回响（Echo）](https://github.com/cyanext/Echo)** 自带的 `ech` 完全兼容：
- 备份路径指到本地文件夹（如 `D:\EchoBackup`），即可纯本地使用；
- 备份路径指到 iCloud 或其他同步盘，即可与 Mac 端的「回响」双向互通。

> 详细图文版安装与使用指引见仓库内的 [`ech-win使用说明.html`](./ech-win使用说明.html)（下载后直接用浏览器打开）。

---

## 核心特性

- **单文件零依赖**：编译产物就是一个 `ech.exe`，不需要安装 Go、Python 或任何运行库。
- **后台无感自动备份**：`ech install` 会注册计划任务 `EchoRealtimeSync`，开机后静默运行 `ech watch`，本机会话停笔 15 秒后自动增量导出并更新索引。
- **自定义备份路径**：支持任意本地目录或同步盘目录，路径不存在时自动创建。
- **秒级全文检索与续聊**：支持关键词组合搜索、按日期/项目/客户端筛选、提取阶段上下文续接新会话、按时间汇总消息数/Token/Git 提交记录。
- **改名、挪文件夹不丢会话**：`ech mv` 给开过会话的文件夹改名或挪位置，Claude Code、Codex 的会话和 Claude 记忆跟着过去，改完在新文件夹里 `--resume` 照样接得上。
- **支持 AI 自动调用**：配合 `ech` Skill，可直接在 Claude Code / Codex / Antigravity 对话中让 AI 自动检索你的历史会话。

---

## 快速安装

前往 [Releases](https://github.com/1145434396-boop/ech-win/releases) 下载最新版本的 `ech-win-v*.zip`（或单独下载 `ech.exe`），解压后在 `ech.exe` 所在目录打开终端执行：

### 1. 自定义本地备份路径（目录不存在会自动新建）

```powershell
.\ech.exe install --root D:\EchoBackup
```

也可以同时指定本机在备份中的电脑名称（默认取 Windows 计算机名）：

```powershell
.\ech.exe install --root D:\EchoBackup --name 办公室电脑
```

### 2. 使用 iCloud / OneDrive / 群晖 Drive 等同步盘

```powershell
.\ech.exe install --root "D:\iCloudDrive\回响备份"
```

> 如果电脑上已通过 iCloud 同步了 Mac 版「回响」默认的「回响备份」目录，直接运行 `.\ech.exe install` 即可自动识别。

### 3. 验证安装

`install` 会自动完成：
- 将 `ech.exe` 安装到 `%USERPROFILE%\.local\bin\ech.exe` 并写入用户 `PATH`
- 将配置保存到 `%LOCALAPPDATA%\回响\设置.json`
- 注册并启动后台自动备份计划任务 `EchoRealtimeSync`（启动时自动完成首次备份和建索引）

**重新打开一个终端窗口**，运行以下命令验证：

```powershell
ech config
ech list --since 7d
```

---

## 常用命令

| 要做的事 | 命令示例 |
|---|---|
| 按关键词搜历史对话 | `ech find "部署 流程"`，再用 `ech read <引用>` 读原文 |
| 按日期/项目/工具筛选 | `ech find 方案 --since 7d --project 官网 --app claude` |
| 查看会话全部分段 | `ech segs ce57ce36` |
| 提取上下文给新会话续聊 | `ech context ce57ce36` |
| 获取原会话恢复命令 | `ech resume ce57ce36` |
| 列出最近 7 天会话总览 | `ech list --since 7d` |
| 按日期出周报（含分段详情） | `ech list --since 2026-11-16 --until 2026-11-22 --detail` |
| 给开过会话的文件夹改名或挪位置 | `ech mv <旧路径> <新路径> --dry-run` 先预览，去掉 `--dry-run` 执行 |
| 立刻手动备份并更新索引 | `ech backup` |
| 查看或修改备份路径/电脑名 | `ech config` / `ech config --root <路径>` / `ech config --name <名字>` |
| 查看全部命令与参数 | `ech help`、`ech schema` |

- 日期支持 `2026-11-16`、`11-16`（今年）或 `7d`（最近 7 天，含今天），按北京时间统计。
- 所有查询命令均可加 `--json` 输出 JSON。

---

## 改名或移动文件夹：`ech mv`

Claude Code 按文件夹路径存会话（`<配置目录>\projects\<路径编码>\`），记忆也按同样的路径归类。在资源管理器里直接给文件夹改名，新文件夹里就找不到以前的会话，`--resume` 也接不上。`ech mv` 改名的同时把会话和记忆一起挪到新路径下：

```powershell
ech mv "D:\work\客户A" "D:\work\02 客户A" --dry-run   # 先看会挪几个会话、几份记忆、哪些不挪
ech mv "D:\work\客户A" "D:\work\02 客户A"             # 执行
```

- **会跟着挪的**：Claude Code 的会话（纯净版配置目录和默认的 `~\.claude` 都算）、子代理记录、Claude 记忆；Codex 的会话只改 `~\.codex\state_5.sqlite` 里记的文件夹，改前先把整个库备份到 `%LOCALAPPDATA%\回响\Codex 数据库备份`（留最近 10 份）。会话文件内容一行不改。
- **备份跟着更新**：备份里的会话挪到新文件夹下，并写进 `<备份路径>\<电脑名>\claude\移动记录.json`，Mac 版回响和 `ech list`、`ech resume` 都按新文件夹显示。
- **新路径是已有的文件夹**时挪进它里面；**旧路径已经不在**（在资源管理器里改过了）时只挪会话。
- **不挪的情况**：2 分钟内还在写、或正在 Claude 里开着的会话（挪文件夹时有这样的会话就整个不动）；记忆在新位置有同名文件时不覆盖，列出来由你处理；对不上唯一文件夹的记忆不动。
- **不能挪的文件夹**：用户目录、盘符根目录和它们上面的；Claude Code、Codex、Antigravity 和回响备份放数据的地方（包括包着它们的文件夹）。跨盘挪文件夹要先在资源管理器里挪好，再用 `ech mv` 只挪会话。
- 文件夹被资源管理器、编辑器或终端开着时 Windows 不让改名，关掉后再试，这时文件夹和会话都不会动。

---

## 自动采集的会话来源

| AI 工具 | 本机读取位置 | 备份写入位置 |
|---|---|---|
| **Claude Code** | `%USERPROFILE%\.claude\projects`（设置 `CLAUDE_CONFIG_DIR` 时优先用其下的 `projects`） | `<备份路径>\<电脑名>\claude\projects\` |
| **Codex** | `%USERPROFILE%\.codex` 下的 `sessions`、`archived_sessions` | `<备份路径>\<电脑名>\codex\sessions\` |
| **Antigravity** | `%USERPROFILE%\.gemini\antigravity` | `<备份路径>\<电脑名>-Antigravity\claude\projects\`（为兼容 Mac 版回响仅识别 `claude/` 与 `codex/` 目录，转成 Claude 格式存放，标题前加 `[AG]`） |

---

## 配置文件说明

配置文件位于 `%LOCALAPPDATA%\回响\设置.json`（本地索引 `索引.sqlite` 与后台日志 `同步日志.log` 也在同一目录下，不放同步盘）：

```json
{
  "root": "D:\\EchoBackup",
  "sources": [
    {"kind": "claude", "dir": "C:\\Users\\me\\.claude\\projects", "computer": "我的电脑", "source": "claude-win"},
    {"kind": "codex", "dir": "C:\\Users\\me\\.codex", "computer": "我的电脑", "source": "codex-win"},
    {"kind": "antigravity", "dir": "C:\\Users\\me\\.gemini\\antigravity", "computer": "我的电脑-Antigravity", "source": "antigravity"}
  ],
  "pathMap": [
    {"win": "D:/iCloudDrive/Desktop", "mac": "/Users/me/Desktop"}
  ],
  "launcher": "claude",
  "defaultCwd": "C:\\Users\\me"
}
```

- `root`：备份根目录（放各台电脑备份文件夹的那一级），也可通过环境变量 `ECH_ROOT` 临时覆盖。
- `sources`：本机要导出的会话来源与对应电脑目录名。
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
| `parse.go` | Claude Code / Codex 会话解析（与原版回响显示规则保持一致） |
| `logic.go` | 索引文本抽取、会话分段、Git 提交与版本号提取、项目名归类 |
| `index.go` | 备份目录扫描、本地 SQLite FTS5 全文索引与查询 |
| `cli.go` | `find`、`list`、`segs`、`read`、`context`、`resume`、`backup`、`config` 实现 |
| `export.go` | 增量导出 Claude Code、Codex、Antigravity 会话 |
| `mv.go` | `ech mv`：改名或移动文件夹，会话、记忆、备份和移动记录跟着更新 |
| `watch.go` | `ech watch` 后台监听与 `ech install` 安装/计划任务注册 |
| `console.go` | Windows 终端 UTF-8 / PowerShell 管道编码适配 |

---

## 致谢

本项目由衷致谢原版 **[回响（Echo）](https://github.com/cyanext/Echo)** 及其自带的 `ech` 命令行工具：

- `ech-win` 是原版 `ech` 在 Windows 平台下的 Go 语言移植与扩展实现；
- 备份目录规范、会话解析与分段逻辑、`ech` 命令行交互及参数设计均源自原版 [Echo](https://github.com/cyanext/Echo)，使得 Windows 与 Mac 端的历史会话能够无缝共享与检索。

感谢原作者打造了如此克制而实用的工具！
