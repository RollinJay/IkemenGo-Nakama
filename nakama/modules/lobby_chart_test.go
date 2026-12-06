package ikemenmodules

// The tournament chart a lobby broadcasts (ikemen_lobby.lua, lobby_state's
// tournament): each round-robin match's winner, the bracket's past rounds,
// entrants as indices into entrants, and names kept for entrants who left.

import "testing"

const lobbyChartPrelude = `
-- The last lobby_state the dispatcher sent, decoded.
function last_state(L)
    for i = #L.d.sent, 1, -1 do
        local m = L.d.sent[i]
        if m.op == OP_STATE then
            return nk.json_decode(m.data)
        end
    end
    return nil
end

-- A tournament lobby of the given members, all ready: it starts at once.
function tournament_lobby(format, members)
    local L = new_lobby(nil, { format = format, interval = 3 })
    local ready = {}
    for _, u in ipairs(members) do
        join(L, u)
        ready[#ready + 1] = cmd(u, { kind = "ready", ready = true })
    end
    loop(L, ready)
    check(L.state.tournament.started, "the %s tournament did not start", format)
    return L
end

-- Both players report winner of the current match, then the results
-- interval passes.
function play(L, winner)
    local cur = L.state.current_match
    check(cur ~= nil, "no match is being played")
    local loser = cur.player1 == winner and cur.player2 or cur.player1
    local seq = L.state.match_seq
    loop(L, { result(cur.player1, winner, loser, seq), result(cur.player2, winner, loser, seq) })
    for i = 1, 40 do loop(L) end
end

function index_of(t, user)
    for i, u in ipairs(t.entrants) do
        if u == user then return i end
    end
    return nil
end
`

func TestLobbyRoundRobinChart(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, lobbyChartPrelude)
	h.run(t, `
local L = tournament_lobby("round_robin", { "a", "b", "c", "d" })
local st = last_state(L)
local t = st.tournament
check(#t.schedule == 6, "schedule of %d", #t.schedule)
check(t.schedule_index == 1, "schedule_index %s", tostring(t.schedule_index))
check(#t.entrant_names == 4, "names %d", #t.entrant_names)
check(t.schedule[1].a == 1 and t.schedule[1].b == 2 and t.schedule[1].winner == nil, "first match before a result")

-- a beats b: the first match keeps its winner, the second is due.
play(L, "a")
t = last_state(L).tournament
check(t.schedule[1].winner == index_of(t, "a"), "first match's winner %s", tostring(t.schedule[1].winner))
check(t.schedule_index == 2, "schedule_index after a result %s", tostring(t.schedule_index))

-- c leaves while a and c play: c forfeits; its later matches are skipped
-- when they come due, and its name is kept.
local cur = L.state.current_match
check(cur.player1 == "a" and cur.player2 == "c", "second match %s-%s", cur.player1, cur.player2)
leave(L, "c")
for i = 1, 40 do loop(L) end
t = last_state(L).tournament
check(t.schedule[2].winner == index_of(t, "a"), "forfeit's winner")
-- The chart stays once the tournament is over.
while L.state.current_match ~= nil do
    play(L, L.state.current_match.player1)
end
st = last_state(L)
check(st.tournament.finished, "not finished")
check(#st.tournament.schedule == 6, "the finished chart")
t = st.tournament
local skipped = 0
for _, m in ipairs(t.schedule) do
    if m.skipped then
        skipped = skipped + 1
        check(m.winner == nil, "a skipped match has a winner")
        check(m.a == 3 or m.b == 3, "a match without c was skipped")
    end
end
check(skipped == 2, "skipped %d", skipped)
check(t.entrant_names[3] ~= nil and t.entrant_names[3] ~= "", "the name of the entrant who left")

`)
}

func TestLobbyBracketChart(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, lobbyChartPrelude)
	h.run(t, `
-- Five entrants: round 1 has two matches and a bye.
local L = tournament_lobby("bracket", { "a", "b", "c", "d", "e" })
local t = last_state(L).tournament
check(#t.rounds == 1 and #t.rounds[1] == 3, "first round")
check(t.rounds[1][3].a == 5 and t.rounds[1][3].b == nil, "the bye")

play(L, "a")
play(L, "d")
t = last_state(L).tournament
-- Round 1 is kept when round 2 replaces it.
check(#t.rounds == 2, "rounds %d", #t.rounds)
local r1 = t.rounds[1]
check(r1[1].winner == 1 and r1[2].winner == 4 and r1[3].winner == 5, "round 1 winners %s %s %s",
    tostring(r1[1].winner), tostring(r1[2].winner), tostring(r1[3].winner))
check(t.rounds[2][1].a == 1 and t.rounds[2][1].b == 4, "round 2's first match")
check(t.rounds[2][2].a == 5 and t.rounds[2][2].b == nil, "round 2's bye")
check(t.round == 2, "round %s", tostring(t.round))

play(L, "d")
t = last_state(L).tournament
check(#t.rounds == 3 and #t.rounds[3] == 1, "the final")
play(L, "e")
local st = last_state(L)
check(st.tournament.finished and st.tournament.rounds[3][1].winner == 5, "the final's winner")
check(st.tournament.rounds[2][1].winner == 4, "round 2 kept")

-- A new tournament starts a new chart.
for i = 1, 40 do loop(L) end
local ready = {}
for _, u in ipairs({ "a", "b", "c", "d", "e" }) do
    ready[#ready + 1] = cmd(u, { kind = "ready", ready = true })
end
loop(L, ready)
t = last_state(L).tournament
check(not t.finished and #t.rounds == 1 and t.rounds[1][1].winner == nil, "the new tournament's chart")
`)
}

// A queue lobby sends no chart, and neither does a tournament before it
// starts.
func TestLobbyChartOnlyForTournaments(t *testing.T) {
	h := lobbyHarness(t)
	h.run(t, lobbyChartPrelude)
	h.run(t, `
local L = playing_lobby()
loop(L)
L.state.dirty = true
loop(L)
local st = last_state(L)
check(st.tournament == nil, "a queue lobby's tournament")

L = new_lobby(nil, { format = "bracket", start = "host" })
join(L, "a"); join(L, "b")
L.state.dirty = true
loop(L)
st = last_state(L)
check(st.tournament ~= nil and st.tournament.rounds == nil and st.tournament.schedule == nil, "a chart before the start")
`)
}
