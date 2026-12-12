package server

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"sort"
	"strings"
	"time"

	ikemenmodules "github.com/ikemen-engine/Ikemen-GO/nakama/modules"
	lua "github.com/yuin/gopher-lua"
)

// The games' server modules, which are written for Nakama's Lua runtime,
// and as much of that runtime as they use: RPCs, hooks, matches, the local
// cache and storage (in memory). What a room does not have (leaderboards,
// SQL) is empty or fails. All of it runs under the server's lock.

//go:embed modules/*.lua
var emulatorModules embed.FS

// firstModules are loaded when the server starts: main loads IKEMEN GO's.
var firstModules = []string{"main", "melonds_channel"}

var luaEnv = map[string]string{
	// Nobody in a room is too far away.
	"IKEMEN_REGION_MATCHING": `{"own_seconds":0,"nearby_seconds":0,"open":"allowed"}`,
}

type luaHost struct {
	caller  *user // of the RPC that is running
	s       *Server
	l       *lua.LState
	env     *lua.LTable
	rpcs    map[string]*lua.LFunction
	hooks   map[string]*lua.LFunction
	onMatch *lua.LFunction
	cache   map[string]cached
	store   map[string]*stored
}

type cached struct {
	v       lua.LValue
	expires time.Time // zero: never
}

type stored struct {
	collection, key, user, value, version string
}

func newLuaHost(s *Server) (*luaHost, error) {
	h := &luaHost{s: s, l: lua.NewState(lua.Options{SkipOpenLibs: true}),
		rpcs: map[string]*lua.LFunction{}, hooks: map[string]*lua.LFunction{}, cache: map[string]cached{}, store: map[string]*stored{}}
	l := h.l
	for _, lib := range []struct {
		name string
		open lua.LGFunction
	}{{lua.LoadLibName, lua.OpenPackage}, {lua.BaseLibName, lua.OpenBase}, {lua.TabLibName, lua.OpenTable},
		{lua.StringLibName, lua.OpenString}, {lua.MathLibName, lua.OpenMath}, {lua.OsLibName, lua.OpenOs}} {
		if err := l.CallByParam(lua.P{Fn: l.NewFunction(lib.open), NRet: 0, Protect: true}, lua.LString(lib.name)); err != nil {
			return nil, err
		}
	}
	for _, name := range []string{"dofile", "loadfile"} {
		l.SetGlobal(name, lua.LNil)
	}
	osLib := l.NewTable()
	for _, name := range []string{"time", "date", "clock", "difftime"} {
		osLib.RawSetString(name, l.GetField(l.GetGlobal("os"), name))
	}
	l.SetGlobal("os", osLib)
	h.env = h.toLua(map[string]any{}).(*lua.LTable)
	for k, v := range luaEnv {
		h.env.RawSetString(k, lua.LString(v))
	}
	l.PreloadModule("nakama", h.nakama)
	sub, err := fs.Sub(emulatorModules, "modules")
	if err != nil {
		return nil, err
	}
	for _, from := range []fs.FS{ikemenmodules.FS, sub} {
		files, err := fs.Glob(from, "*.lua")
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			l.PreloadModule(strings.TrimSuffix(f, ".lua"), func(l *lua.LState) int {
				text, err := fs.ReadFile(from, f)
				if err != nil {
					l.RaiseError("%v", err)
				}
				fn, err := l.Load(strings.NewReader(string(text)), f)
				if err != nil {
					l.RaiseError("%v", err)
				}
				l.Push(fn)
				l.Call(0, 1)
				return 1
			})
		}
	}
	for _, name := range firstModules {
		if _, err := h.require(name); err != nil {
			return nil, fmt.Errorf("module %s: %w", name, err)
		}
	}
	return h, nil
}

func (h *luaHost) require(name string) (lua.LValue, error) {
	out, err := h.call(h.l.GetGlobal("require"), 1, lua.LString(name))
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

// luaError is a module's error({message, code}).
type luaError struct {
	text string
	code int
}

func (e *luaError) Error() string { return e.text }

func (h *luaHost) call(fn lua.LValue, n int, args ...lua.LValue) ([]lua.LValue, error) {
	if err := h.l.CallByParam(lua.P{Fn: fn, NRet: n, Protect: true}, args...); err != nil {
		out := &luaError{text: err.Error(), code: 13}
		var api *lua.ApiError
		if errors.As(err, &api) {
			switch v := api.Object.(type) {
			case *lua.LTable:
				out.text = lua.LVAsString(v.RawGetInt(1))
				if c, ok := v.RawGetInt(2).(lua.LNumber); ok {
					out.code = int(c)
				}
			case lua.LString:
				out.text = string(v)
			}
		}
		return nil, out
	}
	out := make([]lua.LValue, n)
	for i := range out {
		out[i] = h.l.Get(i - n)
	}
	h.l.Pop(n)
	return out, nil
}

// Values.

func (h *luaHost) toLua(v any) lua.LValue {
	switch v := v.(type) {
	case bool:
		return lua.LBool(v)
	case float64:
		return lua.LNumber(v)
	case int:
		return lua.LNumber(v)
	case string:
		return lua.LString(v)
	case []any:
		t := h.l.NewTable()
		for _, e := range v {
			t.Append(h.toLua(e))
		}
		return t
	case map[string]any:
		t := h.l.NewTable()
		for k, e := range v {
			t.RawSetString(k, h.toLua(e))
		}
		return t
	}
	return lua.LNil
}

func fromLua(v lua.LValue, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("a table is too deep")
	}
	switch v := v.(type) {
	case lua.LBool:
		return bool(v), nil
	case lua.LString:
		return string(v), nil
	case lua.LNumber:
		if f := float64(v); !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, nil
		}
		return nil, errors.New("a number is not finite")
	case *lua.LTable:
		if n := v.MaxN(); n > 0 {
			list := make([]any, n)
			for i := range list {
				var err error
				if list[i], err = fromLua(v.RawGetInt(i+1), depth+1); err != nil {
					return nil, err
				}
			}
			return list, nil
		}
		out := map[string]any{}
		var err error
		v.ForEach(func(k, e lua.LValue) {
			x, ee := fromLua(e, depth+1)
			if ee != nil {
				err = ee
			}
			out[k.String()] = x
		})
		return out, err
	}
	return nil, nil
}

func (h *luaHost) presence(p presence) *lua.LTable {
	t := h.l.NewTable()
	t.RawSetString("user_id", lua.LString(p.UserID))
	t.RawSetString("session_id", lua.LString(p.SessionID))
	t.RawSetString("username", lua.LString(p.Username))
	t.RawSetString("node", lua.LString(p.Node))
	return t
}

func (h *luaHost) context(mode string, p *presence) *lua.LTable {
	t := h.l.NewTable()
	t.RawSetString("env", h.env)
	t.RawSetString("execution_mode", lua.LString(mode))
	t.RawSetString("node", lua.LString(node))
	if p != nil {
		t.RawSetString("user_id", lua.LString(p.UserID))
		t.RawSetString("username", lua.LString(p.Username))
		if p.SessionID != "" {
			t.RawSetString("session_id", lua.LString(p.SessionID))
		}
	}
	return t
}

func jsonLua(h *luaHost, b []byte) (lua.LValue, error) {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return lua.LNil, err
	}
	return h.toLua(v), nil
}

// What the server calls.

func (h *luaHost) rpc(id string, u *user, payload string) (string, int, error) {
	fn := h.rpcs[id]
	if fn == nil {
		return "", 5, errors.New("RPC function not found")
	}
	h.caller = u
	defer func() { h.caller = nil }()
	out, err := h.call(fn, 1, h.context("rpc", &presence{UserID: u.id, Username: u.name}), lua.LString(payload))
	if err != nil {
		e := err.(*luaError)
		if e.code == 13 {
			h.s.opt.Logf("%s: %v", id, err)
		}
		return "", e.code, err
	}
	return lua.LVAsString(out[0]), 0, nil
}

// before passes a client's message through the module's hook for it, which
// may change it; nil when the hook refuses it.
func (h *luaHost) before(name string, c *client, raw json.RawMessage) (json.RawMessage, error) {
	fn := h.hooks[strings.ReplaceAll(name, "_", "")]
	if fn == nil {
		return raw, nil
	}
	body, err := jsonLua(h, raw)
	if err != nil {
		return nil, errors.New("The message is not valid.")
	}
	t := h.l.NewTable()
	t.RawSetString(name, body)
	out, err := h.call(fn, 1, h.context("before", &c.p), t)
	if err != nil {
		return nil, err
	}
	t, ok := out[0].(*lua.LTable)
	if !ok {
		return nil, nil
	}
	v, err := fromLua(t.RawGetString(name), 0)
	if err != nil || v == nil {
		return nil, err
	}
	return json.Marshal(v)
}

// matched asks the modules for the match of a group that the matchmaker
// made; "" for a relayed one.
func (h *luaHost) matched(group []*ticket) string {
	if h.onMatch == nil {
		return ""
	}
	users := h.l.NewTable()
	for _, t := range group {
		props := h.l.NewTable()
		for k, v := range t.strings {
			props.RawSetString(k, lua.LString(v))
		}
		for k, v := range t.numbers {
			props.RawSetString(k, lua.LNumber(v))
		}
		u := h.l.NewTable()
		u.RawSetString("presence", h.presence(t.c.p))
		u.RawSetString("properties", props)
		u.RawSetString("party_id", lua.LString(""))
		users.Append(u)
	}
	out, err := h.call(h.onMatch, 1, h.context("matchmaker", nil), users)
	if err != nil {
		h.s.opt.Logf("matchmaker: %v", err)
		return ""
	}
	id := lua.LVAsString(out[0])
	if h.s.matches[id] == nil {
		return ""
	}
	return id
}

// Matches that a module runs.

type luaMatch struct {
	h        *luaHost
	m        *match
	handlers *lua.LTable
	ctx      *lua.LTable
	disp     *lua.LTable
	state    lua.LValue
	tick     int64
	queue    []*lua.LTable
	kicks    []*client
	ended    bool
}

func (h *luaHost) createMatch(module string, params lua.LValue) (string, error) {
	if len(h.s.matches) >= maxMatches {
		return "", errors.New("the room has too many matches")
	}
	if h.caller != nil {
		n := 0
		for _, m := range h.s.matches {
			if m.owner == h.caller {
				n++
			}
		}
		if n >= maxMatchesOf {
			return "", errors.New("you have made too many matches")
		}
	}
	v, err := h.require(module)
	if err != nil {
		return "", err
	}
	handlers, ok := v.(*lua.LTable)
	if !ok {
		return "", fmt.Errorf("module %s runs no matches", module)
	}
	m := h.s.newMatch()
	m.owner = h.caller
	g := &luaMatch{h: h, m: m, handlers: handlers, ctx: h.context("match", nil)}
	g.ctx.RawSetString("match_id", lua.LString(m.id))
	g.ctx.RawSetString("match_node", lua.LString(node))
	g.disp = h.l.SetFuncs(h.l.NewTable(), map[string]lua.LGFunction{
		"broadcast_message":          g.broadcast,
		"broadcast_message_deferred": g.broadcast,
		"match_label_update":         func(l *lua.LState) int { m.label = l.CheckString(1); return 0 },
		"match_kick": func(l *lua.LState) int {
			l.CheckTable(1).ForEach(func(_, p lua.LValue) {
				if c := g.member(p); c != nil {
					g.kicks = append(g.kicks, c)
				}
			})
			return 0
		},
	})
	if params == nil || params == lua.LNil {
		params = h.l.NewTable()
	}
	out, err := h.call(handlers.RawGetString("match_init"), 3, g.ctx, params)
	if err == nil && out[0] == lua.LNil {
		err = errors.New("the match did not start")
	}
	if err != nil {
		delete(h.s.matches, m.id)
		return "", err
	}
	rate := float64(lua.LVAsNumber(out[1]))
	if rate < 1 || rate > 60 {
		rate = 10
	}
	g.state, m.label, m.game = out[0], lua.LVAsString(out[2]), g
	g.ctx.RawSetString("match_tick_rate", lua.LNumber(rate))
	go func() {
		t := time.NewTicker(time.Duration(float64(time.Second) / rate))
		defer t.Stop()
		for {
			select {
			case <-h.s.stop:
				return
			case <-t.C:
			}
			ended := false
			h.s.locked(func() {
				g.step()
				ended = g.ended
			})
			if ended {
				return
			}
		}
	}()
	return m.id, nil
}

// member is the member of the match whose presence this is.
func (g *luaMatch) member(p lua.LValue) *client {
	t, ok := p.(*lua.LTable)
	if !ok {
		return nil
	}
	c := g.h.s.clients[lua.LVAsString(t.RawGetString("session_id"))]
	if c == nil || c.matches[g.m.id] == nil {
		return nil
	}
	return c
}

func (g *luaMatch) broadcast(l *lua.LState) int {
	op, data := int64(l.CheckNumber(1)), []byte(l.OptString(2, ""))
	var from *presence
	if t, ok := l.Get(4).(*lua.LTable); ok {
		from = &presence{
			UserID:    lua.LVAsString(t.RawGetString("user_id")),
			SessionID: lua.LVAsString(t.RawGetString("session_id")),
			Username:  lua.LVAsString(t.RawGetString("username")),
			Node:      lua.LVAsString(t.RawGetString("node")),
		}
	}
	out := dataMessage(g.m.id, op, data, l.OptBool(5, true), from)
	if t, ok := l.Get(3).(*lua.LTable); ok {
		t.ForEach(func(_, p lua.LValue) {
			if c := g.member(p); c != nil {
				c.send(out)
			}
		})
		return 0
	}
	for _, c := range g.m.members {
		c.send(out)
	}
	return 0
}

// run calls one of the match's handlers and keeps the state it returns.
func (g *luaMatch) run(name string, n int, args ...lua.LValue) []lua.LValue {
	fn := g.handlers.RawGetString(name)
	if g.ended || fn == lua.LNil {
		return nil
	}
	g.ctx.RawSetString("match_label", lua.LString(g.m.label))
	out, err := g.h.call(fn, n, append([]lua.LValue{g.ctx, g.disp, lua.LNumber(g.tick), g.state}, args...)...)
	if err != nil {
		g.h.s.opt.Logf("match %s: %v", name, err)
		g.end()
		return nil
	}
	if out[0] == lua.LNil {
		g.end()
		return nil
	}
	g.state = out[0]
	for len(g.kicks) > 0 {
		c := g.kicks[0]
		g.kicks = g.kicks[1:]
		if c.matches[g.m.id] != nil {
			c.leaveMatch(g.m)
		}
	}
	return out
}

func (g *luaMatch) end() {
	if !g.ended {
		g.ended = true
		g.h.s.endMatch(g.m)
	}
}

func (g *luaMatch) step() {
	messages := g.h.l.NewTable()
	for _, m := range g.queue {
		messages.Append(m)
	}
	g.queue = nil
	g.run("match_loop", 1, messages)
	g.tick++
}

func (g *luaMatch) mayJoin(c *client, metadata map[string]string) (string, bool) {
	t := g.h.l.NewTable()
	for k, v := range metadata {
		t.RawSetString(k, lua.LString(v))
	}
	out := g.run("match_join_attempt", 3, g.h.presence(c.p), t)
	if out == nil {
		return "Match not found", false
	}
	if lua.LVAsBool(out[1]) {
		return "", true
	}
	reason := lua.LVAsString(out[2])
	if reason == "" {
		reason = "The match refused you"
	}
	return reason, false
}

func (g *luaMatch) one(c *client) *lua.LTable {
	t := g.h.l.NewTable()
	t.Append(g.h.presence(c.p))
	return t
}

func (g *luaMatch) joined(c *client) { g.run("match_join", 1, g.one(c)) }
func (g *luaMatch) left(c *client)   { g.run("match_leave", 1, g.one(c)) }

func (g *luaMatch) message(c *client, op int64, data []byte, reliable bool) {
	if len(g.queue) >= 1024 {
		return
	}
	t := g.h.l.NewTable()
	t.RawSetString("sender", g.h.presence(c.p))
	t.RawSetString("op_code", lua.LNumber(op))
	t.RawSetString("data", lua.LString(data))
	t.RawSetString("reliable", lua.LBool(reliable))
	t.RawSetString("receive_time_ms", lua.LNumber(time.Now().UnixMilli()))
	g.queue = append(g.queue, t)
}

// The "nakama" module.

func (h *luaHost) nakama(l *lua.LState) int {
	s := h.s
	one := func(v lua.LValue) int { l.Push(v); return 1 }
	none := func(*lua.LState) int { return 0 }
	empty := func(*lua.LState) int { return one(l.NewTable()) }
	log := func(l *lua.LState) int { s.opt.Logf("%s", l.CheckString(1)); return 0 }
	register := func(to map[string]*lua.LFunction) lua.LGFunction {
		return func(l *lua.LState) int {
			to[strings.ToLower(l.CheckString(2))] = l.CheckFunction(1)
			return 0
		}
	}
	fail := func(err error) {
		if err != nil {
			l.RaiseError("%v", err)
		}
	}
	listed := func(list []obj) lua.LValue {
		t := l.NewTable()
		for _, m := range list {
			t.Append(h.toLua(map[string]any(m)))
		}
		return t
	}
	nk := l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		"logger_debug": none, "logger_info": none, "logger_warn": log, "logger_error": log,

		"register_rpc":                register(h.rpcs),
		"register_rt_before":          register(h.hooks),
		"register_rt_after":           none,
		"register_req_before":         none, // of requests that a room does not take
		"register_req_after":          none,
		"register_matchmaker_matched": func(l *lua.LState) int { h.onMatch = l.CheckFunction(1); return 0 },
		"run_once": func(l *lua.LState) int {
			l.Push(l.CheckFunction(1))
			l.Push(h.context("run_once", nil))
			l.Call(1, 0)
			return 0
		},

		"time":    func(*lua.LState) int { return one(lua.LNumber(time.Now().UnixMilli())) },
		"uuid_v4": func(*lua.LState) int { return one(lua.LString(newID())) },
		"json_encode": func(l *lua.LState) int {
			v, err := fromLua(l.Get(1), 0)
			fail(err)
			b, err := json.Marshal(v)
			fail(err)
			return one(lua.LString(b))
		},
		"json_decode": func(l *lua.LState) int {
			v, err := jsonLua(h, []byte(l.CheckString(1)))
			fail(err)
			return one(v)
		},
		"sha256_hash": func(l *lua.LState) int {
			sum := sha256.Sum256([]byte(l.CheckString(1)))
			return one(lua.LString(hex.EncodeToString(sum[:])))
		},
		"hmac_sha256_hash": func(l *lua.LState) int {
			mac := hmac.New(sha256.New, []byte(l.CheckString(2)))
			mac.Write([]byte(l.CheckString(1)))
			return one(lua.LString(mac.Sum(nil)))
		},
		"base16_encode": func(l *lua.LState) int {
			return one(lua.LString(hex.EncodeToString([]byte(l.CheckString(1)))))
		},
		"base64_encode": func(l *lua.LState) int {
			return one(lua.LString(base64.StdEncoding.EncodeToString([]byte(l.CheckString(1)))))
		},

		"localcache_get": func(l *lua.LState) int {
			c, ok := h.cache[l.CheckString(1)]
			if !ok || !c.expires.IsZero() && time.Now().After(c.expires) {
				return one(l.Get(2))
			}
			return one(c.v)
		},
		"localcache_put": func(l *lua.LState) int {
			now := time.Now()
			if len(h.cache) > 10000 {
				for k, c := range h.cache {
					if !c.expires.IsZero() && now.After(c.expires) {
						delete(h.cache, k)
					}
				}
			}
			c := cached{v: l.Get(2)}
			if ttl := l.OptNumber(3, 0); ttl > 0 {
				c.expires = now.Add(time.Duration(float64(ttl) * float64(time.Second)))
			}
			h.cache[l.CheckString(1)] = c
			return 0
		},
		"localcache_delete": func(l *lua.LState) int { delete(h.cache, l.CheckString(1)); return 0 },

		"match_create": func(l *lua.LState) int {
			id, err := h.createMatch(l.CheckString(1), l.Get(2))
			fail(err)
			return one(lua.LString(id))
		},
		"match_get": func(l *lua.LState) int {
			m := s.matches[l.CheckString(1)]
			if m == nil {
				return one(lua.LNil)
			}
			return one(h.toLua(map[string]any(m.describe())))
		},
		"match_list": func(l *lua.LState) int {
			var only *bool
			if b, ok := l.Get(2).(lua.LBool); ok {
				v := bool(b)
				only = &v
			}
			return one(listed(s.listMatches(l.OptInt(1, 1), only, l.OptString(3, ""), l.OptInt(4, 0), l.OptInt(5, maxUsers), l.OptString(6, ""))))
		},
		"match_signal": func(l *lua.LState) int {
			m := s.matches[l.CheckString(1)]
			if m == nil || m.game == nil {
				l.RaiseError("match not found")
			}
			out := m.game.run("match_signal", 2, lua.LString(l.OptString(2, "")))
			if out == nil {
				return one(lua.LNil)
			}
			return one(out[1])
		},

		"users_get_id": func(l *lua.LState) int {
			t := l.NewTable()
			l.CheckTable(1).ForEach(func(_, id lua.LValue) {
				if u := s.users[lua.LVAsString(id)]; u != nil {
					d := u.describe()
					d["user_id"] = u.id
					t.Append(h.toLua(map[string]any(d)))
				}
			})
			return one(t)
		},
		"account_update_id": func(l *lua.LState) int {
			u := s.users[l.CheckString(1)]
			if u == nil {
				l.RaiseError("account not found")
			}
			if name := l.OptString(3, ""); name != "" && !s.rename(u, name) {
				l.RaiseError("Username is already in use.")
			}
			if name := l.OptString(4, ""); name != "" {
				u.display = name
			}
			return 0
		},

		"storage_read":   h.storageRead,
		"storage_write":  h.storageWrite,
		"storage_delete": h.storageDelete,
		"storage_list":   h.storageList,

		// A notification reaches a player who is in the room now.
		"notification_send": func(l *lua.LState) int {
			content, err := fromLua(l.Get(3), 0)
			fail(err)
			text, _ := json.Marshal(content)
			to := l.CheckString(1)
			note := obj{"id": newID(), "subject": l.CheckString(2), "content": string(text), "code": l.CheckInt(4),
				"sender_id": l.OptString(5, ""), "create_time": time.Now().UTC().Format(time.RFC3339), "persistent": false}
			for _, c := range s.clients {
				if c.user.id == to {
					c.send(obj{"notifications": obj{"notifications": []obj{note}}})
				}
			}
			return 0
		},

		// Not in a room.
		"leaderboard_create": none, "leaderboard_record_delete": none,
		"leaderboard_record_write": empty, "leaderboard_records_list": empty, "leaderboards_get_id": empty,
	})
	missing := l.NewTable()
	missing.RawSetString("__index", l.NewFunction(func(l *lua.LState) int {
		name := l.CheckString(2)
		return one(l.NewFunction(func(l *lua.LState) int {
			l.RaiseError("%s is not available in a room", name)
			return 0
		}))
	}))
	l.SetMetatable(nk, missing)
	return one(nk)
}

func field(t *lua.LTable, name string) string { return lua.LVAsString(t.RawGetString(name)) }

func storeKey(t *lua.LTable) string {
	return field(t, "collection") + "\x00" + field(t, "key") + "\x00" + storeUser(field(t, "user_id"))
}

func (h *luaHost) object(o *stored) *lua.LTable {
	t := h.l.NewTable()
	for k, v := range map[string]string{"collection": o.collection, "key": o.key, "user_id": o.user, "version": o.version} {
		t.RawSetString(k, lua.LString(v))
	}
	v, _ := jsonLua(h, []byte(o.value))
	t.RawSetString("value", v)
	return t
}

func (h *luaHost) storageRead(l *lua.LState) int {
	out := l.NewTable()
	l.CheckTable(1).ForEach(func(_, r lua.LValue) {
		if t, ok := r.(*lua.LTable); ok {
			if o := h.store[storeKey(t)]; o != nil {
				out.Append(h.object(o))
			}
		}
	})
	l.Push(out)
	return 1
}

func (h *luaHost) storageWrite(l *lua.LState) int {
	var writes []*stored
	l.CheckTable(1).ForEach(func(_, r lua.LValue) {
		t, ok := r.(*lua.LTable)
		if !ok {
			l.RaiseError("expects a list of objects")
		}
		old, version := h.store[storeKey(t)], field(t, "version")
		if version == "*" && old != nil || version != "" && version != "*" && (old == nil || old.version != version) {
			l.RaiseError("Storage write rejected - version check failed.")
		}
		v, err := fromLua(t.RawGetString("value"), 0)
		if err != nil {
			l.RaiseError("%v", err)
		}
		b, _ := json.Marshal(v)
		sum := md5.Sum(b)
		writes = append(writes, &stored{field(t, "collection"), field(t, "key"), storeUser(field(t, "user_id")), string(b), hex.EncodeToString(sum[:])})
	})
	if len(h.store)+len(writes) > 20000 {
		l.RaiseError("the room keeps too much")
	}
	acks := l.NewTable()
	for _, o := range writes {
		h.store[o.collection+"\x00"+o.key+"\x00"+o.user] = o
		ack := l.NewTable()
		ack.RawSetString("collection", lua.LString(o.collection))
		ack.RawSetString("key", lua.LString(o.key))
		ack.RawSetString("user_id", lua.LString(o.user))
		ack.RawSetString("version", lua.LString(o.version))
		acks.Append(ack)
	}
	l.Push(acks)
	return 1
}

func (h *luaHost) storageDelete(l *lua.LState) int {
	l.CheckTable(1).ForEach(func(_, r lua.LValue) {
		if t, ok := r.(*lua.LTable); ok {
			delete(h.store, storeKey(t))
		}
	})
	return 0
}

// storageList answers a page of a collection and the cursor of the next.
func (h *luaHost) storageList(l *lua.LState) int {
	owner, all := storeUser(lua.LVAsString(l.Get(1))), l.Get(1) == lua.LNil
	collection, limit := l.CheckString(2), max(l.OptInt(3, 100), 1)
	after, err := hex.DecodeString(l.OptString(4, ""))
	if err != nil {
		l.RaiseError("expects a valid cursor")
	}
	var keys []string
	for k, o := range h.store {
		if o.collection == collection && (all || o.user == owner) && k > string(after) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	cursor := ""
	if len(keys) > limit {
		keys = keys[:limit]
		cursor = hex.EncodeToString([]byte(keys[limit-1]))
	}
	out := l.NewTable()
	for _, k := range keys {
		out.Append(h.object(h.store[k]))
	}
	l.Push(out)
	l.Push(lua.LString(cursor))
	return 2
}

// storeUser is an object's owner; Nakama's for none is the zero id.
func storeUser(id string) string {
	if id == "00000000-0000-0000-0000-000000000000" {
		return ""
	}
	return id
}
