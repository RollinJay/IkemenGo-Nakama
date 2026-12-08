package ikemenmodules

// ikemen_replays.lua: the ranked replays for players. replay_sets lists the
// settled sets a player has a kept replay of, replay_file serves a set's
// replay in parts, both behind a session, a setting and a rate limit.

import "testing"

const replaysPrelude = `
ranked = require("ikemen_ranked")
replays = require("ikemen_replays")

A = "0000000a-0000-4000-8000-00000000000a"
B = "0000000b-0000-4000-8000-00000000000b"
C = "0000000c-0000-4000-8000-00000000000c"
D = "0000000d-0000-4000-8000-00000000000d"
NOW = now_ms

-- The set index in order (newest first), paged by nk.storage_list with a
-- cursor that is the offset of the next entry.
index_list = {}
nk.storage_list = function(owner, collection, limit, cursor)
    if collection ~= ranked.INDEX then return {}, nil end
    local from = tonumber(cursor) or 0
    local out = {}
    for i = from + 1, math.min(from + limit, #index_list) do
        out[#out + 1] = { collection = collection, key = string.format("%013d:%s", i, index_list[i]),
            user_id = owner, value = { match_id = index_list[i] } }
    end
    local last = from + limit
    return out, last < #index_list and tostring(last) or nil
end

-- A replay with n streams worth of frames; a long header so the file is
-- longer than a few parts.
function stream(tag, segment)
    return {
        header = '{"engine":"e","segment":' .. (segment or 0) .. ',"match_info":{"tag":"' .. tag .. '"}}',
        chunks = { '{"from":0,"data":"' .. tag .. '-1"}', '{"from":1,"data":"' .. tag .. '-2"}' },
        final = '{"final_frame":2,"content":"c-' .. tag .. '"}',
        frames = 2,
        at = 1700000000,
    }
end

function put_replay(id, uid, opts)
    opts = opts or {}
    local streams = opts.streams or { stream(uid:sub(1, 8)) }
    local bytes = opts.bytes or 100
    local value = { match_id = id, user_id = uid, username = "u" .. uid:sub(8, 8), streams = streams,
        bytes = bytes, complete = opts.complete == true, expires = opts.expires or (math.floor(NOW / 1000) + 86400),
        stored = math.floor(NOW / 1000) }
    store["ikemen_ranked_replays/" .. id .. ":" .. uid .. "/"] = { value = value, version = "r" }
    return value
end

-- A recorded set, added to the index (newest last added = later in the
-- index, so add them in the order they should be listed).
function put_set(id, o)
    o = o or {}
    local p1, p2 = o.p1 or A, o.p2 or B
    local value = { match_id = id, session = id, set = o.set or 1, game = o.game or "g", best_of = 3,
        status = o.status or "settled", created = 1700000000, ended = 1700000100,
        players = { { user_id = p1, username = "one" }, { user_id = p2, username = "two" } },
        results = o.results, winner = o.winner, replays = {} }
    if o.replay ~= false then
        for _, uid in ipairs(o.replayers or { p1 }) do
            local r = put_replay(id, uid, o.replay_opts)
            value.replays[uid] = { user_id = uid, bytes = r.bytes, complete = r.complete }
        end
    end
    store["ikemen_ranked_sets/" .. id .. "/"] = { value = value, version = "v" }
    index_list[#index_list + 1] = id
    return value
end

function ctx(user, env) return { user_id = user, env = env or {} } end
function sets_call(context, req) return rpcs.ikemen_tournament_replay_sets(context, nk.json_encode(req)) end
function file_call(context, req) return rpcs.ikemen_tournament_replay_file(context, nk.json_encode(req)) end
function ids(out)
    local l = {}
    for _, s in ipairs(out.sets) do l[#l + 1] = s.match_id end
    return table.concat(l, ",")
end
function code_of(fn, ...)
    local r, msg, code = try(fn, ...)
    check(r == nil, "expected an error, got a result")
    return code, msg
end
`

const replaysListScript = `
-- Listed, newest first (index order).
put_set("s1")                                                  -- listed
put_set("s2", { status = "open" })                             -- not settled
put_set("s3", { status = "disputed" })
put_set("s4", { status = "void" })
put_set("s5", { p1 = C, p2 = D })                              -- A did not play it
put_set("s6", { replay = false })                              -- no replay kept
put_set("s7", { game = "other" })                              -- listed unless game filters
put_set("s8", { p1 = B, p2 = A, replayers = { B } })           -- A is the second player
put_set("s9", { results = { [A] = { won = true }, [B] = { won = false } } })
put_set("s10", { winner = B })                                 -- won from winner
put_set("s11", { results = { [A] = { won = false }, [B] = { won = true } }, winner = A }) -- results first

local out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(ids(out) == "s1,s7,s8,s9,s10,s11", "listed: %s", ids(out))
check(out.cursor == "", "cursor: %q", tostring(out.cursor))
check(out.days == 30, "days: %s", tostring(out.days))
local by = {}
for _, s in ipairs(out.sets) do by[s.match_id] = s end
check(by.s1.players[1].won == nil and by.s1.players[2].won == nil, "no result, no winner: won must be absent")
check(by.s1.bytes == 100 and by.s1.game == "g" and by.s1.best_of == 3 and by.s1.set == 1, "set fields")
check(by.s1.players[1].user_id == A and by.s1.players[1].username == "one", "players")
check(by.s9.players[1].won == true and by.s9.players[2].won == false, "won from results")
check(by.s10.players[1].won == false and by.s10.players[2].won == true, "won from winner")
check(by.s11.players[1].won == false and by.s11.players[2].won == true, "results beat winner")

-- Another player's sets (the second player's list).
out = nk.json_decode(sets_call(ctx(A), { user_id = string.upper(B) }))
check(ids(out) == "s1,s7,s8,s9,s10,s11", "B's sets: %s", ids(out))
out = nk.json_decode(sets_call(ctx(A), { user_id = C }))
check(ids(out) == "s5", "C's sets: %s", ids(out))

-- The game filter.
out = nk.json_decode(sets_call(ctx(A), { user_id = A, game = "other" }))
check(ids(out) == "s7", "game filter: %s", ids(out))
out = nk.json_decode(sets_call(ctx(A), { user_id = A, game = "" }))
check(#out.sets == 6, "empty game filter: %d", #out.sets)

-- A set listed for the bytes of the replay replay_file would serve.
put_set("s12", { replayers = { A, B }, replay_opts = nil })
store["ikemen_ranked_sets/s12/"].value.replays[B].bytes = 500
cache = {} -- the answers are cached for SETS_CACHE_SECONDS: the data changed
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(out.sets[#out.sets].match_id == "s12" and out.sets[#out.sets].bytes == 500, "longest replay bytes")
store["ikemen_ranked_sets/s12/"].value.replays[B].complete = true
cache = {}
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(out.sets[#out.sets].bytes == 500, "complete replay bytes")
store["ikemen_ranked_sets/s12/"].value.replays[A].complete = true
store["ikemen_ranked_sets/s12/"].value.replays[A].bytes = 7
cache = {}
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(out.sets[#out.sets].bytes == 7, "first complete replay bytes: %s", tostring(out.sets[#out.sets].bytes))

-- Refusals.
local code = code_of(sets_call, ctx(A), { user_id = "not-a-uuid" })
check(code == 3, "bad user_id code %s", tostring(code))
code = code_of(sets_call, ctx(A), {})
check(code == 3, "missing user_id code %s", tostring(code))
code = code_of(sets_call, ctx(A), { user_id = "xyz" .. A })
check(code == 3, "non-hex user_id code %s", tostring(code))
code = code_of(sets_call, ctx(nil), { user_id = A })
check(code == 7, "no session code %s", tostring(code))
code = code_of(sets_call, ctx(""), { user_id = A })
check(code == 7, "empty session code %s", tostring(code))
code = code_of(sets_call, ctx(A, { IKEMEN_RANKED_REPLAYS_PUBLIC = "off" }), { user_id = A })
check(code == 7, "setting off code %s", tostring(code))
code = code_of(file_call, ctx(A, { IKEMEN_RANKED_REPLAYS_PUBLIC = "off" }), { match_id = "s1" })
check(code == 7, "setting off (file) code %s", tostring(code))
out = nk.json_decode(sets_call(ctx(A, { IKEMEN_RANKED_REPLAYS_PUBLIC = "on" }), { user_id = A }))
check(#out.sets > 0, "setting on")
`

func TestReplaysSetsList(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysListScript)
}

const replaysPagingScript = `
replays.PAGE_SIZE = 2
replays.PAGES = 2
for i = 1, 7 do
    -- Odd ones are the user's, the rest another pair's.
    if i % 2 == 1 then put_set("p" .. i) else put_set("p" .. i, { p1 = C, p2 = D }) end
end

-- 7 index entries, 2 per page, 2 pages per call: p1..p4, cursor on.
local out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(ids(out) == "p1,p3", "first call: %s", ids(out))
check(out.cursor ~= "", "first call has a cursor")
local cursor = out.cursor
out = nk.json_decode(sets_call(ctx(A), { user_id = A, cursor = cursor }))
check(ids(out) == "p5,p7", "second call: %s", ids(out))
check(out.cursor == "", "second call reached the end: %q", tostring(out.cursor))

-- Exactly PAGES pages left: the cursor is "" when the list ended.
replays.PAGES = 4
cache = {} -- the first call's answer is cached
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(ids(out) == "p1,p3,p5,p7" and out.cursor == "", "one call reads it all: %s %q", ids(out), tostring(out.cursor))

-- A page can hold no sets of the user.
out = nk.json_decode(sets_call(ctx(A), { user_id = C }))
check(ids(out) == "p2,p4,p6" and out.cursor == "", "C: %s", ids(out))
replays.PAGES = 1
out = nk.json_decode(sets_call(ctx(A), { user_id = A, game = "none" }))
check(#out.sets == 0 and out.cursor ~= "", "empty page still has a cursor")
`

func TestReplaysSetsPaging(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysPagingScript)
}

const replaysFileScript = `
-- Refused: open, disputed, void sets, unknown sets.
put_set("open", { status = "open" })
put_set("disp", { status = "disputed" })
put_set("void", { status = "void" })
for _, id in ipairs({ "open", "disp", "void", "missing" }) do
    local code = code_of(file_call, ctx(A), { match_id = id })
    check(code == 5, "%s: code %s", id, tostring(code))
end
check(code_of(file_call, ctx(A), {}) == 3, "no match_id")
check(code_of(file_call, ctx(A), { match_id = "s", part = 0 }) == 3, "part 0")
check(code_of(file_call, ctx(nil), { match_id = "s" }) == 7, "no session")

-- The longest replay when none is complete.
local sa = { stream("aaaaaaaa") }
local sb = { stream("bbbbbbbb"), stream("bbbbbbbb2", 1) }
put_set("long", { replayers = { A, B } })
put_replay("long", A, { streams = sa, bytes = 10 })
put_replay("long", B, { streams = sb, bytes = 20 })
store["ikemen_ranked_sets/long/"].value.replays[A].bytes = 10
store["ikemen_ranked_sets/long/"].value.replays[B].bytes = 20
local best = store["ikemen_ranked_replays/long:" .. B .. "/"].value
local expect = ranked.replay_file(best)
local out = nk.json_decode(file_call(ctx(A), { match_id = "long" }))
check(out.text == expect and out.parts == 1 and out.part == 1, "longest served")
check(out.bytes == #expect and out.complete == false and out.matches == 1, "longest fields: %s %s", tostring(out.bytes), tostring(out.matches))
check(out.file_name == ranked.replay_file_name(store["ikemen_ranked_sets/long/"].value, best), "file name")

-- The first complete one, though a longer one exists.
put_set("comp", { replayers = { A, B } })
put_replay("comp", A, { streams = { stream("aaaaaaaa") }, bytes = 10, complete = true })
put_replay("comp", B, { streams = { stream("bbbbbbbb"), stream("cccccccc") }, bytes = 999, complete = true })
store["ikemen_ranked_sets/comp/"].value.replays[A] = { user_id = A, bytes = 10, complete = true }
store["ikemen_ranked_sets/comp/"].value.replays[B] = { user_id = B, bytes = 999, complete = true }
best = store["ikemen_ranked_replays/comp:" .. A .. "/"].value
out = nk.json_decode(file_call(ctx(C), { match_id = "comp" }))
check(out.text == ranked.replay_file(best) and out.complete == true, "first complete served")

-- A complete replay after an incomplete longer one.
put_set("comp2", { replayers = { A, B } })
put_replay("comp2", A, { streams = { stream("aaaaaaaa"), stream("aaaaaaab") }, bytes = 900 })
put_replay("comp2", B, { streams = { stream("bbbbbbbb") }, bytes = 10, complete = true })
store["ikemen_ranked_sets/comp2/"].value.replays[A] = { user_id = A, bytes = 900, complete = false }
store["ikemen_ranked_sets/comp2/"].value.replays[B] = { user_id = B, bytes = 10, complete = true }
best = store["ikemen_ranked_replays/comp2:" .. B .. "/"].value
out = nk.json_decode(file_call(ctx(C), { match_id = "comp2" }))
check(out.text == ranked.replay_file(best) and out.complete == true, "complete beats longer")

-- Parts.
replays.CHUNK_BYTES = 64
best = store["ikemen_ranked_replays/long:" .. B .. "/"].value
expect = ranked.replay_file(best)
local first = nk.json_decode(file_call(ctx(A), { match_id = "long" }))
local n = first.parts
check(n == math.ceil(#expect / 64) and n > 2, "parts: %s for %d bytes", tostring(n), #expect)
local texts = {}
for part = 1, n do
    local o = nk.json_decode(file_call(ctx(A), { match_id = "long", part = part }))
    check(o.part == part and o.parts == n and o.bytes == #expect, "part %d fields", part)
    check(#o.text <= 64 and (part == n or #o.text == 64), "part %d size %d", part, #o.text)
    texts[#texts + 1] = o.text
end
check(table.concat(texts) == expect, "parts joined differ from the file")
local code = code_of(file_call, ctx(A), { match_id = "long", part = n + 1 })
check(code == 3, "part past the last: code %s", tostring(code))
local default = nk.json_decode(file_call(ctx(A), { match_id = "long" }))
check(default.part == 1 and default.text == texts[1], "default part is 1")
replays.CHUNK_BYTES = 512 * 1024

-- No replay kept: not found.
put_set("none", { replay = false })
code = code_of(file_call, ctx(A), { match_id = "none" })
check(code == 5, "no replay code %s", tostring(code))

-- An expired replay is 5, and is gone from the set's list afterwards.
put_set("old", { replay_opts = { expires = math.floor(NOW / 1000) - 1 } })
local code, msg = code_of(file_call, ctx(A), { match_id = "old" })
check(code == 5 and string.find(msg, "expired", 1, true), "expired: %s %s", tostring(code), tostring(msg))

-- One of two replays expired: the other is served.
put_set("half", { replayers = { A, B } })
put_replay("half", A, { expires = math.floor(NOW / 1000) - 5 })
put_replay("half", B, { streams = { stream("bbbbbbbb") } })
best = store["ikemen_ranked_replays/half:" .. B .. "/"].value
out = nk.json_decode(file_call(ctx(A), { match_id = "half" }))
check(out.text == ranked.replay_file(best), "the unexpired replay served")
`

func TestReplaysFile(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysFileScript)
}

const replaysRateScript = `
put_set("s1")
local n = replays.SETS_PER_MINUTE
for i = 1, n do
    sets_call(ctx(A), { user_id = A })
end
local code = code_of(sets_call, ctx(A), { user_id = A })
check(code == 8, "set %d: code %s", n + 1, tostring(code))
-- Another player is not limited, nor is replay_file (its own limit).
sets_call(ctx(B), { user_id = A })
file_call(ctx(A), { match_id = "s1" })
-- The next minute starts over.
now_ms = now_ms + 61000
sets_call(ctx(A), { user_id = A })

-- A lowered limit.
replays.PARTS_PER_MINUTE = 3
now_ms = now_ms + 120000
for i = 1, 3 do file_call(ctx(C), { match_id = "s1" }) end
check(code_of(file_call, ctx(C), { match_id = "s1" }) == 8, "file limit")
`

func TestReplaysRateLimit(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysRateScript)
}

// Replays whose text has multi-byte characters, cut into parts of every size.
const replaysUTF8Script = `
local function utf8_stream(segment)
    return {
        header = '{"engine":"e","segment":' .. segment .. ',"match_info":{"p1":"Pelé","p2":"悟空","p3":"悟空 Pelé"}}',
        chunks = { '{"from":0,"data":"é悟é"}', '{"from":1,"data":"悟空悟空"}' },
        final = '{"final_frame":2,"content":"c-悟空"}',
        frames = 2,
        at = 1700000000,
    }
end
put_set("u8")
put_replay("u8", A, { streams = { utf8_stream(0), utf8_stream(1) }, bytes = 10 })
local best = store["ikemen_ranked_replays/u8:" .. A .. "/"].value
local expect = ranked.replay_file(best)
check(string.find(expect, "悟空", 1, true) and string.find(expect, "Pelé", 1, true), "multi-byte text in the file")

local function continuation(b) return b >= 0x80 and b < 0xC0 end
local naive_splits = 0
for size = 20, 120 do
    replays.CHUNK_BYTES = size
    -- part_ends alone: every part at most size, no part starting inside a character.
    local ends = replays.part_ends(expect)
    check(ends[#ends] == #expect, "size %d: the parts reach the end", size)
    local from = 1
    for i, last in ipairs(ends) do
        check(last >= from and last - from + 1 <= size, "size %d part %d: length %d", size, i, last - from + 1)
        if i > 1 then
            check(not continuation(string.byte(expect, from)), "size %d part %d starts inside a character", size, i)
        end
        if from + size - 1 < #expect and continuation(string.byte(expect, from + size)) then
            naive_splits = naive_splits + 1
        end
        from = last + 1
    end
    -- Through the RPC.
    local first = nk.json_decode(file_call(ctx(A), { match_id = "u8" }))
    local texts = {}
    for part = 1, first.parts do
        local o = nk.json_decode(file_call(ctx(A), { match_id = "u8", part = part }))
        check(#o.text > 0 and not continuation(string.byte(o.text, 1)), "size %d part %d starts inside a character", size, part)
        check(not string.find(o.text, "\239\191\189", 1, true), "size %d part %d holds U+FFFD", size, part)
        check(o.bytes == #expect, "size %d part %d bytes", size, part)
        texts[#texts + 1] = o.text
    end
    check(table.concat(texts) == expect, "size %d: the joined parts differ from the file", size)
    cache = {}
    now_ms = now_ms + 61000 -- the rate limit window
end
check(naive_splits > 0, "a cut at the size would have split a character somewhere")
replays.CHUNK_BYTES = 512 * 1024
`

func TestReplaysFileUTF8Parts(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysUTF8Script)
}

// A stream with a line break in a stored message ends the file before it.
const replaysLineBreakScript = `
local warnings = 0
local warn = nk.logger_warn
nk.logger_warn = function(text) warnings = warnings + 1 end
local clean, tainted = stream("cleancl1"), stream("taintedt", 1)
tainted.chunks[2] = '{"from":1,"data":"x\ny"}'
local third = stream("afterafter", 1)
put_set("lb")
put_replay("lb", A, { streams = { clean, tainted, third }, bytes = 10 })
local best = store["ikemen_ranked_replays/lb:" .. A .. "/"].value

local only_first = ranked.replay_file({ match_id = "lb", stored = best.stored, streams = { clean } })
local text = ranked.replay_file(best)
check(text == only_first, "the file holds the first stream only")
check(string.find(text, "cleancl1", 1, true), "first stream is in")
check(not string.find(text, "taintedt", 1, true) and not string.find(text, "afterafter", 1, true), "no line of the tainted stream or after it")
check(not string.find(text, "x\ny", 1, true), "no line from the tainted chunk")
check(warnings == 1, "one warning: %d", warnings)

local out = nk.json_decode(file_call(ctx(A), { match_id = "lb" }))
check(out.text == only_first, "the RPC serves the first stream's lines only")
check(not string.find(out.text, "taintedt", 1, true) and not string.find(out.text, "x\ny", 1, true), "RPC: nothing tainted")

-- CR in the header, in the final message; and a tainted first stream: an empty file.
local t2 = stream("headcr01"); t2.header = '{"engine":"e","segment":0,\r"match_info":{}}'
local t3 = stream("finalcr1"); t3.final = '{"final_frame":2,\r"content":"c"}'
for i, bad in ipairs({ t2, t3 }) do
    local file = ranked.replay_file({ match_id = "lb", stored = 1, streams = { clean, bad } })
    check(file == only_first, "bad %d: the file ends before the stream", i)
    file = ranked.replay_file({ match_id = "lb", stored = 1, streams = { bad } })
    check(file == "\n", "bad %d first: no line (%q)", i, file)
end
nk.logger_warn = warn
`

func TestReplaysFileLineBreak(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysLineBreakScript)
}

// The built file and the list answers are cached.
const replaysCacheScript = `
put_set("c1", { replay_opts = { streams = { stream("aaaaaaaa"), stream("aaaaaaab", 1) } } })
replays.CHUNK_BYTES = 64
local builds = 0
local build = ranked.replay_file
ranked.replay_file = function(...) builds = builds + 1; return build(...) end

local first = nk.json_decode(file_call(ctx(A), { match_id = "c1" }))
check(builds == 1 and first.parts > 2, "first call builds: %d, %d parts", builds, first.parts)
local second = nk.json_decode(file_call(ctx(A), { match_id = "c1", part = 2 }))
check(builds == 1, "another part does not build again: %d", builds)
check(second.part == 2 and second.parts == first.parts and second.file_name == first.file_name
    and second.matches == first.matches and second.complete == first.complete, "cached fields")
file_call(ctx(B), { match_id = "c1", part = first.parts })
check(builds == 1, "another player's call is served from the cache: %d", builds)

-- Just before the time the file is kept: cached; after it: built again.
now_ms = now_ms + replays.FILE_CACHE_SECONDS * 1000 - 1
file_call(ctx(A), { match_id = "c1", part = 3 })
check(builds == 1, "within FILE_CACHE_SECONDS: %d", builds)
now_ms = now_ms + 1
file_call(ctx(A), { match_id = "c1", part = 3 })
check(builds == 2, "after FILE_CACHE_SECONDS the file is built again: %d", builds)
file_call(ctx(A), { match_id = "c1", part = 1 })
check(builds == 2, "and cached again: %d", builds)

-- A replay stored again (another stored) is built at once, with its new content.
local value = store["ikemen_ranked_replays/c1:" .. A .. "/"].value
value.stored = value.stored + 5
value.streams = { stream("newnewne") }
local out = nk.json_decode(file_call(ctx(A), { match_id = "c1", part = 1 }))
check(builds == 3, "a replay stored again is built at once: %d", builds)
check(out.bytes == #build(value) and string.find(out.text, "newnewne", 1, true) ~= nil, "the new replay is served")
file_call(ctx(A), { match_id = "c1", part = 1 })
check(builds == 3, "the new one is cached: %d", builds)
ranked.replay_file = build
replays.CHUNK_BYTES = 512 * 1024
`

func TestReplaysFileCache(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysCacheScript)
}

const replaysSetsCacheScript = `
put_set("k1")
local call = { user_id = A }
local out = nk.json_decode(sets_call(ctx(A), call))
check(ids(out) == "k1", "first: %s", ids(out))
put_set("k2")
out = nk.json_decode(sets_call(ctx(A), call))
check(ids(out) == "k1", "within SETS_CACHE_SECONDS the cached answer: %s", ids(out))
out = nk.json_decode(sets_call(ctx(B), call))
check(ids(out) == "k1", "the cache is not per caller: %s", ids(out))
-- Another game filter or user is another answer.
out = nk.json_decode(sets_call(ctx(A), { user_id = A, game = "g" }))
check(ids(out) == "k1,k2", "another filter is read: %s", ids(out))
now_ms = now_ms + replays.SETS_CACHE_SECONDS * 1000 - 1
out = nk.json_decode(sets_call(ctx(A), call))
check(ids(out) == "k1", "just before the time: %s", ids(out))
now_ms = now_ms + 1
out = nk.json_decode(sets_call(ctx(A), call))
check(ids(out) == "k1,k2", "after SETS_CACHE_SECONDS it is read again: %s", ids(out))
`

func TestReplaysSetsCache(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysSetsCacheScript)
}

// Lists and file names use the players' online names (display name, else
// username), not the username stored with the set.
const replaysNamesScript = `
local asked = 0
nk.users_get_id = function(ids)
    asked = asked + 1
    local out = {}
    for _, id in ipairs(ids) do
        if id == A then out[#out + 1] = { user_id = A, username = "xQzRandom1", display_name = "  Goku\tMain  " } end
        if id == B then out[#out + 1] = { user_id = B, username = "VegetaUser", display_name = "" } end
    end
    return out
end
put_set("n1")
put_set("n2", { p1 = A, p2 = C })
local out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(asked == 1, "one users_get_id call for the page: %d", asked)
local s1, s2 = out.sets[1], out.sets[2]
check(s1.players[1].name == "GokuMain", "display name, cleaned: %q", s1.players[1].name)
check(s1.players[1].username == "one", "username kept: %q", s1.players[1].username)
check(s1.players[2].name == "VegetaUser", "no display name: username: %q", s1.players[2].name)
check(s2.players[2].name == "two", "unknown user: the stored username: %q", s2.players[2].name)

local file = nk.json_decode(file_call(ctx(A), { match_id = "n1" }))
check(string.find(file.file_name, "GokuMain vs VegetaUser", 1, true) ~= nil, "file name: %s", file.file_name)
check(string.find(file.file_name, ", GokuMain).replay", 1, true) ~= nil, "whose replay: %s", file.file_name)

-- users_get_id failing falls back to the stored names.
nk.users_get_id = function() error("down") end
cache = {}
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(out.sets[1].players[1].name == "one", "fallback: %q", out.sets[1].players[1].name)

-- A long name is cut on a character boundary.
nk.users_get_id = function(ids) return { { user_id = A, username = "u", display_name = string.rep("a", 31) .. "\195\169xyz" } } end
cache = {}
out = nk.json_decode(sets_call(ctx(A), { user_id = A }))
check(out.sets[1].players[1].name == string.rep("a", 31), "cut before the two-byte character: %q", out.sets[1].players[1].name)
`

func TestReplaysOnlineNames(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, replaysPrelude)
	h.run(t, replaysNamesScript)
}
