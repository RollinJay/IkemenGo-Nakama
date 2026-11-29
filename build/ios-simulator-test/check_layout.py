#!/usr/bin/env python3
"""Checks the iOS app's classic and grid on-screen layouts against the
Android app's (third_party/ikemen-droid's virtual_controller.xml and
ControllerOverlay arrangeGrid / closeGaps).

    check_layout.py <device-log> [buttons] [start-slot]

The simulator build logs where each element is drawn (TouchOverlayView
logPlaces, "[TouchLayout] layout=... screen=WxH safe=t,l,b,r dpad=x,y,w ...").
For each classic and grid line this works out where the Android app puts
everything on a screen of that size, in dp for points, measured from the
screen's edges, and moved in to the safe area's edge where that is further
in (as the iOS app does), and reports any element more than half a point
off. buttons and start-slot are the test screenpack's [Touch Controls]
buttons and start.slot (default: a,b,c,x,y,z,s,m and d, as run.sh writes).

Lines before the first line of another layout are the app's startup
default, drawn before the game sent the screenpack's buttons and layout,
and are skipped.

Exit status: 0 when every classic and grid line matched (or there were
none: then it says so), 1 otherwise.
"""
import re
import sys

BUTTON = 55.0
DPAD = 150.0
DPAD_LEFT = 50.0
BOTTOM = 55.0
GRID_W, GRID_H = 320.0, 220.0
GRID_RIGHT = 10.0
STICK = 125.0
STICK_GAP = 34.0
# The right stick, below the grid with a top margin of -120 in the layout
# file: RelativeLayout adds the grid's bottom margin (55), so its top is 120
# above the screen's bottom, and it is fitted into those 120.
RIGHT_STICK = 120.0
# Where Android draws its base (two thirds of the view, 80 across, centred):
# its right edge 34 + (125 - 80) / 2 from the screen's right, its bottom
# (120 - 80) / 2 from the screen's bottom. The iOS app keeps the base (not
# the whole view) out of the safe area.
RIGHT_BASE_RIGHT = STICK_GAP + (STICK - RIGHT_STICK * 2 / 3) / 2
RIGHT_BASE_BOTTOM = (RIGHT_STICK - RIGHT_STICK * 2 / 3) / 2
MENU_BOTTOM = 20.0 + 5.0
MENU_MARGIN = 5.0
# Each attack button's centre in the classic layout, from the grid's top
# right corner (x to the left, y down), as virtual_controller.xml places it.
CLASSIC = {
    'a': (198.5, 142.5), 'b': (141.5, 114.5), 'c': (84.5, 94.5), 'x': (198.5, 72.5),
    'y': (141.5, 52.5), 'z': (84.5, 27.5), 'd': (27.5, 94.5), 'w': (27.5, 27.5),
}
ROWS = [['w', 'z', 'y', 'x'], ['d', 'c', 'b', 'a']]
GRID_GAP, GRID_TOP, GRID_START_GAP = 6.0, 20.0, 20.0


def edge(distance, inset):
    """How far in from an edge: Android's distance, or the safe area's edge."""
    return max(distance, inset)


def places(w, h, safe, shown, slot, grid):
    """Every shown element's (centre x, centre y, width) in points."""
    top_in, left_in, bottom_in, right_in = safe
    right = w - edge(GRID_RIGHT, right_in)
    bottom = h - edge(BOTTOM, bottom_in)
    top = bottom - GRID_H
    dleft = edge(DPAD_LEFT, left_in)
    out = {'dpad': (dleft + DPAD / 2, bottom - DPAD / 2, DPAD)}
    start_in_grid = slot is not None and 's' in shown and slot not in shown
    if grid:
        r = 0.0
        ty = top + GRID_TOP + BUTTON / 2
        by = ty + BUTTON + GRID_GAP
        if start_in_grid:
            out['start'] = (right - r - BUTTON / 2, ty + (BUTTON + GRID_GAP) // 2, BUTTON)
            r += BUTTON + GRID_START_GAP
        for col in (('w', 'd'), ('z', 'c'), ('y', 'b'), ('x', 'a')):
            if col[0] == 'w' and 'w' not in shown and 'd' not in shown:
                continue
            x = right - r - BUTTON / 2
            for name, y in ((col[0], ty), (col[1], by)):
                if name in shown:
                    out[name] = (x, y, BUTTON)
            r += BUTTON + GRID_GAP
    else:
        for row in ROWS:
            place = 0
            for name in row:
                who = 'start' if (start_in_grid and name == slot) else name
                if who != 'start' and name not in shown:
                    continue
                spot = CLASSIC[row[place]]
                place += 1
                out[who] = (right - spot[0], top + spot[1], BUTTON)
    mid = (left_in + (w - right_in)) / 2
    start_here = 's' in shown and not start_in_grid
    half = BUTTON / 2 + MENU_MARGIN if (start_here and 'm' in shown) else 0.0
    cy = h - edge(MENU_BOTTOM, bottom_in) - BUTTON / 2
    if 'm' in shown:
        out['menu'] = (mid - half, cy, BUTTON)
    if start_here:
        out['start'] = (mid + half, cy, BUTTON)
    out['lstick'] = (dleft + DPAD + STICK_GAP + STICK / 2, bottom - DPAD + STICK / 2, STICK)
    base = RIGHT_STICK / 3
    out['rstick'] = (w - edge(RIGHT_BASE_RIGHT, right_in) - base, h - edge(RIGHT_BASE_BOTTOM, bottom_in) - base, RIGHT_STICK)
    return out


def parse(line):
    m = re.search(r'\[TouchLayout\] (.*)$', line)
    if not m:
        return None
    fields = dict(kv.split('=', 1) for kv in m.group(1).split() if '=' in kv)
    w, h = (float(v) for v in fields.pop('screen').split('x'))
    safe = tuple(float(v) for v in fields.pop('safe').split(','))
    layout = fields.pop('layout')
    drawn = {k: (None if v == '-' else tuple(float(x) for x in v.split(','))) for k, v in fields.items()}
    return layout, w, h, safe, drawn


def main():
    if len(sys.argv) < 2:
        print(__doc__)
        return 2
    buttons = sys.argv[2] if len(sys.argv) > 2 else 'a,b,c,x,y,z,s,m'
    shown = {b.strip() for b in buttons.split(',') if b.strip()}
    slot = (sys.argv[3] if len(sys.argv) > 3 else 'd') or None
    # The last line for each layout and screen: the game sends its button
    # set and the layout one after the other, so a layout's first lines can
    # still show the previous set. Lines before the first one of another
    # layout are skipped: the app draws its own default (classic, every
    # button) at startup, before the game has sent the screenpack's buttons
    # and layout (the test screenpack's is vewlix).
    last = {}
    started = False
    with open(sys.argv[1], encoding='utf-8', errors='replace') as f:
        for line in f:
            p = parse(line)
            if not p:
                continue
            started = started or p[0] not in ('classic', 'grid')
            if started and p[0] in ('classic', 'grid'):
                last[p[:4]] = p[4]
    checked, bad = 0, 0
    for (layout, w, h, safe), drawn in last.items():
        want = places(w, h, safe, shown, slot, layout == 'grid')
        problems = []
        for name, exp in want.items():
            got = drawn.get(name)
            if got is None:
                problems.append('%s hidden, want %.1f,%.1f,%.0f' % ((name,) + exp))
            elif any(abs(a - b) > 0.5 for a, b in zip(got, exp)):
                problems.append('%s at %.1f,%.1f,%.1f, want %.1f,%.1f,%.0f' % ((name,) + got + exp))
        for name, got in drawn.items():
            if got is not None and name not in want:
                problems.append('%s shown at %.1f,%.1f, want hidden' % ((name,) + got[:2]))
        checked += 1
        desc = '%s %gx%g safe=%s' % (layout, w, h, ','.join('%g' % v for v in safe))
        if problems:
            bad += 1
            print('MISMATCH %s: %s' % (desc, '; '.join(problems)))
        else:
            print('ok %s: as on Android' % desc)
    if checked == 0:
        print('no classic or grid layout lines in the log (after the game sent its layout)')
        return 0
    return 1 if bad else 0


if __name__ == '__main__':
    sys.exit(main())
