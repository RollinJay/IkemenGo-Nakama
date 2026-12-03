package regional

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// ModulesReview is the custom-modules review (§6.2 2(f)): the files that differ from the
// embedded fork modules, each in full (a new file) or as a unified diff against the app's own
// (a changed file), and the lines the scan points out. The scan only helps the reading: it
// cannot prove code safe, and the UI never says that it did.
type ModulesReview struct {
	// Note says why modules are reviewed although a signed fork build holds them (a
	// pre-release, test build or older release than the app's own); "" for custom modules.
	Note    string       `json:"note,omitempty"`
	Added   []string     `json:"added"`
	Changed []string     `json:"changed"`
	Removed []string     `json:"removed"`
	Flags   []ModuleFlag `json:"flags"`
	Files   []ModuleFile `json:"files"`
}

// ModuleFlag is one line worth a look in an added file or in a changed part of a changed
// file.
type ModuleFlag struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Pattern string `json:"pattern"`
	Text    string `json:"text"`
}

// ModuleFile is one added or changed module, for reading.
type ModuleFile struct {
	Name   string `json:"name"`
	Status string `json:"status"`         // "added" or "changed"
	Text   string `json:"text,omitempty"` // added: the whole file
	Diff   string `json:"diff,omitempty"` // changed: a unified diff from this app's file
}

// riskyPatterns are what the review points out: network and database access, run_once, the
// os and io libraries, environment reads (the relay secret lives there), loading code at run
// time, and the ways to reach any of these without naming them: indexing or iterating nk or
// context with a computed key, copying them into another name, reflection (metatables, raw
// access, the globals table, debug, string.dump) and require of a computed name. They run on
// code with comments removed (luaCode) but with strings kept, so a name inside a string is
// pointed out too.
var riskyPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"nk.http_request: reaches your network", regexp.MustCompile(`\bhttp_request\b`)},
	{"nk.sql_exec: full access to the server's database", regexp.MustCompile(`\bsql_exec\b`)},
	{"nk.sql_query: full access to the server's database", regexp.MustCompile(`\bsql_query\b`)},
	{"nk.run_once", regexp.MustCompile(`\brun_once\b`)},
	{"os.", regexp.MustCompile(`\bos\s*\.`)},
	{"io.", regexp.MustCompile(`\bio\s*\.`)},
	{"env read", regexp.MustCompile(`\.\s*env\b|\[\s*["']env["']\s*\]|\bgetenv\b|\benv\b`)},
	{"code loading", regexp.MustCompile(`\b(loadstring|dofile|loadfile)\b|\bload\s*\(`)},
	{"nk or context indexed with a computed key", regexp.MustCompile(`\b(nk|context)\s*\[`)},
	{"nk or context iterated", regexp.MustCompile(`\b(i?pairs|next)\s*\(\s*(nk|context)\s*[,)]`)},
	{"nk or context copied to another name", regexp.MustCompile(`=\s*(nk|context)\s*(?:[,;)}\]]|$)`)},
	{"index built at run time", regexp.MustCompile(`\[[^\]]*(\.\.|\bformat\b|\bchar\b|\breverse\b|\bgsub\b|\brep\b)`)},
	{"reflection", regexp.MustCompile(`\b(getmetatable|setmetatable|rawget|rawset|rawequal|setfenv|getfenv|newproxy|_G|_ENV|package)\b|\bdebug\s*[.:\[]|\bdump\b`)},
	{"name built from character codes or reversed", regexp.MustCompile(`\b(char|reverse)\b`)},
	{"escaped characters in a string (can hide a name)", regexp.MustCompile(`\\([0-9]|x[0-9A-Fa-f]|u\{)`)},
}

// nkWordRE finds the name nk; nkUseOK is the only way the review lets it be used without a
// flag: nk.name or nk:name. Anything else (nk passed to a function, put in a table,
// returned, compared) hands the whole Nakama module to code the other patterns do not see.
var nkWordRE = regexp.MustCompile(`\bnk\b`)

func nkOtherUse(code string) bool {
	if nkRequireRE.MatchString(code) {
		return false
	}
	for _, m := range nkWordRE.FindAllStringIndex(code, -1) {
		rest := strings.TrimLeft(code[m[1]:], " \t")
		if rest == "" || (rest[0] != '.' && rest[0] != ':') {
			return true
		}
	}
	return false
}

// hiddenRunes are characters that change how code looks without being visible: Unicode
// format characters (text direction overrides and isolates, zero-width characters) and
// control characters other than the tab. Lua names are ASCII, so they can only sit in strings
// and comments, where a direction override can make code look like a comment (or a comment
// look like code) in the review.
func hiddenRune(r rune) bool {
	return r != '\t' && (unicode.Is(unicode.Cf, r) || unicode.IsControl(r) || r == '\u2028' || r == '\u2029')
}

// showHidden writes every hidden character of s as <U+XXXX>, so the review shows it.
func showHidden(s string) string {
	if !strings.ContainsFunc(s, hiddenRune) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if hiddenRune(r) && r != '\n' {
			fmt.Fprintf(&b, "<U+%04X>", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var (
	requireRE        = regexp.MustCompile(`\brequire\b`)
	requireLiteralRE = regexp.MustCompile(`\brequire\s*(?:\(\s*)?(?:["']|\[=*\[)`)
)

// riskyIn returns the risky pattern names that code (one line, comments removed) matches.
func riskyIn(code string) []string {
	var out []string
	for _, p := range riskyPatterns {
		if p.re.MatchString(code) {
			out = append(out, p.name)
		}
	}
	if len(requireRE.FindAllStringIndex(code, -1)) > len(requireLiteralRE.FindAllStringIndex(code, -1)) {
		out = append(out, "require of a computed name")
	}
	if nakamaModuleRE.MatchString(code) && !nkRequireRE.MatchString(code) {
		out = append(out, "the nakama module under another name")
	}
	if nkOtherUse(code) {
		out = append(out, "nk used other than nk.name (passed on, stored or returned)")
	}
	return out
}

var (
	// nakamaModuleRE finds the nakama module (nk) being loaded; nkRequireRE is the one usual
	// form, `local nk = require("nakama")`. Any other form gives nk another name, which the
	// patterns on nk would not see.
	nakamaModuleRE = regexp.MustCompile(`["']nakama["']|\[=*\[nakama\]=*\]`)
	nkRequireRE    = regexp.MustCompile(`^\s*local\s+nk\s*=\s*require\s*\(?\s*["']nakama["']\s*\)?\s*;?\s*$`)
)

// ScanModules compares the modules in dir with the embedded fork modules (nil: every file is
// new). Added files are shown whole and changed ones as a diff; every line of an added file,
// and every line inside a changed hunk of a changed file (the changed lines and the lines
// around them), is scanned.
func ScanModules(dir string, embedded fs.FS) (ModulesReview, error) {
	rev := ModulesReview{Added: []string{}, Changed: []string{}, Removed: []string{}, Flags: []ModuleFlag{}, Files: []ModuleFile{}}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return rev, err
	}
	have := map[string]bool{}
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".lua") {
			continue
		}
		have[name] = true
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return rev, err
		}
		var orig []byte
		if embedded != nil {
			orig, err = fs.ReadFile(embedded, name)
		}
		lines := splitLines(b)
		switch {
		case embedded == nil || errors.Is(err, fs.ErrNotExist):
			rev.Added = append(rev.Added, name)
			text := ""
			if len(lines) > 0 {
				text = showHidden(strings.Join(lines, "\n")) + "\n"
			}
			rev.Files = append(rev.Files, ModuleFile{Name: name, Status: "added", Text: text})
			rev.Flags = append(rev.Flags, flagLines(name, lines, nil)...)
		case err != nil:
			return rev, err
		case bytes.Equal(orig, b):
			continue
		default:
			rev.Changed = append(rev.Changed, name)
			diff, inHunk := unifiedDiff(name, splitLines(orig), lines)
			rev.Files = append(rev.Files, ModuleFile{Name: name, Status: "changed", Diff: diff})
			rev.Flags = append(rev.Flags, flagLines(name, lines, inHunk)...)
		}
	}
	if embedded != nil {
		names, err := fs.Glob(embedded, "*.lua")
		if err != nil {
			return rev, err
		}
		for _, n := range names {
			if !have[n] {
				rev.Removed = append(rev.Removed, n)
			}
		}
	}
	sort.Strings(rev.Added)
	sort.Strings(rev.Changed)
	sort.Strings(rev.Removed)
	sort.Slice(rev.Files, func(i, j int) bool { return rev.Files[i].Name < rev.Files[j].Name })
	return rev, nil
}

// lineEndRE is every line end Lua knows: \n, \r, \r\n and \n\r. A lone \r ends a line (and a
// -- comment) for Lua, so the review splits there too: otherwise code after a \r would look
// like part of the comment before it, and the scan would skip it.
var lineEndRE = regexp.MustCompile(`\r\n|\n\r|\r|\n`)

// splitLines splits a file into lines without their line ends.
func splitLines(b []byte) []string {
	s := lineEndRE.ReplaceAllString(string(b), "\n")
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// flagLines scans lines (with comments removed by luaCode) and flags the risky ones; only lines
// whose index is in only (nil: all) are looked at.
func flagLines(name string, lines []string, only map[int]bool) []ModuleFlag {
	code := luaCode(lines)
	var out []ModuleFlag
	for i, c := range code {
		if only != nil && !only[i] {
			continue
		}
		pats := riskyIn(c)
		if strings.ContainsFunc(lines[i], hiddenRune) {
			pats = append(pats, "invisible or text-direction characters (shown as <U+...>)")
		}
		for _, p := range pats {
			// Runs of spaces are shortened so that code pushed far to the right shows.
			text := showHidden(strings.Join(strings.Fields(lines[i]), " "))
			if len(text) > 160 {
				text = text[:160]
			}
			out = append(out, ModuleFlag{File: name, Line: i + 1, Pattern: p, Text: text})
		}
	}
	return out
}

// luaCode returns lines with Lua comments (-- to the line's end, and --[[ ]] / --[==[ ]==]
// long comments over any number of lines) blanked out. Strings, short ('...', "...", with
// escapes) and long ([[ ]], [==[ ]==]), are kept as they are: a "--" inside a string is not a
// comment. A long comment that never ends is kept as code (Lua would refuse the file anyway),
// so nothing is hidden from the scan by a broken comment.
func luaCode(lines []string) []string {
	src := strings.Join(lines, "\n")
	out := []byte(src)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	// longBracket reports the level of a long bracket [==[ at i, or -1.
	longBracket := func(i int) int {
		if i >= len(src) || src[i] != '[' {
			return -1
		}
		j := i + 1
		for j < len(src) && src[j] == '=' {
			j++
		}
		if j < len(src) && src[j] == '[' {
			return j - i - 1
		}
		return -1
	}
	// longEnd returns the index after the ]==] closing a long bracket of level lvl from i, or -1.
	longEnd := func(i, lvl int) int {
		closing := "]" + strings.Repeat("=", lvl) + "]"
		k := strings.Index(src[i:], closing)
		if k < 0 {
			return -1
		}
		return i + k + len(closing)
	}
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			if lvl := longBracket(i + 2); lvl >= 0 {
				end := longEnd(i+4+lvl, lvl)
				if end < 0 {
					i += 2 // never closed: kept as code
					continue
				}
				blank(i, end)
				i = end
				continue
			}
			end := strings.IndexByte(src[i:], '\n')
			if end < 0 {
				end = len(src) - i
			}
			blank(i, i+end)
			i += end
		case c == '[':
			if lvl := longBracket(i); lvl >= 0 {
				end := longEnd(i+2+lvl, lvl)
				if end < 0 {
					return strings.Split(string(out), "\n")
				}
				i = end
				continue
			}
			i++
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				} else if src[j] == '\n' {
					break
				}
				j++
			}
			i = j + 1
		default:
			i++
		}
	}
	return strings.Split(string(out), "\n")
}

// diffContext is the number of unchanged lines shown around a change.
const diffContext = 3

// maxDiffWork bounds the diff's memory (ints kept for the backtrack); beyond it the changed
// part is shown as all removed and all added.
const maxDiffWork = 16 << 20

type diffOp struct {
	kind byte // ' ', '-', '+'
	a, b int  // line index in the old and the new file (-1 when not there)
}

// diffLines is a Myers diff of a (this app's file) and b (the creator's).
func diffLines(a, b []string) []diffOp {
	// Common start and end first: they keep the edit script and its memory small.
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for i := 0; i < pre; i++ {
		ops = append(ops, diffOp{' ', i, i})
	}
	ops = append(ops, myers(a[pre:len(a)-suf], b[pre:len(b)-suf], pre)...)
	for i := 0; i < suf; i++ {
		ops = append(ops, diffOp{' ', len(a) - suf + i, len(b) - suf + i})
	}
	return ops
}

func myers(a, b []string, base int) []diffOp {
	n, m := len(a), len(b)
	replaceAll := func() []diffOp {
		var ops []diffOp
		for i := range a {
			ops = append(ops, diffOp{'-', base + i, -1})
		}
		for j := range b {
			ops = append(ops, diffOp{'+', -1, base + j})
		}
		return ops
	}
	if n == 0 || m == 0 {
		return replaceAll()
	}
	maxD := n + m
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int
	work := 0
	found := false
	for d := 0; d <= maxD && !found; d++ {
		snap := make([]int, len(v))
		copy(snap, v)
		trace = append(trace, snap)
		if work += len(v); work > maxDiffWork {
			return replaceAll()
		}
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[off+k] = x
			if x >= n && y >= m {
				found = true
				break
			}
		}
	}
	var ops []diffOp
	x, y := n, m
	for d := len(trace) - 1; d >= 0; d-- {
		vd := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && vd[off+k-1] < vd[off+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := vd[off+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			ops = append(ops, diffOp{' ', base + x, base + y})
		}
		if d > 0 {
			if x == prevX {
				y--
				ops = append(ops, diffOp{'+', -1, base + y})
			} else {
				x--
				ops = append(ops, diffOp{'-', base + x, -1})
			}
		}
	}
	for i, j := 0, len(ops)-1; i < j; i, j = i+1, j-1 {
		ops[i], ops[j] = ops[j], ops[i]
	}
	return ops
}

// unifiedDiff returns the unified diff from a (this app's name) to b (the creator's), and the
// line indexes of b that its hunks cover (changed lines and their context).
func unifiedDiff(name string, a, b []string) (string, map[int]bool) {
	ops := diffLines(a, b)
	inHunk := map[int]bool{}
	var w strings.Builder
	fmt.Fprintf(&w, "--- %s (this app's modules)\n+++ %s (the creator's modules)\n", name, name)
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		// A hunk: from diffContext lines before this change to diffContext lines after the last
		// change that is no more than 2*diffContext unchanged lines from the one before.
		start := max(0, i-diffContext)
		end := i
		for j := i; j < len(ops); j++ {
			if ops[j].kind != ' ' {
				end = j
			} else if j-end > 2*diffContext {
				break
			}
		}
		stop := min(len(ops), end+diffContext+1)
		aStart, bStart, aLen, bLen := -1, -1, 0, 0
		for _, op := range ops[start:stop] {
			if op.a >= 0 {
				if aStart < 0 {
					aStart = op.a
				}
				aLen++
			}
			if op.b >= 0 {
				if bStart < 0 {
					bStart = op.b
				}
				bLen++
			}
		}
		fmt.Fprintf(&w, "@@ -%s +%s @@\n", hunkRange(aStart, aLen, ops, start, true), hunkRange(bStart, bLen, ops, start, false))
		for _, op := range ops[start:stop] {
			line := ""
			if op.b >= 0 {
				line = b[op.b]
				inHunk[op.b] = true
			} else {
				line = a[op.a]
			}
			w.WriteByte(op.kind)
			w.WriteString(showHidden(line))
			w.WriteByte('\n')
		}
		i = stop
	}
	return w.String(), inHunk
}

// hunkRange formats one side of a hunk header ("start,len", 1-based; an empty side names the
// line before it).
func hunkRange(first, n int, ops []diffOp, start int, old bool) string {
	if n == 0 {
		// The line before the hunk on this side.
		before := 0
		for _, op := range ops[:start] {
			if (old && op.a >= 0) || (!old && op.b >= 0) {
				before++
			}
		}
		return fmt.Sprintf("%d,0", before)
	}
	return fmt.Sprintf("%d,%d", first+1, n)
}
