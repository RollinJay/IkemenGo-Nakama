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
//   - Character, [Info] mugencompat in the character .def: the push, corner and
//     helper rules of that version for the character and its helpers.
//   - Move, StateDef mugencompat (for one state) or AssertSpecial
//     flag = mugencompat / nomugencompat (for one frame). A move wins over the
//     character setting.
//
// The character and move layers can ask for parts of a version's rules only
// (mugencompat.parts, see MugenParts): the corner tie-break, the push itself,
// which boxes gate and shape the push, cornerpush, where a falling player lands,
// which helper helper(ID) finds, and which hits set the slide time. Naming only
// the version asks for all of them.
//
// Everything here is read at load time or derived from state that rollback
// already saves (the current state's bytecode pointer and the AssertSpecial
// flags), except a helper's place in the helper list (Char.helperSlot), a plain
// field rollback copies with the rest of the Char.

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

// MugenParts selects parts of a MUGEN version's character rules. Zero means
// "not named", which a layer that names a version reads as all parts.
type MugenParts uint8

const (
	// tiebreak: who goes left when both players are at the same x (who keeps
	// the corner)
	MugenPartTieBreak MugenParts = 1 << iota
	// push: how the push is shared and run (50/50 split with no cornered
	// compensation, a second pass after hit detection, the 10 pixel snap and
	// widths rounded to game pixels)
	MugenPartPush
	// boxes: which boxes gate and shape the push (Clsn2 overlap and the height
	// rule instead of the size boxes' overlap; widths from size and Width
	// player)
	MugenPartBoxes
	// cornerpush: cornerpush only when the target is at the screen edge as the
	// hit lands
	MugenPartCornerPush
	// landing: where a falling player lands. MUGEN 1.0 and 1.1 default
	// air.gethit.groundlevel to 10 (IKEMEN: 25, KFM's value) when the
	// character's constants do not set it, so the common states land a
	// falling player earlier, while it still moves sideways
	MugenPartLanding
	// helperorder: which helper helper(ID) finds when several share the ID.
	// MUGEN takes the one in the lowest place of its helper list, where a new
	// helper takes the first free place; IKEMEN takes the oldest
	MugenPartHelperOrder
	// slidetime: which hits set GetHitVar(slidetime). In MUGEN only a hit that
	// leaves its target on the ground does; any other keeps the old value.
	// IKEMEN sets it on every hit
	MugenPartSlideTime

	MugenPartsAll = MugenPartTieBreak | MugenPartPush | MugenPartBoxes | MugenPartCornerPush | MugenPartLanding | MugenPartHelperOrder | MugenPartSlideTime
)

var mugenPartNames = []struct {
	name string
	p    MugenParts
}{
	{"tiebreak", MugenPartTieBreak},
	{"push", MugenPartPush},
	{"boxes", MugenPartBoxes},
	{"cornerpush", MugenPartCornerPush},
	{"landing", MugenPartLanding},
	{"helperorder", MugenPartHelperOrder},
	{"slidetime", MugenPartSlideTime},
}

// parseMugenParts reads a mugencompat.parts value: part names separated by
// commas, spaces or plus signs (tiebreak, push, boxes, cornerpush, landing,
// helperorder, slidetime, or all).
// Case is ignored. An empty value is "not named" (zero).
func parseMugenParts(s string) (MugenParts, bool) {
	if i := strings.IndexAny(s, ";"); i >= 0 {
		s = s[:i]
	}
	s = strings.ToLower(strings.Trim(strings.TrimSpace(s), "\""))
	var p MugenParts
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '+' || r == '\t' }) {
		if f == "all" {
			p |= MugenPartsAll
			continue
		}
		found := false
		for _, n := range mugenPartNames {
			if f == n.name {
				p |= n.p
				found = true
			}
		}
		if !found {
			return 0, false
		}
	}
	return p, true
}

// orAll reads "not named" as all parts.
func (p MugenParts) orAll() MugenParts {
	if p == 0 {
		return MugenPartsAll
	}
	return p
}

// String lists the parts as written in .def files, "all" for all of them.
func (p MugenParts) String() string {
	if p.orAll() == MugenPartsAll {
		return "all"
	}
	var out []string
	for _, n := range mugenPartNames {
		if p&n.p != 0 {
			out = append(out, n.name)
		}
	}
	return strings.Join(out, ",")
}

// mcRules is the rules a player or a pair of players uses: a version and the
// parts of it. parts is zero for IKEMEN rules.
type mcRules struct {
	mode  MugenCompat
	parts MugenParts
}

// has reports whether these rules use MUGEN's version of any of the parts p.
func (r mcRules) has(p MugenParts) bool {
	return r.mode.isMugen() && r.parts&p != 0
}

// mugenCompatSetting combines a layer's mugencompat and mugencompat.parts
// values. Parts named without a version ask for MUGEN 1.0 (ver is unset; the
// StateDef layer then takes the character's MUGEN version, if any). Parts are
// dropped with mugencompat = ikemen; warn says so. Parts that do not parse (a
// typo meant to narrow the setting) drop the whole setting, version included,
// so a typo never turns on every MUGEN rule; a StateDef rejects them instead.
func mugenCompatSetting(ver, parts string) (m MugenCompat, p MugenParts, warn string) {
	m, ok := parseMugenCompat(ver)
	if !ok {
		return MugenCompatUnset, 0, "invalid mugencompat = " + ver
	}
	p, ok = parseMugenParts(parts)
	if !ok {
		return MugenCompatUnset, 0, "invalid mugencompat.parts = " + strings.TrimSpace(parts) + " (with the whole mugencompat setting)"
	}
	if m == MugenCompatIkemen && p != 0 {
		return m, 0, "mugencompat.parts ignored with mugencompat = ikemen"
	}
	return m, p, ""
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
// layer the answer came from. Order: AssertSpecial, StateDef, character. A
// layer that names parts without a version uses the version of the layer
// below it, or 1.0.
func (c *Char) mugenCompatEffective() (mcRules, int32) {
	if c.asf(ASF_nomugencompat) {
		return mcRules{mode: MugenCompatIkemen}, mcLevelMove
	}
	var state mcRules
	if c.ss.sb != nil {
		state = mcRules{c.ss.sb.mugenCompat, c.ss.sb.mugenParts}
	}
	char := c.mugenCompatCharSetting()
	// What the StateDef asks for, if anything: a version, or parts only
	stateNames := state.mode != MugenCompatUnset || state.parts != 0
	stateVer := func() MugenCompat {
		switch {
		case state.mode.isMugen():
			return state.mode
		case char.mode.isMugen():
			return char.mode
		}
		return MugenCompat10
	}
	if c.asf(ASF_mugencompat) {
		// The flag carries no version: use the one the state or the character
		// names, or MUGEN 1.0. The parts are those the flags name (flag =
		// mugencompat.tiebreak and so on), else those of the state or the
		// character, else all
		parts := c.mcAssertParts
		if parts == 0 {
			switch {
			case stateNames && state.mode != MugenCompatIkemen:
				parts = state.parts
			case char.mode.isMugen():
				parts = char.parts
			}
		}
		return mcRules{stateVer(), parts.orAll()}, mcLevelMove
	}
	if stateNames {
		if state.mode == MugenCompatIkemen {
			return mcRules{mode: MugenCompatIkemen}, mcLevelMove
		}
		return mcRules{stateVer(), state.parts.orAll()}, mcLevelMove
	}
	switch {
	case char.mode == MugenCompatIkemen:
		return mcRules{mode: MugenCompatIkemen}, mcLevelChar
	case char.mode.isMugen():
		return mcRules{char.mode, char.parts.orAll()}, mcLevelChar
	}
	return mcRules{mode: MugenCompatIkemen}, mcLevelDefault
}

// mugenCompatCharSetting is the character layer's setting for this char: the
// [Info] mugencompat of the player whose state the char is in. A char in
// another player's custom state (a throw) follows that player, as the StateDef
// layer does. It depends on the current state only, never on the phase of the
// frame: stWgi() switches to the char's own info outside the run of its
// current state, so the push (run after the states) and the MugenCompat
// trigger (run inside them) would disagree.
func (c *Char) mugenCompatCharSetting() mcRules {
	pn := c.playerNo
	if c.ss.sb != nil {
		pn = c.ss.sb.playerNo
	}
	if pn < 0 || pn >= len(sys.cgi) {
		return mcRules{}
	}
	return mcRules{sys.cgi[pn].mugenCompat, sys.cgi[pn].mugenParts}
}

// mugenCompatMode is the version this char asks for (IKEMEN when nothing is
// set), whatever parts it asks for.
func (c *Char) mugenCompatMode() MugenCompat {
	r, _ := c.mugenCompatEffective()
	return r.mode
}

// mugenCompatPart returns the version this char asks for and whether it asks
// for MUGEN's version of part p.
func (c *Char) mugenCompatPart(p MugenParts) (MugenCompat, bool) {
	r, _ := c.mugenCompatEffective()
	return r.mode, r.has(p)
}

// freeHelperSlot returns the first free place of the helper list, for a new
// helper. MUGEN keeps the helpers of all players in one list, and a helper keeps
// its place until it is destroyed; one destroyed earlier in the same frame has
// already left its place.
func (cl *CharList) freeHelperSlot() int32 {
	for slot := int32(0); ; slot++ {
		used := false
		for _, h := range cl.creationOrder {
			if h.helperIndex > 0 && !h.csf(CSF_destroy) && h.helperSlot == slot {
				used = true
				break
			}
		}
		if !used {
			return slot
		}
	}
}

// nthHelper returns this player's idx-th helper (from 0) with the ID, or of any
// ID, or nil. IKEMEN counts from the oldest helper. With MUGEN rules (part
// helperorder) the count goes by place in the helper list, so a newer helper
// that took a freed place can come before an older one. MUGEN itself has no
// index; WinMUGEN, 1.0 and 1.1 all return the first.
func (c *Char) nthHelper(id int32, anyID bool, idx int) *Char {
	matches := func(h *Char) bool {
		return h.helperIndex != 0 && h.playerNo == c.playerNo && !h.csf(CSF_destroy) &&
			(anyID || h.helperId == id)
	}
	if _, ok := c.mugenCompatPart(MugenPartHelperOrder); ok {
		// Living helpers never share a place, so each step finds the next one
		last := int32(-1)
		for ; ; idx-- {
			var next *Char
			for _, h := range sys.charList.creationOrder {
				if matches(h) && h.helperSlot > last && (next == nil || h.helperSlot < next.helperSlot) {
					next = h
				}
			}
			if next == nil || idx <= 0 {
				return next
			}
			last = next.helperSlot
		}
	}
	for _, h := range sys.charList.creationOrder {
		if !matches(h) {
			continue
		}
		if idx <= 0 {
			return h
		}
		idx--
	}
	return nil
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
//     settings the earlier player's wins.
//
// The winner's whole setting is used: its version and its parts.
//
// Every input is per-frame game state, so both peers decide alike.
func resolveMugenCompatPair(ra mcRules, la int32, attackA bool,
	rb mcRules, lb int32, attackB bool) mcRules {
	if ra == rb {
		return ra
	}
	ma, mb := ra, rb // the rules below pick one side's whole setting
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
	if !ma.mode.isMugen() {
		return mb
	}
	return ma
}

func mugenCompatPair(a, b *Char) mcRules {
	ra, la := a.mugenCompatEffective()
	rb, lb := b.mugenCompatEffective()
	return resolveMugenCompatPair(ra, la, a.ss.moveType == MT_A, rb, lb, b.ss.moveType == MT_A)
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
	hit       bool    // movetype H, for IKEMEN's tie rule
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

// ikemenTieBLeft is IKEMEN's tie rule (pushDetection) for two players with
// the same PlayerPush priority: the player being hit stays put, then the
// non-attacker, then the lower player. a is the earlier player in the list.
func ikemenTieBLeft(a, b *mcBody) bool {
	var dir float32 // > 0: b goes left
	switch {
	case a.hit && !b.hit:
		dir = -a.facing
	case !a.hit && b.hit:
		dir = b.facing
	case a.attacking && !b.attacking:
		dir = b.facing
	case !a.attacking && b.attacking:
		dir = -a.facing
	case a.y < b.y:
		dir = b.facing
	default:
		dir = -a.facing
	}
	return dir > 0
}

// mcBLeft reports whether b is to the left of a, with the tie rule the parts
// ask for: MUGEN's with the tiebreak part, IKEMEN's without.
func mcBLeft(m MugenCompat, parts MugenParts, a, b *mcBody) bool {
	d := b.x - a.x
	// MUGEN needs exact equality for a tie; a tiny tolerance keeps players of
	// different scales clamped to the same wall from missing it through float
	// error (IKEMEN's distX uses the same one)
	if d < 0 && d > -0.0001 || d > 0 && d < 0.0001 {
		d = 0
	}
	if d != 0 {
		return d < 0
	}
	if parts&MugenPartTieBreak != 0 {
		return mcTieBLeft(m, a, b)
	}
	return ikemenTieBLeft(a, b)
}

// mcHeightOK is MUGEN's height rule: a standing player is not pushed by
// someone more than its own height above it. Crouching and airborne players
// have no such rule, and MUGEN does not look at the size boxes' vertical
// overlap at all.
func mcHeightOK(a, b *mcBody) bool {
	if a.standing && a.y-b.y > a.height {
		return false
	}
	if b.standing && b.y-a.y > b.height {
		return false
	}
	return true
}

// mcWidths returns the widths MUGEN pushes l and r apart by: the size plus
// Width player of the side each one turns to the other. With round they are
// rounded to whole game pixels, as MUGEN stores them; px is game pixels per
// world unit.
func mcWidths(l, r *mcBody, round bool, px float32) (wl, wr float32) {
	wl, wr = l.back, r.back
	if l.facing > 0 {
		wl = l.front
	}
	if r.facing < 0 {
		wr = r.front
	}
	if round {
		wl, wr = mcRound(wl, px), mcRound(wr, px)
	}
	return
}

// mcPushResult is the outcome of one MUGEN push between two players.
type mcPushResult struct {
	ax, bx float32 // new x of a and b
	ok     bool    // false when the height rule kept them apart
}

// mugenPushResolve is MUGEN's push routine for one pair with all parts, in
// world units. unit is world units per 320-wide screen pixel
// (sys.gameWidth/320). a is the earlier player in the list.
func mugenPushResolve(m MugenCompat, a, b mcBody, unit float32) mcPushResult {
	return mugenPushResolveParts(m, MugenPartsAll, a, b, unit, 0)
}

// mugenPushResolveParts is MUGEN's push routine (the push part) for one pair,
// with or without the tiebreak and boxes parts. Without the boxes part the
// caller has checked IKEMEN's size box gate, and boxOverlap is the size boxes'
// x overlap, which then stands in for MUGEN's widths.
func mugenPushResolveParts(m MugenCompat, parts MugenParts, a, b mcBody, unit, boxOverlap float32) mcPushResult {
	res := mcPushResult{ax: a.x, bx: b.x}

	boxes := parts&MugenPartBoxes != 0
	if boxes && !mcHeightOK(&a, &b) {
		return res
	}
	res.ok = true

	// Who is on the left
	l, r := &a, &b
	lx, rx := &res.ax, &res.bx
	if mcBLeft(m, parts, &a, &b) {
		l, r = r, l
		lx, rx = rx, lx
	}

	// How far they overlap: widths on the facing sides, rounded to game
	// pixels, or the size boxes' overlap without the boxes part
	dist := *rx - *lx
	overlap := boxOverlap
	if boxes {
		wl, wr := mcWidths(l, r, true, m.gamePxPer320()/unit)
		overlap = wl + wr - dist
	}

	// Snap: players closer than 10 screen pixels are set 10 apart around their
	// midpoint. The push below still uses the distance from before the snap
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
	if overlap > 0 {
		half := overlap * 0.5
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
		hit:       c.ss.moveType == MT_H,
	}
}

// mugenPush pushes c and getter apart with MUGEN's push (the push part) and
// whichever other parts mc names. c has the lower id.
func (cl *CharList) mugenPush(c, getter *Char, mc mcRules) {
	var boxOverlap float32
	if mc.parts&MugenPartBoxes != 0 {
		// MUGEN only asks for Clsn2 overlap
		if !mcClsn2Gate(c, getter) {
			return
		}
	} else {
		ov, ok := ikemenSizeBoxGate(c, getter)
		if !ok {
			return
		}
		boxOverlap = ov
	}
	res := mugenPushResolveParts(mc.mode, mc.parts, c.mcBody(), getter.mcBody(), sys.gameWidth/320, boxOverlap)
	if !res.ok {
		return
	}
	c.pushed, getter.pushed = true, true
	c.setPosX(res.ax/c.localscl, true)
	getter.setPosX(res.bx/getter.localscl, true)
	c.xScreenBound()
	getter.xScreenBound()
}

// mcClsn2Gate is MUGEN's push gate: the two players' Clsn2 boxes overlap.
// With SizePushOnly the size boxes stand in for Clsn2, as they do in IKEMEN.
func mcClsn2Gate(c, getter *Char) bool {
	if c.asf(ASF_sizepushonly) {
		return mcSizeBoxesOverlap(c, getter)
	}
	return getter.clsnCheck(c, 2, 2, false)
}

// ikemenSizeBoxGate is IKEMEN's 2D push gate (pushDetection): the size boxes
// overlap on both axes by more than nothing along x, and the Clsn2 boxes
// overlap (unless SizePushOnly). It returns the size boxes' x overlap.
func ikemenSizeBoxGate(c, getter *Char) (float32, bool) {
	cboxes := c.getClsnWorld(3)
	gboxes := getter.getClsnWorld(3)
	if cboxes == nil || gboxes == nil {
		return 0, false
	}
	ok, overlapX, _ := sys.clsnOverlap(cboxes, [2]float32{c.pos[0] * c.localscl, c.pos[1] * c.localscl}, c.facing,
		gboxes, [2]float32{getter.pos[0] * getter.localscl, getter.pos[1] * getter.localscl}, getter.facing)
	if !ok || overlapX == 0 {
		return 0, false
	}
	if !c.asf(ASF_sizepushonly) && !getter.clsnCheck(c, 2, 2, false) {
		return 0, false
	}
	return overlapX, true
}

// mugenPartsPush is IKEMEN's push (2D, equal PlayerPush priority: shared by
// weight and pushfactor, the free player taking the whole push when the other
// is cornered) with MUGEN's tie rule (the tiebreak part) and/or MUGEN's gate
// and widths (the boxes part). It is used when mc names either of those parts
// but not the push part. c has the lower id.
func (cl *CharList) mugenPartsPush(c, getter *Char, mc mcRules) {
	cb, gb := c.mcBody(), getter.mcBody()
	// Who is on the left, with the tie rule mc asks for
	gLeft := mcBLeft(mc.mode, mc.parts, &cb, &gb)

	var overlapX float32
	if mc.parts&MugenPartBoxes != 0 {
		// MUGEN's gate (Clsn2 and the height rule) and widths (size plus Width
		// player, unrounded: rounding is part of the push part)
		if !mcClsn2Gate(c, getter) || !mcHeightOK(&cb, &gb) {
			return
		}
		l, r := &cb, &gb
		if gLeft {
			l, r = r, l
		}
		wl, wr := mcWidths(l, r, false, 1)
		overlapX = wl + wr - (r.x - l.x)
		if overlapX <= 0 {
			return
		}
	} else {
		ov, ok := ikemenSizeBoxGate(c, getter)
		if !ok {
			return
		}
		overlapX = ov
	}

	c.pushed, getter.pushed = true, true

	// As pushDetection: weight decides who is pushed more, the average
	// pushfactor how fast
	averageFactor := (c.size.pushfactor + getter.size.pushfactor) / 2
	totalWeight := float32(c.size.weight + getter.size.weight)
	cFactor := averageFactor * float32(getter.size.weight) / totalWeight
	gFactor := averageFactor * float32(c.size.weight) / totalWeight

	cOldPos, gOldPos := c.pos[0], getter.pos[0]
	cMove, gMove := overlapX*cFactor, overlapX*gFactor
	if gLeft {
		getter.pos[0] -= gMove / getter.localscl
		c.pos[0] += cMove / c.localscl
	} else {
		getter.pos[0] += gMove / getter.localscl
		c.pos[0] -= cMove / c.localscl
	}
	c.xScreenBound()
	getter.xScreenBound()

	// A cornered player's partner takes the whole push by its own pushfactor
	cActual := Abs(c.pos[0]-cOldPos) * c.localscl
	gActual := Abs(getter.pos[0]-gOldPos) * getter.localscl
	const cornerEpsilon = float32(0.0001)
	corneredC := cActual+cornerEpsilon < cMove
	corneredGetter := gActual+cornerEpsilon < gMove
	extraPush := func(p *Char, oldPos, actual float32) {
		extra := overlapX*p.size.pushfactor - actual
		if extra <= 0 {
			return
		}
		if dir := p.pos[0] - oldPos; dir > 0 {
			p.pos[0] += extra / p.localscl
		} else if dir < 0 {
			p.pos[0] -= extra / p.localscl
		}
		p.xScreenBound()
	}
	if corneredC && !corneredGetter {
		extraPush(getter, gOldPos, gActual)
	} else if corneredGetter && !corneredC {
		extraPush(c, cOldPos, cActual)
	}

	c.setPosX(c.pos[0], true)
	getter.setPosX(getter.pos[0], true)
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

// anyMugenCompat reports whether any player asks for MUGEN's push (the push
// part) right now. A pair can only use it when one of its players asks for
// it, so the second push pass is skipped entirely otherwise.
func (cl *CharList) anyMugenCompat() bool {
	for _, c := range cl.runOrder {
		if _, ok := c.mugenCompatPart(MugenPartPush); ok {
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
	collect := func(kind string, n int, get func(int) (string, MugenCompat, MugenParts)) []string {
		seen := make(map[string]bool)
		var out []string
		for i := 0; i < n; i++ {
			path, m, p := get(i)
			key := mcNormPath(path)
			if m == MugenCompatUnset || key == "" || !named[key] {
				continue
			}
			v := m.String()
			if m.isMugen() && p.orAll() != MugenPartsAll {
				// Only a setting with some parts adds them, so a roster that
				// names versions only gives the same text as before
				v += "/" + p.String()
			}
			e := kind + ":" + key + "=" + v + ";"
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
		sort.Strings(out)
		return out
	}
	var b strings.Builder
	for _, e := range collect("c", len(chars), func(i int) (string, MugenCompat, MugenParts) {
		return chars[i].addedAs, chars[i].mugenCompat, chars[i].mugenParts
	}) {
		b.WriteString(e)
	}
	for _, e := range collect("s", len(stages), func(i int) (string, MugenCompat, MugenParts) {
		return stages[i].addedAs, stages[i].mugenCompat, 0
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

// MUGEN 1.0 and 1.1 give air.gethit.groundlevel a default of 10 (in 320-wide
// screen pixels, scaled to the character's localcoord like every default);
// IKEMEN's default is 25. The common states (5035, 5050) compare the falling
// player's Pos Y with this constant, so with MUGEN's default the player
// reaches state 5100 up to 15 pixels higher, a frame or more earlier, and
// travels that much less sideways before landing.
const (
	mugenAirGethitGroundLevel  = 10.0
	ikemenAirGethitGroundLevel = 25.0
)

// airGethitGroundLevel is Const(movement.air.gethit.groundlevel) in the
// character's own localcoord: the value its constants set, or the default of
// the rules the character asks for right now (part landing, MUGEN 1.0 or 1.1).
// WinMUGEN has no such constant, so it keeps IKEMEN's default.
func (c *Char) airGethitGroundLevel() float32 {
	gi := c.gi()
	v := gi.movement.air.gethit.groundlevel
	if gi.airGethitGroundLevelSet {
		return v
	}
	if m, ok := c.mugenCompatPart(MugenPartLanding); ok && (m == MugenCompat10 || m == MugenCompat11) {
		// v is IKEMEN's default already scaled to the character's localcoord
		return v * (mugenAirGethitGroundLevel / ikemenAirGethitGroundLevel)
	}
	return v
}

// keepsSlideTime reports whether a hit leaves this char's GetHitVar(slidetime)
// as it was (part slidetime). WinMUGEN, 1.0 and 1.1 set it only for a standing
// or crouching target, and on a hit only when the target is not launched (a
// falling hit without an upward velocity gets a tiny one, so it counts as a
// launch) and ground.type is not None. It must run after the hit has set ghv.yvel,
// KO velocity included: a hit that knocks out a player always launches.
func (c *Char) keepsSlideTime(guarded bool) bool {
	if _, ok := c.mugenCompatPart(MugenPartSlideTime); !ok {
		return false
	}
	if c.ss.stateType != ST_S && c.ss.stateType != ST_C {
		return true
	}
	return !guarded && (c.ghv.yvel != 0 || c.ghv.groundtype == HT_None)
}
