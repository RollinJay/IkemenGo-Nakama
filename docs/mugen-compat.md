# MUGEN push and corner rules (mugencompat)

IKEMEN GO changed how two players push each other and how they meet the edge of the screen. Most content never notices. Some moves made for an older MUGEN do: a corner steal made for MUGEN 1.0 can fail in IKEMEN, because IKEMEN keeps a defender who is being hit in the corner when both players end on the same spot at the wall, and MUGEN 1.0 gives the corner to the attacker who has turned around.

`mugencompat` asks the engine for a MUGEN version's rules. It is opt-in: content that does not set it plays exactly as before, and a move tuned for IKEMEN can keep IKEMEN's rules on a character that otherwise uses MUGEN's.

Values: `ikemen`, `winmugen`, `1.0` and `1.1`. WinMUGEN means the 2002.04.14 WinMUGEN; 1.1 means MUGEN 1.1 beta 1.

## The three layers

| Layer | Where | Changes |
|---|---|---|
| Stage | stage `.def`, `[Bound] mugencompat = 1.0` | Only how the stage and the camera keep players in: the screen bound and the stage's left/right bound. Never the character push rules. |
| Character | character `.def`, `[Info] mugencompat = 1.0` | The push and corner rules of that version, for the character and its helpers. |
| Move | `[Statedef] mugencompat = 1.0` or `= ikemen` (one state); `AssertSpecial flag = mugencompat` or `flag = nomugencompat` (one frame) | The same rules as the character layer, for one move. A move wins over the character. |

For a character the order is: AssertSpecial, then the StateDef, then `[Info]`, then IKEMEN's rules. `flag = mugencompat` names no version: it uses the version the state or the character names, or 1.0. A character in another character's custom state (a throw) follows the state owner's `[Info]` setting, as it follows that state's StateDef. This holds for the whole frame, so the push, the corner checks and the `MugenCompat` trigger always agree (IKEMEN's `mugenversion` checks instead switch to the thrown character's own setting outside the state's run).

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

- `MugenCompat`: the rules this character asks for right now: 0 for IKEMEN, 0.5 for WinMUGEN, 1.0 or 1.1. It sees `AssertSpecial flag = mugencompat` only after that controller ran in the frame. A push between two players can still use the other player's rules (see above).
- `StageVar(bound.mugencompat)`: the stage's setting, same values.
- `IsAsserted(mugencompat)` and `IsAsserted(nomugencompat)`.

## Online play, replays and rollback

The settings are read when the character and the stage load. The per-move setting comes from the current state and the AssertSpecial flags, which rollback already saves, so nothing new is saved.

Character and stage `.def` files are not part of the netplay content check. The check now also covers the `mugencompat` value of every character and stage `select.def` names (by the path written there), so two players whose files disagree are told their content differs. Characters and stages that only arcade paths, storyboards or the training options add are left out: whether they are loaded depends on what a player did before connecting, and including them would make identical installations disagree. List such a character or stage in `select.def` too (it can be hidden) if online play must check its setting. A roster where nothing sets `mugencompat` gives the same digest as before. Update both players' files together; replays recorded before a change will play differently on the changed content.

## Examples for HDBZ

A whole HDBZ character with MUGEN 1.0 push and corner rules (`chars/GokuZ2/GokuZ2.def`):

```ini
[Info]
mugenversion = 1.0
mugencompat  = 1.0
```

Only one move, the corner steal, with MUGEN 1.0 rules:

```ini
[Statedef 1234]
type = S
movetype = A
physics = S
mugencompat = 1.0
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

A stage that keeps players in as MUGEN 1.0 did (`stages/hdbz_chamber.def`; the stage alone does not change who keeps the corner):

```ini
[Bound]
screenleft  = 30
screenright = 30
mugencompat = 1.0
```

## Not emulated

- MUGEN refreshes each player's screen bounds right after that player's own update; IKEMEN computes them once a frame from the camera. This only matters while the camera is moving, away from the stage edges.
- Camera movement itself (follow speed and limits) is IKEMEN's in every mode.
- MUGEN's frame order around the push (when players are clamped and the camera updates between passes) is approximated: the push passes, the clamps after each push and the hit detection between the passes are in the same order.
- The WinMUGEN z-axis push gate.

## Where the rules come from

The rules were read from the executables of WinMUGEN 2002.04.14, MUGEN 1.0 (2011.01.18) and MUGEN 1.1 beta 1 with Ghidra. All three share one push routine (a height rule, ordering by x with a tie rule, a 10 pixel snap and a 50/50 split) and run it twice per frame, before and after hit detection. WinMUGEN has no tie rule and works in whole 320 pixels; 1.0 added the tie rule and game-resolution rounding; 1.1 kept the push as in 1.0, switched to double precision positions and float screen bounds, and stopped holding 1.1 characters inside the stage bound when ScreenBound is off.
