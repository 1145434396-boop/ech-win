package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// 提交记录进备份：每次备份时只读地读本机仓库最近半年的提交记录，写进 <备份路径>\<电脑名>\git\<仓库根前12位>.json；
// 格式与 Mac 版回响（EchoGitLog.swift）完全一致：
//   - Mac 版回响的总览和 ech list 能直接读到 Windows 电脑上提交、Mac 还没拉取的记录；
//   - Windows 的 ech list 也会读取各台电脑的 git/*.json，补全另一台电脑或本机仓库的提交信息。

type GitLogItem struct {
	A int      `json:"a"`
	D string   `json:"d"`
	F []string `json:"f"`
	H string   `json:"h"`
	R int      `json:"r"`
	S string   `json:"s"`
}

type GitLogRecord struct {
	Commits []GitLogItem `json:"commits"`
	Path    string       `json:"path"`
	Project string       `json:"project"`
	Root    string       `json:"root"`
	Updated string       `json:"updated"`
}

type gitLogEntry struct {
	Computer string
	Record   GitLogRecord
}

var (
	gitExeOnce sync.Once
	gitExePath string
)

func findGit() string {
	gitExeOnce.Do(func() {
		if p, err := exec.LookPath("git"); err == nil {
			gitExePath = p
		}
	})
	return gitExePath
}

// runGit：只读执行 git 命令，不弹控制台窗口，出错返回空
func runGit(args ...string) string {
	g := findGit()
	if g == "" {
		return ""
	}
	cmd := exec.Command(g, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return ""
	}
	return out.String()
}

// halfYearAgo：最近半年的起始日期（本地/北京时间）
func halfYearAgo(now time.Time) string {
	return now.In(bjZone).AddDate(0, -6, 0).Format("2006-01-02")
}

// gitRepoRoot：仓库的身份（HEAD 能追到的根提交里字典序最小的）；空仓库返回空
func gitRepoRoot(repo string) string {
	out := runGit("-C", repo, "rev-list", "--max-parents=0", "HEAD")
	var roots []string
	for _, l := range strings.Split(out, "\n") {
		if s := trim(l); s != "" {
			roots = append(roots, s)
		}
	}
	if len(roots) == 0 {
		return ""
	}
	sort.Strings(roots)
	return roots[0]
}

// gitLogOutput：读取仓库自 since 起（含当天 0 点）的非合并提交，只读
func gitLogOutput(repo, since string) string {
	return runGit("-c", "core.quotePath=false", "-C", repo, "log", "--all", "--no-merges",
		"--since="+since+" 00:00:00", "--date=iso-strict", "--pretty=format:%x1e%H%x1f%aI%x1f%s", "--numstat")
}

// parseGitLog：解析 git log --numstat 输出
func parseGitLog(raw string) []GitLogItem {
	var out []GitLogItem
	seen := map[string]bool{}
	for _, rec := range strings.Split(raw, "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		var lines []string
		for _, l := range strings.Split(rec, "\n") {
			l = strings.TrimRight(l, "\r")
			if l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			continue
		}
		head := strings.Split(lines[0], "\x1f")
		if len(head) < 3 || head[0] == "" || seen[head[0]] {
			continue
		}
		seen[head[0]] = true
		item := GitLogItem{H: head[0], D: head[1], S: head[2], F: []string{}}
		for _, l := range lines[1:] {
			parts := strings.SplitN(l, "\t", 3)
			if len(parts) != 3 {
				continue
			}
			if a, err := strconv.Atoi(parts[0]); err == nil {
				item.A += a
			}
			if r, err := strconv.Atoi(parts[1]); err == nil {
				item.R += r
			}
			item.F = append(item.F, parts[2])
		}
		out = append(out, item)
	}
	return out
}

// 常见密钥/Token 打码（避免提交说明里带入敏感凭据）
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(sk-[a-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{16,}|AIza[0-9A-Za-z_-]{35})\b`),
	regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{20,}`),
}

func maskCommitSubject(s string) string {
	out := s
	for i, re := range secretPatterns {
		if i == 1 {
			out = re.ReplaceAllString(out, "${1}[已脱敏]")
		} else {
			out = re.ReplaceAllString(out, "[已脱敏]")
		}
	}
	return out
}

func isTempRepoPath(p string) bool {
	norm := strings.ToLower(strings.ReplaceAll(filepath.Clean(p), `\`, "/"))
	if t := strings.ToLower(strings.ReplaceAll(filepath.Clean(os.TempDir()), `\`, "/")); t != "" && strings.HasPrefix(norm+"/", strings.TrimRight(t, "/")+"/") {
		return true
	}
	for _, sub := range []string{"/appdata/local/temp/", "/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/"} {
		if strings.Contains(norm+"/", sub) {
			return true
		}
	}
	return false
}

// liveRepoDir：会话目录对应的本机真实目录；Mac 映射路径先换回 Windows 路径，分支工作区删掉后回退到主目录
func liveRepoDir(raw string) string {
	if raw == "" {
		return ""
	}
	p := raw
	if strings.HasPrefix(p, "/") {
		p = unmapCwd(p)
	}
	p = filepath.Clean(filepath.FromSlash(p))
	if isDir(p) {
		return p
	}
	norm := strings.ReplaceAll(p, `\`, "/")
	if idx := strings.Index(norm, "/.worktrees/"); idx > 0 {
		mainDir := filepath.FromSlash(norm[:idx])
		if isDir(mainDir) {
			return mainDir
		}
	}
	return ""
}

// reposBelow：目录本身不在仓库里时，往下找两层里的 git 仓库（跳过用户目录和盘符根目录）
func reposBelow(dir string) []string {
	clean := filepath.Clean(dir)
	if strings.EqualFold(clean, filepath.Clean(home)) || len(clean) <= 3 {
		return nil
	}
	kids := func(d string) []string {
		var out []string
		for _, e := range listDir(d) {
			if e.IsDir() {
				out = append(out, filepath.Join(d, e.Name()))
			}
		}
		return out
	}
	isRepo := func(d string) bool { return exists(filepath.Join(d, ".git")) }
	var out []string
	for _, k := range kids(clean) {
		if isRepo(k) {
			out = append(out, k)
			continue
		}
		for _, kk := range kids(k) {
			if isRepo(kk) {
				out = append(out, kk)
			}
		}
	}
	return out
}

// discoverGitRepos：从一批目录里并行找出全部 git 仓库主目录（worktree 归到主仓库）
func discoverGitRepos(dirs []string) []string {
	if findGit() == "" || len(dirs) == 0 {
		return nil
	}
	seenLive := map[string]bool{}
	var live []string
	for _, d := range dirs {
		if ld := liveRepoDir(d); ld != "" {
			k := strings.ToLower(ld)
			if !seenLive[k] {
				seenLive[k] = true
				live = append(live, ld)
			}
		}
	}
	sort.Strings(live)
	if len(live) == 0 {
		return nil
	}
	tops := make([][]string, len(live))
	var wg sync.WaitGroup
	ch := make(chan int, len(live))
	workers := min(runtime.NumCPU(), len(live))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				common := trim(runGit("-C", live[i], "rev-parse", "--path-format=absolute", "--git-common-dir"))
				commonNorm := strings.ReplaceAll(common, `\`, "/")
				if strings.HasSuffix(strings.ToLower(commonNorm), "/.git") {
					tops[i] = []string{filepath.Clean(filepath.FromSlash(commonNorm[:len(commonNorm)-5]))}
					continue
				}
				top := trim(runGit("-C", live[i], "rev-parse", "--show-toplevel"))
				if top != "" {
					tops[i] = []string{filepath.Clean(filepath.FromSlash(top))}
				} else {
					tops[i] = reposBelow(live[i])
				}
			}
		}()
	}
	for i := range live {
		ch <- i
	}
	close(ch)
	wg.Wait()

	seenRepo := map[string]bool{}
	var out []string
	for _, list := range tops {
		for _, r := range list {
			k := strings.ToLower(filepath.Clean(r))
			if !seenRepo[k] {
				seenRepo[k] = true
				out = append(out, filepath.Clean(r))
			}
		}
	}
	sort.Strings(out)
	return out
}

// primaryComputerName：写 git 提交记录归属的主电脑名（优先 claude，其次 codex，再其次第一个来源）
func primaryComputerName() string {
	for _, kind := range []string{"claude", "codex"} {
		for _, s := range cfg.Sources {
			if s.Kind == kind && s.Computer != "" {
				return s.Computer
			}
		}
	}
	if len(cfg.Sources) > 0 && cfg.Sources[0].Computer != "" {
		return cfg.Sources[0].Computer
	}
	return computerName()
}

// localRepoDirsFromIndex：从本机索引收集本机会话涉及的全部文件夹（会话 cwd + 提交所在目录）
func localRepoDirsFromIndex(db *sql.DB) []string {
	if db == nil {
		return nil
	}
	locals := localComputers()
	if len(locals) == 0 {
		return nil
	}
	var dirs []string
	rows, err := db.Query("SELECT id, computer, cwd, rawcwd FROM files WHERE hidden = 0")
	if err != nil {
		return nil
	}
	localFids := map[int64]bool{}
	for rows.Next() {
		var fid int64
		var comp, cwd, rawcwd string
		rows.Scan(&fid, &comp, &cwd, &rawcwd)
		if _, ok := locals[comp]; !ok {
			continue
		}
		localFids[fid] = true
		if rawcwd != "" {
			if strings.HasPrefix(rawcwd, "/") {
				dirs = append(dirs, unmapAllCwds(rawcwd)...)
			} else {
				dirs = append(dirs, rawcwd)
			}
		}
		if cwd != "" {
			if strings.HasPrefix(cwd, "/") {
				dirs = append(dirs, unmapAllCwds(cwd)...)
			} else {
				dirs = append(dirs, cwd)
			}
		}
	}
	rows.Close()

	crows, err := db.Query("SELECT DISTINCT fid, dir FROM commits WHERE dir <> ''")
	if err == nil {
		for crows.Next() {
			var fid int64
			var dir string
			crows.Scan(&fid, &dir)
			if localFids[fid] {
				if strings.HasPrefix(dir, "/") {
					dirs = append(dirs, unmapAllCwds(dir)...)
				} else {
					dirs = append(dirs, dir)
				}
			}
		}
		crows.Close()
	}
	return dirs
}

func gitLogCachePath() string { return filepath.Join(supportDir(), "提交记录缓存.json") }

// writeGitLogs：扫描 dirs 下的 git 仓库，将近半年提交写进 <computerDir>/git/<root前12位>.json；
// 未发生 ref 变化的仓库跳过重写。返回写入的仓库数
func writeGitLogs(dirs []string, computerDir string, now time.Time, keepTemp bool) int {
	if findGit() == "" || computerDir == "" {
		return 0
	}
	all := discoverGitRepos(dirs)
	var repos []string
	for _, r := range all {
		if keepTemp || !isTempRepoPath(r) {
			repos = append(repos, r)
		}
	}
	if len(repos) == 0 {
		return 0
	}
	since := halfYearAgo(now)

	type repoID struct {
		root string
		refs string
	}
	ids := make([]*repoID, len(repos))
	var wg sync.WaitGroup
	ch := make(chan int, len(repos))
	workers := min(runtime.NumCPU(), len(repos))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch {
				root := gitRepoRoot(repos[i])
				if root == "" {
					continue
				}
				refs := runGit("-C", repos[i], "rev-parse", "--all")
				ids[i] = &repoID{root: root, refs: refs}
			}
		}()
	}
	for i := range repos {
		ch <- i
	}
	close(ch)
	wg.Wait()

	type copyInfo struct {
		path string
		refs string
	}
	groups := map[string][]copyInfo{}
	for i, p := range repos {
		if ids[i] != nil {
			groups[ids[i].root] = append(groups[ids[i].root], copyInfo{path: p, refs: ids[i].refs})
		}
	}
	var roots []string
	for r := range groups {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	if len(roots) == 0 {
		return 0
	}

	cache := map[string]string{}
	if b, err := os.ReadFile(gitLogCachePath()); err == nil {
		json.Unmarshal(b, &cache)
	}

	gitDir := filepath.Join(computerDir, "git")
	os.MkdirAll(gitDir, 0o755)
	stamp := now.UTC().Format("2006-01-02T15:04:05Z")

	keys := make([]string, len(roots))
	wrote := make([]bool, len(roots))
	ch2 := make(chan int, len(roots))
	workers2 := min(runtime.NumCPU(), len(roots))
	for w := 0; w < workers2; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range ch2 {
				root := roots[i]
				copies := groups[root]
				sort.Slice(copies, func(a, b int) bool {
					if len(copies[a].path) != len(copies[b].path) {
						return len(copies[a].path) < len(copies[b].path)
					}
					return copies[a].path < copies[b].path
				})
				keyParts := []string{since, computerDir}
				for _, c := range copies {
					keyParts = append(keyParts, c.path+"\n"+c.refs)
				}
				key := strings.Join(keyParts, "\n")
				outPath := filepath.Join(gitDir, prefixRunes(root, 12)+".json")
				if cache[root] == key && exists(outPath) {
					keys[i] = key
					continue
				}
				var fresh []GitLogItem
				have := map[string]bool{}
				for _, c := range copies {
					for _, x := range parseGitLog(gitLogOutput(c.path, since)) {
						if !have[x.H] {
							have[x.H] = true
							x.S = maskCommitSubject(x.S)
							fresh = append(fresh, x)
						}
					}
				}
				var kept []GitLogItem
				if b, err := os.ReadFile(outPath); err == nil {
					var old GitLogRecord
					if json.Unmarshal(b, &old) == nil {
						for _, x := range old.Commits {
							if !have[x.H] && bjDay(x.D) != "" && bjDay(x.D) < since {
								kept = append(kept, x)
							}
						}
					}
				}
				allCommits := append(fresh, kept...)
				sort.SliceStable(allCommits, func(a, b int) bool { return allCommits[a].D > allCommits[b].D })
				if allCommits == nil {
					allCommits = []GitLogItem{}
				}
				mappedPath := mapCwd(copies[0].path)
				rec := GitLogRecord{
					Commits: allCommits,
					Path:    mappedPath,
					Project: projectName(mappedPath),
					Root:    root,
					Updated: stamp,
				}
				if err := writeInPlace(outPath, compactJSON(rec)); err == nil {
					keys[i] = key
					wrote[i] = true
				}
			}
		}()
	}
	for i := range roots {
		ch2 <- i
	}
	close(ch2)
	wg.Wait()

	for i, r := range roots {
		if keys[i] != "" {
			cache[r] = keys[i]
		}
	}
	os.WriteFile(gitLogCachePath(), compactJSON(cache), 0o644)

	count := 0
	for _, w := range wrote {
		if w {
			count++
		}
	}
	return count
}

// syncGitLogs：从本机索引收集仓库并写入当前备份目录
func syncGitLogs() (int, float64) {
	t0 := time.Now()
	if cfg.Root == "" || !exists(indexPath()) {
		return 0, 0
	}
	db, err := openDB()
	if err != nil {
		return 0, 0
	}
	defer db.Close()
	dirs := localRepoDirsFromIndex(db)
	compDir := filepath.Join(cfg.Root, primaryComputerName())
	n := writeGitLogs(dirs, compDir, time.Now(), false)
	return n, time.Since(t0).Seconds()
}

// loadAllGitLogs：读取备份目录下所有电脑的 git/*.json 记录
func loadAllGitLogs(root string) []gitLogEntry {
	if root == "" || !isDir(root) {
		return nil
	}
	var out []gitLogEntry
	for _, c := range listDir(root) {
		if !c.IsDir() {
			continue
		}
		gdir := filepath.Join(root, c.Name(), "git")
		if !isDir(gdir) {
			continue
		}
		for _, f := range listDir(gdir) {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(gdir, f.Name()))
			if err != nil {
				continue
			}
			var rec GitLogRecord
			if json.Unmarshal(b, &rec) == nil && rec.Root != "" {
				out = append(out, gitLogEntry{Computer: c.Name(), Record: rec})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Computer != out[j].Computer {
			return out[i].Computer < out[j].Computer
		}
		return out[i].Record.Root < out[j].Record.Root
	})
	return out
}

// mergeGitLogsIntoList：将各台电脑备份的 git/*.json 中落在 [from, to] 内的提交合并到 ech list 的会话行：
// 1) 复制/分叉会话里重复录到的同一提交，按提交号只算给最早开始的那个会话；
// 2) git/*.json 里本机/另一台电脑的提交若匹配已有 7 位 hash，补齐仓库路径；
// 3) 未被会话日志捕获但在活跃时间窗内的同项目提交，归属到对应会话（按时间区间优先，次选同天最早会话）。
func mergeGitLogsIntoList(byID map[int64]*listRow, root, from, to string) {
	if len(byID) == 0 {
		return
	}
	// 先按会话开始时间排序，保证分叉/复制会话的提交归给最早开始的那个
	rows := make([]*listRow, 0, len(byID))
	for _, r := range byID {
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].start != rows[j].start {
			return rows[i].start < rows[j].start
		}
		return rows[i].fid < rows[j].fid
	})

	// 去重会话内重复提交（按 7 位 hash）
	claimed7 := map[string]*CommitRow{}
	for _, r := range rows {
		if len(r.commits) == 0 {
			continue
		}
		var uniq []CommitRow
		for _, c := range r.commits {
			h7 := prefixRunes(c.Hash, 7)
			if h7 != "" {
				if claimed7[h7] != nil {
					continue
				}
			}
			uniq = append(uniq, c)
		}
		r.commits = uniq
		for i := range r.commits {
			if h7 := prefixRunes(r.commits[i].Hash, 7); h7 != "" {
				claimed7[h7] = &r.commits[i]
			}
		}
	}

	entries := loadAllGitLogs(root)
	if len(entries) == 0 {
		return
	}

	seenFull := map[string]bool{}
	for _, e := range entries {
		rec := e.Record
		proj := rec.Project
		if proj == "" {
			proj = projectName(rec.Path)
		}
		for _, gc := range rec.Commits {
			if gc.H == "" || seenFull[gc.H] {
				continue
			}
			day := bjDay(gc.D)
			if day == "" || day < from || day > to {
				continue
			}
			seenFull[gc.H] = true
			h7 := prefixRunes(gc.H, 7)
			if existing := claimed7[h7]; existing != nil {
				if existing.Dir == "" && rec.Path != "" {
					existing.Dir = rec.Path
				}
				if existing.Subject == "" && gc.S != "" {
					existing.Subject = gc.S
				}
				continue
			}
			// 找最匹配的同项目会话：优先活跃时间覆盖提交时间（含 ±5 分钟容差），否则同天同项目
			ct := epoch(gc.D)
			var best *listRow
			bestScore := 0 // 2=时间区间命中, 1=同天命中
			for _, r := range rows {
				rProj := projectName(r.cwd)
				if !strings.EqualFold(rProj, proj) && !strings.EqualFold(filepath.Base(filepath.FromSlash(r.cwd)), proj) {
					continue
				}
				score := 0
				st, et := epoch(r.start), epoch(r.end)
				if st > 0 && et > 0 && ct >= st-300 && ct <= et+300 {
					score = 2
				} else if r.last == day {
					score = 1
				}
				if score > bestScore {
					bestScore = score
					best = r
				}
			}
			if best != nil {
				dir := rec.Path
				if dir == "" {
					dir = best.cwd
				}
				best.commits = append(best.commits, CommitRow{
					TS:      gc.D,
					Hash:    h7,
					Subject: gc.S,
					Dir:     dir,
				})
				claimed7[h7] = &best.commits[len(best.commits)-1]
				if day > best.last {
					best.last = day
				}
			}
		}
	}

	// 每个会话内的提交按时间排序
	for _, r := range rows {
		if len(r.commits) > 1 {
			sort.SliceStable(r.commits, func(i, j int) bool { return epoch(r.commits[i].TS) < epoch(r.commits[j].TS) })
		}
	}
}
