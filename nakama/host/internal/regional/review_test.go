package regional

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// apply rebuilds the new file from a diff script, checking that it walks both files in order.
func apply(t *testing.T, a, b []string, ops []diffOp) []string {
	t.Helper()
	var out []string
	ai, bi := 0, 0
	for _, op := range ops {
		switch op.kind {
		case ' ':
			if op.a != ai || op.b != bi || a[op.a] != b[op.b] {
				t.Fatalf("bad keep %+v at %d/%d", op, ai, bi)
			}
			out = append(out, a[op.a])
			ai++
			bi++
		case '-':
			if op.a != ai {
				t.Fatalf("bad delete %+v at %d", op, ai)
			}
			ai++
		case '+':
			if op.b != bi {
				t.Fatalf("bad insert %+v at %d", op, bi)
			}
			out = append(out, b[op.b])
			bi++
		}
	}
	if ai != len(a) || bi != len(b) {
		t.Fatalf("script stops at %d/%d of %d/%d", ai, bi, len(a), len(b))
	}
	return out
}

func TestDiffLines(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	words := []string{"a", "b", "c", "d", "e"}
	gen := func(n int) []string {
		s := make([]string, n)
		for i := range s {
			s[i] = words[r.IntN(len(words))]
		}
		return s
	}
	for i := 0; i < 500; i++ {
		a, b := gen(r.IntN(30)), gen(r.IntN(30))
		ops := diffLines(a, b)
		if got := apply(t, a, b, ops); strings.Join(got, ",") != strings.Join(b, ",") {
			t.Fatalf("%v -> %v gives %v", a, b, got)
		}
		// Minimal for small cases: the edit count equals len(a)+len(b)-2*LCS.
		edits := 0
		for _, op := range ops {
			if op.kind != ' ' {
				edits++
			}
		}
		if want := len(a) + len(b) - 2*lcs(a, b); edits != want {
			t.Fatalf("%v -> %v: %d edits, want %d", a, b, edits, want)
		}
	}
}

func lcs(a, b []string) int {
	t := make([][]int, len(a)+1)
	for i := range t {
		t[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				t[i][j] = t[i+1][j+1] + 1
			} else {
				t[i][j] = max(t[i+1][j], t[i][j+1])
			}
		}
	}
	return t[0][0]
}

func TestUnifiedDiff(t *testing.T) {
	a := strings.Split("1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20", " ")
	b := append([]string{}, a...)
	b[1] = "two"
	b = append(b[:15], b[16:]...) // 16 removed
	got, inHunk := unifiedDiff("m.lua", a, b)
	want := `--- m.lua (this app's modules)
+++ m.lua (the creator's modules)
@@ -1,5 +1,5 @@
 1
-2
+two
 3
 4
 5
@@ -13,7 +13,6 @@
 13
 14
 15
-16
 17
 18
 19
`
	if got != want {
		t.Errorf("diff:\n%s\nwant:\n%s", got, want)
	}
	for _, i := range []int{0, 1, 4, 12, 17} {
		if !inHunk[i] {
			t.Errorf("line %d not in a hunk", i+1)
		}
	}
	if inHunk[8] {
		t.Error("line 9 is in a hunk")
	}
}

func TestLuaCode(t *testing.T) {
	in := []string{
		`local a = "x -- y" -- comment`,
		`local b = [[ -- in a long string`,
		`still ]] .. c --[==[ long`,
		`comment ]==] d`,
		`e = 'it\'s -- here' --[[ never closed`,
		`f()`,
	}
	want := []string{
		`local a = "x -- y"           `,
		`local b = [[ -- in a long string`,
		"still ]] .. c " + strings.Repeat(" ", len("--[==[ long")),
		`             d`,
		`e = 'it\'s -- here' --[[ never closed`, // an unclosed long comment stays code
		`f()`,
	}
	got := luaCode(in)
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: %q, want %q", i+1, got[i], want[i])
		}
	}
}
