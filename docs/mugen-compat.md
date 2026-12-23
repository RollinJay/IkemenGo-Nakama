# MUGEN push, corner and helper rules (mugencompat)

IKEMEN GO changed how two players push each other and how they meet the edge of the screen. Most content never notices. Some moves made for an older MUGEN do: a corner steal made for MUGEN 1.0 can fail in IKEMEN, because IKEMEN keeps a defender who is being hit in the corner when both players end on the same spot at the wall, and MUGEN 1.0 gives the corner to the attacker who has turned around.

`mugencompat` asks the engine for a MUGEN version's rules. It is opt-in: content that does not set it plays exactly as before, and a move tuned for IKEMEN can keep IKEMEN's rules on a character that otherwise uses MUGEN's.

Values: `ikemen`, `winmugen`, `1.0` and `1.1`. WinMUGEN means the 2002.04.14 WinMUGEN; 1.1 means MUGEN 1.1 beta 1.

## The three layers

| Layer | Where | Changes |
|---|---|---|
| Stage | stage `.def`, `[Bound] mugencompat = 1.0` | Only how the stage and the camera keep players in: the screen bound and the stage's left/right bound. Never the character push rules. |
| Character | character `.def`, `[Info] mugencompat = 1.0`, optionally `mugencompat.parts = ...` | The push, corner and helper rules of that version (all of them, or the parts named), for the character and its helpers. |
| Move | `[Statedef] mugencompat = 1.0` or `= ikemen`, optionally `mugencompat.parts = ...` (one state); `AssertSpecial flag = mugencompat`, `flag = mugencompat.<part>` or `flag = nomugencompat` (one frame) | The same rules as the character layer, for one move. A move wins over the character. |

For a character the order is: AssertSpecial, then the StateDef, then `[Info]`, then IKEMEN's rules. `flag = mugencompat` names no version: it uses the version the state or the character names, or 1.0, and the parts the state or the character names, or all. A character in another character's custom state (a throw) follows the state owner's `[Info]` setting, as it follows that state's StateDef. This holds for the whole frame, so the push, the corner checks and the `MugenCompat` trigger always agree (IKEMEN's `mugenversion` checks instead switch to the thrown character's own setting outside the state's run).

### What the character and move layer changes

| Rule | IKEMEN | MUGEN 1.0 and 1.1 | WinMUGEN |
|---|---|---|---|
| Tie at the same x (who keeps the corner) | PlayerPush priority, then the player being hit stays put, then the non-attacker | Facing each other: the one facing right goes left. Facing the same way: an attacking (movetype A) or airborne player goes behind; otherwise the player earlier in the list (P1) is on the left | No tie rule: the earlier player is on the left |
| Sharing the push | By weight and pushfactor; a cornered player's partner takes the whole push at once | Half each; the wall puts a cornered player back, so the other one moves only half | Same as 1.0 |
| Push passes per frame | One, before hit detection | Two: before and after hit detection | Two |
| Players closer than 10 px | Normal push | Set 10 px apart around their midpoint, then pushed | Same |
| When players push | Size boxes overlap (both axes), then Clsn2 overlap | Clsn2 overlap only, and a standing player is not pushed by someone more than its height above it | Same |
| Widths | Floats | Rounded to whole game pixels (GameWidth 640: half a 320 pixel) | Whole 320 pixels |
| Cornerpush | Given on every hit; applied once the target reaches the corner | Given only when the target is within 5 game pixels (2.5 pixels at 320) of the screen edge as the hit lands | Within 4 pixels |
| Where a falling player lands (`air.gethit.groundlevel` when the constants leave it out) | 25 (KFM's value) | 10 | No such constant (IKEMEN's 25 is kept) |
| Which helper `helper(ID)` finds when several share the ID | The oldest | The one in the lowest place of the helper list (see below) | Same |
| Slide time of a hit (`GetHitVar(slidetime)`) | Set by every hit; a reversal sets it to 0 | Set only by a hit that leaves its target on the ground (see below) | Same |

Distances are in 320-wide screen pixels. MUGEN 1.0 and 1.1 keep positions in game resolution pixels; the emulation assumes MUGEN's default (and HDBZ's) GameWidth of 640.

### Parts

The character and move layers can ask for some of these rules only, with `mugencompat.parts`: a list of part names separated by commas (or spaces or `+`). Naming only the version asks for all seven parts; `all` does too.

| Part | Rules it switches to the version's | Rows of the table above |
|---|---|---|
| `tiebreak` | Who goes left when both players are at the same x, which decides who keeps the corner | Tie at the same x |
| `push` | How the push is shared and run: half each with no cornered compensation, the second pass after hit detection, the 10 px snap and the width rounding | Sharing the push, push passes, players closer than 10 px, widths |
| `boxes` | Which boxes gate and shape the push: Clsn2 overlap and the height rule instead of the size boxes' overlap, and widths from size plus Width player (the hitbox/hurtbox/pushbox part) | When players push |
| `cornerpush` | When a hit gives cornerpush | Cornerpush |
| `landing` | The default of `air.gethit.groundlevel`, the height at which the common states (5035, 5050) put a falling player into state 5100. It only applies when the character's constants do not set the value | Where a falling player lands |
| `helperorder` | Which helper `helper(ID)` finds when several of the player's helpers share the ID. It follows the character (or helper) that does the lookup | Which helper `helper(ID)` finds |
| `slidetime` | Which hits set `GetHitVar(slidetime)`. It follows the character (or helper) that is hit; when the hit puts it in the attacker's state (`p2stateno`), the attacker, as for any custom state | Slide time of a hit |

A part that is not named keeps IKEMEN's rule. With `tiebreak` or `boxes` but not `push`, the pair is pushed IKEMEN's way (by weight and pushfactor, the free player taking the whole push when the other is cornered, one pass) with MUGEN's tie rule or MUGEN's gate and widths. With `push` but not `boxes`, MUGEN's split uses the size boxes' overlap, after IKEMEN's size box gate. With `push` but not `tiebreak`, the push uses IKEMEN's tie rule.

`mugencompat.parts` without `mugencompat` asks for MUGEN 1.0 (in a StateDef: the character's MUGEN version, if it names one). It cannot be combined with `mugencompat = ikemen`. A part name that is not one of the seven (a typo such as `tiebrake`) is a load error in a StateDef; in `[Info]` the engine logs a warning and ignores the whole setting, version included, so a typo meant to narrow the rules never turns all of them on. In a frame, `AssertSpecial flag = mugencompat.tiebreak` (also `.push`, `.boxes`, `.cornerpush`, `.landing`, `.helperorder`, `.slidetime`) asks for MUGEN rules with that part; several such flags add up, and they win over the parts the state or the character names. `IsAsserted(mugencompat)` is true with any of them.

When two players ask for different settings, the rules below pick one player's, and the pair uses that player's version with that player's parts.

PlayerPush priority is an IKEMEN feature and keeps its meaning: when the two players' priorities differ, the push uses IKEMEN's rules. MUGEN rules apply in 2D stages only (not with the z-axis on). `SizePushOnly` still works: the size boxes stand in for Clsn2.

### Helper order

A character can have several helpers with the same ID, and `helper(ID)` has to pick one. IKEMEN picks the oldest. MUGEN keeps the helpers of all players in one list, gives a new helper the first free place in it, and picks the helper in the lowest place. So a newer helper that took the place of a destroyed one (of either player) is found before an older helper further down the list. `helper` without an ID, or with ID 0, takes the lowest place of all the player's helpers in the same way.

The index of `helper(ID, index)` is an IKEMEN feature. With this part, it counts in MUGEN's order too, and so does the index of `isHelper(ID, index)`. `helperIndex(n)`, `playerIndex(n)` and the order in which helpers run do not change.

A helper leaves its place when it is destroyed, also for a helper created later in the same frame. The place a helper has does not depend on the setting, so a single move can ask for this part while its helpers are already out.

This matters for characters whose code looks a helper up by an ID it uses more than once, such as a super that reads `helper(9001), StateNo` to pick its ending: with the other helper, the move can take a different ending. If a move was changed to work with IKEMEN's order, give it `[Statedef] mugencompat = ikemen`, or name the parts the character needs without `helperorder`.

### Slide time of a hit

IKEMEN sets `GetHitVar(slidetime)` on every hit, to `ground.slidetime` (`guard.slidetime` when guarded). In MUGEN only a hit that leaves its target on the ground sets it: a standing or crouching target that is not launched, or that guards. A hit on an airborne or lying target, a launch (a hit that knocks out a player always is one), an air guard or a reversal (`ReversalDef`) keeps the value from the last hit that did set it (0 when there was none).

This matters for air hit states that read the slide time. A helper that waits `GetHitVar(slidetime)` ticks in an air state before it falls would, with IKEMEN's value, still be in that state when it touches the ground, and could land in its owner's state 52.

### What the stage layer changes

| Rule | IKEMEN | MUGEN 1.0 | MUGEN 1.1 | WinMUGEN |
|---|---|---|---|---|
| Screen bound | Float, edge as is | Truncated to whole game pixels, Width edge rounded | Float, Width edge rounded | Whole pixels; 1 extra pixel in the air, 2 lying down |
| Stage left/right bound with `ScreenBound value = 0` | Not applied | Always applied | Applied to characters older than 1.1 | Always applied |

The stage layer changes a move only where the stage or camera meets it differently in that version, as these two rules do. Because such a stage stops players a little inside IKEMEN's screen bound (the truncated bound, the rounded Width edge, WinMUGEN's extra pixels), IKEMEN's cornerpush test on that stage uses the bound the stage really stops the target at, so a move using IKEMEN's rules keeps its cornerpush there.

### Two players asking for different rules

Each push is between two players, and the pair uses one set of rules, decided in this order:

1. A move-level choice (StateDef or AssertSpecial) beats a character or default one.
2. If exactly one of them is attacking (movetype A), the attacker's choice wins. Who keeps the corner is part of the attacking move, so an attack tuned for IKEMEN keeps working against MUGEN-mode characters, and the other way round.
3. A character setting beats no setting.
4. Otherwise MUGEN rules beat IKEMEN rules, and between two MUGEN versions the earlier player's (lower player id) wins.

Everything this looks at is game state of the current frame, so both players of an online match decide the same way.

## Triggers

- `MugenCompat`: the version this character asks for right now: 0 for IKEMEN, 0.5 for WinMUGEN, 1.0 or 1.1 (whatever parts it asks for). It sees `AssertSpecial flag = mugencompat` only after that controller ran in the frame. A push between two players can still use the other player's rules (see above).
- `StageVar(bound.mugencompat)`: the stage's setting, same values.
- `IsAsserted(mugencompat)` and `IsAsserted(nomugencompat)`.

## Online play, replays and rollback

The settings are read when the character and the stage load. The per-move setting comes from the current state and the AssertSpecial flags, which rollback already saves. A helper's place in the helper list is saved with the helper.

Character and stage `.def` files are not part of the netplay content check. The check now also covers the `mugencompat` value (and a character's `mugencompat.parts`) of every character and stage `select.def` names (by the path written there), so two players whose files disagree are told their content differs. Characters and stages that only arcade paths, storyboards or the training options add are left out: whether they are loaded depends on what a player did before connecting, and including them would make identical installations disagree. List such a character or stage in `select.def` too (it can be hidden) if online play must check its setting. A roster where nothing sets `mugencompat` gives the same digest as before. Update both players' files together; replays recorded before a change will play differently on the changed content.

## Examples for HDBZ

A whole HDBZ character with MUGEN 1.0 push and corner rules (`chars/GokuZ2/GokuZ2.def`):

```ini
[Info]
mugenversion = 1.0
mugencompat  = 1.0
```

A character with only MUGEN 1.0's corner tie-break, and IKEMEN's push otherwise:

```ini
[Info]
mugencompat       = 1.0
mugencompat.parts = tiebreak
```

Only one move, the corner steal, with MUGEN 1.0 rules:

```ini
[Statedef 1234]
type = S
movetype = A
physics = S
mugencompat = 1.0
```

The same move with only the corner tie-break:

```ini
[Statedef 1234]
type = S
movetype = A
physics = S
mugencompat.parts = tiebreak
```

A move tuned for IKEMEN on a character that is set to 1.0:

```ini
[Statedef 1300]
type = S
movetype = A
mugencompat = ikemen
```

Or for a few frames only:

```ini
[State 1234, MUGEN corner rules]
type = AssertSpecial
trigger1 = AnimElem = 3, >= 0
flag = mugencompat
```

With only the corner tie-break for those frames:

```ini
[State 1234, MUGEN corner tie-break]
type = AssertSpecial
trigger1 = AnimElem = 3, >= 0
flag = mugencompat.tiebreak
```

A stage that keeps players in as MUGEN 1.0 did (`stages/hdbz_chamber.def`; the stage alone does not change who keeps the corner):

```ini
[Bound]
screenleft  = 30
screenright = 30
mugencompat = 1.0
```

## The HDBZ corner steal reports

Two community reports showed a corner steal that works in MUGEN 1.0 and fails in IKEMEN: SSJ Vegeta's air reverse kick (back + medium kick in the air, state 645) and Gohan's back air kicks (back, down-back or up-back + strong kick in the air: states 1460, 1450 and 1470, which turn him round and go on to 1420, 1430 and 1410).

### SSJ Vegeta: not a push or corner rule

In both videos the move is the same: a combo knocks SSJ Goku down in the left corner, Goku gets up, Vegeta super jumps and comes down with 645 facing the wall. 645 shows the 650 sprites flipped and hits behind Vegeta (Clsn1 at x -79 to -50), so a hit needs Goku behind him, between Vegeta and the open side. In MUGEN the kick hits and Vegeta lands in the corner; in IKEMEN the same kick misses and Goku keeps the corner.

The difference is where Goku stands, not who wins a tie. Measured from the stills (both videos show the same camera position at the stage edge): before the combo Goku is at the wall in both. After the knockdown he lies facing the wall in both, but about 22 px further from the wall in MUGEN, and he gets up about 22 to 25 px from the wall in MUGEN and at the wall in IKEMEN. The gap first shows when Goku lands from the spike earlier in the combo (MUGEN frames 308 to 318 against IKEMEN 387 to 397).

Reproduced with HDBZ's own files, Vegeta above SSJ Goku facing the wall and drifting into it, then 645 (Vegeta lands in the corner when he takes it):

| Setting | Goku at the wall | Goku 22 or 25 px from the wall |
|---|---|---|
| none (IKEMEN) | kick misses, Goku keeps the corner | kick hits, Vegeta takes the corner |
| stage `[Bound] mugencompat = 1.0` | same as IKEMEN | same as IKEMEN |
| `[Info] mugencompat = 1.0` | same as IKEMEN | same as IKEMEN |
| `[Statedef 645] mugencompat = 1.0` | same as IKEMEN | same as IKEMEN |
| 645, each part alone | same as IKEMEN | same as IKEMEN |

With Goku at the wall the two never tie: HDBZ's "Prevent Crossup" `Width` block (edge 4 in front when the two face different ways) stops Vegeta 4 px from the wall, in front of Goku, so the tie-break never applies. So no `mugencompat` setting fixes this report, and the HDBZ files need no change for it. A scripted stand-in for that knockdown (a 645 from Vegeta, his back to the wall, driving the airborne Goku down at the wall; which move the videos use there is not certain) followed by the getup, with 1.0 on both characters and on the stage, still leaves Goku at the wall, so these rules do not reproduce the 22 px either. Why MUGEN puts Goku further out during that knockdown is not known yet.

#### Checked against MUGEN 1.0 itself

The same scripted combos were then run in MUGEN 1.0 (2011.01.18) under Wine and in IKEMEN, with the same CNS in both: a frame clock in each character's `[Statedef -2]` forces the start positions at the left wall and drives SSJ Vegeta through his moves with ChangeState, and both engines log each frame's positions and states (MUGEN by reading its memory, IKEMEN with a Lua hook). The characters are HDBZ's own; only Goku's three IKEMEN-only `MapSet` controllers (his dive move) were taken out so that MUGEN loads him.

- Launcher (420) into 645, Goku at the wall: the engines agree until the two meet in the air. With `mugencompat = 1.0` on both characters and on the stage, IKEMEN now matches MUGEN on every frame of the combo, through the knockdown and the getup.
- Royal Buster High Ender (1421), super jump (10230) and 645: with 1.0 everywhere, Goku matches on every frame; Vegeta is 1 to 2 px off after his super jump starts, which does not change the outcome.
- A knockdown stand-in (Vegeta's 645 hitting a juggled Goku): without the setting, Goku lands one frame later in IKEMEN and ends 6 px further along. This is the `landing` part. HDBZ's constants leave `air.gethit.groundlevel` out; MUGEN 1.0 and 1.1 then use 10 and IKEMEN uses 25, so IKEMEN's common states land a falling player later, while it is still moving sideways. With `[Info] mugencompat = 1.0`, or only `mugencompat.parts = landing`, IKEMEN matches MUGEN on every frame of the stand-in.

None of these scripts reproduces the videos' 22 to 25 px gap. In every version, Goku ends at the wall in both engines. The videos' combo has not been rebuilt exactly. Its spike is 645 (the sprites match) and hits Goku behind Vegeta, yet Goku comes down at the wall. In both engines a 645 hit sends the target away from the wall. So the gap remains unexplained, and the `landing` part is a real MUGEN 1.0 difference that has not been shown to be this report's cause.

### Gohan: the tie it sets up

1450, 1460 and 1470 turn Gohan round on their first frame, so he comes down with his back to the wall, facing the same way as a cornered defender. The "Prevent Crossup" block then adds no front edge, Gohan reaches exactly the defender's x at the wall, and HDBZ's "Variable Height" `PlayerPush` block keeps the push off while he is above the defender. That is a tie at the wall: MUGEN 1.0 puts the attacker (airborne, attacking, same facing) behind, in the corner; IKEMEN keeps the defender in the corner and pushes the attacker out.

Reproduced the same way, Gohan above SSJ Goku at the left wall, positions after landing:

| Setting | Gohan, 1450/1460/1470 |
|---|---|
| none (IKEMEN) | Goku keeps the corner (Gohan 55, Goku 0) |
| stage `[Bound] mugencompat = 1.0` only | Goku, unchanged |
| `[Info] mugencompat = 1.0` | Gohan takes the corner (0, Goku 50) |
| `[Statedef] mugencompat = 1.0` on 1410/1420/1430 | Gohan |
| same states, `mugencompat.parts = tiebreak` | Gohan |
| same states, `push`, `boxes` or `cornerpush` alone | Goku, unchanged |

This is scripted, and no MUGEN or IKEMEN footage of the Gohan move has been compared yet. The SSJ Vegeta report shows that a matching outcome in a scripted setup is not proof, so the tie-break on these states is a candidate until it is checked against a clip. The StateDef keys are safe in older HDBZ builds, which ignore unknown StateDef keys. An `AssertSpecial flag = mugencompat.tiebreak` limited to the turned versions (`prevstateno = [1450,1470]`) would be narrower, but older builds reject an unknown AssertSpecial flag.

### Gotenks: the air fireball loop (push and boxes)

The report: in Gotenks's loop of jump Medium Kick (state 640) into the air Miracle Blast (1031, then the follow-up 1032), IKEMEN's Gotenks "gains more height" after the fireball hits, crosses over the opponent and switches sides again and again, where MUGEN 1.0 keeps him on one side and carries the opponent to the corner.

The lift itself is not tied to the fireball hitting. The fireball is a helper (1033) with its own HitDef; on a hit it only adds to Gotenks's damage dampener and to the fireball counter that makes the third hit knock down (`ParentVarAdd fvar(13)`, `fvar(19)`). Gotenks's own height comes from 1031/1032: `VelAdd y = cond(Vel Y >= 0, -5, 0)` on their first two ticks when entered from a jump normal, and `VelAdd y = cond(Vel Y >= 0, -2, 0)` around the frame the fireball appears. No `ProjHit`, `ProjContact` or `MoveHit` trigger feeds his velocity. In every scripted run (Gotenks against held or free SSJ Goku and Satan, mid-screen and at the wall, jMK into 1031 and 1032, landing and jumping again) Gotenks's vertical velocity is the same in both engines on every frame until the two engines' x positions part.

What parts first is the push between Gotenks and an airborne opponent. Gotenks's `height` is 50, while his air sprites' Clsn2 reach about 88 px up. IKEMEN only pushes while the size boxes overlap on both axes, so when Gotenks jumps from under an airborne opponent, or falls past one, the boxes stop overlapping long before the sprites do and Gotenks passes straight through to the other side. MUGEN pushes on Clsn2 overlap (the height rule only covers a standing player), snaps the two 10 px apart and shares the push, so Gotenks stays on his side. Example from the logs, Satan held at 80 px, Gotenks jumping 10 px to his left: on Gotenks's second tick in the air MUGEN puts him at -265 and Satan at -234.5; IKEMEN does not push, Gotenks is 24 px on Satan's far side two ticks later, and the rest of the combo goes the other way.

| Setting (IKEMEN) | Against MUGEN 1.0, same script |
|---|---|
| none | parts on Gotenks's first air tick near the opponent; side switch |
| `[Info] mugencompat = 1.0` on Gotenks | same on every frame (600 to 900 frames, several scripts) |
| Gotenks `mugencompat.parts = push, boxes` | same on every frame |
| Gotenks `boxes` alone | parts later |
| Gotenks `push` alone | parts at the same frame as no setting |

So this report needs no new rule, only the existing `push` and `boxes` parts on Gotenks (`chars/GotenksZ2/GotenksZ2.def`):

```ini
[Info]
mugenversion = 1.0
mugencompat = 1.0
mugencompat.parts = push, boxes
```

The scripted loops are shorter than the players' ones (the scripted Gotenks drops the juggle after one or two cycles), and the stand-in opponents were SSJ Goku and Satan, not Vegeta. Older HDBZ builds ignore the two `[Info]` keys.

## Not emulated

- MUGEN refreshes each player's screen bounds right after that player's own update; IKEMEN computes them once a frame from the camera. This only matters while the camera is moving, away from the stage edges.
- Camera movement itself (follow speed and limits) is IKEMEN's in every mode.
- MUGEN's frame order around the push (when players are clamped and the camera updates between passes) is approximated: the push passes, the clamps after each push and the hit detection between the passes are in the same order.
- The WinMUGEN z-axis push gate.

## Where the rules come from

The slide time rule is the same in all three versions, and was checked in play in MUGEN 1.0 only. The helper lookup is the same in all three versions. The helper order was also checked in play in MUGEN 1.0 only: a test character that destroys and creates helpers with a shared ID, with the opponent's helpers taking and leaving places, finds the same helper in both engines at every change.

The rules were read from the executables of WinMUGEN 2002.04.14, MUGEN 1.0 (2011.01.18) and MUGEN 1.1 beta 1 with Ghidra. All three share one push routine (a height rule, ordering by x with a tie rule, a 10 pixel snap and a 50/50 split) and run it twice per frame, before and after hit detection. WinMUGEN has no tie rule and works in whole 320 pixels; 1.0 added the tie rule and game-resolution rounding; 1.1 kept the push as in 1.0, switched to double precision positions and float screen bounds, and stopped holding 1.1 characters inside the stage bound when ScreenBound is off.
