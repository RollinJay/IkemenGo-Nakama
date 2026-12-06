package ikemenmodules

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Nakama loads each module once and shares it between all its Lua runtimes
// (runtime.lua_read_only_globals, on by default). Tables reachable from the
// globals become read-only, but a table held only by a module-level local
// (an upvalue) is shared and writable: two requests that write it at the
// same moment crash the whole server ("fatal error: concurrent map writes";
// the tournament core's index caches did, in the phase 3 live test). So no
// function may write a module-level table: per-request data belongs to the
// request's own tables, and what must outlive a request goes in the node's
// local cache (limits.cache_get/put) or storage. Tables a module fills while
// it loads (one runtime, before any request) are fine.
func TestNoModuleLevelTableWritesAtRunTime(t *testing.T) {
	names, err := fs.Glob(FS, "*.lua")
	if err != nil {
		t.Fatal(err)
	}
	// Written only when Nakama has no local cache (the tests' harness).
	allowed := map[string]bool{"ikemen_limits.lua:fallback": true}
	decl := regexp.MustCompile(`^local\s+([A-Za-z_]\w*)\s*=\s*(\{|setmetatable\()`)
	weak := regexp.MustCompile(`__mode`)
	funcStart := regexp.MustCompile(`^(local\s+)?function\b|^[A-Za-z_][\w.:]*\s*=\s*function\b|^local\s+[A-Za-z_]\w*\s*=\s*function\b`)
	for _, name := range names {
		b, err := fs.ReadFile(FS, name)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		tables := map[string]bool{}
		for i, l := range lines {
			if m := decl.FindStringSubmatch(l); m != nil {
				tables[m[1]] = true
				if weak.MatchString(l) {
					t.Errorf("%s:%d: a module-level weak table is a cache every runtime shares: %s", name, i+1, strings.TrimSpace(l))
				}
			}
		}
		var writes []*regexp.Regexp
		var which []string
		for n := range tables {
			q := regexp.QuoteMeta(n)
			writes = append(writes, regexp.MustCompile(`(^|[^\w.])`+q+`\s*(\[[^\]]*\]|\.[A-Za-z_]\w*)\s*=[^=]|table\.(insert|remove)\(\s*`+q+`\b|(^|[^\w.])rawset\(\s*`+q+`\b`))
			which = append(which, n)
		}
		inFunc := false
		for i, l := range lines {
			if !inFunc {
				if funcStart.MatchString(l) && !strings.Contains(l, " end") {
					inFunc = true
				}
				continue
			}
			if l == "end" || strings.HasPrefix(l, "end)") || strings.HasPrefix(l, "end,") {
				inFunc = false
				continue
			}
			code := l
			if c := strings.Index(code, "--"); c >= 0 {
				code = code[:c]
			}
			for k, re := range writes {
				if re.MatchString(code) && !allowed[name+":"+which[k]] {
					t.Errorf("%s:%d: a function writes the module-level table %s, which every runtime shares: %s", name, i+1, which[k], strings.TrimSpace(l))
				}
			}
		}
	}
}
