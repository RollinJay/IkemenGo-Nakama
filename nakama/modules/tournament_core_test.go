package ikemenmodules

// The tournament core (ikemen_tournament_core.lua), offline: the seeded
// generator, seeding and separation, single and double elimination (byes,
// shapes, the losers' bracket and the grand-final reset), pools into a
// bracket, Swiss, redraws, results and undo, standings and the export,
// the schedule, and series points (placement snapshots and standings).
// Every test stores the tournament as JSON between steps, as the server
// does, so a table storage would break shows up here.

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const tournamentCorePrelude = `
core = require("ikemen_tournament_core")

-- must returns v, or fails with the message.
function must(v, msg)
    if v == nil then error(tostring(msg), 2) end
    return v
end

-- refused checks that a call failed with a message holding text.
function refused(text, v, msg)
    if v ~= nil then error("not refused: " .. text, 2) end
    if not tostring(msg):find(text, 1, true) then
        error(string.format("refused with %q, want %q", tostring(msg), text), 2)
    end
end

-- stored: the tournament as storage gives it back (JSON).
function stored(t)
    local c = nk.json_decode(nk.json_encode(t))
    core.ensure(c)
    return c
end

function make(format, n, options, fields)
    local t = must(core.new({ id = "t1", name = "Cup", format = format, options = options or {} }))
    for i = 1, n do
        local f = { name = "P" .. i }
        if fields then for k, v in pairs(fields(i) or {}) do f[k] = v end end
        must(core.add_entrant(t, f))
    end
    return t
end

function ready(t)
    local out = {}
    for _, s in ipairs(t.sets) do if s.status == "ready" then out[#out + 1] = s end end
    return out
end

function seed_of(t, id) return core.find_entrant(t, id).final_seed end

-- play reports every ready set until the tournament ends: pick(t, s)
-- returns the winner (by default the better seed). Returns the stored
-- tournament.
function play(t, pick)
    pick = pick or function(t, s) return seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b end
    local guard = 0
    while t.state == "running" do
        guard = guard + 1
        check(guard < 5000, "play does not end")
        local list = ready(t)
        check(#list > 0, "running with no ready set")
        local s = list[1]
        must(core.report(t, s.id, { winner = pick(t, s) }))
        t = stored(t)
    end
    return t
end

-- A deterministic coin for random results.
coin = core.rng(7)
function random_pick(t, s) return core.rng_int(coin, 2) == 1 and s.a or s.b end

function losses(t)
    local l = {}
    for _, s in ipairs(t.sets) do
        if s.status == "done" and s.loser then l[s.loser] = (l[s.loser] or 0) + 1 end
    end
    return l
end

function count(t, pred)
    local n = 0
    for _, s in ipairs(t.sets) do if pred(s) then n = n + 1 end end
    return n
end

SIZES = { 2, 3, 5, 8, 13, 16, 33 }
`

func tournamentHarness(t *testing.T) *luaHarness {
	h := newLuaHarness(t)
	h.run(t, tournamentCorePrelude)
	return h
}

// The generator gives the same numbers everywhere (Park and Miller's
// minimal standard), and shuffles follow from it.
func TestTournamentRandom(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local r = core.rng(42)
local want = { 2027382, 1226992407, 551494037, 961371815 }
for i, w in ipairs(want) do
    local got = core.rng_next(r)
    check(got == w, "value %d: %s, want %d", i, tostring(got), w)
end
check(core.hash("cup") == 193488781, "hash %s", tostring(core.hash("cup")))
local function shuffled(seed)
    local l = {}
    for i = 1, 20 do l[i] = i end
    return table.concat(core.shuffle(core.rng(seed), l), ",")
end
check(shuffled("a") == shuffled("a"), "same seed, other shuffle")
check(shuffled("a") ~= shuffled("b"), "other seeds, same shuffle")
for _ = 1, 1000 do
    local v = core.rng_int(r, 6)
    check(v >= 1 and v <= 6 and v == math.floor(v), "rng_int %s", tostring(v))
end
`)
}

// Seeding: organiser seeds first, then points, then entry order; the
// standard bracket order; byes to the top seeds.
func TestTournamentSeeding(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = must(core.new({ id = "t", name = "Cup", format = "single" }))
must(core.add_entrant(t, { name = "late" }))                     -- e1
must(core.add_entrant(t, { name = "rated", points = 1500 }))     -- e2
must(core.add_entrant(t, { name = "seed2", seed = 2 }))          -- e3
must(core.add_entrant(t, { name = "rated high", points = 1800 }))-- e4
must(core.add_entrant(t, { name = "seed1", seed = 1, points = 1 }))-- e5
must(core.add_entrant(t, { name = "later" }))                    -- e6
local order = table.concat(core.seed_order(t), ",")
check(order == "e5,e3,e4,e2,e1,e6", "seed order %s", order)

check(table.concat(core.bracket_order(8), ",") == "1,8,4,5,2,7,3,6", "order 8")
check(table.concat(core.bracket_order(16), ",") == "1,16,8,9,4,13,5,12,2,15,7,10,3,14,6,11", "order 16")
check(core.tier_of_seed(1) == 1 and core.tier_of_seed(2) == 2 and core.tier_of_seed(4) == 3 and core.tier_of_seed(5) == 4
    and core.tier_of_seed(16) == 5, "tiers")
check(core.meet_round(0, 1) == 1 and core.meet_round(0, 3) == 2 and core.meet_round(0, 7) == 3 and core.meet_round(5, 6) == 2, "meet")

-- Byes go to the top seeds: 13 entrants in 16 slots, seeds 1-3 get them.
local b = make("single", 13)
must(core.start(b))
local byes = {}
for _, s in ipairs(b.sets) do
    if s.kind == "bye" then byes[#byes + 1] = seed_of(b, s.winner) end
end
table.sort(byes)
check(table.concat(byes, ",") == "1,2,3", "byes to %s", table.concat(byes, ","))
-- Round one: 1-16 (bye), 8-9, 4-13, ...
local w = core.find_set(b, "W1-2")
check(seed_of(b, w.a) == 8 and seed_of(b, w.b) == 9, "W1-2 %s-%s", seed_of(b, w.a), seed_of(b, w.b))
`)
}

// Single elimination: shapes, byes and placements for every sample size.
func TestTournamentSingleElimination(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
for _, n in ipairs(SIZES) do
    local t = make("single", n)
    must(core.start(t))
    t = stored(t)
    local size = 1
    while size < n do size = size * 2 end
    check(#t.sets == size - 1, "%d: %d sets", n, #t.sets)
    check(count(t, function(s) return s.kind == "bye" end) == size - n, "%d: byes", n)
    t = play(t)
    check(t.state == "finished", "%d: %s", n, t.state)
    local st = core.standings(t)
    check(#st == n, "%d: %d rows", n, #st)
    check(st[1].placement == 1 and seed_of(t, st[1].id) == 1, "%d: champion", n)
    check(st[2].placement == 2 and seed_of(t, st[2].id) == 2, "%d: runner-up", n)
    if n >= 3 then check(st[3].placement == 3, "%d: third %s", n, tostring(st[3].placement)) end
    if n >= 5 then check(st[5].placement == 5, "%d: fifth %s", n, tostring(st[5].placement)) end
    -- Everyone but the champion lost exactly once.
    local l = losses(t)
    for _, r in ipairs(st) do
        check((l[r.id] or 0) == (r.placement == 1 and 0 or 1), "%d: %s lost %d", n, r.id, l[r.id] or 0)
    end
end
-- Random winners still end with one champion.
for _, n in ipairs(SIZES) do
    local t = make("single", n)
    must(core.start(t))
    t = play(t, random_pick)
    local ones = 0
    for _, r in ipairs(core.standings(t)) do if r.placement == 1 then ones = ones + 1 end end
    check(ones == 1, "%d: %d champions", n, ones)
end
`)
}

// Double elimination: the losers' bracket takes every winners' side loser,
// everyone but the champion leaves with two losses (with the reset), and
// the grand final resets only when the losers' side wins it.
func TestTournamentDoubleElimination(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
for _, n in ipairs(SIZES) do
    for rep = 1, 3 do
        local t = make("double", n)
        must(core.start(t))
        local pick = nil
        if rep > 1 then pick = random_pick end
        t = play(t, pick)
        check(t.state == "finished", "%d: %s", n, t.state)
        local st = core.standings(t)
        local l = losses(t)
        local champion = st[1]
        check(champion.placement == 1, "%d: no champion", n)
        if rep == 1 then check(seed_of(t, champion.id) == 1, "%d: champion seed %d", n, seed_of(t, champion.id)) end
        check((l[champion.id] or 0) <= 1, "%d: champion lost %d", n, l[champion.id] or 0)
        for _, r in ipairs(st) do
            if r.id ~= champion.id then
                check(l[r.id] == 2, "%d rep %d: %s lost %s times", n, rep, r.id, tostring(l[r.id]))
                check(r.placement ~= nil and r.placement >= 2, "%d: %s placement %s", n, r.id, tostring(r.placement))
            end
        end
        check(st[2].placement == 2, "%d: second", n)
        if n >= 3 then check(st[3].placement == 3, "%d: third %s", n, tostring(st[3].placement)) end
        if n >= 4 then check(st[4].placement == 4, "%d: fourth %s", n, tostring(st[4].placement)) end
    end
end

-- The losers' bracket of 8: L1 takes W1's losers, L2 W2's (reversed),
-- L4 the winners' final loser.
local t = make("double", 8)
must(core.start(t))
check(core.find_set(t, "W1-1").loser_next == "L1-1" and core.find_set(t, "W1-2").loser_slot == "b", "W1 drops")
check(core.find_set(t, "W2-1").loser_next == "L2-2" and core.find_set(t, "W2-2").loser_next == "L2-1", "W2 drops reversed")
check(core.find_set(t, "W3-1").loser_next == "L4-1", "winners' final drop")
check(core.find_set(t, "L4-1").next == "GF1" and core.find_set(t, "L4-1").next_slot == "b", "losers' final")

-- The reset: the losers' side wins the first grand final.
local function to_grand_final(reset)
    local t = make("double", 4, { grand_final_reset = reset })
    must(core.start(t))
    while true do
        local list = ready(t)
        local s = list[1]
        if s.id == "GF1" then return t, s end
        must(core.report(t, s.id, { winner = seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b }))
        t = stored(t)
    end
end
local t2, gf = to_grand_final(true)
local winners_side, losers_side = gf.a, gf.b
must(core.report(t2, "GF1", { winner = losers_side, scores = { 1, 3 } }))
t2 = stored(t2)
local gf2 = core.find_set(t2, "GF2")
check(gf2.status == "ready" and gf2.a == winners_side and gf2.b == losers_side, "reset %s", gf2.status)
check(t2.state == "running", "finished before the reset")
must(core.report(t2, "GF2", { winner = losers_side }))
t2 = stored(t2)
check(t2.state == "finished" and core.standings(t2)[1].id == losers_side, "reset winner")
-- The winners' side wins the first grand final: no reset.
local t3, gf3 = to_grand_final(true)
must(core.report(t3, "GF1", { winner = gf3.a }))
t3 = stored(t3)
check(core.find_set(t3, "GF2").status == "dead" and t3.state == "finished", "no reset needed")
-- Without the reset option, the first grand final decides.
local t4, gf4 = to_grand_final(false)
check(core.find_set(t4, "GF2") == nil, "a GF2 without the reset option")
must(core.report(t4, "GF1", { winner = gf4.b }))
t4 = stored(t4)
check(t4.state == "finished" and core.standings(t4)[1].id == gf4.b, "no reset")
`)
}

// Pools: snake seeding, a full round robin in each pool, and the top of
// each pool placed in the bracket by pool rank, pool winners apart and
// players of the same pool on opposite halves.
func TestTournamentPools(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("pools", 12, { pools = 3, advance = 2 })
local draft = must(core.place(t))
local function names(list)
    local out = {}
    for i, id in ipairs(list) do out[i] = core.find_entrant(t, id).name end
    return table.concat(out, ",")
end
-- Snake: 1 2 3 | 6 5 4 | 7 8 9 | 12 11 10
check(names(draft.pools[1]) == "P1,P6,P7,P12", "pool 1 %s", names(draft.pools[1]))
check(names(draft.pools[2]) == "P2,P5,P8,P11", "pool 2 %s", names(draft.pools[2]))
check(names(draft.pools[3]) == "P3,P4,P9,P10", "pool 3 %s", names(draft.pools[3]))
must(core.start(t))
t = stored(t)
check(count(t, function(s) return s.phase == "pools" end) == 3 * 6, "pool sets")
-- Every pair of a pool meets once.
local met = {}
for _, s in ipairs(t.sets) do
    local k = s.a < s.b and s.a .. s.b or s.b .. s.a
    check(not met[k], "%s twice", k)
    met[k] = true
end
-- Play the pools (better seed wins): the bracket starts.
while t.phase == "pools" do
    local s = ready(t)[1]
    must(core.report(t, s.id, { winner = seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b, scores = seed_of(t, s.a) < seed_of(t, s.b) and { 2, 0 } or { 0, 2 } }))
    t = stored(t)
end
check(t.phase == "bracket", "phase %s", tostring(t.phase))
-- Pool winners P1 P2 P3 are the bracket's top seeds, then runners-up P6 P5 P4.
check(names(t.bracket.seeds) == "P1,P2,P3,P6,P5,P4", "bracket seeds %s", names(t.bracket.seeds))
-- Each pool's two players are on opposite halves (positions 0-3 and 4-7 of 8).
local half = {}
for i, id in ipairs(t.bracket.slots) do
    if id ~= "" then half[id] = (i <= #t.bracket.slots / 2) and 1 or 2 end
end
for p, members in ipairs(t.pools) do
    local adv = {}
    for _, id in ipairs(members) do if half[id] then adv[#adv + 1] = id end end
    check(#adv == 2 and half[adv[1]] ~= half[adv[2]], "pool %d players on one half", p)
end
t = play(t)
check(t.state == "finished", "state %s", t.state)
local st = core.standings(t)
check(st[1].name == "P1" and st[1].placement == 1, "champion %s", st[1].name)
-- Those who did not advance come after the bracket's six, third places first.
check(st[7].placement == 7 and st[7].pool_rank == 3, "seventh %s rank %s", tostring(st[7].placement), tostring(st[7].pool_rank))
check(st[10].placement == 10 and st[10].pool_rank == 4, "tenth %s", tostring(st[10].placement))

-- Pools into a double-elimination bracket.
local d = make("pools", 16, { pools = 4, advance = 2, bracket = "double" })
must(core.start(d))
d = play(d, random_pick)
check(d.state == "finished" and core.find_set(d, "GF1") ~= nil, "pools into double")

-- Too few entrants for the pools.
refused("2 pools need at least 4 entrants", core.place(make("pools", 3)))
refused("every pool needs more than 2", core.place(make("pools", 8, { pools = 4 })))
`)
}

// Swiss: no rematches when they can be avoided, at most one bye each, to
// the lowest-ranked player without one, and the default round count.
func TestTournamentSwiss(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
for _, n in ipairs(SIZES) do
    local t = make("swiss", n)
    must(core.start(t))
    local rounds = t.swiss.rounds
    local want = 0
    local p = 1
    while p < n do p = p * 2; want = want + 1 end
    check(rounds == want, "%d: %d rounds, want %d", n, rounds, want)
    t = play(t, random_pick)
    check(t.state == "finished" and t.swiss.round == rounds, "%d: %s round %d", n, t.state, t.swiss.round)
    local met, byes = {}, {}
    for _, s in ipairs(t.sets) do
        if s.a and s.b then
            local k = s.a < s.b and s.a .. "|" .. s.b or s.b .. "|" .. s.a
            check(not met[k], "%d: rematch %s", n, k)
            met[k] = true
        elseif s.kind == "bye" then
            check(not byes[s.winner], "%d: second bye for %s", n, s.winner)
            byes[s.winner] = true
        end
    end
    -- Every player plays (or has a bye) once a round.
    for r = 1, rounds do
        local seen = {}
        for _, s in ipairs(t.sets) do
            if s.round == r then
                for _, id in ipairs({ s.a, s.b }) do
                    if id then check(not seen[id], "%d: %s twice in round %d", n, id, r); seen[id] = true end
                end
            end
        end
        local k = 0
        for _ in pairs(seen) do k = k + 1 end
        check(k == n, "%d: round %d has %d players", n, r, k)
    end
    check(#core.standings(t) == n, "%d: standings", n)
end

-- Round one: the top half plays the bottom half; the bye goes to the
-- lowest seed, and in round two to the lowest-ranked player without one.
local t = make("swiss", 7)
must(core.start(t))
local function pairing(id)
    local s = core.find_set(t, id)
    return seed_of(t, s.a) .. "-" .. (s.b and seed_of(t, s.b) or "bye")
end
check(pairing("S1-1") == "1-4" and pairing("S1-2") == "2-5" and pairing("S1-3") == "3-6", "round 1 %s %s %s",
    pairing("S1-1"), pairing("S1-2"), pairing("S1-3"))
check(pairing("S1-bye") == "7-bye", "bye %s", pairing("S1-bye"))
-- The better seed wins round 1: 1, 2, 3 and 7 (the bye) have a win; the
-- lowest ranked of those without a win is 6, who gets the bye now.
for _, id in ipairs({ "S1-1", "S1-2", "S1-3" }) do
    local s = core.find_set(t, id)
    must(core.report(t, id, { winner = s.a }))
end
t = stored(t)
check(t.swiss.round == 2, "round %d", t.swiss.round)
check(pairing("S2-bye") == "6-bye", "round 2 bye %s", pairing("S2-bye"))

-- Too many rounds.
refused("can play at most 3 Swiss rounds", core.place(make("swiss", 4, { swiss_rounds = 4 })))
`)
}

// Swiss pairing stays quick when a rule cannot hold: a team with most of
// the players is let go at once, and one work limit covers every search
// (and every bye tried) of a level.
func TestTournamentSwissWork(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- A search that cannot succeed stops at the limit, counting every player
-- it looks at.
local list, score = {}, {}
for i = 1, 40 do list[i] = "p" .. i; score[list[i]] = 0 end
local work = { left = 5000 }
local r = core.pair_dfs(list, score, function(p, q) return p ~= "p40" and q ~= "p40" end, false, work)
check(r == nil and work.left < 0 and work.left > -100, "search: %s, work left %s", tostring(r), tostring(work.left))
work = { left = math.huge }
check(#core.pair_dfs(list, score, function() return true end, false, work) == 20, "no rules: pairs")

-- 200 of 255 on one team, apart until the final: the team rule gives way
-- at once (it took over a minute).
for _, n in ipairs({ 255, 256 }) do
    local t = make("swiss", n, { separation = { team_until = 2 } }, function(i)
        if i <= 200 then return { team = "Big" } end
    end)
    local c = os.clock()
    must(core.start(t))
    check(os.clock() - c < 5, "%d: round one took %.1f s", n, os.clock() - c)
    local rel = t.swiss.relaxed.R1
    check(rel and rel[1].rule == "same_team", "%d: relaxed %s", n, rel and rel[1].rule or "none")
end

-- A player kept apart from everyone else (no team or region to count):
-- the levels with keep-apart pairs run out of work, quickly, and the
-- pair gives way.
local k = make("swiss", 255)
local ka = {}
for i = 1, 255 do if i ~= 200 then ka[#ka + 1] = { a = "e200", b = "e" .. i } end end
must(core.set_keep_apart(k, ka))
local c = os.clock()
must(core.start(k))
check(os.clock() - c < 5, "keep-apart: round one took %.1f s", os.clock() - c)
local rel = k.swiss.relaxed.R1
check(rel and rel[1].rule == "keep_apart" and #rel == 1, "keep-apart: relaxed %s", rel and rel[1].rule or "none")
`)
}

// Redraws: deterministic for a seed; a round is drawn only once the round
// before is over; double elimination shuffles within a round only.
func TestTournamentRedraw(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local function run(format, n, seed)
    local t = make(format, n, { redraw = true, seed = seed })
    must(core.start(t))
    t = stored(t)
    -- Round two waits for round one.
    if format ~= "swiss" then
        local first = ready(t)[1]
        must(core.report(t, first.id, { winner = first.a }))
        t = stored(t)
        for _, s in ipairs(t.sets) do
            if s.round == 2 and s.bracket == "W" then check(s.status == "pending", "%s ready early", s.id) end
        end
    end
    local log = {}
    t = play(t, function(t, s)
        log[#log + 1] = s.id .. ":" .. core.find_entrant(t, s.a).name .. "-" .. core.find_entrant(t, s.b).name
        return seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b
    end)
    check(t.state == "finished", "%s %d: %s", format, n, t.state)
    return table.concat(log, " "), t
end
for _, format in ipairs({ "single", "double", "swiss" }) do
    for _, n in ipairs({ 8, 13, 16 }) do
        local a, ta = run(format, n, "x")
        local b = run(format, n, "x")
        check(a == b, "%s %d: two runs differ", format, n)
        local c = run(format, n, "other")
        check(a ~= c, "%s %d: the seed changes nothing", format, n)
        if format == "double" then
            local l = losses(ta)
            local champ = core.standings(ta)[1].id
            for _, e in ipairs(ta.entrants) do
                if e.id ~= champ then check(l[e.id] == 2, "double %d: %s lost %s", n, e.id, tostring(l[e.id])) end
            end
        end
    end
end

-- The organiser draws an unplayed round again.
local t = make("single", 8, { redraw = true, seed = 1 })
must(core.start(t))
for _ = 1, 4 do
    local s = ready(t)[1]
    must(core.report(t, s.id, { winner = s.a }))
end
local before = {}
for _, s in ipairs(t.sets) do if s.round == 2 then before[#before + 1] = s.a .. s.b end end
local drew
for _ = 1, 5 do
    drew = must(core.redraw(t))
    local now = {}
    for _, s in ipairs(t.sets) do if s.round == 2 then now[#now + 1] = s.a .. s.b end end
    if table.concat(now) ~= table.concat(before) then break end
end
check(drew[1] == "W2", "redrew %s", tostring(drew[1]))
-- Once a set of the round has a result, there is nothing to redraw.
must(core.report(t, "W2-1", { winner = core.find_set(t, "W2-1").a }))
refused("nothing to redraw", core.redraw(t))
-- Swiss round one drawn again: the round is made again, not lost.
local sw = make("swiss", 8, { redraw = true, seed = 2 })
must(core.start(sw))
must(core.redraw(sw))
sw = stored(sw)
check(sw.swiss.round == 1 and #ready(sw) == 4 and sw.state == "running", "Swiss round one redrawn: round %d, %d ready",
    sw.swiss.round, #ready(sw))
-- Without the option, no redraw once running.
local plain = make("single", 4)
must(core.start(plain))
refused("does not redraw", core.redraw(plain))
`)
}

// Separation: rules hold when they can, by swaps within seed tiers; when
// they cannot, the lowest-priority broken rule is relaxed and reported.
func TestTournamentSeparation(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- Seeds 1 and 16 share a team: they would meet in round one.
local t = make("single", 16, { separation = { team_until = 8 } }, function(i)
    if i == 1 or i == 16 then return { team = "Crew" } end
end)
local d = must(core.place(t))
check(#d.relaxed == 0, "relaxed %d", #d.relaxed)
check(#core.check(t) == 0, "rules broken")
local pos = {}
for i, id in ipairs(d.slots) do pos[id] = i - 1 end
local one, sixteen = core.seed_order(t)[1], core.seed_order(t)[16]
local r = core.meet_round(pos[one], pos[sixteen])
check(16 / 2 ^ (r - 1) <= 8, "teammates meet in round %d", r)
-- Seed 1 stays put; 16 moved within its tier (positions of seeds 9-16).
check(pos[one] == 0, "seed 1 moved")

-- Four teams of four in 16, apart until the top 4: every rule holds.
local teams = make("single", 16, { separation = { team_until = 4 } }, function(i) return { team = "T" .. (i % 4) } end)
local d2 = must(core.place(teams))
check(#d2.relaxed == 0 and #core.check(teams) == 0, "four teams: %d relaxed", #d2.relaxed)

-- Pools: teammates in different pools.
local pools = make("pools", 12, { pools = 3, separation = { team_until = 2 } }, function(i)
    if i == 1 or i == 6 or i == 7 then return { team = "Crew" } end
end)
local d3 = must(core.place(pools))
check(#d3.relaxed == 0 and #core.check(pools) == 0, "pools: relaxed %d", #d3.relaxed)

-- Impossible: everyone on one team, apart until the final. The team rule
-- is relaxed and reported.
local all = make("single", 8, { separation = { team_until = 2 } }, function() return { team = "One" } end)
local d4 = must(core.place(all))
check(#d4.relaxed == 1 and d4.relaxed[1].rule == "same_team" and #d4.relaxed[1].pairs > 0, "relaxed %s",
    d4.relaxed[1] and d4.relaxed[1].rule or "none")

-- A keep-apart pair and a region rule that cannot both hold: the region
-- rule (lower priority) gives way, the pair stays apart.
local kr = make("single", 4, { separation = { region_until = 2 } }, function(i)
    return { region = (i % 2 == 1) and "EU" or "NA" }
end)
local ids = core.seed_order(kr)
-- Seeds 1 and 4 meet in round one; kept apart until the final, 4 swaps
-- with 3, and then 1 meets 3 (both EU) and 2 meets 4 (both NA).
must(core.set_keep_apart(kr, { { a = ids[1], b = ids[4] } }))
local d5 = must(core.place(kr))
local p5 = {}
for i, id in ipairs(d5.slots) do p5[id] = i - 1 end
check(core.meet_round(p5[ids[1]], p5[ids[4]]) == 2, "keep-apart pair meets early")
local rules = {}
for _, x in ipairs(d5.relaxed) do rules[#rules + 1] = x.rule end
check(table.concat(rules, ",") == "same_region", "relaxed %s", table.concat(rules, ","))

-- Top seeds in different quarters hold, and a manual move that breaks
-- them is reported.
local top = make("single", 16, { separation = { top_apart = 4 } })
must(core.place(top))
check(#core.check(top) == 0, "top 4 broken")
local o = core.seed_order(top)
local broken = must(core.swap(top, o[2], o[5]))
check(#broken == 1 and broken[1].rule == "top_seeds", "swap report %s", broken[1] and broken[1].rule or "none")
check(top.draft.moves == 1, "moves")
-- A change places the bracket again, dropping the move.
must(core.add_entrant(top, { name = "new" }))
local note = core.refresh(top)
check(note and note:find("1 manual move", 1, true), "note %s", tostring(note))
check(top.draft.moves == 0 and #core.check(top) == 0, "placed again")

-- Redraws keep the rules: two teammates never meet in a drawn round while
-- the rule holds.
for seed = 1, 10 do
    local rt = make("single", 16, { redraw = true, seed = seed, separation = { team_until = 4 } }, function(i)
        if i == 1 or i == 2 or i == 3 or i == 4 then return { team = "Crew" } end
    end)
    must(core.start(rt))
    rt = play(rt, function(t, s)
        local ta, tb = core.find_entrant(t, s.a).team, core.find_entrant(t, s.b).team
        if s.bracket == "W" and s.round <= 2 then
            check(not (ta == "Crew" and tb == "Crew"), "seed %d: teammates meet in %s", seed, s.id)
        end
        return seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b
    end)
end

-- A rule with more pairs than placement looks at is relaxed at once, and
-- the report says why.
core.MAX_CONSTRAINTS = 100
local wide = make("single", 32, { separation = { region_until = 2 } }, function(i) return { region = "R" .. (i % 2) } end)
local dw = must(core.place(wide))
check(#dw.relaxed == 1 and dw.relaxed[1].rule == "same_region" and dw.relaxed[1].too_many, "too many: %s",
    dw.relaxed[1] and dw.relaxed[1].rule or "none")
local cw = core.check(wide)
check(cw[1] and cw[1].rule == "same_region" and cw[1].too_many, "check of a rule with too many pairs")
core.MAX_CONSTRAINTS = 20000

-- 256 entrants in 32 teams place quickly and hold the rule.
local big = make("double", 256, { separation = { team_until = 16, region_until = 64 } }, function(i)
    return { team = "T" .. (i % 32), region = "R" .. (i % 5) }
end)
local d6 = must(core.place(big))
for _, x in ipairs(d6.relaxed) do check(x.rule ~= "same_team", "256: team rule relaxed") end
`)
}

// Results: validation, players' claims, undo (and what it refuses),
// disqualifications and no-shows.
func TestTournamentResults(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("single", 8, { best_of = 3 })
must(core.start(t))
local s = core.find_set(t, "W1-1")
refused("winner must be one of", core.report(t, "W1-1", { winner = "e99" }))
refused("no set", core.report(t, "W9-9", { winner = s.a }))
refused("won more games", core.report(t, "W1-1", { winner = s.a, scores = { 1, 2 } }))
refused("winner wins 2 games", core.report(t, "W1-1", { winner = s.a, scores = { 3, 0 } }))
refused("two numbers", core.report(t, "W1-1", { winner = s.a, scores = { 2 } }))
refused("not ready", core.report(t, "W2-1", { winner = s.a }))
refused("not both", core.report(t, "W1-1", { winner = s.a, dq = true, no_show = true }))
must(core.report(t, "W1-1", { winner = "a", scores = { 2, 1 } }))
check(s.winner == s.a and s.kind == "played", "recorded")
refused("has a result already", core.report(t, "W1-1", { winner = s.b }))

-- Undo, and the override.
must(core.report(t, "W1-2", { winner = core.find_set(t, "W1-2").b }))
must(core.report(t, "W2-1", { winner = core.find_set(t, "W2-1").a }))
refused("undo set W2-1 first", core.undo(t, "W1-1"))
must(core.undo(t, "W2-1"))
must(core.undo(t, "W1-1"))
check(core.find_set(t, "W1-1").status == "ready" and core.find_set(t, "W2-1").a == nil, "undone")
must(core.report(t, "W1-1", { winner = s.a, scores = { 2, 0 } }))
must(core.report(t, "W1-1", { winner = s.b, scores = { 0, 2 }, override = true }))
check(core.find_set(t, "W1-1").winner == s.b and core.find_set(t, "W2-1").a == s.b, "override moved on")
refused("no result to undo", core.undo(t, "W1-3"))

-- An undo through byes: 5 in double elimination; the bye cascade comes back.
local d = make("double", 5)
must(core.start(d))
d = stored(d)
local first = ready(d)[1]
-- The sets without their generations (a set ready again has a new one).
local function shape(sets)
    local c = nk.json_decode(nk.json_encode(sets))
    for _, s in ipairs(c) do s.gen, s.done_gen = nil, nil end
    return nk.json_encode(c)
end
local before = shape(d.sets)
must(core.report(d, first.id, { winner = first.a }))
d = stored(d)
must(core.undo(d, first.id))
d = stored(d)
check(shape(d.sets) == before, "undo did not restore the sets")

-- Claims: both players must agree.
local c = make("single", 4)
must(core.start(c))
local w = core.find_set(c, "W1-1")
check(must(core.claim(c, "W1-1", w.a, { winner = w.a, scores = { 2, 1 } })) == "waiting", "first claim")
check(must(core.claim(c, "W1-1", w.b, { winner = w.b })) == "disputed", "disagreeing claim")
check(w.disputed and w.status == "ready", "disputed set")
refused("disagree", core.confirm(c, "W1-1"))
check(must(core.claim(c, "W1-1", w.b, { winner = w.a })) == "recorded", "agreeing claim")
check(w.status == "done" and w.by == "players" and w.scores[1] == 2, "claim result")
refused("only the set's players", core.claim(c, "W1-2", w.a, { winner = w.a }))
refused("only organisers", core.claim(c, "W1-2", core.find_set(c, "W1-2").a, { winner = core.find_set(c, "W1-2").a, dq = true }))
-- One claim, confirmed by the organiser.
local w2 = core.find_set(c, "W1-2")
must(core.claim(c, "W1-2", w2.b, { winner = w2.b }))
must(core.confirm(c, "W1-2"))
check(w2.winner == w2.b, "confirmed")

-- A no-show forfeits the set only; a DQ takes the player out.
local q = make("double", 4)
must(core.start(q))
local q1 = core.find_set(q, "W1-1")
must(core.report(q, "W1-1", { winner = q1.a, no_show = true }))
check(core.find_set(q, q1.loser_next)[q1.loser_slot] == q1.loser, "no-show drops to losers")
local q2 = core.find_set(q, "W1-2")
must(core.report(q, "W1-2", { winner = q2.a, dq = true }))
q = stored(q)
check(core.find_entrant(q, q2.loser).dropped, "dq entrant not out")
check(core.find_set(q, "L1-1").status == "done" and core.find_set(q, "L1-1").kind == "bye", "L1 after a DQ %s", core.find_set(q, "L1-1").status)
-- Undoing the DQ brings the player back.
must(core.undo(q, "W1-2"))
q = stored(q)
check(not core.find_entrant(q, q2.loser).dropped and core.find_set(q, "L1-1").status == "pending", "undo dq")

-- The dq call: the player forfeits the set they are in and every later one.
local p = make("pools", 6, { pools = 2, advance = 1 })
must(core.start(p))
local victim = p.pools[1][2]
must(core.dq(p, victim))
p = stored(p)
for _, x in ipairs(p.sets) do
    if x.a == victim or x.b == victim then
        check(x.status == "done" and x.loser == victim and x.kind == "dq", "%s not forfeited", x.id)
    end
end
refused("out already", core.dq(p, victim))
`)
}

// Claims belong to a set's players while it waits for a result: when its
// players change (an undo, a redraw, a grand final taken back) or the
// server records a result, the claims go.
func TestTournamentStaleClaims(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- W2-1 is e1 against W1-2's winner; e1 claims; W1-2 is undone and given
-- to the other player: the claim made against someone else goes.
local t = make("single", 4)
must(core.start(t))
must(core.report(t, "W1-1", { winner = "a" }))
must(core.report(t, "W1-2", { winner = "a" }))
local w21 = core.find_set(t, "W2-1")
local e1, first = w21.a, w21.b
check(must(core.claim(t, "W2-1", e1, { winner = e1 })) == "waiting", "claim")
must(core.undo(t, "W1-2"))
t = stored(t)
check(core.find_set(t, "W2-1").claims == nil, "the claim survived the undo")
must(core.report(t, "W1-2", { winner = "b" }))
w21 = core.find_set(t, "W2-1")
check(w21.status == "ready" and w21.b ~= first and w21.claims == nil, "W2-1 %s %s", w21.status, tostring(w21.b))
refused("no claim to confirm", core.confirm(t, "W2-1"))
check(t.state == "running", "state %s", t.state)

-- A redraw takes the drawn round's claims with it.
local r = make("single", 8, { redraw = true, seed = 3 })
must(core.start(r))
for _ = 1, 4 do
    local s = ready(r)[1]
    must(core.report(r, s.id, { winner = s.a }))
end
local s = ready(r)[1]
check(s.round == 2, "round %d", s.round)
must(core.claim(r, s.id, s.a, { winner = s.a }))
must(core.claim(r, s.id, s.b, { winner = s.b }))
check(core.find_set(r, s.id).disputed, "not disputed")
must(core.redraw(r))
r = stored(r)
for _, x in ipairs(r.sets) do
    check(x.claims == nil and not x.disputed, "%s keeps claims after the redraw", x.id)
end

-- A grand-final reset taken back drops the reset's claims.
local d = make("double", 4)
must(core.start(d))
d = play(d, function(t, s)
    if s.bracket == "GF" then return s.b end
    return seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b
end)
-- play ends only when finished: undo GF2 and claim it again.
must(core.undo(d, "GF2"))
local gf2 = core.find_set(d, "GF2")
must(core.claim(d, "GF2", gf2.a, { winner = gf2.a }))
must(core.undo(d, "GF1"))
d = stored(d)
gf2 = core.find_set(d, "GF2")
check(gf2.claims == nil and gf2.a == nil, "GF2 claims %s", tostring(gf2.claims))
must(core.report(d, "GF1", { winner = "b" }))
check(core.find_set(d, "GF2").claims == nil, "the old GF2 claim came back")

-- A disqualification records the forfeit, and the claims go.
local q = make("single", 4)
must(core.start(q))
local q1 = core.find_set(q, "W1-1")
must(core.claim(q, "W1-1", q1.a, { winner = q1.a }))
must(core.dq(q, q1.b))
check(q1.status == "done" and q1.claims == nil, "claims on a forfeit")
`)
}

// Pools: a disqualified player who would go to the bracket is replaced by
// the next of their pool; and an undo in pools after the pools ended goes
// back to the pools, even when no bracket was made.
func TestTournamentPoolsDisqualified(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- Pools of 4 (1 4 5 8 | 2 3 6 7), one player each to the bracket. Seed 2
-- beats 3 and 6, then is disqualified in their last set (against 7):
-- 2 tops pool 2 (beat 3, who also has 2 wins) but is out, so 3 goes.
local t = make("pools", 8, { pools = 2, advance = 1 })
must(core.start(t))
local order = core.seed_order(t)
local function seed(n) return order[n] end
local two, seven = seed(2), seed(7)
local last
for _, s in ipairs(t.sets) do
    if (s.a == two and s.b == seven) or (s.a == seven and s.b == two) then last = s.id end
end
for _, s in ipairs(ready(t)) do
    if s.id ~= last then
        must(core.report(t, s.id, { winner = seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b }))
    end
end
check(t.phase == "pools", "phase %s", t.phase)
must(core.report(t, last, { winner = seven, dq = true }))
t = stored(t)
check(t.state == "running" and t.phase == "bracket", "%s %s", t.state, t.phase)
check(#t.bracket.seeds == 2 and t.bracket.seeds[1] == seed(1) and t.bracket.seeds[2] == seed(3),
    "bracket seeds %s", table.concat(t.bracket.seeds, ","))
t = play(t)
check(t.state == "finished" and core.standings(t)[1].id == seed(1), "champion")

-- Every player of pool 2 out: one player left, so no bracket; undoing a
-- pool set goes back to the pools, and the pools can end again.
local p = make("pools", 8, { pools = 2, advance = 1 })
must(core.start(p))
for _, id in ipairs(p.pools[2]) do must(core.dq(p, id)) end
local played
for _, s in ipairs(ready(p)) do
    must(core.report(p, s.id, { winner = seed_of(p, s.a) < seed_of(p, s.b) and s.a or s.b }))
    played = s.id
end
p = stored(p)
check(p.state == "finished" and p.phase == "bracket" and #p.bracket.seeds == 1, "%s %s", p.state, p.phase)
must(core.undo(p, played))
p = stored(p)
check(p.state == "running" and p.phase == "pools" and p.bracket == nil, "after undo: %s %s", p.state, p.phase)
local s = core.find_set(p, played)
must(core.report(p, played, { winner = s.a }))
p = stored(p)
check(p.state == "finished", "stuck after the undo: %s %s", p.state, p.phase)
`)
}

// Standings: wins, then head to head, then game difference (pools) or
// Buchholz (Swiss), then seed.
func TestTournamentStandings(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- A pool of four: A and B have two wins each, A beat B, B has the better
-- game difference: A ranks first. C and D have one each, D beat C.
local t = make("pools", 8, { pools = 2, advance = 1 })
must(core.start(t))
local pool = t.pools[1]
local A, B, C, D = pool[1], pool[2], pool[3], pool[4]
local function result(x, y, sx, sy)
    for _, s in ipairs(t.sets) do
        if (s.a == x and s.b == y) or (s.a == y and s.b == x) then
            local sa, sb = sx, sy
            if s.a == y then sa, sb = sy, sx end
            must(core.report(t, s.id, { winner = sx > sy and x or y, scores = { sa, sb } }))
            return
        end
    end
    error("no set")
end
result(A, B, 2, 1); result(A, C, 0, 2); result(A, D, 2, 1)
result(B, C, 2, 0); result(B, D, 2, 0); result(C, D, 0, 2)
local rows = {}
for _, r in ipairs(core.standings(t)) do if r.pool == 1 then rows[r.pool_rank] = r.id end end
check(rows[1] == A and rows[2] == B and rows[3] == D and rows[4] == C, "pool order %s %s %s %s", rows[1], rows[2], rows[3], rows[4])

-- Swiss: A and B have one win each and never met; A's opponents won more
-- (Buchholz), so A ranks above B though B is the better seed.
local sw = {
    id = "s", name = "S", format = "swiss", state = "finished", phase = "swiss",
    options = { separation = {} }, swiss = { rounds = 2, round = 2 },
    entrants = {
        { id = "B", name = "B", order = 1, final_seed = 1 },
        { id = "A", name = "A", order = 2, final_seed = 2 },
        { id = "C", name = "C", order = 3, final_seed = 3 },
        { id = "D", name = "D", order = 4, final_seed = 4 },
        { id = "E", name = "E", order = 5, final_seed = 5 },
        { id = "F", name = "F", order = 6, final_seed = 6 },
    },
    sets = {
        { id = "S1-1", phase = "swiss", round = 1, a = "C", b = "A", status = "done", winner = "C", loser = "A", kind = "played" },
        { id = "S1-2", phase = "swiss", round = 1, a = "B", b = "D", status = "done", winner = "B", loser = "D", kind = "played" },
        { id = "S2-1", phase = "swiss", round = 2, a = "C", b = "E", status = "done", winner = "C", loser = "E", kind = "played" },
        { id = "S2-2", phase = "swiss", round = 2, a = "A", b = "F", status = "done", winner = "A", loser = "F", kind = "played" },
    },
}
local order = {}
for _, r in ipairs(core.standings(sw)) do order[#order + 1] = r.id end
check(table.concat(order, ",") == "C,A,B,E,D,F", "swiss order %s", table.concat(order, ","))
local st = core.standings(sw)
check(st[2].buchholz == 2 and st[3].buchholz == 0, "buchholz %s %s", tostring(st[2].buchholz), tostring(st[3].buchholz))
`)
}

// Entrants and options are validated with clear messages.
func TestTournamentValidation(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
refused("format must be", core.new({ name = "x", format = "ladder" }))
refused("name is missing", core.new({ format = "single" }))
refused("unknown option colour", core.new({ name = "x", options = { colour = 1 } }))
refused("unknown separation rule", core.new({ name = "x", options = { separation = { teams = 2 } } }))
refused("team_until must be 0 (off) or", core.new({ name = "x", options = { separation = { team_until = 6 } } }))
refused("best_of must be odd", core.new({ name = "x", options = { best_of = 4 } }))
refused("redraw works with", core.new({ name = "x", format = "pools", options = { redraw = true } }))
refused("bracket must be single or double", core.new({ name = "x", format = "pools", options = { bracket = "triple" } }))
refused("advance must be a whole number", core.new({ name = "x", options = { advance = 1.5 } }))
refused("has control characters", core.new({ name = "bad\0name" }))
refused("more than 64 characters", core.new({ name = string.rep("x", 65) }))
must(core.new({ name = "ok", rules_text = "Best of 3.\nBest of 5 from top 8." }))

local t = must(core.new({ id = "t", name = "Cup" }))
refused("name is empty", core.add_entrant(t, { name = "  " }))
refused("more than 32 characters", core.add_entrant(t, { name = string.rep("é", 33) }))
must(core.add_entrant(t, { name = string.rep("é", 32) }))
refused("control characters", core.add_entrant(t, { name = "a\tb" }))
refused("unknown entrant field sede", core.add_entrant(t, { name = "x", sede = 1 }))
refused("seed must be a whole number from 1 to 9999", core.add_entrant(t, { name = "x", seed = 0 }))
refused("seed must be", core.add_entrant(t, { name = "x", seed = "two" }))
refused("points must be a number", core.add_entrant(t, { name = "x", points = 1e12 }))
refused("user_id must be", core.add_entrant(t, { name = "x", user_id = "a b" }))
local k = must(core.add_entrant(t, { name = "Kai", user_id = "u-1" }))
refused("already named", core.add_entrant(t, { name = "KAI" }))
refused("already linked", core.add_entrant(t, { name = "Other", user_id = "u-1" }))
refused("no entrant", core.edit_entrant(t, "e99", { tag = "x" }))
must(core.edit_entrant(t, k.id, { tag = "EG", seed = 3 }))
check(k.tag == "EG" and k.seed == 3, "edit")
must(core.edit_entrant(t, k.id, { seed = "" }))
check(k.seed == nil, "seed cleared")
refused("a and b must be entrant ids", core.set_keep_apart(t, { { a = k.id, b = "e99" } }))
refused("from themselves", core.set_keep_apart(t, { { a = k.id, b = k.id } }))
refused("until must be", core.set_keep_apart(t, { { a = k.id, b = "e1", ["until"] = 3 } }))
must(core.set_keep_apart(t, { { a = k.id, b = "e1", ["until"] = 4 }, { a = "e1", b = k.id } }))
check(#t.keep_apart == 1, "duplicate pair kept")
must(core.remove_entrant(t, "e1"))
check(#t.keep_apart == 0, "pair of a removed entrant kept")

-- CSV
refused("no name column", core.import(t, "csv", "tag,team\nA,B\n"))
refused("line 2: a quoted field does not end", core.import(t, "csv", 'name\n"Kai\n'))
refused("line 3: seed must be", core.import(t, "csv", "name,seed\nA,1\nB,x\n"))
refused("line 2: an entrant is already named", core.import(t, "csv", "name\nkai\n"))
check(#t.entrants == 1, "a failed import added entrants")
check(must(core.import(t, "csv", '\239\187\191Name,Crew,Rating,Extra\r\n"Doe, J","Team ""A"""\r\n\r\nZed,,1500,x\r\n')) == 2, "csv count")
local doe = t.entrants[2]
check(doe.name == "Doe, J" and doe.team == 'Team "A"' and t.entrants[3].points == 1500, "csv fields %s|%s", doe.name, doe.team)
refused("entrant 1 is not an object", core.import(t, "json", { "x" }))
check(must(core.import(t, "json", { entrants = { { name = "J1", tag = "T", seed = 2 } } }, true)) == 1, "json replace")
check(#t.entrants == 1 and t.entrants[1].name == "J1", "replace")

-- The cap on entrants.
local small = must(core.new({ name = "s", max_entrants = 2 }))
must(core.add_entrant(small, { name = "a" }))
must(core.add_entrant(small, { name = "b" }))
refused("at most 2 entrants", core.add_entrant(small, { name = "c" }))
refused("at most 2 entrants", core.import(small, "csv", "name\nc\n"))

-- After the start: no new entrants, only names and tags change.
must(core.start(small))
refused("only before the tournament starts", core.add_entrant(small, { name = "c" }))
refused("seeds and points cannot change", core.edit_entrant(small, "e1", { seed = "" }))
refused("only names, tags", core.edit_entrant(small, "e1", { seed = 2 }))
must(core.edit_entrant(small, "e1", { tag = "NEW" }))
refused("has started already", core.start(small))
`)
}

// Check-in: once the window has been used, those who did not check in are
// left out at the start; the organiser's tag and team win over the profile's.
func TestTournamentCheckin(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("single", 5, {}, function(i) if i == 1 then return { team = "Org" } end end)
t.checkin.open, t.checkin.used = true, true
must(core.checkin(t, "e1", { tag = "PRO", team = "Mine" }))
must(core.checkin(t, "e2", { team = "Crew" }))
must(core.checkin(t, "e3"))
refused("no entrant", core.checkin(t, "e9"))
-- Checked in again without a team (an organiser's check-in): the team the
-- player gave stays; "" clears it.
must(core.checkin(t, "e2"))
check(core.team_of(core.find_entrant(t, "e2")) == "Crew", "profile team lost")
must(core.checkin(t, "e3", { team = "Gone" }))
must(core.checkin(t, "e3", { team = "" }))
check(core.team_of(core.find_entrant(t, "e3")) == "", "profile team not cleared")
local e1 = core.find_entrant(t, "e1")
check(core.team_of(e1) == "Org" and core.tag_of(e1) == "PRO", "organiser's team wins: %s %s", core.team_of(e1), core.tag_of(e1))
check(core.team_of(core.find_entrant(t, "e2")) == "Crew", "profile team")
local notes = must(core.start(t))
check(notes[#notes]:find("2 entrant", 1, true), "note %s", tostring(notes[#notes]))
check(core.find_entrant(t, "e4").absent and core.find_entrant(t, "e5").dropped, "absent")
check(#t.sets == 3, "a bracket of 3 has %d sets", #t.sets)
refused("check-in is over", core.checkin(t, "e4"))
`)
}

// The export: stable ids, signed rounds for bracket sites, and JSON and
// CSV that import back into the same entrants.
func TestTournamentExport(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("double", 6, {}, function(i)
    return { tag = (i == 2) and "=HYPERLINK" or "T" .. i, team = (i % 2 == 0) and "Even" or "", region = "EU", seed = i, points = 1000 + i }
end)
must(core.edit_entrant(t, "e3", { name = "-dash, \"quoted\"" }))
must(core.start(t))
t = play(t, random_pick)
local x = core.export(t)
check(x.format_version == 1 and #x.entrants == 6 and #x.sets == #t.sets and #x.standings == 6, "export sizes")
check(nk.json_encode(core.export(stored(t))) == nk.json_encode(x), "export is not stable")
local signed = {}
for _, s in ipairs(x.sets) do signed[s.id] = s.round_signed end
check(signed["W1-1"] == 1 and signed["L2-1"] == -2 and signed["GF1"] == 4 and signed["GF2"] == 5, "signed rounds %s %s %s",
    tostring(signed["L2-1"]), tostring(signed["GF1"]), tostring(signed["GF2"]))
for _, e in ipairs(x.entrants) do check(e.user_id == nil, "user ids exported") end

-- JSON round trip.
local back = must(core.new({ id = "b", name = "Back" }))
check(must(core.import(back, "json", nk.json_decode(nk.json_encode(x)))) == 6, "json import")
-- CSV round trip.
local csv = core.export_csv(t)
check(csv.entrants:find("'=HYPERLINK", 1, true), "formula not protected")
local fromcsv = must(core.new({ id = "c", name = "CSV" }))
check(must(core.import(fromcsv, "csv", csv.entrants)) == 6, "csv import")
for i, e in ipairs(x.entrants) do
    for _, other in ipairs({ back.entrants[i], fromcsv.entrants[i] }) do
        check(other.name == e.name and other.tag == e.tag and other.team == e.team and other.region == e.region
            and other.seed == e.seed and other.points == e.points, "entrant %d: %s|%s|%s vs %s|%s|%s", i,
            other.name, other.tag, other.team, e.name, e.tag, e.team)
    end
end
local rows = must(core.parse_csv(csv.sets))
check(#rows == #t.sets + 1 and rows[1].fields[1] == "id" and rows[1].fields[5] == "round_signed", "sets csv")
local st = must(core.parse_csv(csv.standings))
check(#st == 7 and st[2].fields[1] == "1", "standings csv first %s", st[2].fields[1])
`)
}

// Set generations: every set that becomes ready gets a new one, so a set
// that leaves ready (an undo, a redraw, a slot change) and comes back is a
// new set to the venue's calls; done_gen keeps the generation a result was
// recorded for.
func TestTournamentGenerations(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- Every ready set has a generation, in the order the sets became ready.
local t = make("single", 8)
check(t.next_gen == 1, "a new tournament starts at 1")
must(core.start(t))
t = stored(t)
local seen, last = {}, 0
for _, s in ipairs(ready(t)) do
    check(s.gen ~= nil and not seen[s.gen], "%s gen %s", s.id, tostring(s.gen))
    seen[s.gen] = true
    last = math.max(last, s.gen)
end
check(t.next_gen == last + 1, "next_gen %d after %d", t.next_gen, last)
for _, s in ipairs(t.sets) do
    if s.status ~= "ready" then check(s.gen == nil, "%s (%s) has a gen", s.id, s.status) end
end
must(core.report(t, "W1-1", { winner = "a" }))
must(core.report(t, "W1-2", { winner = "a" }))
t = stored(t)
local w21 = core.find_set(t, "W2-1")
check(w21.status == "ready" and w21.gen > last, "W2-1 gen %s", tostring(w21.gen))
check(core.find_set(t, "W1-1").done_gen == core.find_set(t, "W1-1").gen, "done_gen")

-- An undo takes the set out of ready (gen gone); the refill gives a new one.
local g = w21.gen
must(core.undo(t, "W1-2"))
t = stored(t)
w21 = core.find_set(t, "W2-1")
check(w21.status == "pending" and w21.gen == nil, "W2-1 after the undo: %s %s", w21.status, tostring(w21.gen))
-- The undone set is ready again with a new gen, and its done_gen is gone.
local w12 = core.find_set(t, "W1-2")
check(w12.status == "ready" and w12.done_gen == nil and w12.gen > g, "W1-2 %s %s %s", w12.status,
    tostring(w12.done_gen), tostring(w12.gen))
must(core.report(t, "W1-2", { winner = "b" }))
t = stored(t)
w21 = core.find_set(t, "W2-1")
check(w21.status == "ready" and w21.gen > g, "refilled W2-1 gen %s (was %d)", tostring(w21.gen), g)
-- An override goes through the undo: a new gen again.
local before = core.find_set(t, "W2-1").gen
must(core.report(t, "W1-2", { winner = "a", override = true }))
check(core.find_set(t, "W2-1").gen > before, "override kept the gen")

-- A redraw of an unplayed round: new gens for the redrawn sets.
local r = make("single", 8, { redraw = true, seed = 5 })
must(core.start(r))
for _ = 1, 4 do
    local s = ready(r)[1]
    must(core.report(r, s.id, { winner = s.a }))
end
r = stored(r)
local old = {}
for _, s in ipairs(ready(r)) do old[s.id] = s.gen end
local top = r.next_gen
must(core.redraw(r))
r = stored(r)
for _, s in ipairs(ready(r)) do
    check(s.gen >= top, "%s kept gen %s after the redraw (old %s)", s.id, tostring(s.gen), tostring(old[s.id]))
end

-- Swiss: the redone round's sets (rebuilt with the same ids) get new gens.
local sw = make("swiss", 8, { redraw = true, seed = 2 })
must(core.start(sw))
sw = stored(sw)
local s1 = {}
for _, s in ipairs(ready(sw)) do s1[s.id] = s.gen end
top = sw.next_gen
must(core.redraw(sw))
sw = stored(sw)
for _, s in ipairs(ready(sw)) do
    check(s.gen >= top, "Swiss %s gen %s (was %s)", s.id, tostring(s.gen), tostring(s1[s.id]))
end
-- A Swiss undo of an earlier round rebuilds the later round: new gens.
for _, s in ipairs(ready(sw)) do must(core.report(sw, s.id, { winner = "a" })) end
sw = stored(sw)
check(sw.swiss.round == 2, "Swiss round %d", sw.swiss.round)
top = sw.next_gen
must(core.undo(sw, "S1-1"))
sw = stored(sw)
check(core.find_set(sw, "S1-1").gen >= top and core.find_set(sw, "S2-1") == nil, "Swiss undo")

-- An old record (before generations): its ready sets get gens in t.sets
-- order, and the same ones on every read.
local o = make("double", 8)
must(core.start(o))
must(core.report(o, "W1-1", { winner = "a" }))
local raw = nk.json_decode(nk.json_encode(o))
raw.next_gen = nil
for _, s in ipairs(raw.sets) do s.gen, s.done_gen = nil, nil end
local text = nk.json_encode(raw)
local m1 = core.ensure(nk.json_decode(text))
local m2 = core.ensure(nk.json_decode(text))
local n = 0
for i, s in ipairs(m1.sets) do
    if s.status == "ready" then
        n = n + 1
        check(s.gen == n and m2.sets[i].gen == n, "migrated %s gen %s", s.id, tostring(s.gen))
    else
        check(s.gen == nil, "migrated %s (%s) has a gen", s.id, s.status)
    end
end
check(n > 0 and m1.next_gen == n + 1, "migrated next_gen %d (%d ready)", m1.next_gen, n)
-- Once migrated, a set that becomes ready continues from next_gen.
local s = ready(m1)[1]
must(core.report(m1, s.id, { winner = "a" }))
for _, x in ipairs(ready(m1)) do check(x.gen ~= nil, "%s without a gen", x.id) end
`)
}

// A setup's dispute: the set stays ready and disputed, the organiser's
// report clears it, and so does any change of the set's players.
func TestTournamentSetupDispute(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("single", 4, { best_of = 3 })
must(core.start(t))
refused("not waiting", core.flag_dispute(t, "W2-1", { setup = "s1", winner = "a" }))
refused("no set", core.flag_dispute(t, "W9-1", { setup = "s1", winner = "a" }))
refused("a or b", core.flag_dispute(t, "W1-1", { setup = "s1", winner = "e1" }))
refused("two numbers", core.flag_dispute(t, "W1-1", { setup = "s1", winner = "a", scores = { 1 } }))
-- A paused set's score (1-0 in a best of 3) can go to the organiser.
must(core.flag_dispute(t, "W1-1", { setup = "s1", winner = "a", scores = { 1, 0 } }))
t = stored(t)
local s = core.find_set(t, "W1-1")
check(s.status == "ready" and s.disputed and s.dispute.by == "setup" and s.dispute.setup == "s1"
    and s.dispute.gen == s.gen and s.dispute.winner == "a" and s.dispute.scores[2] == 0, "dispute %s",
    nk.json_encode(s.dispute))
refused("disagree", (function() must(core.claim(t, "W1-1", s.a, { winner = s.a })); return core.confirm(t, "W1-1") end)())
-- Players see the dispute, not the setup that sent it.
for _, x in ipairs(core.view(t, false).sets) do
    if x.id == "W1-1" then check(x.dispute and x.dispute.setup == nil and x.dispute.winner == "a", "player view") end
end
for _, x in ipairs(core.view(t, true).sets) do
    if x.id == "W1-1" then check(x.dispute.setup == "s1", "organiser view") end
end
-- The organiser's report clears it.
must(core.report(t, "W1-1", { winner = "b", scores = { 1, 2 } }))
s = core.find_set(t, "W1-1")
check(s.dispute == nil and not s.disputed and s.claims == nil and s.done_gen == s.gen, "after the report")

-- A slot change (an undo before it) clears it.
must(core.report(t, "W1-2", { winner = "a" }))
must(core.flag_dispute(t, "W2-1", { setup = "s2", winner = "b" }))
must(core.undo(t, "W1-2"))
t = stored(t)
s = core.find_set(t, "W2-1")
check(s.dispute == nil and not s.disputed and s.gen == nil, "after the undo %s", nk.json_encode(s))

-- A redraw clears the redrawn sets' disputes.
local r = make("single", 8, { redraw = true, seed = 3 })
must(core.start(r))
for _ = 1, 4 do
    local x = ready(r)[1]
    must(core.report(r, x.id, { winner = x.a }))
end
local x = ready(r)[1]
must(core.flag_dispute(r, x.id, { setup = "s1", winner = "a" }))
must(core.redraw(r))
r = stored(r)
for _, y in ipairs(r.sets) do check(y.dispute == nil and not y.disputed, "%s keeps its dispute", y.id) end
`)
}

// Claims and disputes are cleared in one place (clear_claims): no raw
// "s.claims, s.disputed = nil, nil" is left in the core.
func TestTournamentClearClaimsOnly(t *testing.T) {
	b, err := os.ReadFile("ikemen_tournament_core.lua")
	if err != nil {
		t.Fatal(err)
	}
	raw := regexp.MustCompile(`\.claims\s*,\s*[\w.]+\.disputed\s*=\s*nil`)
	if m := raw.FindAllString(string(b), -1); len(m) > 0 {
		t.Errorf("raw claim clearing left in the core: %q", m)
	}
	if n := strings.Count(string(b), "clear_claims("); n < 8 {
		t.Errorf("clear_claims used %d times, want the helper and its 7 sites", n)
	}
}

// Best-of per stage: the top cut (top_size, top_best_of, grand finals
// included) and pools (pools_best_of); round names; a player's status.
func TestTournamentStages(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local function tops(t)
    local out = {}
    for _, s in ipairs(t.sets) do if s.top then out[#out + 1] = s.id end end
    table.sort(out)
    return table.concat(out, ",")
end
local function rounds_top(t, side)
    local r = {}
    for _, s in ipairs(t.sets) do
        if s.bracket == side then
            r[s.round] = r[s.round] or { top = s.top == true, mixed = false }
            if r[s.round].top ~= (s.top == true) then r[s.round].mixed = true end
        end
    end
    local out = {}
    for i, x in ipairs(r) do
        check(not x.mixed, "%s round %d is partly top", side, i)
        if x.top then out[#out + 1] = i end
    end
    return table.concat(out, ",")
end

-- Single elimination: rounds with at most top/2 sets.
local s8 = make("single", 8, { top_size = 8 })
must(core.start(s8))
check(rounds_top(s8, "W") == "1,2,3", "single 8 top 8: %s", rounds_top(s8, "W"))
local s16 = make("single", 16, { top_size = 8 })
must(core.start(s16))
check(rounds_top(s16, "W") == "2,3,4", "single 16 top 8: %s", rounds_top(s16, "W"))
local s16b = make("single", 16, { top_size = 16 })
must(core.start(s16b))
check(rounds_top(s16b, "W") == "1,2,3,4", "single 16 top 16")
local s16c = make("single", 16, { top_size = 4 })
must(core.start(s16c))
check(rounds_top(s16c, "W") == "3,4", "single 16 top 4: %s", rounds_top(s16c, "W"))

-- Double elimination: rounds with at most top/4 sets a side, and the GF.
local function double(n, top)
    local d = make("double", n, { top_size = top })
    must(core.start(d))
    d = stored(d)
    return rounds_top(d, "W"), rounds_top(d, "L"), core.find_set(d, "GF1").top and core.find_set(d, "GF2").top
end
local w, l, gf = double(16, 8)
check(w == "3,4" and l == "3,4,5,6" and gf, "double 16 top 8: W %s L %s", w, l)
w, l, gf = double(16, 16)
check(w == "2,3,4" and l == "1,2,3,4,5,6" and gf, "double 16 top 16: W %s L %s", w, l)
w, l, gf = double(32, 8)
check(w == "4,5" and l == "5,6,7,8" and gf, "double 32 top 8: W %s L %s", w, l)
w, l, gf = double(32, 16)
check(w == "3,4,5" and l == "3,4,5,6,7,8" and gf, "double 32 top 16: W %s L %s", w, l)
-- No top cut: nothing is top.
local plain = make("double", 8)
must(core.start(plain))
check(tops(plain) == "", "no top_size: %s", tops(plain))

-- Bo3 pools (4 of 5) into a double-elimination bracket of 16 with a Bo5 top 8.
local p = make("pools", 20, { pools = 4, advance = 4, bracket = "double", best_of = 3, pools_best_of = 3, top_size = 8,
    top_best_of = 5 })
must(core.start(p))
for _, s in ipairs(p.sets) do
    check(s.phase == "pools" and not s.top and core.set_best_of(p, s) == 3, "pool set %s", s.id)
end
local first = ready(p)[1]
refused("winner wins 2 games", core.report(p, first.id, { winner = "a", scores = { 3, 0 } }))
must(core.report(p, first.id, { winner = "a", scores = { 2, 1 } }))
p = play(p, nil) -- the pools and the bracket, no scores
-- Play again, stopping at the bracket.
p = make("pools", 20, { pools = 4, advance = 4, bracket = "double", best_of = 3, pools_best_of = 3, top_size = 8,
    top_best_of = 5 })
must(core.start(p))
while p.phase == "pools" do
    local s = ready(p)[1]
    must(core.report(p, s.id, { winner = "a", scores = { 2, 0 } }))
    p = stored(p)
end
check(rounds_top(p, "W") == "3,4" and rounds_top(p, "L") == "3,4,5,6" and core.find_set(p, "GF1").top,
    "pools into double: W %s L %s", rounds_top(p, "W"), rounds_top(p, "L"))
local w11 = core.find_set(p, "W1-1")
check(core.set_best_of(p, w11) == 3, "W1-1 best of %s", tostring(core.set_best_of(p, w11)))
must(core.report(p, "W1-1", { winner = "a", scores = { 2, 1 } }))
-- Play to the winners' semis, then a top set wants 3 wins.
while core.find_set(p, "W3-1").status ~= "ready" do
    local s
    for _, x in ipairs(ready(p)) do if not x.top then s = x break end end
    must(core.report(p, s.id, { winner = "a", scores = core.set_best_of(p, s) == 3 and { 2, 0 } or { 3, 0 } }))
end
local w31 = core.find_set(p, "W3-1")
check(core.set_best_of(p, w31) == 5, "W3-1 best of %s", tostring(core.set_best_of(p, w31)))
refused("winner wins 3 games", core.report(p, "W3-1", { winner = "a", scores = { 2, 1 } }))
must(core.report(p, "W3-1", { winner = "a", scores = { 3, 1 } }))
-- The view and the export name each set's best-of and round.
p = stored(p)
for _, x in ipairs(core.view(p, false).sets) do
    if x.id == "W3-2" then check(x.best_of == 5 and x.round_info.key == "winners_semis", "view W3-2") end
    if x.id == "W1-2" then check(x.best_of == 3 and x.round_info.key == "winners" and x.round_info.n == 1, "view W1-2") end
    if x.id == "P1-1-1" then check(x.best_of == 3 and x.round_info.key == "pool" and x.round_info.n == 1, "view pool") end
end
for _, x in ipairs(core.export(p).sets) do
    if x.id == "GF1" then check(x.best_of == 5 and x.round_info.key == "grand_final", "export GF1") end
end

-- Option checks.
refused("top_best_of needs top_size", core.new({ id = "x", name = "X", options = { top_best_of = 5 } }))
refused("pools format only", core.new({ id = "x", name = "X", format = "single", options = { pools_best_of = 3 } }))
refused("top_size must be", core.new({ id = "x", name = "X", options = { top_size = 6 } }))
refused("top_best_of must be odd", core.new({ id = "x", name = "X", options = { top_size = 8, top_best_of = 4 } }))
refused("pools_best_of must be odd", core.new({ id = "x", name = "X", format = "pools", options = { pools_best_of = 2 } }))
refused("signup must be", core.new({ id = "x", name = "X", options = { signup = "maybe" } }))
local n = must(core.new({ id = "x", name = "X" }))
check(n.options.signup == "closed" and n.options.top_size == 0 and n.options.top_best_of == nil, "defaults")
-- top_best_of without its top cut falls back to best_of; so does a top set
-- with no top_best_of.
local nb = make("single", 8, { best_of = 3, top_size = 4 })
must(core.start(nb))
check(core.set_best_of(nb, core.find_set(nb, "W3-1")) == 3, "top set without top_best_of")

-- Round names.
local function keys(t)
    local out = {}
    for _, s in ipairs(t.sets) do
        local r = core.round_info(t, s)
        out[s.id] = r.key .. (r.n and ("/" .. r.n) or "")
    end
    return out
end
local k = keys(s16)
check(k["W1-1"] == "round/1" and k["W2-1"] == "quarters/2" and k["W3-1"] == "semis/3" and k["W4-1"] == "final/4",
    "single 16 names %s %s %s %s", k["W1-1"], k["W2-1"], k["W3-1"], k["W4-1"])
local d = make("double", 16)
must(core.start(d))
k = keys(d)
check(k["W1-1"] == "winners/1" and k["W2-1"] == "winners_quarters/2" and k["W3-1"] == "winners_semis/3"
    and k["W4-1"] == "winners_final/4", "winners names %s %s %s %s", k["W1-1"], k["W2-1"], k["W3-1"], k["W4-1"])
check(k["L1-1"] == "losers/1" and k["L3-1"] == "losers/3" and k["L4-1"] == "losers_quarters/4" and k["L5-1"] == "losers_semis/5"
    and k["L6-1"] == "losers_final/6", "losers names %s %s %s %s", k["L1-1"], k["L4-1"], k["L5-1"], k["L6-1"])
check(k["GF1"] == "grand_final/1" and k["GF2"] == "grand_final_reset/2", "GF names %s %s", k["GF1"], k["GF2"])
k = keys(p)
check(k["P2-1-1"] == "pool/2", "pool name %s", k["P2-1-1"])
local sw = make("swiss", 6)
must(core.start(sw))
check(keys(sw)["S1-1"] == "swiss/1", "swiss name")

-- A player's status through a grand-final reset.
local g = make("double", 4)
must(core.start(g))
g = stored(g)
local function play_until(t, stop)
    while not stop(t) do
        local s = ready(t)[1]
        local winner = s.bracket == "GF" and s.b or (seed_of(t, s.a) < seed_of(t, s.b) and s.a or s.b)
        must(core.report(t, s.id, { winner = winner }))
        t = stored(t)
    end
    return t
end
g = play_until(g, function(t) return core.find_set(t, "GF1").status == "done" end)
local gf1 = core.find_set(g, "GF1")
local champ_side, other = gf1.a, gf1.b
local st = must(core.player_status(g, champ_side))
check(not st.eliminated and #st.live == 1 and st.live[1] == "GF2", "after GF1 the winners' side player is still in: %s",
    nk.json_encode(st))
check(not must(core.player_status(g, other)).eliminated, "GF1's winner is in")
-- Someone knocked out earlier.
local out
for _, e in ipairs(g.entrants) do
    if e.id ~= champ_side and e.id ~= other then out = e.id end
end
st = must(core.player_status(g, out))
check(st.eliminated and #st.live == 0 and st.place ~= nil, "knocked out: %s", nk.json_encode(st))
g = play_until(g, function(t) return t.state == "finished" end)
st = must(core.player_status(g, champ_side))
local st2 = must(core.player_status(g, other))
check(core.find_set(g, "GF2").winner == other, "GF2 winner")
check(st.eliminated and st.place == 2 and not st2.eliminated and st2.place == 1, "after the reset: %s / %s",
    nk.json_encode(st), nk.json_encode(st2))
-- Without a reset, GF1's loser is out at once.
local nr = make("double", 4, { grand_final_reset = false })
must(core.start(nr))
nr = play_until(nr, function(t) return t.state == "finished" end)
check(must(core.player_status(nr, core.find_set(nr, "GF1").loser)).eliminated, "no reset: GF1's loser")
-- Pools: those left out of the bracket are out; Swiss keeps everyone.
local pp = make("pools", 8, { pools = 2, advance = 1 })
must(core.start(pp))
while pp.phase == "pools" do
    local s = ready(pp)[1]
    must(core.report(pp, s.id, { winner = seed_of(pp, s.a) < seed_of(pp, s.b) and s.a or s.b }))
end
local outs = 0
for _, e in ipairs(pp.entrants) do
    if must(core.player_status(pp, e.id)).eliminated then outs = outs + 1 end
end
check(outs == 6, "pools: %d out", outs)
sw = play(sw, random_pick)
for _, e in ipairs(sw.entrants) do check(not must(core.player_status(sw, e.id)).eliminated, "Swiss eliminated %s", e.id) end
refused("no entrant", core.player_status(sw, "e99"))

-- An old record (no new options, no rules): it reads and plays on.
local o = make("single", 4, { best_of = 3 })
must(core.start(o))
local raw = nk.json_decode(nk.json_encode(o))
raw.options.signup, raw.options.top_size, raw.rules, raw.requests = nil, nil, nil, nil
local back = core.ensure(nk.json_decode(nk.json_encode(raw)))
check(type(back.rules) == "table" and type(back.requests) == "table", "old record tables")
local v = core.view(back, true)
check(v.sets[1].best_of == 3 and v.sets[1].round_info.key == "semis", "old record view")
refused("winner wins 2 games", core.report(back, "W1-1", { winner = "a", scores = { 3, 0 } }))
back = play(back)
check(back.state == "finished", "old record finishes")
`)
}

// A record that code from before generations changed after newer code
// ran (a downgrade, then an upgrade) has next_gen and ready sets without
// one: ensure gives them theirs, in the order of t.sets, the same on every
// read, so that they can be called and claimed again.
func TestTournamentGenlessReadySets(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local t = make("single", 8)
must(core.start(t))
must(core.report(t, "W1-1", { winner = "a" }))
must(core.report(t, "W1-2", { winner = "a" }))
t = stored(t)
local next_gen = t.next_gen
-- Old code: W2-1 became ready without a gen, W1-3 lost its gen.
local w21, w13 = core.find_set(t, "W2-1"), core.find_set(t, "W1-3")
w21.gen, w13.gen = nil, nil
local text = nk.json_encode(t)
local a = core.ensure(nk.json_decode(text))
local b = core.ensure(nk.json_decode(text))
check(core.find_set(a, "W1-3").gen == next_gen and core.find_set(a, "W2-1").gen == next_gen + 1
    and a.next_gen == next_gen + 2, "gens %s %s", tostring(core.find_set(a, "W1-3").gen), tostring(core.find_set(a, "W2-1").gen))
check(nk.json_encode(a) == nk.json_encode(b), "two reads disagree")
must(core.claim(a, "W2-1", core.find_set(a, "W2-1").a, { winner = "a" }))
`)
}

// Phase 3's core: disagreeing claims carry a dispute bound to the gen, a
// claim keeps its time, confirm by auto, a player's dispute, the
// grand-final best-of, the new options and the hidden draw.
func TestTournamentPhase3Core(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
-- Disagreeing claims: a dispute by the players, with the set's gen.
local c = make("single", 4)
must(core.start(c))
local w = core.find_set(c, "W1-1")
check(must(core.claim(c, "W1-1", w.a, { winner = w.a, scores = { 2, 1 } }, 1000)) == "waiting", "first claim")
check(w.claims[w.a].at == 1000, "claim at %s", tostring(w.claims[w.a].at))
check(must(core.claim(c, "W1-1", w.b, { winner = w.b }, 1010)) == "disputed", "second claim")
c = stored(c)
w = core.find_set(c, "W1-1")
check(w.disputed and w.dispute.by == "players" and w.dispute.gen == w.gen, "dispute %s", nk.json_encode(w.dispute))
check(w.claims[w.b].at == 1010, "stored claim at")
-- An agreeing claim still records it, and the dispute goes.
check(must(core.claim(c, "W1-1", w.b, { winner = w.a }, 1020)) == "recorded", "agreeing claim")
check(w.dispute == nil and not w.disputed and w.by == "players", "after agreement")

-- confirm by auto, and by the organiser by default.
local w2 = core.find_set(c, "W1-2")
must(core.claim(c, "W1-2", w2.b, { winner = w2.b }, 1030))
must(core.confirm(c, "W1-2", "auto"))
check(w2.status == "done" and w2.winner == w2.b and w2.by == "auto", "confirmed by %s", tostring(w2.by))
local f = core.find_set(c, "W2-1")
must(core.claim(c, "W2-1", f.a, { winner = f.a }, 1040))
must(core.confirm(c, "W2-1"))
check(f.by == "organiser", "confirm by %s", tostring(f.by))

-- A player's dispute keeps the entrant; only the set's players dispute.
local p = make("single", 4, { best_of = 3 })
must(core.start(p))
local s = core.find_set(p, "W1-1")
refused("only the set's players", core.flag_dispute(p, "W1-1", { by = "player", entrant = "e99", winner = "a" }))
refused("by a setup or a player", core.flag_dispute(p, "W1-1", { by = "players", winner = "a" }))
must(core.flag_dispute(p, "W1-1", { by = "player", entrant = s.b, winner = "a", scores = { 2, 0 } }))
p = stored(p)
s = core.find_set(p, "W1-1")
check(s.disputed and s.dispute.by == "player" and s.dispute.entrant == s.b and s.dispute.gen == s.gen
    and s.dispute.setup == nil and s.dispute.scores[1] == 2, "player dispute %s", nk.json_encode(s.dispute))
must(core.flag_dispute(p, "W1-2", { setup = "s1", winner = "b" }))
check(core.find_set(p, "W1-2").dispute.by == "setup", "setup dispute by default")

-- The live score goes with the claims.
local g = core.find_set(p, "W1-2")
g.games = { 1, 0 }
must(core.report(p, "W1-2", { winner = "b" }))
check(g.games == nil, "games kept after the result")

-- gf_best_of beats top_best_of on GF1 and GF2 only.
local d = make("double", 8, { best_of = 3, top_size = 8, top_best_of = 5, gf_best_of = 7 })
must(core.start(d))
d = stored(d)
for _, x in ipairs(d.sets) do
    local want = x.bracket == "GF" and 7 or (x.top and 5 or 3)
    check(core.set_best_of(d, x) == want, "%s best of %s, want %d", x.id, tostring(core.set_best_of(d, x)), want)
end
check(core.find_set(d, "GF2") and core.set_best_of(d, core.find_set(d, "GF2")) == 7, "GF2")
local sv = core.view(d, false)
for _, x in ipairs(sv.sets) do
    if x.id == "GF1" then check(x.best_of == 7, "view best_of %s", tostring(x.best_of)) end
end
refused("gf_best_of needs a bracket", core.new({ id = "x", name = "X", format = "swiss", options = { gf_best_of = 5 } }))
refused("gf_best_of must be odd", core.new({ id = "x", name = "X", format = "double", options = { gf_best_of = 4 } }))
must(core.new({ id = "x", name = "X", format = "single", options = { gf_best_of = 5 } }))
must(core.new({ id = "x", name = "X", format = "pools", options = { gf_best_of = 5, bracket = "double" } }))

-- The new options: defaults, checks, and a record from before them.
local o = must(core.normalize_options("single", {}))
check(o.test_ai == false and o.auto_no_show == false and o.confirm_seconds == 180 and o.hide_opponents == nil
    and o.gf_best_of == nil, "defaults %s", nk.json_encode(o))
o = must(core.normalize_options("single", { test_ai = true, auto_no_show = true, confirm_seconds = 0, hide_opponents = false }))
check(o.test_ai and o.auto_no_show and o.confirm_seconds == 0 and o.hide_opponents == false, "set %s", nk.json_encode(o))
refused("confirm_seconds must be 0", core.normalize_options("single", { confirm_seconds = 10 }))
refused("confirm_seconds must be 0", core.normalize_options("single", { confirm_seconds = 3601 }))
refused("test_ai must be true or false", core.normalize_options("single", { test_ai = "yes" }))
refused("hide_opponents must be true or false", core.normalize_options("single", { hide_opponents = 1 }))
local old = make("single", 4)
old.options.test_ai, old.options.auto_no_show, old.options.confirm_seconds = nil, nil, nil
old = stored(old)
check(old.options.test_ai == false and old.options.auto_no_show == false and old.options.confirm_seconds == 180,
    "an old record's options %s", nk.json_encode(old.options))

-- The hidden draw: players do not see a redraw group's ready or pending
-- sets until they are called; organisers see everything; done sets show.
local r = make("single", 8, { redraw = true, seed = 3 })
check(core.hides(r), "redraw hides by default")
must(core.start(r))
local function set_in(v, id)
    for _, x in ipairs(v.sets) do if x.id == id then return x end end
end
-- Round one is drawn at the start; round two is a redraw group.
local w22 = core.find_set(r, "W2-2")
check(w22.group ~= nil and w22.status == "pending", "W2-2 %s", nk.json_encode(w22))
check(set_in(core.view(r, false), "W2-2").hidden == true, "a pending group set is shown")
for _ = 1, 4 do
    local x = ready(r)[1]
    must(core.report(r, x.id, { winner = x.a }))
end
r = stored(r)
local first = ready(r)[1]
check(first.group ~= nil and first.round == 2, "round two is a redraw group")
local pv = core.view(r, false)
check(set_in(pv, first.id).hidden == true and set_in(pv, first.id).a == nil and set_in(pv, first.id).b == nil, "hidden")
local ov = core.view(r, true)
check(set_in(ov, first.id).hidden == nil and set_in(ov, first.id).a == first.a, "organiser sees the draw")
pv = core.view(r, false, { called = { [first.id] = true } })
check(set_in(pv, first.id).hidden == nil and set_in(pv, first.id).a == first.a, "a called set shows")
must(core.report(r, first.id, { winner = first.a }))
r = stored(r)
pv = core.view(r, false)
check(set_in(pv, first.id).hidden == nil and set_in(pv, first.id).winner == first.a, "a done set shows")
local off = make("single", 8, { redraw = true, seed = 3, hide_opponents = false })
must(core.start(off))
check(not core.hides(off), "hide_opponents off")
for _, x in ipairs(core.view(off, false).sets) do check(x.hidden == nil, "%s hidden with the option off", x.id) end
local plain = make("single", 8, { hide_opponents = true })
must(core.start(plain))
for _, x in ipairs(core.view(plain, false).sets) do check(x.hidden == nil, "%s hidden without a redraw group", x.id) end

-- JSON round trip of the new fields.
local j = make("double", 4, { gf_best_of = 5, test_ai = true, confirm_seconds = 60, auto_no_show = true, hide_opponents = true })
must(core.start(j))
local js = ready(j)[1]
must(core.claim(j, js.id, js.a, { winner = js.a, scores = { 2, 0 } }, 77))
js.games = { 2, 0 }
j = stored(j)
js = core.find_set(j, js.id)
check(j.options.gf_best_of == 5 and j.options.test_ai == true and j.options.confirm_seconds == 60
    and j.options.auto_no_show == true and j.options.hide_opponents == true, "options %s", nk.json_encode(j.options))
check(js.claims[js.a].at == 77 and js.games[1] == 2, "set fields %s", nk.json_encode(js))
`)
}

// Phase 4's start time and check-in window, offline: set_schedule's
// checks (and t untouched when it refuses), the window's due time and its
// once-per-start-time latch, the virtual check-in of view, ensure on a
// record from before the schedule, and the export.
func TestTournamentScheduleCore(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local N = 1800000000
local t = make("single", 4)
check(t.starts_at == nil and t.checkin_minutes == 0, "a new tournament is unscheduled")
check(core.set_schedule(t, nil, nil, N, 90) == true and t.starts_at == nil, "no change")

-- The start time: whole seconds, from a minute ago to days ahead.
refused("starts_at is in the past", core.set_schedule(t, N - 61, nil, N, 90))
refused("within the next 90 days", core.set_schedule(t, N + 90 * 86400 + 1, nil, N, 90))
refused("whole seconds", core.set_schedule(t, N + 0.5, nil, N, 90))
refused("whole seconds", core.set_schedule(t, "tomorrow", nil, N, 90))
refused("whole seconds", core.set_schedule(t, true, nil, N, 90))
check(t.starts_at == nil and t.checkin_minutes == 0, "a refusal changed t")
must(core.set_schedule(t, N - 60, nil, N, 90))
must(core.set_schedule(t, N + 90 * 86400, nil, N, 90))
check(t.starts_at == N + 90 * 86400, "starts_at %s", tostring(t.starts_at))
-- The time t has is taken back as it is, even past the range now.
must(core.set_schedule(t, N + 90 * 86400, 15, N + 86400, 1))
check(t.checkin_minutes == 15, "the same time with a window")

-- The window: 0 to 240 minutes, and only with a start time.
refused("checkin_minutes must be a whole number from 0 to 240", core.set_schedule(t, nil, 241, N, 90))
refused("checkin_minutes must be a whole number from 0 to 240", core.set_schedule(t, nil, 2.5, N, 90))
refused("checkin_minutes must be a whole number from 0 to 240", core.set_schedule(t, nil, "", N, 90))
check(t.checkin_minutes == 15, "a refusal changed the window")
-- 0 and false take the start time off, and its window with it.
must(core.set_schedule(t, 0, nil, N, 90))
check(t.starts_at == nil and t.checkin_minutes == 0, "cleared %s %s", tostring(t.starts_at), tostring(t.checkin_minutes))
refused("checkin_minutes needs a start time", core.set_schedule(t, nil, 30, N, 90))
must(core.set_schedule(t, N + 3600, 30, N, 90))
refused("checkin_minutes needs a start time", core.set_schedule(t, false, 30, N, 90))
check(t.starts_at == N + 3600 and t.checkin_minutes == 30, "a refused clear changed t")

-- Due from checkin_minutes before the start time, once per start time.
local at = N + 3600
check(not core.window_due(t, at - 1801), "due early")
check(core.window_due(t, at - 1800) and core.window_due(t, at + 600), "not due in the window")
check(not core.window_due(t, nil), "due without a time")
-- view shows it open only with opts.now; nothing is written to t.
check(core.view(t, false).checkin.open == false, "open without now")
local pv = core.view(t, false, { now = at - 1800 })
check(pv.checkin.open == true and pv.checkin.used == true and pv.starts_at == at and pv.checkin_minutes == 30,
    "virtual check-in %s", nk.json_encode(pv.checkin))
check(t.checkin.open == false and t.checkin.auto_at == nil, "view changed t")
core.apply_window(t, at - 1800)
check(t.checkin.open == true and t.checkin.used == true and t.checkin.auto_at == at, "applied %s",
    nk.json_encode(t.checkin))
t = stored(t)
check(not core.window_due(t, at - 1700), "due again after it opened")
-- The organisers' close stands; a new start time arms it again.
t.checkin.open = false
check(not core.window_due(t, at) and core.view(t, false, { now = at }).checkin.open == false, "close did not stand")
must(core.set_schedule(t, at + 600, nil, at - 1700, 90))
check(not core.window_due(t, at - 1700) and core.window_due(t, at - 1200), "re-armed")
-- Already open by hand: it stays open, used as it was, and latches.
t.checkin.open, t.checkin.used = true, true
core.apply_window(t, at - 1200)
check(t.checkin.open and t.checkin.used and t.checkin.auto_at == at + 600, "manual open %s", nk.json_encode(t.checkin))
-- No window, or not open: never due.
local w = make("single", 2)
must(core.set_schedule(w, N + 60, nil, N, 90))
check(not core.window_due(w, N + 120), "due without a window")
must(core.set_schedule(w, nil, 10, N, 90))
check(core.window_due(w, N), "a 10 minute window")
must(core.start(w))
check(not core.window_due(w, N) and core.view(w, false, { now = N }).checkin.open == false, "due while running")
refused("only before the tournament starts", core.set_schedule(w, N + 120, nil, N, 90))
refused("only before the tournament starts", core.set_schedule(w, nil, 0, N, 90))

-- ensure: a record from before the schedule, and one stored as text.
local old = core.ensure({ id = "old", name = "Old", state = "open", checkin = { open = false } })
check(old.starts_at == nil and old.checkin_minutes == 0 and not core.window_due(old, N), "old record")
local text = core.ensure({ id = "x", state = "open", starts_at = "1800003600", checkin_minutes = "30", checkin = {} })
check(text.starts_at == N + 3600 and text.checkin_minutes == 30 and core.window_due(text, N + 1800), "text fields")

-- The export carries the start time.
check(core.export(t).starts_at == at + 600 and core.export(old).starts_at == nil, "export starts_at")
`)
}

// Series points: the points table's checks, the points a placement scores
// (ties share them), and the standings added up from placement snapshots:
// only finished events with a snapshot, count_best, the tiebreaks (points,
// best placement, firsts, events, then name), shared ranks, the name of
// the newest counted event, and no keys or user ids in the answer.
func TestTournamentSeriesCore(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
check(core.SERIES_EVENTS == 64 and core.SERIES_PLACES == 256, "series limits")

-- The default table is a valid one; a JSON round trip gives it back.
local def = must(core.clean_points(nk.json_decode(nk.json_encode(core.SERIES_POINTS))))
check(nk.json_encode(def) == nk.json_encode(core.SERIES_POINTS), "default table %s", nk.json_encode(def))
local flat = must(core.clean_points({ { place = 1, points = 10 }, { place = 2, points = "7" }, { place = 3, points = 5 },
    { place = 5, points = 3 }, { place = 9, points = 1, note = "x" } }))
check(flat[2].points == 7 and flat[5].note == nil, "clean copy %s", nk.json_encode(flat))
must(core.clean_points({ { place = 1, points = 1 }, { place = 2, points = 0 } }))
must(core.clean_points({ { place = 1, points = 0 }, { place = 1024, points = 10000 } }))

-- Bad tables.
local rows33 = {}
for i = 1, 33 do rows33[i] = { place = i, points = 33 - i } end
refused("points_table must be a list of 1 to 32 rows", core.clean_points(rows33))
rows33[33] = nil
must(core.clean_points(rows33))
refused("points_table must be a list of 1 to 32 rows", core.clean_points({}))
refused("points_table must be a list of 1 to 32 rows", core.clean_points(nil))
refused("points_table must be a list of 1 to 32 rows", core.clean_points("100,75"))
refused("points_table must be a list of 1 to 32 rows", core.clean_points({ { place = 1, points = 1 }, x = 1 }))
refused("points_table row 2 needs a place and points", core.clean_points({ { place = 1, points = 1 }, { place = 2 } }))
refused("points_table row 1 needs a place and points", core.clean_points({ 100 }))
refused("points_table row 2 place must be after row 1 place",
    core.clean_points({ { place = 1, points = 9 }, { place = 1, points = 8 } }))
refused("points_table row 3 place must be after row 2 place",
    core.clean_points({ { place = 1, points = 9 }, { place = 3, points = 8 }, { place = 2, points = 7 } }))
refused("points_table must start at place 1", core.clean_points({ { place = 2, points = 9 } }))
refused("points_table row 1 points must be a whole number from 0 to 10000",
    core.clean_points({ { place = 1, points = -1 } }))
refused("points_table row 2 points must be a whole number from 0 to 10000",
    core.clean_points({ { place = 1, points = 1 }, { place = 2, points = 10001 } }))
refused("points_table row 1 points must be a whole number from 0 to 10000",
    core.clean_points({ { place = 1, points = 2.5 } }))
refused("points_table row 2 place must be a whole number from 1 to 1024",
    core.clean_points({ { place = 1, points = 1 }, { place = 1025, points = 1 } }))
local _, _, kind = core.clean_points({})
check(kind == "invalid", "kind %s", tostring(kind))

-- The points of a placement: the last row at or above it.
local want = { [1] = 100, [2] = 75, [3] = 60, [4] = 50, [5] = 40, [6] = 40, [7] = 32, [8] = 32, [9] = 24, [12] = 24,
    [13] = 18, [16] = 18, [17] = 12, [24] = 12, [25] = 8, [33] = 5, [48] = 5, [49] = 3, [64] = 3, [65] = 2, [96] = 2,
    [97] = 1, [256] = 1 }
for p, w in pairs(want) do
    check(core.series_points(nil, p) == w, "place %d scores %s, want %d", p, tostring(core.series_points(nil, p)), w)
end
check(core.series_points(nil, nil) == 0 and core.series_points(nil, 0) == 0, "no placement scores")
check(core.series_points(flat, 4) == 5 and core.series_points(flat, 8) == 3 and core.series_points(flat, 100) == 1, "flat")
local winner = { { place = 1, points = 1 }, { place = 2, points = 0 } }
check(core.series_points(winner, 1) == 1 and core.series_points(winner, 2) == 0 and core.series_points(winner, 9) == 0,
    "winner only")

-- Standings with the default table. E3 was undone back to running, E4
-- has no snapshot, E5 is not in the series, E1 is listed twice.
local U = "11111111-2222-3333-4444-555555555555"
local places = {
    E1 = { id = "E1", finished = 200, entrants = 6, rows = {
        { k = "u:" .. U, n = "Alice", g = "AA", p = 1 },
        { k = "n:bob", n = "Bob", g = "", p = 2 },
        { k = "n:carl", n = "Carl", g = "", p = 3 },
        { k = "n:dan", n = "Dan", g = "D", p = 3 },
        { k = "n:eve", n = "Eve", g = "", p = 5 },
        { k = "n:eve", n = "Eve", g = "", p = 6 },
    } },
    E2 = { id = "E2", finished = 300, entrants = 2, rows = {
        { k = "n:bob", n = "BOB", g = "B", p = 1 },
        { k = "u:" .. U, n = "ALICE", g = "A2", p = 2 },
    } },
    E3 = { id = "E3", finished = 400, rows = { { k = "n:carl", n = "Carl", g = "", p = 1 } } },
    E5 = { id = "E5", finished = 500, rows = { { k = "n:dan", n = "Dan", g = "", p = 1 } } },
}
local index = {
    E1 = { state = "finished" }, E2 = { state = "finished" }, E3 = { state = "running" },
    E4 = { state = "finished" }, E5 = { state = "finished" },
}
local series = { id = "S", events = { "E1", "E2", "E3", "E4", "E1" } }
local function line(rows)
    local out = {}
    for _, r in ipairs(rows) do
        out[#out + 1] = string.format("%d %s %d/%d/%d/%d", r.rank, r.name, r.points, r.events, r.best, r.firsts)
    end
    return table.concat(out, ", ")
end
local st = core.series_standings(series, places, index, U)
check(line(st) == "1 ALICE 175/2/1/1, 1 BOB 175/2/1/1, 3 Carl 60/1/3/0, 3 Dan 60/1/3/0, 5 Eve 40/1/5/0",
    "standings %s", line(st))
-- Alice and Bob tie on points, best and firsts and events: they share a
-- rank, in name order; the newest event (E2, finished last) gives their
-- names and tags.
check(st[1].rank == 1 and st[2].rank == 1 and st[1].tag == "A2" and st[2].tag == "B", "shared rank and newest name")
check(st[1].you == true and not st[2].you and not st[3].you, "you")
check(#st[1].results == 2 and st[1].results[1].event == "E1" and st[1].results[1].p == 1
    and st[1].results[1].points == 100 and st[1].results[2].points == 75 and st[1].results[2].counted, "results %s",
    nk.json_encode(st[1].results))
local text = nk.json_encode(st)
check(not text:find(U, 1, true) and not text:find("u:", 1, true) and not text:find("n:", 1, true)
    and not text:find('"k"', 1, true), "keys in the answer %s", text)
check(not core.series_standings(series, places, index, nil)[1].you, "you with no viewer")
check(not core.series_standings(series, places, index, "")[1].you, "you with an empty viewer")

-- count_best = 1: Alice's best (E1, 100) counts and E2 does not, so her
-- name comes from E1; Bob's 1st in E2 (100) counts, not his 2nd in E1.
series.count_best = 1
st = core.series_standings(series, places, index, U)
check(line(st) == "1 Alice 100/2/1/1, 1 BOB 100/2/1/1, 3 Carl 60/1/3/0, 3 Dan 60/1/3/0, 5 Eve 40/1/5/0",
    "count_best %s", line(st))
check(st[1].results[1].counted and not st[1].results[2].counted and not st[2].results[1].counted
    and st[2].results[2].counted, "counted flags %s", nk.json_encode(st))
-- Equal scores: the earlier event counts.
local same = {
    A = { rows = { { k = "n:x", n = "X1", g = "", p = 1 } } },
    B = { rows = { { k = "n:x", n = "X2", g = "", p = 1 } } },
}
st = core.series_standings({ events = { "A", "B" }, count_best = 1 }, same,
    { A = { state = "finished" }, B = { state = "finished" } })
check(st[1].points == 100 and st[1].results[1].counted and not st[1].results[2].counted and st[1].name == "X1",
    "equal scores %s", nk.json_encode(st))
series.count_best = 0

-- Undone E1 drops out; a finished E3 with its snapshot counts.
index.E1.state = "running"
index.E3.state = "finished"
check(line(core.series_standings(series, places, index)) == "1 BOB 100/1/1/1, 1 Carl 100/1/1/1, 3 ALICE 75/1/2/0",
    "after undo %s", line(core.series_standings(series, places, index)))
index.E1.state, index.E3.state = "finished", "running"

-- A new points table scores every event again; a broken stored one
-- scores as the default.
series.points_table = winner
check(line(core.series_standings(series, places, index)) ==
    "1 ALICE 1/2/1/1, 1 BOB 1/2/1/1, 3 Carl 0/1/3/0, 3 Dan 0/1/3/0, 5 Eve 0/1/5/0", "winner only %s",
    line(core.series_standings(series, places, index)))
series.points_table = { { place = 2, points = 1 } }
check(core.series_standings(series, places, index)[1].points == 175, "broken table")
series.points_table = nil

-- The tiebreaks, with the table 1st 10, 2nd 6, 3rd 4, 4th and below 0:
-- U beats V on firsts, P and Q tie on all four (name order, without
-- regard to case), R is behind them on best, Z beats Y on events.
local tb = { { place = 1, points = 10 }, { place = 2, points = 6 }, { place = 3, points = 4 }, { place = 4, points = 0 } }
local function r(k, p) return { k = "n:" .. k, n = k, g = "", p = p } end
local tp = {
    S1 = { rows = { r("U", 1), r("V", 2), r("pat", 1), r("Quin", 3), r("R", 3), r("Y", 2), r("Z", 2) } },
    S2 = { rows = { r("U", 1), r("V", 3), r("pat", 3), r("Quin", 1), r("R", 3), r("Y", 3), r("Z", 3) } },
    S3 = { r("V", 1), r("R", 2), r("Z", 4) },
}
local ti = { S1 = { state = "finished" }, S2 = { state = "finished" }, S3 = { state = "finished" } }
st = core.series_standings({ events = { "S1", "S2", "S3" }, points_table = tb }, tp, ti, "U")
check(line(st) == "1 U 20/2/1/2, 2 V 20/3/1/1, 3 pat 14/2/1/1, 3 Quin 14/2/1/1, 5 R 14/3/2/0, 6 Z 10/3/2/0, 7 Y 10/2/2/0",
    "tiebreaks %s", line(st))
check(not st[1].you, "a name key is never you")
check(#core.series_standings({}, nil, nil) == 0 and #core.series_standings({ events = { "S1" } }, tp, {}) == 0, "empty")

-- ensure: a record from before series has none; "" is none.
check(core.ensure({ id = "o" }).series == nil and core.ensure({ id = "o", series = "" }).series == nil
    and core.ensure({ id = "o", series = 5 }).series == nil and core.ensure({ id = "o", series = "s1" }).series == "s1",
    "ensure series")
`)
}

// Placement snapshots for a series: every format's placed players, best
// first, ties sharing a placement, keyed by account or by name (lower
// case, trimmed), at most SERIES_PLACES rows and placements.
func TestTournamentPlaces(t *testing.T) {
	h := tournamentHarness(t)
	h.run(t, `
local U = "11111111-2222-3333-4444-555555555555"
-- snap checks t's snapshot against its standings and returns the
-- placements in order.
local function snap(t)
    local s = core.places(t)
    check(s.id == t.id and s.series == t.series and s.finished == t.finished and s.entrants == #t.entrants, "snapshot head")
    local want = {}
    for _, r in ipairs(core.standings(t)) do
        if r.placement and r.placement <= 256 then want[#want + 1] = r.placement end
    end
    table.sort(want)
    check(#s.rows == math.min(#want, 256), "rows %d, want %d", #s.rows, #want)
    local ps = {}
    for i, r in ipairs(s.rows) do
        check(r.p == want[i], "row %d placement %s, want %s", i, tostring(r.p), tostring(want[i]))
        check(type(r.k) == "string" and type(r.n) == "string" and type(r.g) == "string", "row %d fields", i)
        ps[i] = tostring(r.p)
    end
    return table.concat(ps, ","), s
end

-- Single elimination of 8: ties share 3rd and 5th. P1 is linked; P2 is
-- entered by name with spaces and capitals.
local t = make("single", 8, {}, function(i)
    if i == 1 then return { user_id = U, tag = "ONE" } end
    if i == 2 then return { name = "  Mixed Case  " } end
    return { tag = "T" .. i }
end)
t.series = "S1"
must(core.start(t))
t = play(t)
check(t.state == "finished", "single not finished")
local ps, s = snap(t)
check(ps == "1,2,3,3,5,5,5,5", "single %s", ps)
check(s.series == "S1", "series %s", tostring(s.series))
check(s.rows[1].k == "u:" .. U and s.rows[1].n == "P1" and s.rows[1].g == "ONE", "linked row %s", nk.json_encode(s.rows[1]))
check(s.rows[2].k == "n:mixed case" and s.rows[2].n == "Mixed Case" and s.rows[2].g == "", "name row %s",
    nk.json_encode(s.rows[2]))
check(s.rows[3].k == "n:p3" or s.rows[3].k == "n:p4", "third %s", s.rows[3].k)
-- It survives storage as it is.
check(nk.json_encode(core.places(stored(t))) == nk.json_encode(s), "snapshot not stable")

-- A running event: only those already placed.
local live = make("single", 4)
must(core.start(live))
must(core.report(live, ready(live)[1].id, { winner = ready(live)[1].a }))
ps = snap(live)
check(ps == "3", "running %s", ps)

-- Double elimination, Swiss and pools into a bracket.
local d = make("double", 6)
must(core.start(d))
d = play(d, random_pick)
ps = snap(d)
check(ps:sub(1, 4) == "1,2," and #core.places(d).rows == 6, "double %s", ps)
local sw = make("swiss", 6)
must(core.start(sw))
sw = play(sw, random_pick)
ps = snap(sw)
check(ps == "1,2,3,4,5,6", "swiss %s", ps)
local pl = make("pools", 8, { pools = 2, advance = 2 })
must(core.start(pl))
pl = play(pl, random_pick)
ps = snap(pl)
check(ps == "1,2,3,3,5,5,7,7", "pools %s", ps)

-- 300 players: the 44 who lost the first round place 257th and are left
-- out, which leaves 256 rows.
local big = make("single", 300)
must(core.start(big))
while big.state == "running" do
    for _, x in ipairs(ready(big)) do
        must(core.report(big, x.id, { winner = seed_of(big, x.a) < seed_of(big, x.b) and x.a or x.b }))
    end
end
big = stored(big)
ps, s = snap(big)
check(#s.rows == 256 and s.rows[256].p == 129 and s.entrants == 300, "big %d %s", #s.rows, tostring(s.rows[256].p))

-- At most 256 rows even when a tie crosses 256th.
local real = core.standings
core.standings = function(t)
    local rows = {}
    for i, e in ipairs(t.entrants) do rows[i] = { id = e.id, placement = i <= 250 and i or 251 } end
    return rows
end
local ok, err = pcall(function()
    local s = core.places(big)
    check(#s.rows == 256 and s.rows[250].p == 250 and s.rows[256].p == 251, "cap %d", #s.rows)
    -- Placements past 256th are left out even when the rows would fit.
    core.standings = function(t)
        return { { id = t.entrants[1].id, placement = 1 }, { id = t.entrants[2].id, placement = 257 } }
    end
    s = core.places(big)
    check(#s.rows == 1 and s.rows[1].p == 1, "past 256th %d", #s.rows)
end)
core.standings = real
check(ok, "%s", tostring(err))
`)
}
