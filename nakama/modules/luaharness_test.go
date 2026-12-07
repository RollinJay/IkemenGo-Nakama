package ikemenmodules

// A stand-in for Nakama's runtime module, enough to run the lobby, session,
// relay and rating modules with gopher-lua (of which the Lua of Nakama's
// runtime is a fork): JSON and hashes in Go, the rest (clock, local cache,
// matches, storage, hooks) in Lua, so that a test can look at and change it.
// The engine's tests (src/nakama_relay_lua_test.go and the files after it)
// have a larger one; this one lets the modules' own package test them.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

const harnessPrelude = `
nk = require("nakama")
now_ms = 1800000000000
logs = {}
for _, name in ipairs({ "logger_debug", "logger_info", "logger_warn", "logger_error" }) do
    nk[name] = function(text) logs[#logs + 1] = name .. ": " .. tostring(text) end
end
nk.time = function() return now_ms end

-- Nakama's local cache: values with a TTL in seconds.
cache = {}
nk.localcache_get = function(key, default)
    local e = cache[key]
    if e ~= nil and (e.expires == 0 or e.expires > now_ms) then return e.value end
    return default
end
nk.localcache_put = function(key, value, ttl)
    cache[key] = { value = value, expires = (ttl ~= nil and ttl > 0) and now_ms + ttl * 1000 or 0 }
end
nk.localcache_delete = function(key) cache[key] = nil end

local uuids = 0
nk.uuid_v4 = function()
    uuids = uuids + 1
    local h = nk.sha256_hash("uuid" .. uuids)
    return h:sub(1, 8) .. "-" .. h:sub(9, 12) .. "-" .. h:sub(13, 16) .. "-" .. h:sub(17, 20) .. "-" .. h:sub(21, 32)
end

-- Registrations.
rpcs, rt_before, req_before = {}, {}, {}
nk.register_rpc = function(fn, id) rpcs[id] = fn end
nk.register_rt_before = function(fn, id) rt_before[id] = fn end
nk.register_req_before = function(fn, id) req_before[id] = fn end
nk.register_req_after = function() end
nk.register_rt_after = function() end
nk.register_matchmaker_matched = function(fn) rt_before.matchmaker_matched = fn end
run_once_env = {}
nk.run_once = function(fn) fn({ env = run_once_env }) end
nk.users_get_id = function(ids) return {} end
nk.match_signal = function() error("match not found") end

-- Matches: created (module, params) and running until a test ends them.
created, running = {}, {}
nk.match_create = function(module, params)
    local id = string.format("%08d-0000-4000-8000-000000000000.node", #created + 1)
    created[#created + 1] = { id = id, module = module, params = params }
    running[id] = module
    return id
end
nk.match_get = function(id)
    if running[id] == nil then return nil end
    return { match_id = id, authoritative = true }
end
nk.match_list = function(limit, authoritative, label, min_size, max_size, query)
    local out = {}
    for _, m in ipairs(created) do
        if running[m.id] == "ikemen_lobby" and #out < limit then
            out[#out + 1] = { match_id = m.id, authoritative = true }
        end
    end
    return out
end

-- Storage. A write's version is a counter, so every write moves it; with
-- the global content_versions true, it is the value's JSON instead (keys
-- sorted, by the Go-backed json_encode), so that a write of an unchanged
-- value keeps its version, as Nakama's (an MD5 of the value) does.
store = {}
content_versions = false
local version = 0
local function skey(c, k, u) return c .. "/" .. k .. "/" .. (u or "") end
nk.storage_read = function(reads)
    local out = {}
    for _, r in ipairs(reads) do
        local o = store[skey(r.collection, r.key, r.user_id)]
        if o ~= nil then
            out[#out + 1] = { collection = r.collection, key = r.key, user_id = r.user_id, value = o.value, version = o.version }
        end
    end
    return out
end
nk.storage_write = function(writes)
    for _, w in ipairs(writes) do
        local o = store[skey(w.collection, w.key, w.user_id)]
        if w.version == "*" and o ~= nil then error("exists") end
        if w.version ~= nil and w.version ~= "*" and (o == nil or o.version ~= w.version) then error("version") end
    end
    for _, w in ipairs(writes) do
        version = version + 1
        local v = tostring(version)
        if content_versions == true then v = "h" .. nk.json_encode(w.value) end
        store[skey(w.collection, w.key, w.user_id)] = { value = w.value, version = v }
    end
    return {}
end
nk.storage_delete = function(ids)
    for _, r in ipairs(ids) do store[skey(r.collection, r.key, r.user_id)] = nil end
end
nk.storage_list = function() return {}, nil end

function check(cond, ...)
    if not cond then error(string.format(...), 2) end
end

-- Calls fn(...) and returns its result, or nil and the {message, code} of
-- its error.
function try(fn, ...)
    local ok, result = pcall(fn, ...)
    if ok then return result, nil, nil end
    if type(result) == "table" then return nil, result[1], result[2] end
    return nil, tostring(result), nil
end

function presence(user)
    return { user_id = user, session_id = "session-" .. user, username = user, node = "node" }
end

function new_dispatcher()
    local d = { sent = {}, kicked = {} }
    d.broadcast_message = function(op, data, to, sender, reliable)
        d.sent[#d.sent + 1] = { op = op, data = data, to = to, sender = sender }
    end
    d.match_label_update = function(label) d.label = label end
    d.match_kick = function(list) d.kicked[#d.kicked + 1] = list end
    return d
end

function message(user, op, data)
    return { sender = presence(user), op_code = op, data = data or "{}", reliable = true }
end

-- The messages with op sent to user since the dispatcher was cleared (op
-- nil: all of them).
function sent_to(d, user, op)
    local n = 0
    for _, m in ipairs(d.sent) do
        if op == nil or m.op == op then
            if m.to == nil then
                n = n + 1
            else
                for _, p in ipairs(m.to) do
                    if p.user_id == user then n = n + 1 end
                end
            end
        end
    end
    return n
end
`

// luaHarness is a Lua state with the stand-in loaded and the modules on
// package.path.
type luaHarness struct {
	l *lua.LState
}

func newLuaHarness(t *testing.T) *luaHarness {
	t.Helper()
	h := &luaHarness{l: lua.NewState()}
	t.Cleanup(h.l.Close)
	h.l.PreloadModule("nakama", func(l *lua.LState) int {
		nk := l.NewTable()
		set := func(name string, fn lua.LGFunction) { nk.RawSetString(name, l.NewFunction(fn)) }
		set("json_decode", func(l *lua.LState) int {
			var v any
			if err := json.Unmarshal([]byte(l.CheckString(1)), &v); err != nil {
				l.RaiseError("json_decode: %v", err)
			}
			l.Push(goToLua(l, v))
			return 1
		})
		set("json_encode", func(l *lua.LState) int {
			b, err := json.Marshal(luaToGo(l.Get(1)))
			if err != nil {
				l.RaiseError("json_encode: %v", err)
			}
			l.Push(lua.LString(b))
			return 1
		})
		set("sha256_hash", func(l *lua.LState) int {
			// Like Nakama, which refuses an empty input.
			in := l.CheckString(1)
			if in == "" {
				l.ArgError(1, "expects input string")
				return 0
			}
			sum := sha256.Sum256([]byte(in))
			l.Push(lua.LString(hex.EncodeToString(sum[:])))
			return 1
		})
		set("hmac_sha256_hash", func(l *lua.LState) int {
			mac := hmac.New(sha256.New, []byte(l.CheckString(2)))
			mac.Write([]byte(l.CheckString(1)))
			l.Push(lua.LString(mac.Sum(nil)))
			return 1
		})
		set("base16_encode", func(l *lua.LState) int {
			l.Push(lua.LString(hex.EncodeToString([]byte(l.CheckString(1)))))
			return 1
		})
		l.Push(nk)
		return 1
	})
	h.run(t, `package.path = "./?.lua"`)
	h.run(t, harnessPrelude)
	return h
}

func (h *luaHarness) run(t *testing.T, script string) {
	t.Helper()
	if err := h.l.DoString(script); err != nil {
		t.Fatal(err)
	}
}

func goToLua(l *lua.LState, v any) lua.LValue {
	switch x := v.(type) {
	case nil:
		return lua.LNil
	case bool:
		return lua.LBool(x)
	case float64:
		return lua.LNumber(x)
	case string:
		return lua.LString(x)
	case []any:
		t := l.NewTable()
		for _, e := range x {
			t.Append(goToLua(l, e))
		}
		return t
	case map[string]any:
		t := l.NewTable()
		for k, e := range x {
			t.RawSetString(k, goToLua(l, e))
		}
		return t
	}
	return lua.LNil
}

// luaToGo: a table whose keys are 1..n is an array, any other an object.
func luaToGo(v lua.LValue) any {
	switch x := v.(type) {
	case lua.LBool:
		return bool(x)
	case lua.LNumber:
		f := float64(x)
		if f == math.Trunc(f) && math.Abs(f) < 1e15 {
			return int64(f)
		}
		return f
	case lua.LString:
		return string(x)
	case *lua.LTable:
		n := x.Len()
		count := 0
		x.ForEach(func(lua.LValue, lua.LValue) { count++ })
		if n > 0 && n == count {
			out := make([]any, 0, n)
			for i := 1; i <= n; i++ {
				out = append(out, luaToGo(x.RawGetInt(i)))
			}
			return out
		}
		out := map[string]any{}
		x.ForEach(func(k, e lua.LValue) { out[fmt.Sprint(k)] = luaToGo(e) })
		return out
	}
	return nil
}
