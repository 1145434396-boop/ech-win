package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// MARK: watch

func logPath() string { return filepath.Join(supportDir(), "同步日志.log") }

// wlog：写同步日志，超过 300 行时只留最后 150 行
func wlog(msg string) {
	p := logPath()
	line := time.Now().Format("2006-01-02 15:04:05") + " " + msg + "\n"
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	f.WriteString(line)
	f.Close()
	if b, err := os.ReadFile(p); err == nil {
		ls := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(ls) > 300 {
			os.WriteFile(p, []byte(strings.Join(ls[len(ls)-150:], "\n")+"\n"), 0o644)
		}
	}
}

// fingerprint：一个来源的会话文件合起来的大小和修改时间，变了就是有新内容
func fingerprint(s Source) string {
	var n, size, mt int64
	add := func(p string) {
		if info, err := os.Stat(p); err == nil {
			n++
			size += info.Size()
			mt ^= info.ModTime().UnixNano() * (n + 1)
		}
	}
	switch s.Kind {
	case "claude":
		for _, p := range claudeFiles(s.Dir) {
			add(p)
		}
	case "codex":
		for _, f := range codexFiles(s.Dir) {
			add(f.src)
		}
	case "antigravity":
		for _, root := range agRoots(s.Dir) {
			for _, e := range listDir(filepath.Join(root, "brain")) {
				if p := agTranscript(filepath.Join(root, "brain", e.Name())); p != "" {
					add(p)
				}
			}
		}
	}
	return fmt.Sprintf("%d-%d-%d", n, size, mt)
}

func exportAndIndex(srcs []Source) {
	for _, s := range srcs {
		r, err := exportSource(s)
		if err != nil {
			wlog("[错误] " + err.Error())
			continue
		}
		if r.Written > 0 || len(r.Failed) > 0 {
			wlog(r.text())
		}
	}
	if ix, err := updateIndex(cfg.Root); err != nil {
		wlog("[错误] 更新索引：" + err.Error())
	} else if ix.changed > 0 || ix.removed > 0 {
		wlog(fmt.Sprintf("索引：更新 %d 个，删掉 %d 个，%.1f 秒", ix.changed, ix.removed, ix.seconds))
	}
	if gn, gs := syncGitLogs(); gn > 0 {
		wlog(fmt.Sprintf("提交记录：写了 %d 个仓库，%.1f 秒", gn, gs))
	}
}

// cmdWatch：常驻，每 5 秒看一眼各来源；有变化、停笔 15 秒后导出并更新索引。同一时间只跑一个
func cmdWatch() error {
	// 开机自启的那份以 SYSTEM 身份跑在另一个会话里：用全局的名字，各会话之间也只跑一份；没有权限建全局的时退回本会话
	name, _ := windows.UTF16PtrFromString(`Global\EchWindowsWatch`)
	h, err := windows.CreateMutex(nil, true, name)
	if err == windows.ERROR_ACCESS_DENIED {
		name, _ = windows.UTF16PtrFromString(`Local\EchWindowsWatch`)
		h, err = windows.CreateMutex(nil, true, name)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		return failf("ech watch 已经在运行")
	}
	if h != 0 {
		defer windows.CloseHandle(h)
	}
	wlog(fmt.Sprintf("=== ech watch 启动（%s）===", version))
	exportAndIndex(cfg.Sources)
	sourceKey := func(s Source) string { return s.Computer + "|" + s.Kind + "|" + s.Dir }
	last := map[string]string{}
	for _, s := range cfg.Sources {
		last[sourceKey(s)] = fingerprint(s)
	}
	dirty := map[string]bool{}
	var lastEvent time.Time
	for {
		time.Sleep(5 * time.Second)
		for _, s := range cfg.Sources {
			k := sourceKey(s)
			if fp := fingerprint(s); fp != last[k] {
				last[k] = fp
				dirty[k] = true
				lastEvent = time.Now()
			}
		}
		if len(dirty) > 0 && time.Since(lastEvent) >= 15*time.Second {
			var todo []Source
			for _, s := range cfg.Sources {
				if dirty[sourceKey(s)] {
					todo = append(todo, s)
				}
			}
			dirty = map[string]bool{}
			exportAndIndex(todo)
		}
	}
}

// MARK: install

const taskName = "EchoRealtimeSync"

func binDir() string { return filepath.Join(home, ".local", "bin") }

func cmdInstall(a Args) (string, error) {
	var out []string
	hadConfig := exists(configPath())
	if root, name := a.opt["root"], a.opt["name"]; root != "" || name != "" {
		created, err := applyConfigOpts(root, name)
		if err != nil {
			return "", err
		}
		if created != "" {
			out = append(out, "已新建备份文件夹："+created)
		}
	}
	if cfg.Root == "" {
		return "", failf(`没找到备份文件夹：请运行 ech.exe install --root <备份路径> 指定（不存在会自动创建，例如 ech.exe install --root D:\EchoBackup）`)
	}
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	dst := filepath.Join(binDir(), "ech.exe")
	if !strings.EqualFold(filepath.Clean(self), filepath.Clean(dst)) {
		os.MkdirAll(binDir(), 0o755)
		stopWatchers()
		// 以前留下的旧程序删掉；还被占用的留到下次
		olds, _ := filepath.Glob(dst + ".old*")
		for _, o := range olds {
			os.Remove(o)
		}
		// 还有进程占着 ech.exe 时不能覆盖：先改名挪开再放新的
		if exists(dst) {
			old := fmt.Sprintf("%s.old-%d", dst, time.Now().UnixNano())
			if err := os.Rename(dst, old); err != nil {
				return "", failf("换不掉 " + dst + "：" + err.Error())
			}
		}
		b, err := os.ReadFile(self)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, b, 0o755); err != nil {
			return "", err
		}
		out = append(out, "已装到 "+dst)
	} else {
		out = append(out, "ech.exe 已在 "+dst)
	}
	// 首次安装或通过 --root/--name 指定时，把完整设置（含自动探测到的 sources/pathMap）记进设置文件，
	// 避免计划任务以别的身份运行时缺少用户环境变量（如 CLAUDE_CONFIG_DIR）
	if !hadConfig || a.opt["root"] != "" || a.opt["name"] != "" {
		if err := saveConfig(cfg); err == nil {
			out = append(out, "已把设置记进 "+configPath()+"（备份位置："+cfg.Root+"）")
		}
	}
	if added, err := addToPath(binDir()); err != nil {
		out = append(out, "加进 PATH 失败："+err.Error())
	} else if added {
		out = append(out, "已把 "+binDir()+" 加进用户 PATH（新开的终端生效）")
	}
	if sOut, err := cmdInstallSkill(Args{opt: map[string]string{}, flags: map[string]bool{}}); err != nil {
		out = append(out, "安装 ech skill 失败："+err.Error())
	} else {
		out = append(out, sOut)
	}
	out = append(out, installTask(dst))
	return strings.Join(out, "\n"), nil
}

func addToPath(dir string) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	cur, typ, err := k.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return false, err
	}
	for _, p := range strings.Split(cur, ";") {
		if strings.EqualFold(strings.TrimRight(os.ExpandEnv(p), `\`), strings.TrimRight(dir, `\`)) {
			return false, nil
		}
	}
	nv := dir
	if cur != "" {
		nv = strings.TrimRight(cur, ";") + ";" + dir
	}
	if typ == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", nv)
	} else {
		err = k.SetStringValue("Path", nv)
	}
	if err != nil {
		return false, err
	}
	// 通知已开的程序环境变量变了（资源管理器里新开的终端就能用）
	env, _ := windows.UTF16PtrFromString("Environment")
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	var res uintptr
	proc.Call(0xffff, 0x001A, 0, uintptr(unsafe.Pointer(env)), 0x0002, 5000, uintptr(unsafe.Pointer(&res)))
	return true, nil
}

// stopWatchers：结束正在跑的 ech watch 和以前的 PowerShell 监听（计划任务以 SYSTEM 身份跑的也算，要管理员权限）
func stopWatchers() {
	script := `Stop-ScheduledTask -TaskName '` + taskName + `' -ErrorAction SilentlyContinue
Get-CimInstance Win32_Process | Where-Object { ($_.Name -eq 'ech.exe' -and $_.CommandLine -match ' watch') -or $_.CommandLine -match 'watch-echo-sync\.ps1' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Run()
	time.Sleep(time.Second)
}

// installTask：开机自启的自动导出换成 ech watch（用 conhost --headless 跑，不弹窗口）
func installTask(exe string) string {
	script := fmt.Sprintf(`$ErrorActionPreference='Stop'
$name = '%s'
$a = New-ScheduledTaskAction -Execute 'conhost.exe' -Argument '--headless "%s" watch --home "%s"'
$t = Get-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue
if ($t) { Stop-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue }
# 停任务只停外层的 conhost，里面的 ech watch 和以前的 PowerShell 监听要单独结束
Get-CimInstance Win32_Process | Where-Object { ($_.Name -eq 'ech.exe' -and $_.CommandLine -match ' watch') -or $_.CommandLine -match 'watch-echo-sync\.ps1' } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
if ($t) {
  Set-ScheduledTask -TaskName $name -Action $a | Out-Null
  'changed'
} else {
  $tr = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
  $s = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
  Register-ScheduledTask -TaskName $name -Action $a -Trigger $tr -Settings $s -Description 'ech watch：本机 Claude Code、Antigravity 会话有新内容时自动导出进回响备份' | Out-Null
  'created'
}
Start-ScheduledTask -TaskName $name`, taskName, exe, home)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	b, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(b))
	if err != nil {
		return "自动导出的计划任务没设好（" + s + "）：可以自己在开机启动里加上 ech watch"
	}
	if strings.Contains(s, "changed") {
		return "计划任务 " + taskName + " 已换成 ech watch 并重新启动"
	}
	return "已建计划任务 " + taskName + "：登录后自动运行 ech watch"
}
