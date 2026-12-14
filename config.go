package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// 设置：%LOCALAPPDATA%\回响\设置.json。写了的项照写的用；没写的按本机情况自动找，
// 找到的备份位置记进设置文件（下次不用再找），ech install 把全部记下（开机自启以 SYSTEM 身份运行时照它找）

// Source 是本机要导出进回响备份的一个来源
type Source struct {
	Kind     string `json:"kind"`     // claude | codex | antigravity
	Dir      string `json:"dir"`      // claude：projects 目录；codex：~/.codex；antigravity：~/.gemini/antigravity
	Computer string `json:"computer"` // 写到备份里哪个电脑文件夹
	Tag      string `json:"source"`   // 备份日志里的 source
}

// PathMap：本机的一个文件夹在 Mac 上是哪个文件夹。会话的工作目录按它换成 Mac 路径，回响里两台电脑的同一个项目归到一起
type PathMap struct {
	Win string `json:"win"`
	Mac string `json:"mac"`
}

type Config struct {
	Root     string    `json:"root,omitempty"`     // 回响备份位置（放各台电脑文件夹的那一级）
	Sources  []Source  `json:"sources,omitempty"`  // 本机要导出的来源
	PathMap  []PathMap `json:"pathMap,omitempty"`  // 路径映射，按先后取第一个对上的
	Launcher string    `json:"launcher,omitempty"` // 恢复命令里启动 Claude Code 的程序
	// DefaultCwd：没有工作区的对话（Antigravity 不选文件夹时）算在哪个文件夹，没写时是本机的用户目录
	DefaultCwd string `json:"defaultCwd,omitempty"`
}

// home：用哪个用户的目录。计划任务以 SYSTEM 身份运行时用 --home 指定（SYSTEM 自己的家目录里没有会话）
var home string
var cfg Config

func setup(homeArg string) {
	home = homeArg
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cfg = loadConfig()
}

// supportDir：本机的索引、设置、同步日志，不放 iCloud。在 home 的 AppData\Local\回响 下
func supportDir() string {
	d := filepath.Join(home, "AppData", "Local", "回响")
	os.MkdirAll(d, 0o755)
	return d
}

func configPath() string { return filepath.Join(supportDir(), "设置.json") }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// MARK: 找备份位置

// isComputerDir：一台电脑的备份文件夹（有备份日志，或 claude/、codex/、antigravity/ 里有备份记录）
func isComputerDir(p string) bool {
	return exists(filepath.Join(p, "备份日志.jsonl")) ||
		exists(filepath.Join(p, "claude", "备份记录.json")) ||
		exists(filepath.Join(p, "codex", "备份记录.json")) ||
		exists(filepath.Join(p, "antigravity", "备份记录.json")) ||
		exists(filepath.Join(p, "antigravity", "session_index.jsonl"))
}

// icloudRoots：本机的 iCloud 云盘文件夹（iCloud for Windows 默认在 %USERPROFILE%\iCloudDrive，也常被挪到别的盘）
func icloudRoots() []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		k := strings.ToLower(filepath.Clean(p))
		if !seen[k] && isDir(p) {
			seen[k] = true
			out = append(out, p)
		}
	}
	// 有的装法外面还套一层同名文件夹（D:\iCloudDrive\iCloudDrive）：有里层时只算里层
	try := func(p string) {
		if inner := filepath.Join(p, "iCloudDrive"); isDir(inner) {
			add(inner)
		} else {
			add(p)
		}
	}
	try(filepath.Join(home, "iCloudDrive"))
	for c := 'C'; c <= 'Z'; c++ {
		d := string(c) + `:\`
		try(filepath.Join(d, "iCloudDrive"))
		try(filepath.Join(d, "iCloud", "iCloudDrive"))
	}
	return out
}

var icloudOnce sync.Once
var icloudList []string

// icloudRootsCached：分项目时每行都要用，只找一次
func icloudRootsCached() []string {
	icloudOnce.Do(func() {
		if home != "" {
			icloudList = icloudRoots()
		}
	})
	return icloudList
}

// findRoot：先看回响默认的位置（iCloud 云盘/回响备份、Echo Backup），再在 iCloud 云盘里往下找几层，
// 找到一台电脑的备份文件夹，它的上一级就是备份位置
func findRoot() string {
	roots := icloudRoots()
	for _, r := range roots {
		for _, name := range []string{"回响备份", "Echo Backup"} {
			if p := filepath.Join(r, name); isDir(p) {
				return p
			}
		}
	}
	type item struct {
		p     string
		depth int
	}
	var queue []item
	for _, r := range roots {
		queue = append(queue, item{r, 0})
	}
	visited := 0
	for len(queue) > 0 && visited < 5000 {
		x := queue[0]
		queue = queue[1:]
		visited++
		for _, e := range listDir(x.p) {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(x.p, e.Name())
			if isComputerDir(p) {
				return x.p
			}
			if x.depth < 4 && e.Name() != "node_modules" {
				queue = append(queue, item{p, x.depth + 1})
			}
		}
	}
	return ""
}

// macHome：Mac 上的家目录，从 Mac 备份里的项目文件夹名（-Users-名字-…）看出来
func macHome(root string) string {
	n := map[string]int{}
	for _, c := range listDir(root) {
		for _, p := range listDir(filepath.Join(root, c.Name(), "claude", "projects")) {
			if s := p.Name(); strings.HasPrefix(s, "-Users-") {
				name := strings.SplitN(strings.TrimPrefix(s, "-Users-"), "-", 2)[0]
				if name != "" {
					n[name]++
				}
			}
		}
	}
	best := ""
	for k, v := range n {
		if best == "" || v > n[best] || (v == n[best] && k < best) {
			best = k
		}
	}
	if best == "" {
		return ""
	}
	return "/Users/" + best
}

// defaultPathMap：iCloud 云盘里的文件夹在 Mac 上的位置（开了「桌面与文稿」同步时桌面、文稿在家目录下）
func defaultPathMap(root string) []PathMap {
	mh := macHome(root)
	if mh == "" {
		return nil
	}
	var out []PathMap
	for _, r := range icloudRoots() {
		w := filepath.ToSlash(r)
		out = append(out,
			PathMap{w + "/Desktop", mh + "/Desktop"},
			PathMap{w + "/Documents", mh + "/Documents"},
			PathMap{w, mh + "/Library/Mobile Documents/com~apple~CloudDocs"})
	}
	return out
}

func computerName() string {
	if n := os.Getenv("COMPUTERNAME"); n != "" {
		return n
	}
	n, _ := os.Hostname()
	if n == "" {
		return "Windows"
	}
	return n
}

func defaultSources() []Source {
	name := computerName()
	var out []Source
	claude := filepath.Join(home, ".claude", "projects")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" && isDir(filepath.Join(d, "projects")) {
		claude = filepath.Join(d, "projects")
	}
	if isDir(claude) {
		out = append(out, Source{Kind: "claude", Dir: claude, Computer: name, Tag: "claude-win"})
	}
	if codex := filepath.Join(home, ".codex"); isDir(filepath.Join(codex, "sessions")) || isDir(filepath.Join(codex, "archived_sessions")) {
		out = append(out, Source{Kind: "codex", Dir: codex, Computer: name, Tag: "codex-win"})
	}
	// Antigravity：原生格式放在 antigravity/ 下，默认自动合并 ~/.gemini/antigravity-cli（CLI 优先）与 ~/.gemini/antigravity
	if len(agRoots("")) > 0 {
		out = append(out, Source{Kind: "antigravity", Dir: "", Computer: name, Tag: "antigravity"})
	}
	return out
}

func defaultLauncher() string {
	return "claude"
}

func readConfigFile() (Config, bool) {
	var c Config
	b, err := os.ReadFile(configPath())
	if err != nil {
		return c, false
	}
	return c, json.Unmarshal(b, &c) == nil
}

func saveConfig(c Config) error {
	return os.WriteFile(configPath(), []byte(toJSON(c)+"\n"), 0o644)
}

// loadConfig：设置文件里写了的照写的用，没写的自动找；ECH_ROOT 环境变量优先。自动找到的备份位置记进设置文件
func loadConfig() Config {
	file, _ := readConfigFile()
	c := file
	if r := os.Getenv("ECH_ROOT"); r != "" {
		c.Root = r
	} else if c.Root == "" {
		if c.Root = findRoot(); c.Root != "" {
			file.Root = c.Root
			saveConfig(file)
		}
	}
	if c.Sources == nil {
		c.Sources = defaultSources()
	}
	if c.PathMap == nil && c.Root != "" {
		c.PathMap = defaultPathMap(c.Root)
	}
	if c.Launcher == "" {
		c.Launcher = defaultLauncher()
	}
	if c.DefaultCwd == "" {
		c.DefaultCwd = home
	}
	// 长的在前：映射先对最具体的文件夹
	sort.SliceStable(c.PathMap, func(i, j int) bool { return len(c.PathMap[i].Win) > len(c.PathMap[j].Win) })
	return c
}

func localComputers() map[string]Source {
	out := map[string]Source{}
	for _, s := range cfg.Sources {
		if _, ok := out[s.Computer]; !ok || s.Kind == "claude" {
			out[s.Computer] = s
		}
	}
	return out
}

func normWin(p string) string { return strings.TrimRight(strings.ReplaceAll(p, `\`, "/"), "/") }

// mapCwd：Windows 路径换成 Mac 上同一个文件夹的路径（对不上的照原样，斜杠换成 /）。空的不换
func mapCwd(raw string) string {
	if raw == "" {
		return ""
	}
	norm := normWin(raw)
	low := strings.ToLower(norm)
	for _, m := range cfg.PathMap {
		w := strings.ToLower(normWin(m.Win))
		if low == w {
			return m.Mac
		}
		if strings.HasPrefix(low, w+"/") {
			return m.Mac + norm[len(w):]
		}
	}
	return norm
}

// unmapCwd：Mac 路径换回本机的路径（恢复命令与 Git 扫描用）：先找完整存在的路径，再退而求其次找父目录存在的路径
func unmapCwd(p string) string {
	for _, m := range cfg.PathMap {
		if p == m.Mac || strings.HasPrefix(p, m.Mac+"/") {
			cand := filepath.FromSlash(normWin(m.Win) + p[len(m.Mac):])
			if exists(cand) {
				return cand
			}
		}
	}
	for _, m := range cfg.PathMap {
		if p == m.Mac || strings.HasPrefix(p, m.Mac+"/") {
			cand := filepath.FromSlash(normWin(m.Win) + p[len(m.Mac):])
			if exists(filepath.Dir(cand)) {
				return cand
			}
		}
	}
	return filepath.FromSlash(p)
}

// unmapAllCwds：同一 Mac 路径对应多条 PathMap 时（例如 iCloud 目录和本地代码目录），返回所有本机存在的路径
func unmapAllCwds(p string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(cand string) {
		c := filepath.Clean(cand)
		k := strings.ToLower(c)
		if !seen[k] && exists(c) {
			seen[k] = true
			out = append(out, c)
		}
	}
	for _, m := range cfg.PathMap {
		if p == m.Mac || strings.HasPrefix(p, m.Mac+"/") {
			add(filepath.FromSlash(normWin(m.Win) + p[len(m.Mac):]))
		}
	}
	if len(out) == 0 {
		if c := filepath.FromSlash(p); exists(c) {
			out = append(out, filepath.Clean(c))
		}
	}
	return out
}
