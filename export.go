package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 把本机的会话导出进回响备份：Claude Code 和 Codex 的会话只换工作目录（Windows 路径映射成 Mac 上同一个项目），
// Antigravity 按原生格式（<电脑名>/antigravity/sessions/*.jsonl + session_index.jsonl）备份，和 Mac 版回响 v0.21.1 完全一致

type stateEntry struct {
	Mtime   float64 `json:"mtime"`
	Size    int64   `json:"size"`
	OutPath string  `json:"out_path,omitempty"`
}

type stateFile struct {
	Files       map[string]stateEntry `json:"files"`
	LastSuccess string                `json:"lastSuccess"`
}

type logLine struct {
	App     string  `json:"app"`
	Source  string  `json:"source"`
	Failed  int     `json:"failed"`
	Files   int     `json:"files"`
	In      int64   `json:"in"`
	Out     int64   `json:"out"`
	Sec     float64 `json:"sec"`
	T       string  `json:"t"`
	Written int     `json:"written"`
}

type exportResult struct {
	Source           Source
	Checked, Written int
	OutBytes         int64
	Failed           []string
	Seconds          float64
}

func (s Source) outProjects() string {
	return filepath.Join(cfg.Root, s.Computer, "claude", "projects")
}
func (s Source) stateFile() string {
	sub := "claude"
	switch s.Kind {
	case "codex":
		sub = "codex"
	case "antigravity":
		sub = "antigravity"
	}
	return filepath.Join(cfg.Root, s.Computer, sub, "备份记录.json")
}
func (s Source) logFile() string { return filepath.Join(cfg.Root, s.Computer, "备份日志.jsonl") }

func loadState(p string) map[string]stateEntry {
	var s stateFile
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Files == nil {
		s.Files = map[string]stateEntry{}
	}
	return s.Files
}

func saveState(p string, files map[string]stateEntry) error {
	os.MkdirAll(filepath.Dir(p), 0o755)
	return writeInPlace(p, compactJSON(stateFile{Files: files, LastSuccess: time.Now().UTC().Format("2006-01-02T15:04:05Z")}))
}

// writeInPlace：直接原地覆写，不走临时文件改名（改名会触发 Windows iCloud 云盘「移动文件」确认弹窗）
func writeInPlace(p string, data []byte) error {
	os.MkdirAll(filepath.Dir(p), 0o755)
	return os.WriteFile(p, data, 0o644)
}

func appendLog(s Source, r exportResult, in int64) {
	app := "claude"
	switch s.Kind {
	case "codex":
		app = "codex"
	case "antigravity":
		app = "antigravity"
	}
	l := logLine{App: app, Source: s.Tag, Failed: len(r.Failed), Files: r.Checked, In: in, Out: r.OutBytes,
		Sec: math.Round(r.Seconds*100) / 100, T: time.Now().UTC().Format("2006-01-02T15:04:05Z"), Written: r.Written}
	f, err := os.OpenFile(s.logFile(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(compactJSON(l), '\n'))
}

func fileStamp(info os.FileInfo) float64 { return float64(info.ModTime().UnixNano()) / 1e9 }

func sameStamp(o stateEntry, info os.FileInfo) bool {
	return math.Abs(o.Mtime-fileStamp(info)) < 1e-3 && o.Size == info.Size()
}

var slugRe = regexp.MustCompile(`[^A-Za-z0-9]`)

// slugOf：和 Claude Code 给项目文件夹起名一样，字母数字以外都换成 -
func slugOf(p string) string { return slugRe.ReplaceAllString(p, "-") }

// MARK: Claude Code

// claudeFiles：projects 下的会话（<项目>/<会话>.jsonl）和子代理记录（<项目>/<会话>/subagents/agent-*.jsonl）
func claudeFiles(dir string) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && p != dir {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".jsonl") {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

var cwdKey = []byte(`"cwd":`)

// cwdField：一行 JSON 里的 "cwd":"…"（前面不是反斜杠：字符串里转义着写的不算），Claude Code 在顶层，Codex 在 payload 里
var cwdField = regexp.MustCompile(`(^|[^\\])"cwd":"((?:[^"\\]|\\.)*)"`)

// mapCwdLine：一行里的工作目录换成映射后的路径，其余原样。返回新行和第一个映射后的路径
func mapCwdLine(line []byte) ([]byte, string) {
	if !bytes.Contains(line, cwdKey) {
		return line, ""
	}
	first := ""
	out := cwdField.ReplaceAllFunc(line, func(m []byte) []byte {
		sm := cwdField.FindSubmatch(m)
		var v string
		if json.Unmarshal(append(append([]byte{'"'}, sm[2]...), '"'), &v) != nil || v == "" {
			return m
		}
		mapped := mapCwd(v)
		if first == "" {
			first = mapped
		}
		return append(append(append([]byte{}, sm[1]...), `"cwd":`...), compactJSON(mapped)...)
	})
	return out, first
}

func exportClaude(s Source) (exportResult, error) {
	t0 := time.Now()
	r := exportResult{Source: s}
	if !exists(s.Dir) {
		return r, nil
	}
	out := s.outProjects()
	os.MkdirAll(out, 0o755)
	state := loadState(s.stateFile())
	// ech mv 挪过的会话：会话文件里记的还是旧文件夹，备份按移动记录放到新文件夹下
	moved := loadMoved(filepath.Join(cfg.Root, s.Computer, "claude", "移动记录.json"))
	var in int64
	for _, src := range claudeFiles(s.Dir) {
		info, err := os.Stat(src)
		if err != nil || info.Size() == 0 {
			continue
		}
		r.Checked++
		rel, _ := filepath.Rel(s.Dir, src)
		rel = filepath.ToSlash(rel)
		parts := strings.SplitN(rel, "/", 2) // 项目文件夹 / 余下的路径
		if len(parts) != 2 {
			continue
		}
		var lines [][]byte
		mapped := ""
		old, had := state[rel]
		// 没变、输出也在：跳过（输出位置要和现在的规则一致，旧版把子代理记录平铺到项目文件夹下的，挪回原位）
		if had && sameStamp(old, info) && old.OutPath != "" && strings.HasSuffix(old.OutPath, filepath.FromSlash(parts[1])) && exists(old.OutPath) {
			continue
		}
		err = eachLine(src, func(b []byte, _ int) error {
			if len(b) == 0 {
				return nil
			}
			nl, m := mapCwdLine(b)
			if mapped == "" && m != "" {
				mapped = m
			}
			lines = append(lines, append([]byte{}, nl...))
			return nil
		})
		if err != nil {
			r.Failed = append(r.Failed, rel+"："+err.Error())
			continue
		}
		if len(lines) == 0 {
			continue
		}
		slug := parts[0]
		if mapped != "" {
			slug = slugOf(mapped)
		}
		if m := moved[strings.TrimSuffix(strings.SplitN(parts[1], "/", 2)[0], ".jsonl")]; m != "" {
			slug = slugOf(m)
		}
		outPath := filepath.Join(out, slug, filepath.FromSlash(parts[1]))
		if had && sameStamp(old, info) && old.OutPath == outPath && exists(outPath) {
			continue
		}
		data := append(bytes.Join(lines, []byte("\n")), '\n')
		if err := writeInPlace(outPath, data); err != nil {
			r.Failed = append(r.Failed, rel+"："+err.Error())
			continue
		}
		// 旧位置的输出（旧版平铺的子代理记录、项目文件夹换了的）删掉，免得回响里多出一份
		if had && old.OutPath != "" && old.OutPath != outPath && strings.HasPrefix(old.OutPath, out) {
			os.Remove(old.OutPath)
		}
		in += info.Size()
		r.OutBytes += int64(len(data))
		r.Written++
		state[rel] = stateEntry{Mtime: fileStamp(info), Size: info.Size(), OutPath: outPath}
	}
	if err := saveState(s.stateFile(), state); err != nil {
		return r, err
	}
	r.Seconds = time.Since(t0).Seconds()
	if r.Written > 0 {
		appendLog(s, r, in)
	}
	return r, nil
}

// MARK: Codex

// codexFile：一个要导出的 Codex 文件和它在备份里的位置（codex/ 下）
type codexFile struct{ src, rel string }

var rolloutDate = regexp.MustCompile(`^rollout-(\d{4})-(\d{2})-(\d{2})T`)

// codexFiles：sessions 下的会话照原样的日期文件夹放；archived_sessions 里的按文件名里的日期放回 sessions/年/月/日（和 Mac 版回响一样）；
// 再加上会话名索引 session_index.jsonl
func codexFiles(dir string) []codexFile {
	var out []codexFile
	sess := filepath.Join(dir, "sessions")
	filepath.WalkDir(sess, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".jsonl") {
			rel, _ := filepath.Rel(sess, p)
			out = append(out, codexFile{p, "sessions/" + filepath.ToSlash(rel)})
		}
		return nil
	})
	for _, e := range listDir(filepath.Join(dir, "archived_sessions")) {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		rel := "sessions/archived/" + name
		if m := rolloutDate.FindStringSubmatch(name); m != nil {
			rel = "sessions/" + m[1] + "/" + m[2] + "/" + m[3] + "/" + name
		}
		out = append(out, codexFile{filepath.Join(dir, "archived_sessions", name), rel})
	}
	if p := filepath.Join(dir, "session_index.jsonl"); exists(p) {
		out = append(out, codexFile{p, "session_index.jsonl"})
	}
	return out
}

func exportCodex(s Source) (exportResult, error) {
	t0 := time.Now()
	r := exportResult{Source: s}
	out := filepath.Join(cfg.Root, s.Computer, "codex")
	statePath := filepath.Join(out, "备份记录.json")
	state := loadState(statePath)
	var in int64
	for _, f := range codexFiles(s.Dir) {
		info, err := os.Stat(f.src)
		if err != nil || info.Size() == 0 {
			continue
		}
		if f.rel != "session_index.jsonl" {
			r.Checked++
		}
		outPath := filepath.Join(out, filepath.FromSlash(f.rel))
		if o, ok := state[f.rel]; ok && sameStamp(o, info) && exists(outPath) {
			continue
		}
		var lines [][]byte
		err = eachLine(f.src, func(b []byte, _ int) error {
			if len(b) > 0 {
				nl, _ := mapCwdLine(b)
				lines = append(lines, append([]byte{}, nl...))
			}
			return nil
		})
		if err != nil {
			r.Failed = append(r.Failed, f.rel+"："+err.Error())
			continue
		}
		data := append(bytes.Join(lines, []byte("\n")), '\n')
		if err := writeInPlace(outPath, data); err != nil {
			r.Failed = append(r.Failed, f.rel+"："+err.Error())
			continue
		}
		in += info.Size()
		r.OutBytes += int64(len(data))
		r.Written++
		state[f.rel] = stateEntry{Mtime: fileStamp(info), Size: info.Size()}
	}
	if err := saveState(statePath, state); err != nil {
		return r, err
	}
	r.Seconds = time.Since(t0).Seconds()
	if r.Written > 0 {
		appendLog(s, r, in)
	}
	return r, nil
}

func agTranscript(cdir string) string {
	logs := filepath.Join(cdir, ".system_generated", "logs")
	if p := filepath.Join(logs, "transcript_full.jsonl"); exists(p) {
		return p
	}
	if p := filepath.Join(logs, "transcript.jsonl"); exists(p) {
		return p
	}
	return ""
}

func exportSource(s Source) (exportResult, error) {
	if cfg.Root == "" || !exists(cfg.Root) {
		return exportResult{Source: s}, failf("找不到回响备份文件夹：在 " + configPath() + " 里写上 root，或设置环境变量 ECH_ROOT")
	}
	switch s.Kind {
	case "claude":
		return exportClaude(s)
	case "antigravity":
		return exportAG(s)
	case "codex":
		return exportCodex(s)
	}
	return exportResult{Source: s}, failf("不认识的来源类型「" + s.Kind + "」")
}

func (r exportResult) text() string {
	name := map[string]string{"claude": "Claude Code", "codex": "Codex", "antigravity": "Antigravity"}[r.Source.Kind]
	s := fmt.Sprintf("%s → %s：检查 %d 个会话，导出 %d 个（%d KB），%.1f 秒", name, r.Source.Computer, r.Checked, r.Written, r.OutBytes/1024, r.Seconds)
	for i, f := range r.Failed {
		if i >= 5 {
			break
		}
		s += "\n  导出失败：" + f
	}
	return s
}

// MARK: 上次导出之后又有新内容的

type pendingItem struct {
	SID      string
	Computer string
	Changed  time.Time
}

func pending() []pendingItem {
	var out []pendingItem
	for _, s := range cfg.Sources {
		state := loadState(s.stateFile())
		switch s.Kind {
		case "claude":
			for _, src := range claudeFiles(s.Dir) {
				rel, _ := filepath.Rel(s.Dir, src)
				rel = filepath.ToSlash(rel)
				if strings.Count(rel, "/") != 1 {
					continue
				}
				info, err := os.Stat(src)
				if err != nil || info.Size() == 0 {
					continue
				}
				if o, ok := state[rel]; !ok || !sameStamp(o, info) {
					out = append(out, pendingItem{strings.TrimSuffix(filepath.Base(src), ".jsonl"), s.Computer, info.ModTime()})
				}
			}
		case "codex":
			cstate := loadState(filepath.Join(cfg.Root, s.Computer, "codex", "备份记录.json"))
			for _, f := range codexFiles(s.Dir) {
				info, err := os.Stat(f.src)
				if err != nil || info.Size() == 0 || f.rel == "session_index.jsonl" {
					continue
				}
				if o, ok := cstate[f.rel]; !ok || !sameStamp(o, info) {
					out = append(out, pendingItem{sessionIDOf(f.src), s.Computer, info.ModTime()})
				}
			}
		case "antigravity":
			seen := map[string]bool{}
			for _, root := range agRoots(s.Dir) {
				brain := filepath.Join(root, "brain")
				for _, e := range listDir(brain) {
					cid := e.Name()
					if !e.IsDir() || seen[cid] {
						continue
					}
					src := agTranscript(filepath.Join(brain, cid))
					if src == "" {
						continue
					}
					seen[cid] = true
					info, err := os.Stat(src)
					if err != nil || info.Size() == 0 {
						continue
					}
					rel := "brain/" + cid + "/.system_generated/logs/transcript_full.jsonl"
					if o, ok := state[rel]; !ok || !sameStamp(o, info) {
						out = append(out, pendingItem{cid, s.Computer, info.ModTime()})
					}
				}
			}
		}
	}
	return out
}
