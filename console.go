package main

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 控制台编码：直接显示在控制台里时按 UTF-8 写（把控制台切到 65001，退出时切回）；
// 输出被 PowerShell 接走时（Antigravity、脚本里 $x = ech …）按 PowerShell 读外部程序用的编码写——
// Windows PowerShell 默认按控制台原来的代码页（中文系统是 936）解码，写 UTF-8 中文会乱码。
// 别的程序（bash、Claude Code、Python）接走时照旧写 UTF-8

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")

var (
	origOutCP uint32 // 启动时控制台的输出代码页，0 是没有控制台
	origInCP  uint32
	outCP     uint32 = 65001 // 标准输出、标准错误按哪个代码页写
)

func getCP(name string) uint32 {
	r, _, _ := kernel32.NewProc(name).Call()
	return uint32(r)
}

func isConsole(f *os.File) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(f.Fd()), &mode) == nil
}

// parentName：父进程的程序名（小写，不带路径）
func parentName() string {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snap)
	me := uint32(os.Getpid())
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	parent := uint32(0)
	names := map[uint32]string{}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		names[e.ProcessID] = windows.UTF16ToString(e.ExeFile[:])
		if e.ProcessID == me {
			parent = e.ParentProcessID
		}
	}
	return strings.ToLower(filepath.Base(names[parent]))
}

func setupConsole() {
	origOutCP, origInCP = getCP("GetConsoleOutputCP"), getCP("GetConsoleCP")
	if !isConsole(os.Stdout) {
		switch parentName() {
		case "powershell.exe", "pwsh.exe", "powershell_ise.exe":
			if origOutCP != 0 {
				outCP = origOutCP
			}
		}
	}
	if origOutCP != 0 {
		windows.SetConsoleOutputCP(65001)
		windows.SetConsoleCP(65001)
	}
}

func restoreConsole() {
	if origOutCP != 0 {
		windows.SetConsoleOutputCP(origOutCP)
		windows.SetConsoleCP(origInCP)
	}
}

// encodeOut：UTF-8 换成要写的代码页（写不出的字换成 ?）
func encodeOut(s string) []byte {
	if outCP == 65001 || s == "" {
		return []byte(s)
	}
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return []byte(s)
	}
	u = u[:len(u)-1]
	if len(u) == 0 {
		return nil
	}
	proc := kernel32.NewProc("WideCharToMultiByte")
	n, _, _ := proc.Call(uintptr(outCP), 0, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), 0, 0, 0, 0)
	if n == 0 {
		return []byte(s)
	}
	buf := make([]byte, n)
	proc.Call(uintptr(outCP), 0, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&buf[0])), n, 0, 0)
	return buf
}

func writeOut(f *os.File, s string) { f.Write(encodeOut(s)) }
