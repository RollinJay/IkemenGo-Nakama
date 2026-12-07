--IKEMEN GO Rematch 1.6
--This mod adds rematch support to any fight unless specified otherwise
--by turning on the ik_rematch.override value
--All values otherwise depend on the rematch.def values under [Rematch]

local function createfont(t)

local s = textImgNew()

if t.font ==nil then
t.font = motif.Fnt[2]
end

textImgSetFont(s,t.font)
if t.localcoord==nil then
t.localcoord={ t.window[3],t.window[4]}
end

textImgSetFont(s, motif.Fnt[1])
textImgSetLocalcoord(s,  t.localcoord[1] , t.localcoord[2])



--textImgSetColor(s,  255, t.g or 255, t.b or 255, t.a or 256)
textImgSetText(s, "test")
textImgSetPos(s, t.x or 100, t.y or 100)
textImgSetScale(s, t.scaleX or 1, t.scaleY or 1)
textImgSetFocalLength(s,t.flength or 2048)


--textImgDebug(s, 'new font')
return s
end

local function updatefont(s,t)
textImgReset(s)

-- Other functions are optional - use them only if you want to change the default values.
if t.text ~=nil then
textImgSetText(s, t.text)
end



if t.font ~=nil then

local fnt = motif.Fnt[t.font]
textImgSetFont(s,fnt)
end



textImgSetAccel(s, t.ax or 0, t.ay or 0)
textImgSetAlign(s, t.align or 0)
textImgSetBank(s, t.bank or 0)
textImgSetColor(s, t.r or 256, t.g or 256, t.b or 256, t.a or 256)
textImgSetPos(s, t.x or 0, t.y or 0)
textImgAddPos(s,t.sx or 0,t.sy or 0)
textImgSetFriction(s, t.fx or 0, t.fy or 0)
textImgSetLayerno(s, t.layer or 0)
if t.xDist then
textImgSetMaxDist(s, t.xDist , t.yDist)
end
textImgSetScale(s, t.scaleX or 1, t.scaleY or 1)

textImgSetTextDelay(s, t.delay or 0)
textImgSetTextSpacing(s, t.spx or 0,t.spy or 0 )
textImgSetTextWrap(s, t.wrap or 0)
textImgSetVelocity(s, t.vx or 0, t.vy or 0)
if t.source then
textImgApplyVel(s, t.source or 0)
end

textImgSetXShear(s, t.xshear or 0)
textImgSetAngle(s, t.angle or 0)
textImgSetXAngle(s, t.xangle or 0)
textImgSetYAngle(s, t.yangle or 0)
--textImgSetProjection(s, t.projection)
--textImgSetFocalLegth(s, t.length or 1)

end

--It will trigger when the starttime reaches 0, also based on your screenpack settings.
function table.contains(tbl, val)
    for _, v in ipairs(tbl) do
        if v == val then return true end
    end
    return false
end

-- usage
local tt = gameOption("Common.States")
if not table.contains(tt, "external/mods/ik_rematch.zss") then
print('not found')
    table.insert(tt, "external/mods/ik_rematch.zss")
    modifyGameOption("Common.States", tt)
end

ik_rematch = {}
ik_rematch.sd=loadIni('external/mods/rematch.def')

-- The coordinate space of the texts' offsets: an optional "localcoord = W,H"
-- in [Rematch] (the offline prompt and the "Rematch?" title) and in
-- [RematchOnline] (the online choices, waiting text and countdown; without
-- its own key it takes [Rematch]'s). Without the key, the motif's.
local function rematchLocalcoord(...)
	for _, section in ipairs({...}) do
		local cfg = ik_rematch.sd[section]
		local lc = type(cfg) == 'table' and cfg.localcoord or nil
		if type(lc) == 'table' then
			local w, h = tonumber(lc[1]), tonumber(lc[2])
			if w ~= nil and h ~= nil and w > 0 and h > 0 then
				return {w, h}
			end
		end
	end
	return {motif.info.localcoord[1], motif.info.localcoord[2]}
end
local offlineLocalcoord = rematchLocalcoord('rematch')
local onlineLocalcoord = rematchLocalcoord('rematchonline', 'rematch')

--ik_rematch.sd.rematchbgdef.BGDef = bgNew('data/xjl/system.sff', 'external/mods/rematch.def', 'rematch', nil, 1)

local starttime =0
if ik_rematch.sd.rematch ~= nil then

ik_rematch.main = {TextSpriteData=createfont(
	{
	fontTuple=ik_rematch.sd.rematch.font,
	window={0,0,offlineLocalcoord[1],offlineLocalcoord[2]}
	})}
	
starttime=  ik_rematch.sd.rematch.starttime
end
ik_rematch.p = {}
ik_rematch.pa={}
ik_rematch.override=false
ik_rematch.wincount={0,0}



local hv =0

local txt_yes = {}
for i = 1, 2 do
	table.insert(txt_yes,{TextSpriteData=createfont(
	{
	window={0,0,offlineLocalcoord[1],offlineLocalcoord[2]}
	})})

	 --main.f_createTextImg(motif.select_info, 'selected_p'..i)
end

local txt_no =  {}
for i = 1, 2 do
	table.insert(txt_no,{TextSpriteData=createfont(
	{
	window={0,0,offlineLocalcoord[1],offlineLocalcoord[2]}
	})})

	 --main.f_createTextImg(motif.select_info, 'selected_p'..i)
end

-- Online rematch UI is deliberately separate from the legacy two-choice UI so
-- existing offline modes keep Kamekaze's original behavior.
local onlineText = {{}, {}}
for side = 1, 2 do
	for choice = 1, 3 do
		onlineText[side][choice] = {TextSpriteData = createfont({
			window = {0, 0, onlineLocalcoord[1], onlineLocalcoord[2]}
		})}
	end
end
local onlineWaitingText = {TextSpriteData = createfont({
	window = {0, 0, onlineLocalcoord[1], onlineLocalcoord[2]}
})}
local onlineTimeoutText = {TextSpriteData = createfont({
	window = {0, 0, onlineLocalcoord[1], onlineLocalcoord[2]}
})}

-- [RematchOnline] timeout: frames the prompt waits for a choice (default 900,
-- 15 seconds). When it runs out without a decision, the game sends Exit
-- marked as a timeout; the server then ends the session (in a ranked set, a
-- player who did not choose while the other did forfeits instead).
-- 0 = wait for ever.
local function onlineTimeoutFrames()
	local cfg = ik_rematch.sd.rematchonline
	local t = cfg and tonumber(cfg.timeout)
	if t == nil then return 900 end
	return math.max(0, math.floor(t))
end

local online = {
	active = false,
	prompt = false,
	choice = {1, 1},
	sent = {false, false},
	navHeld = {false, false},
	decision = nil,	
	lastRound = 1,
	promptTime = 0,
	timeoutSent = false,
	matchId = '',
	applied = false,
	overrideCaptured = false,
	previousOverride = false,
}

ik_rematch.cursor={true,true}
ik_rematch.done={false,false}
local fade =false
local winadd=false

function ik_rematch.rematchend()

return ik_rematch.done[1] and ik_rematch.done[2]
end

local function rematchmode(p)
local result = false

-- A tournament set (tournament.lua) runs its own games and result screen.
if tournament ~= nil and tournament.playing then
return false
end

if ik_rematch.sd.rematch.enabledmodes==nil then
return true
end

 for _, v in pairs(ik_rematch.sd.rematch.enabledmodes) do
        if v == gameMode() then 
            result = true 
        end
    end


return result
end

local function rematchtxtpos(p)

if p== nil then
if ik_rematch.sd.rematch[gameMode()] == nil then
return ik_rematch.sd.rematch.rematch.offset
end

 return ik_rematch.sd.rematch[gameMode()].rematch.offset
else

if ik_rematch.sd.rematch[gameMode()] == nil then

return {ik_rematch.sd.rematch['p'..p].offset,ik_rematch.sd.rematch['p'..p].spacing}
end

 return {ik_rematch.sd.rematch[gameMode()]['p'..p].offset,ik_rematch.sd.rematch[gameMode()]['p'..p].spacing}
 end
end

local onlineRankedSetEndsOnCurrentMatch

local function isOnlineRematchMode()
	return nakama ~= nil and nakama.currentMatch ~= nil and nakama.currentMatch() ~= '' and gameMode('netplayversus')
end

local function onlineConfig(side)
	local cfg = ik_rematch.sd.rematchonline
	if cfg == nil then return nil end
	return cfg['p' .. side] or cfg.p1
end

local function onlineRankedState()
	if nakama == nil or nakama.rankedSet == nil then return nil end
	local ok, rs = pcall(nakama.rankedSet)
	if not ok or type(rs) ~= 'table' then return nil end
	return rs
end

local function onlineRankedActive()
	local rs = onlineRankedState()
	return rs ~= nil and rs.active == true
end

-- A tournament set (nakama.beginSet) never goes on to another set: the
-- organiser calls the next one.
local function onlineTournamentSet(rs)
	return rs ~= nil and rs.kind == 'tournament'
end

local function onlineChoiceCount()
	local rs = onlineRankedState()
	if rs ~= nil and rs.active and onlineRankedSetEndsOnCurrentMatch() then
		if onlineTournamentSet(rs) then
			return 1
		end
		return 2
	end
	return 3
end

local function onlineChoiceAction(side, choice)
	local rs = onlineRankedState()
	local finalSet = rs ~= nil and rs.active and onlineRankedSetEndsOnCurrentMatch()
	if finalSet then
		if choice == 1 and not onlineTournamentSet(rs) then return 'new_set' end
		return 'exit'
	end
	if choice == 1 then return 'rematch' end
	if choice == 2 then return 'select' end
	if rs ~= nil and rs.active then return 'forfeit' end
	return 'exit'
end

local function onlineChoiceText(side, choice)
	local cfg = onlineConfig(side)
	if cfg == nil then return '' end
	local action = onlineChoiceAction(side, choice)
	if action == 'new_set' then return (cfg.newset and cfg.newset.text) or 'Play Another Set' end
	if action == 'rematch' then return cfg.rematch.text end
	if action == 'select' then return cfg.select.text end
	if action == 'forfeit' then return (cfg.forfeit and cfg.forfeit.text) or 'Forfeit' end
	return cfg.exit.text
end

local function onlinePromptText()
	local rs = onlineRankedState()
	if rs ~= nil and rs.active and onlineTournamentSet(rs) and onlineRankedSetEndsOnCurrentMatch() then
		-- [RematchOnline] setover.prompt.text, when the screenpack has it.
		local prompt = ik_rematch.sd.rematchonline.setover
		return (prompt and prompt.prompt and prompt.prompt.text) or 'Set Over'
	end
	if rs ~= nil and rs.active and onlineRankedSetEndsOnCurrentMatch() then
		local prompt = ik_rematch.sd.rematchonline.newset
		return (prompt and prompt.prompt and prompt.prompt.text) or 'Play Another Set?'
	end
	return ik_rematch.sd.rematch.rematch.text
end

-- [RematchOnline] rematch.offset (optional): where the online prompt's title
-- goes, so it can move off the fight screen's round-end texts without moving
-- the offline prompt's. Without the key, [Rematch]'s rematch.offset.
local function onlineTitlePos()
	local cfg = ik_rematch.sd.rematchonline
	local o = cfg ~= nil and type(cfg.rematch) == 'table' and cfg.rematch.offset or nil
	if type(o) == 'table' and tonumber(o[1]) ~= nil and tonumber(o[2]) ~= nil then
		return {tonumber(o[1]), tonumber(o[2])}
	end
	return rematchtxtpos()
end

-- [RematchOnline] overlay.window = x1, y1, x2, y2 (optional): a box drawn
-- behind the online prompt, so it reads over a busy stage; overlay.col
-- (default 0, 0, 0) and overlay.alpha (src, dst; default 20, 100) as a
-- screenpack's overlay keys. Without overlay.window nothing is drawn.
local onlineOverlay = nil
local function drawOnlineOverlay()
	local cfg = ik_rematch.sd.rematchonline and ik_rematch.sd.rematchonline.overlay
	if type(cfg) ~= 'table' or type(cfg.window) ~= 'table' then return end
	local w = cfg.window
	local x1, y1, x2, y2 = tonumber(w[1]), tonumber(w[2]), tonumber(w[3]), tonumber(w[4])
	if x1 == nil or y1 == nil or x2 == nil or y2 == nil then return end
	if onlineOverlay == nil then
		onlineOverlay = rectNew()
		rectSetLocalcoord(onlineOverlay, onlineLocalcoord[1], onlineLocalcoord[2])
	end
	local col = type(cfg.col) == 'table' and cfg.col or {}
	local alpha = type(cfg.alpha) == 'table' and cfg.alpha or {}
	rectSetWindow(onlineOverlay, x1, y1, x2, y2)
	rectSetColor(onlineOverlay, tonumber(col[1]) or 0, tonumber(col[2]) or 0, tonumber(col[3]) or 0)
	rectSetAlpha(onlineOverlay, tonumber(alpha[1]) or 20, tonumber(alpha[2]) or 100)
	-- the layer of the prompt's texts, which are drawn after it
	rectSetLayerno(onlineOverlay, 2)
	rectUpdate(onlineOverlay)
	rectDraw(onlineOverlay)
end

-- For tests: the online menu's choices.
ik_rematch.onlineChoiceCount = onlineChoiceCount
ik_rematch.onlineChoiceAction = onlineChoiceAction

local function onlineCaptureSnapshot()
	if start.f_captureOnlineRematchSnapshot ~= nil then
		return start.f_captureOnlineRematchSnapshot()
	end
	return start.onlineLastFightSnapshot
end

onlineRankedSetEndsOnCurrentMatch = function()
	if nakama == nil or nakama.rankedSet == nil then return false end
	local rs = nakama.rankedSet()
	if type(rs) ~= 'table' or not rs.active then return false end
	local winnerSide = tonumber(getWinnerTeam()) or 0
	if winnerSide < 1 or winnerSide > 2 then return false end
	local player = (tonumber(rs.p1_side) == winnerSide) and 1 or ((tonumber(rs.p2_side) == winnerSide) and 2 or 0)
	if player < 1 then return false end
	local wins = player == 1 and tonumber(rs.p1_wins or 0) or tonumber(rs.p2_wins or 0)
	local bestOf = tonumber(rs.best_of or 3) or 3
	local needed = math.floor(bestOf / 2) + 1
	return wins + 1 >= needed
end

local function onlineApplyDecision()
	if online.decision == nil or online.applied then return end
	local d = online.decision
	local action = d.action or ''
	if action ~= 'rematch' and action ~= 'select' and action ~= 'exit' and action ~= 'forfeit' and action ~= 'new_set' then
		return
	end
	-- The snapshot comes from the server: one this game cannot use (or a
	-- forged one) means Character Select instead (start.f_validRematchSnapshot).
	if action == 'rematch' and start.f_validRematchSnapshot ~= nil and not start.f_validRematchSnapshot(d.snapshot) then
		print('Nakama rematch: invalid snapshot; using Character Select instead')
		action = 'select'
	end
	online.applied = true
	online.prompt = false
	if action == 'rematch' then
		start.onlineRematchSnapshot = d.snapshot
		start.onlineNextAction = 'rematch'
	elseif action == 'select' then
		start.onlineNextAction = 'select'
	elseif action == 'forfeit' then
		start.onlineForfeitUserId = d.source_user_id or ''
		start.onlineNextAction = 'forfeit'
	elseif action == 'new_set' then
		start.onlineNextAction = 'new_set'
	elseif action == 'exit' then
		start.onlineNextAction = 'exit'
	end
end

local function onlineSubmit(side)
	if online.sent[side] then return end
	local action = onlineChoiceAction(side, online.choice[side])
	local snapshot = nil
	if action == 'rematch' then
		snapshot = onlineCaptureSnapshot()
		if snapshot == nil then
			print('Nakama rematch: no VS snapshot available; using Character Select instead')
			action = 'select'
		end
	end
	local setFinal = onlineRankedActive() and onlineRankedSetEndsOnCurrentMatch() or false
	local ok, err = pcall(nakama.rematchChoice, action, snapshot, online.lastRound, setFinal)
	if not ok then
		print('Nakama rematch choice failed: ' .. tostring(err))
		return
	end
	online.sent[side] = true
	if not online.prompt then online.prompt = true end
end

function ik_rematch.nakamaDecision(_, event)
	local payload = event and event.payload or nil
	if type(payload) ~= 'table' then return end
	if payload.kind ~= 'ikemen-rematch-decision' or tonumber(payload.version or 0) ~= 1 then return end
	local round = tonumber(payload.round or online.lastRound) or online.lastRound
	if round < online.lastRound then return end
	online.lastRound = round + 1
	online.decision = {action = payload.action, snapshot = payload.snapshot, source_user_id = payload.source_user_id or ''}
	print('Nakama rematch decision: ' .. tostring(payload.action) .. ' (' .. tostring(payload.reason or '') .. ')')
	online.applied = false
end

if nakama ~= nil and nakama.on ~= nil then
	nakama.on('rematch_decision', ik_rematch.nakamaDecision)
end

-- Each online match starts without the choices and the decision of the
-- match before it (whose decision ended that match): left set, the decision
-- would end the next match on its first frame. The decision rounds go on
-- counting (online.lastRound).
function ik_rematch.onlineMatchStart()
	online.prompt = false
	online.sent = {false, false}
	online.choice = {1, 1}
	online.navHeld = {false, false}
	online.decision = nil
	online.applied = false
	online.promptTime = 0
	online.timeoutSent = false
end
hook.add("start.f_game", "ik_rematch_online", ik_rematch.onlineMatchStart)

-- Frames after the timeout that the game waits for the server's decision
-- before it leaves the session on its own.
local ONLINE_TIMEOUT_GRACE = 300

-- The server's decision (or the game's own Exit after the timeout) ends the
-- match: true when it did.
local function onlineEndOnDecision()
	if online.decision == nil then return false end
	onlineApplyDecision()
	if not online.applied then return false end
	-- endMatch() below makes a rollback session report the match as
	-- quit (game() returns -1), so start.f_game takes the winner of a
	-- match that is over from here (0 for a draw).
	start.onlineMatchWinner = matchOver() and tonumber(getWinnerTeam()) or nil
	for i = 1, 2 do
		player(i)
		mapSet('ik_rematch_on', 0, 'set')
		mapSet('ik_rematch_online', 0, 'set')
	end
	togglePause(false)
	main.pauseMenu = false
	closeMenu()
	endMatch()
	return true
end

-- Out of an online session (or the connection dropped): nothing may keep
-- holding the match for the online prompt.
local function onlineLeaveMode()
	if online.active and online.overrideCaptured then
		ik_rematch.override = online.previousOverride
		online.overrideCaptured = false
	end
	online.active = false
	online.prompt = false
	for i = 1, 2 do
		if player(i) and map('ik_rematch_online') ~= 0 then
			mapSet('ik_rematch_online', 0, 'set')
		end
	end
end

function ik_rematch.runOnline()
	if ik_rematch.sd.rematchonline == nil then return end
	if not isOnlineRematchMode() then
		onlineLeaveMode()
		return false
	end
	local matchId = nakama.currentMatch()
	if online.active and online.matchId ~= matchId then
		-- A new coordination match restarts its decision rounds at 1.
		online.active = false
	end
	if not online.active then
		online.active = true
		online.matchId = matchId
		online.prompt = false
		online.sent = {false, false}
		online.choice = {1, 1}
		online.navHeld = {false, false}
		online.decision = nil
		online.lastRound = 1
		online.applied = false
		online.promptTime = 0
		online.timeoutSent = false
		if not online.overrideCaptured then
			online.overrideCaptured = true
			online.previousOverride = ik_rematch.override
			-- Disable Kamekaze's local Yes/No flow while this Nakama session is active.
			ik_rematch.override = true
		end
	end

	-- Lua state is not part of the rollback snapshot: running this during GGPO
	-- re-simulation would replay inputs/sends against stale menu state.
	if nakama.inRollback ~= nil and nakama.inRollback() then
		return true
	end

	if roundStart() then
		online.prompt = false
		online.sent = {false, false}
		online.choice = {1, 1}
		online.navHeld = {false, false}
		online.decision = nil
		online.applied = false
		online.promptTime = 0
		online.timeoutSent = false
	end

	if onlineEndOnDecision() then return true end

	if matchOver() and not online.prompt and not online.sent[1] and not online.sent[2] then
		online.prompt = true
		online.promptTime = 0
		online.timeoutSent = false
	end
	if not online.prompt then return true end

	-- ik_rematch.zss holds the match while the prompt is up (round states 3
	-- and 4); ik_rematch_online is set only by the online prompt, so the
	-- offline Yes/No flow keeps its own rules. Set again on every frame: a
	-- rollback to before the prompt opened takes the map vars back, and Lua
	-- does not run while the frames are simulated again.
	for i = 1, 2 do player(i); mapSet('ik_rematch_on', 1, 'set'); mapSet('ik_rematch_online', 1, 'set') end

	-- No decision in time: send Exit as a timeout. Sent even after this
	-- player chose, so a game whose opponent never answers is not stuck.
	-- Sent again once a second until a decision comes; with none after
	-- ONLINE_TIMEOUT_GRACE more frames (no connection, a lost reply), the game
	-- leaves the session as if the server had decided Exit.
	local timeout = onlineTimeoutFrames()
	online.promptTime = online.promptTime + 1
	if timeout > 0 and online.promptTime >= timeout then
		local late = online.promptTime - timeout
		if late >= ONLINE_TIMEOUT_GRACE then
			print('Nakama rematch: no decision from the server; leaving the session')
			online.decision = {action = 'exit', source_user_id = ''}
			online.applied = false
			if onlineEndOnDecision() then return true end
		elseif late % 60 == 0 then
			local setFinal = onlineRankedActive() and onlineRankedSetEndsOnCurrentMatch() or false
			local ok, err = pcall(nakama.rematchChoice, 'exit', nil, online.lastRound, setFinal, true)
			if ok then
				if not online.timeoutSent then
					print('Nakama rematch: no choice in time; leaving the session')
				end
				online.timeoutSent = true
			else
				print('Nakama rematch timeout failed: ' .. tostring(err))
			end
		end
	end

	drawOnlineOverlay()
	local titlePos = onlineTitlePos()
	updatefont(ik_rematch.main.TextSpriteData, {
		font = ik_rematch.sd.rematch.rematch.font[1],
		bank = ik_rematch.sd.rematch.rematch.font[2],
		align = ik_rematch.sd.rematch.rematch.font[3],
		text = onlinePromptText(),
		x = titlePos[1],
		y = titlePos[2],
		scaleX = ik_rematch.sd.rematch.rematch.scale[1],
		scaleY = ik_rematch.sd.rematch.rematch.scale[2],
		r = ik_rematch.sd.rematch.rematch.font[4],
		g = ik_rematch.sd.rematch.rematch.font[5],
		b = ik_rematch.sd.rematch.rematch.font[6],
		layer = 2,
	})
	textImgDraw(ik_rematch.main.TextSpriteData)

	-- Both peers see both players' synchronized inputs; each machine submits
	-- only its own player's choice, otherwise one press counts as both players.
	local localSide = (nakama.localSide ~= nil) and nakama.localSide() or 0
	for side = 1, 2 do
		player(side)
		if side ~= localSide then
			-- The opponent's menu is theirs to drive; nothing to read here.
		elseif not online.sent[side] and aiLevel() == 0 then
			if getInput({side}, ik_rematch.sd.rematch.accept.key) then
				sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].done.snd[1], ik_rematch.sd.rematch['p'..side].done.snd[2])
				onlineSubmit(side)
			end
			local nav = commandGetState(side, 'U') or commandGetState(side, 'D')
			if nav and not online.navHeld[side] then
				local dir = commandGetState(side, 'U') and -1 or 1
				local count = onlineChoiceCount()
				online.choice[side] = online.choice[side] + dir
				if online.choice[side] < 1 then online.choice[side] = count end
				if online.choice[side] > count then online.choice[side] = 1 end
				sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].cursor.snd[1], ik_rematch.sd.rematch['p'..side].cursor.snd[2])
			end
			online.navHeld[side] = nav
		end

		local cfg = side == localSide and onlineConfig(side) or nil
		if cfg ~= nil then
			for choice = 1, onlineChoiceCount() do
				local active = online.choice[side] == choice and not online.sent[side]
				local font = active and cfg.active.font or cfg.font
				updatefont(onlineText[side][choice].TextSpriteData, {
					font = font[1],
					bank = font[2],
					align = font[3],
					text = onlineChoiceText(side, choice),
					x = cfg.offset[1],
					y = cfg.offset[2] + (choice - 1) * cfg.spacing[2],
					scaleX = cfg.scale[1],
					scaleY = cfg.scale[2],
					r = font[4],
					g = font[5],
					b = font[6],
					layer = 2,
				})
				textImgDraw(onlineText[side][choice].TextSpriteData)
			end
		end

		-- [RematchOnline] waiting.text (falls back to the side's
		-- pN.waiting.text), drawn at waiting.offset with waiting.font.
		local wcfg = ik_rematch.sd.rematchonline.waiting
		local sideCfg = onlineConfig(side)
		local wtext = type(wcfg) == 'table' and wcfg.text or nil
		if wtext == nil and sideCfg ~= nil and type(sideCfg.waiting) == 'table' then
			wtext = sideCfg.waiting.text
		end
		if online.sent[side] and type(wcfg) == 'table' and wtext ~= nil and type(wcfg.font) == 'table' and type(wcfg.offset) == 'table' then
			local wscale = type(wcfg.scale) == 'table' and wcfg.scale or {1, 1}
			updatefont(onlineWaitingText.TextSpriteData, {
				font = wcfg.font[1],
				bank = wcfg.font[2],
				align = wcfg.font[3],
				text = tostring(wtext),
				x = wcfg.offset[1],
				y = wcfg.offset[2],
				scaleX = wscale[1],
				scaleY = wscale[2],
				r = wcfg.font[4],
				g = wcfg.font[5],
				b = wcfg.font[6],
				layer = 2,
			})
			textImgDraw(onlineWaitingText.TextSpriteData)
		end
	end

	-- The countdown, in whole seconds (60 frames). In a ranked set still
	-- being played, a player who has not chosen is warned with
	-- countdown.forfeit.text instead (they forfeit if the other chose).
	local tcfg = ik_rematch.sd.rematchonline.countdown
	if timeout > 0 and type(tcfg) == 'table' and tcfg.text ~= nil and type(tcfg.font) == 'table' and type(tcfg.offset) == 'table' then
		local left = math.max(0, math.ceil((timeout - online.promptTime) / 60))
		local fmt = tcfg.text
		if localSide >= 1 and localSide <= 2 and not online.sent[localSide]
			and onlineRankedActive() and not onlineRankedSetEndsOnCurrentMatch()
			and type(tcfg.forfeit) == 'table' and tcfg.forfeit.text ~= nil then
			fmt = tcfg.forfeit.text
		end
		local okFmt, ttext = pcall(string.format, tostring(fmt), left)
		if not okFmt then ttext = tostring(fmt) end
		local tscale = type(tcfg.scale) == 'table' and tcfg.scale or {1, 1}
		updatefont(onlineTimeoutText.TextSpriteData, {
			font = tcfg.font[1],
			bank = tcfg.font[2],
			align = tcfg.font[3],
			text = ttext,
			x = tcfg.offset[1],
			y = tcfg.offset[2],
			scaleX = tscale[1],
			scaleY = tscale[2],
			r = tcfg.font[4],
			g = tcfg.font[5],
			b = tcfg.font[6],
			layer = 2,
		})
		textImgDraw(onlineTimeoutText.TextSpriteData)
	end
	return true
end

local enabled =true

function ik_rematch.run()

if ik_rematch.sd.rematch ==nil then
return 
end

if isOnlineRematchMode() then
	ik_rematch.runOnline()
	return
end
onlineLeaveMode()

if rematchmode() then
for i =1,2 do
player(i)
mapSet('ikr_wincount',ik_rematch.wincount[i],'set')
end

end



if not ik_rematch.override and roundStart() then

enabled=rematchmode()
starttime = ik_rematch.sd.rematch.starttime or 1

if start.t_victory~=nil then
start.t_victory.active=false
end
start.victoryInit=false
ik_rematch.cursor={true,true}
ik_rematch.done={false,false}
fade=false
for i =1,2 do
player(i)
mapSet('ik_rematch',0,'set')
mapSet('ik_rematch_on',0,'set')
end
winadd=false
hv =0
end

local canRematch = (((player(1) and aiLevel()==0 and lose()) or (player(2) and aiLevel()==0 and lose()))  or (gameMode('watch') or gameMode('freebattle'))) and enabled

if  matchOver() and not ik_rematch.rematchend() then
for i =1,2 do
player(i)
mapSet('ik_rematch_on',1,'set')
end

	   if not winadd then
		if player(1) and win() then

	   ik_rematch.wincount[1] = ik_rematch.wincount[1]+1
	   else
	    ik_rematch.wincount[2] = ik_rematch.wincount[2]+1
	   end
	   winadd=true
	   end
end

if not ik_rematch.override and ik_rematch.sd.rematch.victoryscreen==0 then




if  ik_rematch.sd.rematch.enabled>=1 and matchOver() and (roundState()==4 )  and (canRematch or map('ik_rematch')>0) then 
if starttime>0 then
starttime=starttime-1

else

if not ik_rematch.rematchend() then
for i =1,2 do
player(i)
mapSet('ik_rematch',1,'set')
end

end
end



if (player(1) and  map('ik_rematch') >0 and starttime==0 ) and (not ik_rematch.rematchend()) then
if not fade and (ik_rematch.sd.rematch.pausegame>=1 ) then
togglePause(true)
fade=true
end

--bgDraw(ik_rematch.sd.rematchbgdef.BGDef, 0)


		updatefont(ik_rematch.main.TextSpriteData,{
							font =   ik_rematch.sd.rematch.rematch.font[1],
							bank =   ik_rematch.sd.rematch.rematch.font[2],
							align =   ik_rematch.sd.rematch.rematch.font[3],
							text =  ik_rematch.sd.rematch.rematch.text,
							x =      rematchtxtpos()[1],
							y =      rematchtxtpos()[2],
							scaleX = ik_rematch.sd.rematch.rematch.scale[1],
							scaleY = ik_rematch.sd.rematch.rematch.scale[2],
							r =      ik_rematch.sd.rematch.rematch.font[4],
							g =      ik_rematch.sd.rematch.rematch.font[5],
							b =      ik_rematch.sd.rematch.rematch.font[6],
							layer= 2
						})

	textImgDraw(ik_rematch.main.TextSpriteData)
	for side =1,2 do
	player(side) 
		if (aiLevel()==0 or gameMode('watch')) then
			if not ik_rematch.done[side] then
					
				if getInput({side}, ik_rematch.sd.rematch.accept.key) then
					sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].done.snd[1], ik_rematch.sd.rematch['p'..side].done.snd[2])
					ik_rematch.done[side]=true
				end
			
				if (commandGetState(side, 'U')  or commandGetState(side, 'D'))  then
				
					sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].cursor.snd[1], ik_rematch.sd.rematch['p'..side].cursor.snd[2])
					if ik_rematch.cursor[side] then
						ik_rematch.cursor[side]=false
					else
						ik_rematch.cursor[side]=true
					end
				end
					
		end

		if ik_rematch.cursor[side] then
			updatefont(txt_yes[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].active.font[1],
				bank =   ik_rematch.sd.rematch['p'..side].active.font[2],
				align =  ik_rematch.sd.rematch['p'..side].active.font[3],
				text =  ik_rematch.sd.rematch['p'..side].yes.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].active.font[4],
				g =      ik_rematch.sd.rematch['p'..side].active.font[5],
				b =      ik_rematch.sd.rematch['p'..side].active.font[6],
				layer= 2
				})
				
				updatefont(txt_no[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].font[1],
				bank =   ik_rematch.sd.rematch['p'..side].font[2],
				align =  ik_rematch.sd.rematch['p'..side].font[3],
				text =  ik_rematch.sd.rematch['p'..side].no.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				sx=rematchtxtpos(side)[2][1],
				sy=rematchtxtpos(side)[2][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].font[4],
				g =      ik_rematch.sd.rematch['p'..side].font[5],
				b =      ik_rematch.sd.rematch['p'..side].font[6],
				layer= 2
				})
			else
				updatefont(txt_yes[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].font[1],
				bank =   ik_rematch.sd.rematch['p'..side].font[2],
				align =  ik_rematch.sd.rematch['p'..side].font[3],
				text =  ik_rematch.sd.rematch['p'..side].yes.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].font[4],
				g =      ik_rematch.sd.rematch['p'..side].font[5],
				b =      ik_rematch.sd.rematch['p'..side].font[6],
				layer= 2
				})
				
				updatefont(txt_no[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].active.font[1],
				bank =   ik_rematch.sd.rematch['p'..side].active.font[2],
				align =  ik_rematch.sd.rematch['p'..side].active.font[3],
				text =  ik_rematch.sd.rematch['p'..side].no.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				sx=rematchtxtpos(side)[2][1],
				sy=rematchtxtpos(side)[2][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].active.font[4],
				g =      ik_rematch.sd.rematch['p'..side].active.font[5],
				b =      ik_rematch.sd.rematch['p'..side].active.font[6],
				layer= 2
				})
			end
			textImgDraw(txt_yes[side].TextSpriteData)
			textImgDraw(txt_no[side].TextSpriteData)
					else
					    ik_rematch.done[side] =true
					end
					
		end
		if ik_rematch.rematchend() then
		togglePause(false)
		main.pauseMenu = false
		closeMenu()
		if ik_rematch.cursor[1] and ik_rematch.cursor[2] then
		
		reload()
		else
		for i =1,2 do
		player(i)
		mapSet('ik_rematch_on',0,'set')
		endMatch()
start.characterchange = true
		end

		end
		end
end

end
end
end

 
 
 local victoryend=false
function ik_rematch.victory() 

if ik_rematch.sd.rematch ==nil then
return 
end

if isOnlineRematchMode() then
	-- The online path is driven from loop/main-thread events. The loop hook keeps the
	-- decision visible regardless of whether the motif uses a victory screen.
	return
end


if start.t_victory ~=nil then
victoryend = start.t_victory.textend
end
 
if ik_rematch.sd.rematch.victoryscreen==0 or ik_rematch.sd.rematch.endabled==0 then
ik_rematch.done={true,true}
end

if not ik_rematch.override and ik_rematch.sd.rematch.victoryscreen>=1 then

local canRematch = (((player(1) and aiLevel()==0 and lose()) or (player(2) and aiLevel()==0 and lose()))  or (gameMode('watch') or gameMode('freebattle'))) and rematchmode()

if hv==0 and start.t_victory.counter - start.t_victory.textcnt >= ik_rematch.sd.victory_screen.time-5 then
hv = start.t_victory.counter- start.t_victory.textcnt

end



if canRematch and ik_rematch.sd.rematch.enabled>=1 and matchOver() then
for i =1,2 do
player(i)
mapSet('ik_rematch_on',1,'set')
end

end

if  ik_rematch.sd.rematch.enabled>=1 and matchOver() and ( roundState()==0 and motifState('victoryscreen'))  and (canRematch or map('ik_rematch')>0) and victoryend  then 



if not ik_rematch.rematchend() then
for i =1,2 do
player(i)
mapSet('ik_rematch',1,'set')
end

--lock victory counter
if hv>0 then
start.t_victory.counter = hv
end
end




if (player(1) and  map('ik_rematch')>0  and starttime==0 or (roundState()==-1 )) and (not ik_rematch.rematchend()) then
if not fade and (roundState()==-1  and starttime==0 ) then
--togglePause(true)
fade=true
end

	updatefont(ik_rematch.main.TextSpriteData,{
							font =   ik_rematch.sd.rematch.rematch.font[1],
							bank =   ik_rematch.sd.rematch.rematch.font[2],
							align =   ik_rematch.sd.rematch.rematch.font[3],
							text =  ik_rematch.sd.rematch.rematch.text,
							x =      rematchtxtpos()[1],
							y =      rematchtxtpos()[2],
							scaleX = ik_rematch.sd.rematch.rematch.scale[1],
							scaleY = ik_rematch.sd.rematch.rematch.scale[2],
							r =      ik_rematch.sd.rematch.rematch.font[4],
							g =      ik_rematch.sd.rematch.rematch.font[5],
							b =      ik_rematch.sd.rematch.rematch.font[6],
							layer= 2
						})

	textImgDraw(ik_rematch.main.TextSpriteData)
	for side =1,2 do
		if (player(side) and aiLevel()==0 or gameMode('watch')) then
				if not ik_rematch.done[side] then
					
				if getInput({side}, ik_rematch.sd.rematch.accept.key)  then
					sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].done.snd[1], ik_rematch.sd.rematch['p'..side].done.snd[2])
					ik_rematch.done[side]=true
				end

				if (commandGetState(side, 'U')  or commandGetState(side, 'D'))  then
				
					sndPlay(motif.Snd, ik_rematch.sd.rematch['p'..side].cursor.snd[1], ik_rematch.sd.rematch['p'..side].cursor.snd[2])
					if ik_rematch.cursor[side] then
						ik_rematch.cursor[side]=false
					else
						ik_rematch.cursor[side]=true
					end
				end
					
		end

		if ik_rematch.cursor[side] then
			updatefont(txt_yes[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].active.font[1],
				bank =   ik_rematch.sd.rematch['p'..side].active.font[2],
				align =  ik_rematch.sd.rematch['p'..side].active.font[3],
				text =  ik_rematch.sd.rematch['p'..side].yes.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].active.font[4],
				g =      ik_rematch.sd.rematch['p'..side].active.font[5],
				b =      ik_rematch.sd.rematch['p'..side].active.font[6],
				layer= 2
				})
				
				updatefont(txt_no[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].font[1],
				bank =   ik_rematch.sd.rematch['p'..side].font[2],
				align =  ik_rematch.sd.rematch['p'..side].font[3],
				text =  ik_rematch.sd.rematch['p'..side].no.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				sx=rematchtxtpos(side)[2][1],
				sy=rematchtxtpos(side)[2][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].font[4],
				g =      ik_rematch.sd.rematch['p'..side].font[5],
				b =      ik_rematch.sd.rematch['p'..side].font[6],
				layer= 2
				})
			else
				updatefont(txt_yes[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].font[1],
				bank =   ik_rematch.sd.rematch['p'..side].font[2],
				align =  ik_rematch.sd.rematch['p'..side].font[3],
				text =  ik_rematch.sd.rematch['p'..side].yes.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].font[4],
				g =      ik_rematch.sd.rematch['p'..side].font[5],
				b =      ik_rematch.sd.rematch['p'..side].font[6],
				layer= 2
				})
				
				updatefont(txt_no[side].TextSpriteData,{
				font =   ik_rematch.sd.rematch['p'..side].active.font[1],
				bank =   ik_rematch.sd.rematch['p'..side].active.font[2],
				align =  ik_rematch.sd.rematch['p'..side].active.font[3],
				text =  ik_rematch.sd.rematch['p'..side].no.text,
				x =      rematchtxtpos(side)[1][1],
				y =      rematchtxtpos(side)[1][2],
				sx=rematchtxtpos(side)[2][1],
				sy=rematchtxtpos(side)[2][2],
				scaleX = ik_rematch.sd.rematch['p'..side].scale[1],
				scaleY = ik_rematch.sd.rematch['p'..side].scale[2],
				r =      ik_rematch.sd.rematch['p'..side].active.font[4],
				g =      ik_rematch.sd.rematch['p'..side].active.font[5],
				b =      ik_rematch.sd.rematch['p'..side].active.font[6],
				layer= 2
				})
			end
			textImgDraw(txt_yes[side].TextSpriteData)
			textImgDraw(txt_no[side].TextSpriteData)
					else
					    ik_rematch.done[side] =true
					end
					
		end
					
		if ik_rematch.rematchend() then
		togglePause(false)
		main.pauseMenu = false
		closeMenu()
		if ik_rematch.cursor[1] and ik_rematch.cursor[2] then
		toggleNoSound(false)
		start.bgmround=0
		reload()
		else
		for i =1,2 do
		player(i)
		mapSet('ik_rematch_on',0,'set')
		end
		end
		end
end

end
end
end
 hook.add("game.victory", "rematch2", ik_rematch.victory)

function ik_rematch.resetwincount()
ik_rematch.wincount={0,0}
end

hook.add("main.t_itemname", "rematch3", ik_rematch.resetwincount)
 hook.add("loop", "rematch", ik_rematch.run)
