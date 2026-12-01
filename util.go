package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
)

// 北京时间：输出、分段跨天、日期参数都按它
var bjZone = time.FixedZone("CST", 8*3600)

// Fail：给用户看的错误，原样写到标准错误
type Fail struct{ text string }

func (f Fail) Error() string { return f.text }

func failf(s string) error { return Fail{s} }

var errStop = errors.New("stop")

// eachLine：按行读文件，行号从 1 起（空行也算一行），回调返回 errStop 时停下
func eachLine(path string, fn func(line []byte, n int) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	n := 0
	for {
		b, err := r.ReadBytes('\n')
		if len(b) > 0 {
			n++
			if e := fn(bytes.TrimSpace(b), n); e != nil {
				if e == errStop {
					return nil
				}
				return e
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// parseTS：会话里的时间（2026-11-04T11:41:10.072Z、带 +08:00 的、不带小数的）
func parseTS(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func epoch(s string) float64 {
	t, ok := parseTS(s)
	if !ok {
		return 0
	}
	return float64(t.UnixNano()) / 1e9
}

// bjDay：北京时间的日期 2026-11-22
func bjDay(ts string) string {
	t, ok := parseTS(ts)
	if !ok {
		return ""
	}
	return t.In(bjZone).Format("2006-01-02")
}

// hm：11-22 14:03（北京时间）
func hm(ts string) string {
	t, ok := parseTS(ts)
	if !ok {
		return ""
	}
	return t.In(bjZone).Format("01-02 15:04")
}

// isoBJ：JSON 里的时间统一写成北京时间 2026-11-22T14:03:05+08:00，认不出的原样返回
func isoBJ(ts string) string {
	t, ok := parseTS(ts)
	if !ok {
		return ts
	}
	return t.In(bjZone).Format("2006-01-02T15:04:05-07:00")
}

func cnTime(t time.Time) string {
	t = t.In(bjZone)
	return t.Format("1月2日 15:04")
}

func trim(s string) string { return strings.TrimSpace(s) }

func runeLen(s string) int { return len([]rune(s)) }

func prefixRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func suffixRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// indexFold：不分大小写找子串，返回 rune 下标
func indexFold(hay []rune, needle []rune) int {
	if len(needle) == 0 {
		return 0
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		ok := true
		for j := range needle {
			if unicode.ToLower(hay[i+j]) != unicode.ToLower(needle[j]) {
				ok = false
				break
			}
		}
		if ok {
			return i
		}
	}
	return -1
}

func containsFold(s, sub string) bool { return indexFold([]rune(s), []rune(sub)) >= 0 }

// toJSON：给脚本的 JSON，缩进、不转义 < > &
func toJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(v) != nil {
		return "{}"
	}
	return strings.TrimRight(buf.String(), "\n")
}

// compactJSON：一行 JSON，不转义 < > &（和 Python 的 ensure_ascii=False、紧凑分隔符一样）
func compactJSON(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func obj(m map[string]any, k string) map[string]any {
	o, _ := m[k].(map[string]any)
	return o
}

func arr(m map[string]any, k string) []any {
	a, _ := m[k].([]any)
	return a
}

// truthy：和 Python 的真值判断一致
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

// shellQuote：命令里带空格、引号的参数加双引号
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \"'") {
			out[i] = `"` + a + `"`
		} else {
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}
