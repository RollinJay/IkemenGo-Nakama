package main

// MUGEN version behaviour emulation ("mugencompat"), opt-in.
//
// IKEMEN changed how players push each other and how they meet the screen
// edge. Content written for an older MUGEN (for example corner steals that
// rely on MUGEN 1.0's tie-break at the wall) can behave differently. This file
// lets content ask for a MUGEN version's rules without changing anything for
// content that does not ask.
//
// There are three layers (see docs/mugen-compat.md):
//
//   - Stage, [Bound] mugencompat: how the stage and camera confine players
//     (screen bound rounding, the stage left/right bound with ScreenBound 0).
//     It never switches the character push rules.
//   - Character, [Info] mugencompat in the character .def: the push and corner
//     rules of that version for the character and its helpers.
//   - Move, StateDef mugencompat (for one state) or AssertSpecial
//     flag = mugencompat / nomugencompat (for one frame). A move wins over the
//     character setting.
//
// Everything here is read at load time or derived from state that rollback
// already saves (the current state's bytecode pointer and the AssertSpecial
// flags), so no new rollback state is needed.

import (
	"math"
	"sort"
	"strings"
)

// MugenCompat names an emulated engine version. The zero value means "not set
// here" so that a layer that says nothing falls through to the next one.
type MugenCompat int32

const (
	MugenCompatUnset MugenCompat = iota
	MugenCompatIkemen
	MugenCompatWinMugen
	MugenCompat10
	MugenCompat11
)

// Where an effective setting came from. Used to decide between two players.
const (
	mcLevelDefault int32 = iota
	mcLevelChar
	mcLevelMove
)

// parseMugenCompat reads a mugencompat value. Accepted: ikemen (also none, off,
// 0), winmugen (also 0.5 and 2002), 1.0 (also 1) and 1.1. Case and spaces are
// ignored. An empty value is unset.
func parseMugenCompat(s string) (MugenCompat, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if i := strings.IndexAny(s, ";"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	s = strings.Trim(s, "\"")
	switch s {
	case "":
		return MugenCompatUnset, true
	case "ikemen", "none", "off", "0":
		return MugenCompatIkemen, true
	case "winmugen", "0.5", "2002", "2002.04.14":
		return MugenCompatWinMugen, true
	case "1.0", "1", "1.00", "2011.01.18":
		return MugenCompat10, true
	case "1.1", "1.10":
		return MugenCompat11, true
	}
	return MugenCompatUnset, false
}

// isMugen reports whether m asks for MUGEN rules (any version).
func (m MugenCompat) isMugen() bool {
	return m >= MugenCompatWinMugen
}

// String gives the canonical spelling, as written in .def files.
func (m MugenCompat) String() string {
	switch m {
	case MugenCompatIkemen:
		return "ikemen"
	case MugenCompatWinMugen:
		return "winmugen"
	case MugenCompat10:
		return "1.0"
	case MugenCompat11:
		return "1.1"
	}
	return ""
}

// triggerValue is what the MugenCompat trigger returns: 0 for IKEMEN rules,
// 0.5 for WinMUGEN (as IKEMEN's MugenVersion treats WinMUGEN), 1.0 or 1.1.
func (m MugenCompat) triggerValue() float32 {
	switch m {
	case MugenCompatWinMugen:
		return 0.5
	case MugenCompat10:
		return 1.0
	case MugenCompat11:
		return 1.1
	}
	return 0
}

// gamePxPer320 is how many MUGEN game pixels make one 320-wide screen pixel.
// MUGEN 1.0 and 1.1 keep positions in game resolution pixels (GameWidth, 640
// by default and in HDBZ's mugen.cfg) and round widths and screen bounds
// there. WinMUGEN works in 320 pixels.
func (m MugenCompat) gamePxPer320() float32 {
	switch m {
	case MugenCompat10, MugenCompat11:
		return 2
	}
	return 1
}

// mugenCompatEffective returns the rules this char asks for right now and the
// layer the answer came from. Order: AssertSpecial, StateDef, character.
func (c *Char) mugenCompatEffective() (MugenCompat, int32) {
	if c.asf(ASF_nomugencompat) {
		return MugenCompatIkemen, mcLevelMove
	}
	var stateMode MugenCompat
	if c.ss.sb != nil {
		stateMode = c.ss.sb.mugenCompat
	}
	charMode := c.mugenCompatCharSetting()
	if c.asf(ASF_mugencompat) {
		// The flag carries no version: use the one the state or the character
		// names, or MUGEN 1.0
		switch {
		case stateMode.isMugen():
			return stateMode, mcLevelMove
		case charMode.isMugen():
			return charMode, mcLevelMove
		}
		return MugenCompat10, mcLevelMove
	}
	if stateMode != MugenCompatUnset {
		return stateMode, mcLevelMove
	}
	if charMode != MugenCompatUnset {
		return charMode, mcLevelChar
	}
	return MugenCompatIkemen, mcLevelDefault
}

// mugenCompatCharSetting is the character layer's setting for this char: the
// [Info] mugencompat of the player whose state the char is in. A char in
// another player's custom state (a throw) follows that player, as the StateDef
// layer does. It depends on the current state only, never on the phase of the
// frame: stWgi() switches to the char's own info outside the run of its
// current state, so the push (run after the states) and the MugenCompat
// trigger (run inside them) would disagree.
func (c *Char) mugenCompatCharSetting() MugenCompat {
	pn := c.playerNo
	if c.ss.sb != nil {
		pn = c.ss.sb.playerNo
	}
	if pn < 0 || pn >= len(sys.cgi) {
		return MugenCompatUnset
	}
	return sys.cgi[pn].mugenCompat
}

// mugenCompatMode is the rules this char asks for (IKEMEN when nothing is set).
func (c *Char) mugenCompatMode() MugenCompat {
	m, _ := c.mugenCompatEffective()
	return m
}

// resolveMugenCompatPair decides which rules a push between two players uses
// when they ask for different ones. a is the player earlier in the list (lower
// id). Rules, in order:
//  1. A move-level choice (StateDef or AssertSpecial) beats a character or
//     default one: the move was written for those rules.
//  2. If exactly one side is attacking (movetype A), its choice wins: the push
//     outcome at a corner is part of the attacking move, and an attack tuned
//     for IKEMEN keeps working against MUGEN-mode characters and vice versa.
//  3. A character setting beats no setting.
//  4. Still undecided: MUGEN rules beat IKEMEN rules, and between two MUGEN
//     versions the earlier player's wins.
//
// Every input is per-frame game state, so both peers decide alike.
func resolveMugenCompatPair(ma MugenCompat, la int32, attackA bool,
	mb MugenCompat, lb int32, attackB bool) MugenCompat {
	if ma == mb {
		return ma
	}
	moveA, moveB := la >= mcLevelMove, lb >= mcLevelMove
	if moveA != moveB {
		if moveA {
			return ma
		}
		return mb
	}
	if attackA != attackB {
		if attackA {
			return ma
		}
		return mb
	}
	if la != lb {
		if la > lb {
			return ma
		}
		return mb
	}
	if !ma.isMugen() {
		return mb
	}
	return ma
}

func mugenCompatPair(a, b *Char) MugenCompat {
	ma, la := a.mugenCompatEffective()
	mb, lb := b.mugenCompatEffective()
	return resolveMugenCompatPair(ma, la, a.ss.moveType == MT_A, mb, lb, b.ss.moveType == MT_A)
}

// mcBody is one player as the MUGEN push routine sees it, in world units.
type mcBody struct {
	x, y      float32
	facing    float32
	front     float32 // size front + Width player front, unrounded
	back      float32
	height    float32 // stand height, for the height rule
	standing  bool    // statetype S
	airborne  bool    // statetype A
	attacking bool    // movetype A
}

// mcRound rounds a width to whole MUGEN game pixels, as MUGEN stores it.
// pxPerUnit is game pixels per world unit.
func mcRound(w, pxPerUnit float32) float32 {
	return float32(math.Floor(float64(w*pxPerUnit)+0.5)) / pxPerUnit
}

// mcTieBLeft reports whether, at an exact tie in x, b goes to the left of a.
// a is the earlier player in the list.
func mcTieBLeft(m MugenCompat, a, b *mcBody) bool {
	if m == MugenCompatWinMugen {
		// WinMUGEN has no tie rule: the earlier player stays on the left
		return false
	}
	// MUGEN 1.0 and 1.1
	if a.facing != b.facing {
		// The player facing right goes left
		return b.facing > 0
	}
	qualifies := func(p *mcBody) bool { return p.attacking || p.airborne }
	if a.facing > 0 {
		// Facing right, left is behind: b goes behind if it attacks or is airborne
		return qualifies(b)
	}
	// Facing left, right is behind: a goes behind (right) if it attacks or is
	// airborne, which puts b on the left
	return qualifies(a)
}

// mcPushResult is the outcome of one MUGEN push between two players.
type mcPushResult struct {
	ax, bx float32 // new x of a and b
	ok     bool    // false when the height rule kept them apart
}

// mugenPushResolve is MUGEN's push routine for one pair, in world units.
// unit is world units per 320-wide screen pixel (sys.gameWidth/320). a is the
// earlier player in the list.
func mugenPushResolve(m MugenCompat, a, b mcBody, unit float32) mcPushResult {
	res := mcPushResult{ax: a.x, bx: b.x}

	// Height rule: a standing player is not pushed by someone more than its
	// own height above it. Crouching and airborne players have no such rule,
	// and MUGEN does not look at the size boxes' vertical overlap at all
	if a.standing && a.y-b.y > a.height {
		return res
	}
	if b.standing && b.y-a.y > b.height {
		return res
	}
	res.ok = true

	// Who is on the left. MUGEN needs exact equality for a tie; a tiny
	// tolerance keeps players of different scales clamped to the same wall
	// from missing it through float error
	l, r := &a, &b
	lx, rx := &res.ax, &res.bx
	d := b.x - a.x
	if d < 0 && d > -0.0001 || d > 0 && d < 0.0001 {
		d = 0
	}
	if d < 0 || d == 0 && mcTieBLeft(m, &a, &b) {
		l, r = r, l
		lx, rx = rx, lx
	}

	// Widths on the facing sides, rounded to game pixels
	px := m.gamePxPer320() / unit
	wl, wr := l.back, r.back
	if l.facing > 0 {
		wl = l.front
	}
	if r.facing < 0 {
		wr = r.front
	}
	wl, wr = mcRound(wl, px), mcRound(wr, px)

	// Snap: players closer than 10 screen pixels are set 10 apart around their
	// midpoint. The push below still uses the distance from before the snap
	dist := *rx - *lx
	if dist < 10*unit {
		// float32() keeps the compiler from fusing these into FMA
		// instructions on some CPUs, so every platform rounds alike
		mid := (*lx + *rx) * 0.5
		off := float32(5 * unit)
		*lx = mid - off
		*rx = mid + off
	}

	// Each moves out by half the overlap. There is no compensation for a
	// cornered player: the wall clamp puts it back, and the other player only
	// moved half, which is what lets a second push pass and later frames
	// finish the job
	if wl+wr > dist {
		half := (wl + wr - dist) * 0.5
		*lx -= half
		*rx += half
	}
	return res
}

// mcBody builds the push view of this char.
func (c *Char) mcBody() mcBody {
	box := c.size.standbox
	if c.ss.stateType == ST_A {
		box = c.size.airbox
	}
	scl := c.sizeBoxScaleWorld()[0]
	return mcBody{
		x:         c.pos[0] * c.localscl,
		y:         c.pos[1] * c.localscl,
		facing:    c.facing,
		front:     (box[2] + c.widthPlayer[0]) * scl,
		back:      (-box[0] + c.widthPlayer[1]) * scl,
		height:    -c.size.standbox[1] * scl,
		standing:  c.ss.stateType == ST_S,
		airborne:  c.ss.stateType == ST_A,
		attacking: c.ss.moveType == MT_A,
	}
}

// mugenPush pushes c and getter apart with MUGEN rules. c has the lower id.
func (cl *CharList) mugenPush(c, getter *Char, m MugenCompat) {
	// MUGEN only asks for Clsn2 overlap. With SizePushOnly the size boxes
	// stand in for Clsn2, as they do in IKEMEN
	if c.asf(ASF_sizepushonly) {
		if !mcSizeBoxesOverlap(c, getter) {
			return
		}
	} else if !getter.clsnCheck(c, 2, 2, false) {
		return
	}
	res := mugenPushResolve(m, c.mcBody(), getter.mcBody(), sys.gameWidth/320)
	if !res.ok {
		return
	}
	c.pushed, getter.pushed = true, true
	c.setPosX(res.ax/c.localscl, true)
	getter.setPosX(res.bx/getter.localscl, true)
	c.xScreenBound()
	getter.xScreenBound()
}

// mcSizeBoxesOverlap reports whether the two players' size boxes overlap.
func mcSizeBoxesOverlap(c, getter *Char) bool {
	cboxes := c.getClsnWorld(3)
	gboxes := getter.getClsnWorld(3)
	if len(cboxes) == 0 || len(gboxes) == 0 {
		return false
	}
	ok, _, _ := sys.clsnOverlap(cboxes, [2]float32{c.pos[0] * c.localscl, c.pos[1] * c.localscl}, c.facing,
		gboxes, [2]float32{getter.pos[0] * getter.localscl, getter.pos[1] * getter.localscl}, getter.facing)
	return ok
}

// mcScreenBounds returns the screen bounds (without Width edge) the given
// version clamps to, in world units. WinMUGEN and 1.0 keep them as whole game
// pixels truncated toward zero; 1.1 keeps them as floats.
func mcScreenBounds(m MugenCompat) (float32, float32) {
	if m == MugenCompat11 {
		return sys.xmin, sys.xmax
	}
	px := m.gamePxPer320() / (sys.gameWidth / 320)
	return float32(math.Trunc(float64(sys.xmin*px))) / px,
		float32(math.Trunc(float64(sys.xmax*px))) / px
}

// mugenScreenClamp is xScreenBound's screen part for a stage in a MUGEN mode.
func (c *Char) mugenScreenClamp(m MugenCompat, x float32) float32 {
	lo, hi := c.mugenScreenLimits(m)
	return Clamp(x*c.localscl, lo, hi) / c.localscl
}

// mugenScreenLimits is the range, in world units, a stage in MUGEN mode m keeps
// this char's x in: the version's screen bounds less the Width edge facing
// each wall.
func (c *Char) mugenScreenLimits(m MugenCompat) (float32, float32) {
	left, right := mcScreenBounds(m)
	scl := c.localscl
	// Width edge of the side that faces each wall
	edgeL, edgeR := c.widthEdge[1], c.widthEdge[0]
	if c.facing < 0 {
		edgeL, edgeR = c.widthEdge[0], c.widthEdge[1]
	}
	edgeL, edgeR = edgeL*scl, edgeR*scl
	if m == MugenCompatWinMugen {
		// WinMUGEN adds a pixel in the air and two lying down
		extra := float32(0)
		switch c.ss.stateType {
		case ST_A:
			extra = 1
		case ST_L:
			extra = 2
		}
		add := float32(extra * (sys.gameWidth / 320))
		edgeL += add
		edgeR += add
	} else {
		px := m.gamePxPer320() / (sys.gameWidth / 320)
		edgeL, edgeR = mcRound(edgeL, px), mcRound(edgeR, px)
	}
	return left + edgeL, right - edgeR
}

// ikemenScreenLimits is the same range for an IKEMEN stage, as xScreenBound
// computes it.
func (c *Char) ikemenScreenLimits() (float32, float32) {
	min, max := c.widthEdge[0], -c.widthEdge[1]
	if c.facing > 0 {
		min, max = -max, -min
	}
	scl := c.localscl
	return (min + sys.xmin/scl) * scl, (max + sys.xmax/scl) * scl
}

// cornerScreenBounds returns the screen bounds IKEMEN's cornerpush test
// compares this char (the target) with, and the tolerance of that test, in
// world units.
//
// On an IKEMEN stage they are sys.xmin and sys.xmax with no tolerance, as
// before. A stage in a MUGEN mode stops players a little inside them (bounds
// truncated to game pixels, the Width edge rounded, WinMUGEN's extra pixel in
// the air and two lying down), so a target resting at the wall would never
// reach them and an IKEMEN move would lose its cornerpush there. The bounds
// move by exactly the amount the stage clamp moves the target's limits, so
// the stage changes a move only where that version's stage really differs.
// The tolerance covers float rounding between the clamp and this test.
func (c *Char) cornerScreenBounds() (xmin, xmax, tol float32) {
	m := MugenCompatUnset
	if sys.stage != nil {
		m = sys.stage.mugenCompat
	}
	if !m.isMugen() {
		return sys.xmin, sys.xmax, 0
	}
	ilo, ihi := c.ikemenScreenLimits()
	mlo, mhi := c.mugenScreenLimits(m)
	return sys.xmin + (mlo - ilo), sys.xmax + (mhi - ihi), 0.001
}

// mugenStageClampAlways reports whether a stage in mode m keeps this char inside
// its left/right bound even with ScreenBound off. WinMUGEN and 1.0 always do;
// 1.1 does it only for characters older than 1.1.
func (c *Char) mugenStageClampAlways(m MugenCompat) bool {
	switch m {
	case MugenCompatWinMugen, MugenCompat10:
		return true
	case MugenCompat11:
		v := c.stWgi().mugenver
		return !(v[0] == 1 && v[1] == 1)
	}
	return false
}

// mugenCornered is MUGEN's cornerpush test for target t, made when the hit
// lands: is t within a few pixels of a screen bound (not counting its Width
// edge)? WinMUGEN: within 4 screen pixels; 1.0 and 1.1: less than 5 game pixels
// (2.5 screen pixels at the default GameWidth of 640).
func mugenCornered(m MugenCompat, t *Char) bool {
	left, right := mcScreenBounds(m)
	x := t.pos[0] * t.localscl
	u := sys.gameWidth / 320
	if m == MugenCompatWinMugen {
		xi := float32(math.Trunc(float64(x / u)))
		l, r := left/u, right/u
		return Abs(xi-l) <= 4 || Abs(xi-r) <= 4
	}
	limit := 5 / m.gamePxPer320() * u
	return Abs(x-left) < limit || Abs(x-right) < limit
}

// anyMugenCompat reports whether any player asks for MUGEN rules right now.
// A pair can only use MUGEN rules when one of its players asks for them, so
// the second push pass is skipped entirely otherwise.
func (cl *CharList) anyMugenCompat() bool {
	for _, c := range cl.runOrder {
		if c.mugenCompatMode().isMugen() {
			return true
		}
	}
	return false
}

// mugenCompatRoster lists the mugencompat setting of every character and
// stage named in select.def that has one, for the netplay content fingerprint.
// Empty when none has one.
func (s *System) mugenCompatRoster() string {
	text := ""
	if s.motif.Files.Select != "" {
		text, _ = LoadText(s.motif.Files.Select)
	}
	return mugenCompatRosterFrom(text, s.sel.charlist, s.sel.stagelist)
}

// mugenCompatRosterFrom builds mugenCompatRoster from select.def's text and the
// loaded roster.
//
// The roster lists grow while the game runs: arcade paths, storyboards and
// the training options add characters and stages select.def does not name,
// so what they hold depends on what this player did before connecting. Only
// entries added under a path select.def names are used, keyed by that path
// (not by list position), sorted and without duplicates, so two players with
// the same files get the same text whatever they played before.
func mugenCompatRosterFrom(selectText string, chars []SelectChar, stages []SelectStage) string {
	named := mcSelectDefPaths(selectText)
	collect := func(kind string, n int, get func(int) (string, MugenCompat)) []string {
		seen := make(map[string]bool)
		var out []string
		for i := 0; i < n; i++ {
			path, m := get(i)
			key := mcNormPath(path)
			if m == MugenCompatUnset || key == "" || !named[key] {
				continue
			}
			e := kind + ":" + key + "=" + m.String() + ";"
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
		sort.Strings(out)
		return out
	}
	var b strings.Builder
	for _, e := range collect("c", len(chars), func(i int) (string, MugenCompat) {
		return chars[i].addedAs, chars[i].mugenCompat
	}) {
		b.WriteString(e)
	}
	for _, e := range collect("s", len(stages), func(i int) (string, MugenCompat) {
		return stages[i].addedAs, stages[i].mugenCompat
	}) {
		b.WriteString(e)
	}
	return b.String()
}

// mcNormPath is a roster path as compared with select.def's text.
func mcNormPath(p string) string {
	return strings.ToLower(strings.TrimSpace(strings.ReplaceAll(p, "\\", "/")))
}

// mcSelectDefPaths returns every value select.def's lines hold, comments
// removed and split at commas and equals signs: a character's path is a line's
// first field, a stage's is an [ExtraStages] line's first field or a
// character's stage parameter. Other values (numbers, parameter names) never
// match a roster path, so the set need not know select.def's sections.
func mcSelectDefPaths(text string) map[string]bool {
	set := make(map[string]bool)
	for _, line := range strings.Split(text, "\n") {
		line = StripComment(line)
		for _, field := range strings.Split(line, ",") {
			for _, v := range strings.Split(field, "=") {
				if v = mcNormPath(v); v != "" {
					set[v] = true
				}
			}
		}
	}
	return set
}
