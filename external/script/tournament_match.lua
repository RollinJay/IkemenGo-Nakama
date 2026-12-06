-- One game of a tournament set on a setup (external/script/tournament.lua
-- sets main.luaPath to this file in setup mode): local versus between the
-- two controllers. The game's winner side (1 or 2; 0 for a draw, -1 when
-- it was quit) is turned into the winner's seat (controller), which
-- differs when switch sides put the players on the other sides, and goes
-- to tournament.f_afterGame, which counts it: draws and quit games count
-- nothing and are played again. While the set is not decided, the select
-- loop goes back to character select and both players pick again; once
-- it is decided (or the organiser changed the set), the loop ends and
-- setup mode shows the result.

local winner = nil
local game = start.f_game
start.f_game = function(common)
	tournament.f_beforeGame()
	local result = game(common)
	winner = tournament.f_seatOf(result)
	return result
end
local ok, err = pcall(launchFight, {})
start.f_game = game
if not ok then
	error(err, 0)
end
local done = tournament.f_afterGame(winner)
setMatchNo(-1)
start.exit = done
