# MUGEN push and corner rules (mugencompat)

IKEMEN GO changed how two players push each other and how they meet the edge of the screen. Most content never notices. Some moves made for an older MUGEN do: a corner steal made for MUGEN 1.0 can fail in IKEMEN, because IKEMEN keeps a defender who is being hit in the corner when both players end on the same spot at the wall, and MUGEN 1.0 gives the corner to the attacker who has turned around.

`mugencompat` asks the engine for a MUGEN version's rules. It is opt-in: content that does not set it plays exactly as before, and a move tuned for IKEMEN can keep IKEMEN's rules on a character that otherwise uses MUGEN's.

Values: `ikemen`, `winmugen`, `1.0` and `1.1`. WinMUGEN means the 2002.04.14 WinMUGEN; 1.1 means MUGEN 1.1 beta 1.

## The three layers

| Layer | Where | Changes |
|---|---|---|
| Stage | stage `.def`, `[Bound] mugencompat = 1.0` | Only how the stage and the camera keep players in: the screen bound and the stage's left/right bound. Never the character push rules. |
| Character | character `.def`, `[Info] mugencompat = 1.0`, optionally `mugencompat.parts = ...` | The push and corner rules of that version (all of them, or the parts named), for the character and its helpers. |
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

Distances are in 320-wide screen pixels. MUGEN 1.0 and 1.1 keep positions in game resolution pixels; the emulation assumes MUGEN's default (and HDBZ's) GameWidth of 640.

### Parts

The character and move layers can ask for some of these rules only, with `mugencompat.parts`: a list of part names separated by commas (or spaces or `+`). Naming only the version asks for all four parts; `all` does too.

| Part | Rules it switches to the version's | Rows of the table above |
|---|---|---|
| `tiebreak` | Who goes left when both players are at the same x, which decides who keeps the corner | Tie at the same x |
| `push` | How the push is shared and run: half each with no cornered compensation, the second pass after hit detection, the 10 px snap and the width rounding | Sharing the push, push passes, players closer than 10 px, widths |
| `boxes` | Which boxes gate and shape the push: Clsn2 overlap and the height rule instead of the size boxes' overlap, and widths from size plus Width player (the hitbox/hurtbox/pushbox part) | When players push |
| `cornerpush` | When a hit gives cornerpush | Cornerpush |

A part that is not named keeps IKEMEN's rule. With `tiebreak` or `boxes` but not `push`, the pair is pushed IKEMEN's way (by weight and pushfactor, the free player taking the whole push when the other is cornered, one pass) with MUGEN's tie rule or MUGEN's gate and widths. With `push` but not `boxes`, MUGEN's split uses the size boxes' overlap, after IKEMEN's size box gate. With `push` but not `tiebreak`, the push uses IKEMEN's tie rule.

`mugencompat.parts` without `mugencompat` asks for MUGEN 1.0 (in a StateDef: the character's MUGEN version, if it names one). It cannot be combined with `mugencompat = ikemen`. In a frame, `AssertSpecial flag = mugencompat.tiebreak` (also `.push`, `.boxes`, `.cornerpush`) asks for MUGEN rules with that part; several such flags add up, and they win over the parts the state or the character names. `IsAsserted(mugencompat)` is true with any of them.

When two players ask for different settings, the rules below pick one player's, and the pair uses that player's version with that player's parts.

PlayerPush priority is an IKEMEN feature and keeps its meaning: when the two players' priorities differ, the push uses IKEMEN's rules. MUGEN rules apply in 2D stages only (not with the z-axis on). `SizePushOnly` still works: the size boxes stand in for Clsn2.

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

The settings are read when the character and the stage load. The per-move setting comes from the current state and the AssertSpecial flags, which rollback already saves, so nothing new is saved.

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

The same move with only the corner tie-break (enough for SSJ Vegeta's air reverse kick, state 645, see below):

```ini
[Statedef 645]
type = A
movetype = A
physics = A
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

Both moves come down on a cornered opponent with the attacker's back to the wall. HDBZ's `Width` "Prevent Crossup" block only adds a front edge when the two face each other, so the attacker, facing the same way as the defender, reaches exactly the defender's x at the wall. HDBZ's "Variable Height" `PlayerPush` block keeps the push off while the attacker is above the defender, so they share that x until the attacker comes down below the defender's height. That is a tie at the wall: MUGEN 1.0 puts the attacker (airborne, attacking, same facing) behind, in the corner; IKEMEN keeps the defender in the corner and pushes the attacker out.

Reproduced with HDBZ's own files, P2 SSJ Goku standing at the left wall facing right, the attacker above him facing right and drifting left into the wall (positions in pixels from the wall after landing; "Goku" means Goku keeps the corner):

| Setting | SSJ Vegeta, 645 | Gohan, 1450/1460/1470 |
|---|---|---|
| none (IKEMEN) | Goku (Vegeta 69, Goku 19) | Goku (Gohan 55, Goku 0) |
| stage `[Bound] mugencompat = 1.0` only | Goku, unchanged | Goku, unchanged |
| `[Info] mugencompat = 1.0` | attacker (0, Goku 50) | attacker (0, Goku 50) |
| `[Statedef] mugencompat = 1.0` on the move | attacker | attacker |
| move, `mugencompat.parts = tiebreak` | attacker | attacker |
| move, `push`, `boxes` or `cornerpush` alone | Goku, unchanged | Goku, unchanged |
| `AssertSpecial flag = mugencompat.tiebreak` in the move | attacker | not run |

The stage setting does not fix it, because the stage layer never changes who keeps the corner. The tie-break alone, on the move, does. Defender standing, or in a movetype H state, gives the same results. A plain jump onto a cornered opponent (Vegeta's state 50, no attack) is the same tie and stays as IKEMEN has it unless the character layer asks for the tie-break; MUGEN 1.0 gives the corner to any airborne player there.

## Not emulated

- MUGEN refreshes each player's screen bounds right after that player's own update; IKEMEN computes them once a frame from the camera. This only matters while the camera is moving, away from the stage edges.
- Camera movement itself (follow speed and limits) is IKEMEN's in every mode.
- MUGEN's frame order around the push (when players are clamped and the camera updates between passes) is approximated: the push passes, the clamps after each push and the hit detection between the passes are in the same order.
- The WinMUGEN z-axis push gate.

## Where the rules come from

The rules were read from the executables of WinMUGEN 2002.04.14, MUGEN 1.0 (2011.01.18) and MUGEN 1.1 beta 1 with Ghidra. All three share one push routine (a height rule, ordering by x with a tie rule, a 10 pixel snap and a 50/50 split) and run it twice per frame, before and after hit detection. WinMUGEN has no tie rule and works in whole 320 pixels; 1.0 added the tie rule and game-resolution rounding; 1.1 kept the push as in 1.0, switched to double precision positions and float screen bounds, and stopped holding 1.1 characters inside the stage bound when ScreenBound is off.
