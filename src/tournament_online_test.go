package main

import (
	"os"
	"testing"

	lua "github.com/yuin/gopher-lua"
)

// tournamentOnlineStubs stands in for the engine's online calls around
// T.f_playOnline: steps records each step in order, joinMatch puts this
// game in the session (status().match_id), openResult is what
// online.f_openSession answers, and begun keeps beginSet's table.
const tournamentOnlineStubs = `
tournament = T
steps = {}
local function step(name)
	table.insert(steps, name)
end
matchId = ''
openResult = {true}
synced = true
nakama.userId = function() return 'me' end
nakama.clearError = function() end
nakama.joinMatch = function(id) step('joinMatch') matchId = id end
nakama.setPairing = function(peer, host, levels) step('setPairing') pairing = {peer = peer, host = host, levels = levels} end
beginAnswer = {true}
nakama.beginSet = function(t) step('beginSet') begun = t return unpack(beginAnswer) end
nakama.setMatchNames = function(...) if select('#', ...) > 0 then names = {...} end end
online.f_status = function() return {connected = true, match_id = matchId} end
online.f_ensureConnected = function() return true end
online.f_openSession = function(interactive, host) step('openSession') openHost = host return unpack(openResult) end
online.f_leave = function() step('leave') matchId = '' end
online.f_endSession = function() step('endSession') end
online.f_clearMatchNames = function() end
replay = {}
synchronize = function() step('synchronize') return synced end
replayStop = function() end
exitNetPlay = function() step('exitNetPlay') end
exitReplay = function() end
playBgm = function() end
main.cpuSide = {}
main.motif = {}
main.orderSelect = {}
main.selectMenu = {true, false}
main.teamMenu = {{}, {}}
setGameMode = function(m) gameModeSet = m end
setHomeTeam = function() end
start.f_selectMode = function() step('selectMode') end
-- The floor's call as player a, the host.
call = {online = true, set = 'W1-1', gen = 3, side = 'a', host = true, peer = 'them', session = 'sess1', state = 'playing',
	best_of = 5, rules = {rounds = 3}, sides = {switch = true, keep = false}, test_ai = {b = 4},
	opponent = {name = 'BEN'}, here = {mine = true, theirs = true}}
function readyRPCs()
	local out = {}
	for _, r in ipairs(rpcs) do
		if r.id == 'ikemen_tournament_ready' then
			table.insert(out, r.payload)
		end
	end
	return out
end
`

func runTournamentOnlineLua(t *testing.T, body string) {
	t.Helper()
	runTournamentLua(t, tournamentOnlineStubs+body)
}

// An online set joins the session first, then pairs, begins the set and
// opens the P2P session, in that order; players are a then b, side 1 is
// the host.
func TestTournamentOnlineJoinOrder(t *testing.T) {
	runTournamentOnlineLua(t, `
		local r = T.f_playOnline('t1', call, {name = 'ANNA'})
		check(r == 'played', 'result: ' .. tostring(r))
		check(table.concat(steps, ' ') == 'joinMatch setPairing beginSet openSession synchronize selectMode exitNetPlay endSession leave',
			'steps: ' .. table.concat(steps, ' '))
		check(pairing.peer == 'them' and pairing.host == true, 'pairing')
		check(pairing.levels.player1 == nil and pairing.levels.player2 == 4, 'test AI levels by host and guest')
		check(begun.kind == 'tournament' and begun.id == 't1' and begun.set == 'W1-1' and begun.gen == 3, 'set')
		check(begun.players[1] == 'me' and begun.players[2] == 'them' and begun.host == 'a', 'players a, b; host a')
		check(begun.best_of == 5 and begun.switch_sides == true and begun.winner_keeps == false and begun.rules.rounds == 3, 'set rules')
		check(openHost == true, 'host to openSession')
		check(names[1] == 'ANNA' and names[2] == 'BEN' and names[3] == 'me' and names[4] == 'them', 'names: side 1 is the host')
		check(gameModeSet == 'netplayversus', 'game mode: ' .. tostring(gameModeSet))
		check(#readyRPCs() == 0, 'ready sent after a set that played')
		check(T.onlineSet == nil and T.onlineJoining == nil, 'online set kept')
		-- Player b, guest: a still hosts and is player 1.
		steps = {}
		local c = {online = true, set = 'W1-2', gen = 1, side = 'b', host = false, peer = 'them', session = 'sess2',
			best_of = 3, rules = {}, sides = {}, test_ai = {a = 2, b = 5}, opponent = {name = 'CAL'}}
		check(T.f_playOnline('t1', c, {name = 'ANNA'}) == 'played', 'guest set')
		check(begun.players[1] == 'them' and begun.players[2] == 'me' and begun.host == 'a', 'guest: players a, b; host a')
		check(pairing.host == false and pairing.levels.player1 == 2 and pairing.levels.player2 == 5, 'guest levels')
		check(openHost == false, 'guest to openSession')
		check(names[1] == 'CAL' and names[2] == 'ANNA' and names[3] == 'them' and names[4] == 'me', 'guest names')
		-- b hosts: b is on side 1.
		c.host = true
		T.f_playOnline('t1', c, {name = 'ANNA'})
		check(begun.host == 'b' and names[1] == 'ANNA' and names[3] == 'me', 'b hosts')
	`)
}

// A session that does not open sends ready {failed, session} with the
// reason (an unknown reason as p2p) and the session's id, leaves the session and plays nothing; so does
// a join that never lands, and a set the engine refuses to begin.
func TestTournamentOnlineFailedOpen(t *testing.T) {
	runTournamentOnlineLua(t, `
		openResult = {false, 'p2p_old'}
		local r = T.f_playOnline('t1', call, {name = 'ANNA'})
		check(r == 'p2p_old', 'result: ' .. tostring(r))
		local sent = readyRPCs()
		check(#sent == 1 and sent[1].failed == 'p2p_old' and sent[1].id == 't1' and sent[1].set == 'W1-1' and sent[1].gen == 3,
			'failed not sent')
		check(sent[1].session == call.session and sent[1].session ~= nil, 'session not sent: ' .. tostring(sent[1].session))
		check(sent[1].here == nil, 'here sent with failed')
		check(table.concat(steps, ' ') == 'joinMatch setPairing beginSet openSession exitNetPlay leave', 'steps: ' .. table.concat(steps, ' '))
		openResult = {false, 'ended'}
		check(T.f_playOnline('t1', call, {}) == 'p2p', 'unknown reason')
		check(readyRPCs()[2].failed == 'p2p', 'unknown reason sent as ' .. tostring(readyRPCs()[2].failed))
		openResult = {false, 'cancel'}
		check(T.f_playOnline('t1', call, {}) == 'cancel' and readyRPCs()[3].failed == 'cancel', 'cancel')
		-- The engine refuses the set.
		openResult = {true}
		beginAnswer = {false, 'not in the set session'}
		steps = {}
		check(T.f_playOnline('t1', call, {}) == 'session_failed', 'refused set')
		check(readyRPCs()[4].failed == 'session_failed', 'refused set not sent')
		check(table.concat(steps, ' ') == 'joinMatch setPairing beginSet exitNetPlay leave', 'refused steps: ' .. table.concat(steps, ' '))
		-- The join never lands.
		beginAnswer = {true}
		nakama.joinMatch = function() table.insert(steps, 'joinMatch') end
		steps = {}
		check(T.f_playOnline('t1', call, {}) == 'session_failed', 'join timeout')
		check(table.concat(steps, ' ') == 'joinMatch exitNetPlay leave', 'join steps: ' .. table.concat(steps, ' '))
		-- The two games cannot agree on a session.
		nakama.joinMatch = function(id) table.insert(steps, 'joinMatch') matchId = id end
		synced = false
		steps = {}
		check(T.f_playOnline('t1', call, {}) == 'session_failed', 'not synced')
		check(readyRPCs()[6].failed == 'session_failed' and readyRPCs()[6].session == call.session, 'not synced not sent')
		check(not table.concat(steps, ' '):find('selectMode'), 'played without a session')
	`)
}

// The other player's game leaves an undecided set after a game (the
// session broke: lost in a fight, or the next game could not synchronize):
// this game forfeits them, claims and shows the screen after the set, and
// sends no failed. Nothing new when this player left (Esc: no warning;
// leaving select: the session still runs), before any game, after the set
// was decided, or for another set.
func TestTournamentOnlineOpponentLeft(t *testing.T) {
	runTournamentOnlineLua(t, `
		-- The set as the engine keeps it: a is me, b them; one game played.
		local function newSet()
			return {active = true, kind = 'tournament', ['local'] = false, tournament = {id = 't1', set = 'W1-1', gen = 3},
				p1_id = 'me', p2_id = 'them', matches = 1, p1_wins = 1, p2_wins = 0, winner = 0}
		end
		rs = newSet()
		nakama.rankedSet = function() return rs end
		forfeits = {}
		nakama.rankedSetForfeit = function(p) table.insert(forfeits, p) rs.winner = 3 - p return true end
		running = false
		warning = 'Netplay synchronization failed: Cannot connect to the other player'
		nakama.sessionFrame = function() return -1, running end
		getSessionWarning = function() local w = warning warning = '' return w end
		online.f_submitRankedSet = function() table.insert(steps, 'claim') return true end
		online.f_rankedSetOver = function() table.insert(steps, 'setOver') return true end
		-- b's game is gone mid-set.
		check(T.f_playOnline('t1', call, {name = 'ANNA'}) == 'played', 'result')
		check(table.concat(steps, ' ') == 'joinMatch setPairing beginSet openSession synchronize selectMode claim setOver exitNetPlay endSession leave',
			'steps: ' .. table.concat(steps, ' '))
		check(#forfeits == 1 and forfeits[1] == 2, 'forfeit of player 2: ' .. table.concat(forfeits, ' '))
		check(#readyRPCs() == 0, 'failed sent after a forfeit claim')
		-- As b (player 2), a's game is gone: player 1 forfeits.
		rs = newSet()
		rs.p1_id, rs.p2_id = 'them', 'me'
		forfeits, steps = {}, {}
		warning = 'Player 1 disconnected'
		local cb = {online = true, set = 'W1-1', gen = 3, side = 'b', host = false, peer = 'them', session = 'sess1',
			best_of = 3, rules = {}, sides = {}, test_ai = {}, opponent = {name = 'ANNA'}}
		check(T.f_playOnline('t1', cb, {name = 'BEN'}) == 'played' and forfeits[1] == 1, 'b: forfeit of player 1')
		-- This player left with Esc: the session ended with no warning.
		local function noClaim(what)
			forfeits, steps = {}, {}
			T.f_playOnline('t1', call, {name = 'ANNA'})
			check(#forfeits == 0 and not table.concat(steps, ' '):find('claim'), what .. ': ' .. table.concat(steps, ' '))
		end
		rs = newSet()
		warning = ''
		noClaim('Esc')
		-- Both games left the select screen: the session still runs (the
		-- warning, if any, is left alone).
		running = true
		warning = 'stale'
		noClaim('select left')
		check(warning == 'stale', 'the warning was taken while the session runs')
		running = false
		-- No game finished yet: the session just ended.
		rs.matches, rs.p1_wins = 0, 0
		noClaim('no game')
		check(warning == 'stale', 'the warning was taken before any game')
		-- Decided already (the ranked flow claimed it).
		rs = newSet()
		rs.winner = 1
		noClaim('decided')
		-- Another set, a local set, a ranked set.
		rs = newSet()
		rs.tournament.gen = 2
		noClaim('another gen')
		rs = newSet()
		rs['local'] = true
		noClaim('local set')
		rs = {active = true, kind = 'ranked', p1_id = 'me', p2_id = 'them', matches = 1, winner = 0}
		noClaim('ranked set')
		-- A set this game is not in.
		rs = newSet()
		rs.p1_id, rs.p2_id = 'x', 'y'
		warning = 'Player 2 disconnected'
		noClaim('not in the set')
	`)
}

// The screen after an online set waits for the answer to this game's
// claim, then shows it; alone it ends once the answer came.
func TestTournamentOnlineSetOver(t *testing.T) {
	runTournamentOnlineLua(t, `
		local tr = motif.lobby_info.tournament
		local function line(text)
			return {offset = {0, 0}, text = text}
		end
		tr.event.next = {pos = {0, 0}, bg = line(''), round = line('SET %s  %s')}
		tr.claim = {recorded = line('RECORDED'), waiting = line('WAITING'), saved = line('SAVED'), disputed = line('DISPUTED'),
			conflict = line('CONFLICT')}
		readyBits = {}
		running = false
		bothReady = false
		pendingClaims = {{set_id = 't:t1:W1-1:3'}}
		nakama.setReady = function(v) table.insert(readyBits, v) end
		nakama.ready = function() return bothReady end
		nakama.sessionFrame = function() return frameNo, running end
		nakama.tournamentClaims = function() return pendingClaims end
		nakama.rankedSet = function() return {active = true, kind = 'tournament', tournament = {id = 't1', set = 'W1-1', gen = 3}} end
		T.onlineWaitSeconds = 2
		-- Alone: the answer comes on frame 30.
		frameNo = 0
		onFrame = {[30] = function()
			handlers.tournament_result('tournament_result', {payload = {set_id = 't:t1:W1-1:3', status = 'recorded', final = true}})
		end}
		check(T.f_onlineSetOver() == true, 'answer not in time')
		check(frameNo < 30 + T.onlineResultFrames + 5, 'waited past the answer: ' .. frameNo)
		check(T.claimKey(T.claimAnswers['t:t1:W1-1:3']) == 'recorded', 'answer kept')
		-- In step: the ready bit goes up once the answer is here, and the
		-- screen ends when both are up.
		T.claimAnswers = {}
		running = true
		frameNo = 0
		onFrame = {
			[5] = function() handlers.tournament_result('tournament_result', {payload = {set_id = 't:t1:W1-1:3', status = 'waiting', final = false}}) end,
			[20] = function() bothReady = true end,
		}
		readyBits = {}
		check(T.f_onlineSetOver() == true, 'waiting answer')
		local up = false
		for _, b in ipairs(readyBits) do
			up = up or b == true
		end
		check(up and readyBits[#readyBits] == false, 'ready bit')
		check(frameNo < 25 + T.onlineResultFrames, 'did not end with both bits: ' .. frameNo)
		-- No answer at all: SAVED, WILL SEND after the wait.
		T.claimAnswers = {}
		running, bothReady = false, false
		frameNo = 0
		onFrame = {}
		check(T.f_onlineSetOver() == false, 'no answer')
		-- A failed send does not hide an answer.
		handlers.tournament_result('tournament_result', {payload = {set_id = 'x', status = 'waiting'}})
		handlers.tournament_result('tournament_result', {payload = {set_id = 'x', status = 'error'}, error = 'timeout'})
		check(T.claimAnswers.x.status == 'waiting', 'error hid the answer')
		-- The answers' lines.
		check(T.claimKey(nil) == 'saved' and T.claimKey({status = 'error'}) == 'saved' and T.claimKey({status = 'expired'}) == 'saved', 'saved')
		check(T.claimKey({status = 'disputed'}) == 'disputed' and T.claimKey({status = 'waiting'}) == 'waiting', 'disputed, waiting')
		check(T.claimKey({status = 'superseded'}) == 'conflict' and T.claimKey({status = 'refused'}) == 'conflict', 'conflict')
		-- Not a tournament set: nothing.
		nakama.rankedSet = function() return {active = true, kind = 'ranked'} end
		check(T.f_onlineSetOver() == false, 'ranked set')
	`)
}

// The two sides of a call: user ids by side, and the host's side.
func TestTournamentOnlineSides(t *testing.T) {
	runTournamentOnlineLua(t, `
		local u, h, g = T.onlineSides({side = 'a', host = true, peer = 'p'}, 'me')
		check(u.a == 'me' and u.b == 'p' and h == 'a' and g == 'b', 'a hosts')
		u, h, g = T.onlineSides({side = 'a', host = false, peer = 'p'}, 'me')
		check(h == 'b' and g == 'a', 'b hosts')
		u, h, g = T.onlineSides({side = 'b', host = true, peer = 'p'}, 'me')
		check(u.a == 'p' and u.b == 'me' and h == 'b', 'b is me and hosts')
	`)
}

// online.f_rankedSetOver hands a tournament set to tournament.lua's
// screen, and keeps the ranked screen for a ranked set; the set's id is
// the tournament claim's.
func TestOnlineRankedSetOverDelegates(t *testing.T) {
	if _, err := os.Stat("../external/script/online.lua"); err != nil {
		t.Skip(err)
	}
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(`
		handlers = {}
		resumed = {}
		kind = 'tournament'
		nakama = {
			on = function(event, fn) handlers[event] = fn end,
			resumeRankedClaims = function() table.insert(resumed, 'ranked') end,
			resumeTournamentClaims = function() table.insert(resumed, 'tournament') end,
			setReady = function() end,
			ready = function() return false end,
			sessionFrame = function() return 0, false end,
			rankedSet = function()
				if kind == 'tournament' then
					return {active = true, kind = 'tournament', tournament = {id = 't1', set = 'W1-1', gen = 3}}
				end
				return {active = true, kind = 'ranked', match_id = 'm1', set = 1}
			end,
		}
		hook = {add = function() end, run = function() end}
		print = function() end
		refresh = function() end
		delegated = 0
		tournament = {f_onlineSetOver = function() delegated = delegated + 1 return true end}
	`); err != nil {
		t.Fatal(err)
	}
	if err := l.DoFile("../external/script/online.lua"); err != nil {
		t.Fatal(err)
	}
	l.SetGlobal("online", l.Get(-1))
	l.Pop(1)
	if err := l.DoString(`
		local function check(c, what) if not c then error(what, 2) end end
		check(table.concat(resumed, ' ') == 'ranked tournament', 'resumed: ' .. table.concat(resumed, ' '))
		check(online.f_rankedSetId() == 't:t1:W1-1:3', 'tournament id: ' .. online.f_rankedSetId())
		check(online.f_rankedSetOver() == true and delegated == 1, 'tournament set not delegated')
		kind = 'ranked'
		online.rankedResultFrames = 1
		check(online.f_rankedSetId() == 'm1', 'ranked id: ' .. online.f_rankedSetId())
		online.f_rankedSetOver()
		check(delegated == 1, 'ranked set delegated')
	`); err != nil {
		t.Fatal(err)
	}
}

// ik_rematch's online menu: a tournament set's last game offers only
// exit; mid-set it offers rematch, select and forfeit; a ranked set's last
// game still offers another set.
func TestIkRematchTournamentChoices(t *testing.T) {
	src, err := os.ReadFile("../external/mods/ik_rematch.lua")
	if err != nil {
		t.Skip(err)
	}
	l := lua.NewState()
	defer l.Close()
	if err := l.DoString(`
		-- Any engine function the mod calls while it loads does nothing.
		setmetatable(_G, {__index = function(_, k) return function() return {} end end})
		motif = {info = {localcoord = {320, 240}}, Fnt = {}}
		gameOption = function() return {'external/mods/ik_rematch.zss'} end
		loadIni = function() return {} end
		hook = {add = function() end, run = function() end}
		nakama = nil
		tournament = nil
		winnerTeam = 1
		getWinnerTeam = function() return winnerTeam end
		rs = {}
		nakama = {rankedSet = function() return rs end}
	`); err != nil {
		t.Fatal(err)
	}
	if err := l.DoString(string(src)); err != nil {
		t.Fatal(err)
	}
	if err := l.DoString(`
		local function check(c, what) if not c then error(what, 2) end end
		local function actions()
			local out = {}
			for i = 1, ik_rematch.onlineChoiceCount() do
				table.insert(out, ik_rematch.onlineChoiceAction(1, i))
			end
			return table.concat(out, ' ')
		end
		-- A tournament set, Bo3, player 1 on side 1 wins the second game.
		rs = {active = true, kind = 'tournament', best_of = 3, p1_side = 1, p2_side = 2, p1_wins = 1, p2_wins = 0}
		check(actions() == 'exit', 'tournament set end: ' .. actions())
		-- Mid-set.
		rs.p1_wins = 0
		check(actions() == 'rematch select forfeit', 'tournament mid-set: ' .. actions())
		-- A ranked set's end.
		rs = {active = true, kind = 'ranked', best_of = 3, p1_side = 1, p2_side = 2, p1_wins = 1, p2_wins = 0}
		check(actions() == 'new_set exit', 'ranked set end: ' .. actions())
		-- No set.
		rs = {active = false}
		check(actions() == 'rematch select exit', 'no set: ' .. actions())
	`); err != nil {
		t.Fatal(err)
	}
}
