#!/usr/bin/env bash
# Runs the iOS app in an iOS Simulator and screenshots it, for CI
# (.github/workflows/ios-simulator.yml); it also works on a Mac with Xcode.
#
#   build/ios-simulator-test/run.sh <app> <default-assets-dir> <device> <out-dir>
#
#   app                 the simulator .app (./build/build.sh iOSSimulator puts it in
#                       bin/ios-simulator/I.K.E.M.E.N-Go.app)
#   default-assets-dir  the files staged for DefaultAssets.zip
#                       (build/ios-sim-app/ikemen-ios/DefaultAssets)
#   device              iPhone or iPad: the newest available simulator of that kind
#                       on the newest iOS runtime
#   out-dir             screenshots/, logs/ and result.txt go here (an iPhone's
#                       screenshots also upright in screenshots/upright/, and
#                       logs/touch-layout*.txt: where each on-screen element was
#                       drawn, the classic and grid layouts checked against
#                       Android's by check_layout.py; the app's lines are read
#                       from its stderr, game-stderr.txt, first, then from the
#                       unified log: app-log.txt, read after the run, and
#                       device-log.txt, streamed during it)
#
# The app gets a fresh test game folder in its Documents (IKEMEN_TEST_GAME_FOLDER,
# a test hook that only simulator builds have) holding only the test's files:
#   - external/mods/zz_ios_ci.lua, which walks the menus and logs each step;
#   - data/ikemen1/system_ci.def, the default screenpack with HDBZ-like
#     [Touch Controls] (the vewlix panel with the punches and D over the
#     kicks and W, no D and W buttons, Start in D's place, and HDBZ's glyph
#     token lists: ^TSTART, ^TAUNT, ^TTAG, ^TAST, ^TLP...), those tokens in
#     [Glyphs] (drawn with the default glyphs.sff's Start, Menu, W, D and
#     attack sprites, as HDBZ's own glyphs.sff is not in this repository),
#     and the select screen's Start pop-up on Menu ([Select Info]
#     menu.key = m, as HDBZ);
#   - save/config.ini choosing that screenpack.
# The app installs the engine's default assets (DefaultAssets.zip) around them on
# its first run, as it does on a device, keeping the test's files.
#
# GAME_FOLDER_MODE=auto leaves IKEMEN_TEST_GAME_FOLDER out: the folder gets an
# ikemen-game.json marker instead, and the app must find it in its Documents on
# its own (the device builds' way), with no folder picker. The default, hook,
# names the folder through the test hook.
#
# Exit status: 0 when the title screen came up and the app did not crash; 1
# otherwise. Missing later steps are reported as warnings. STRICT=1 fails on
# them too.
set -uo pipefail

app="${1:?app path}"
assets="${2:?default assets dir}"
kind="${3:?iPhone or iPad}"
out="${4:?output dir}"
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

title_timeout="${TITLE_TIMEOUT:-420}" # s: first run unzips the assets, then a 5 s controller wait
step_timeout="${STEP_TIMEOUT:-120}"   # s, for each later step
settle="${SETTLE:-3}"                 # s to let the screen settle before a screenshot
folder_mode="${GAME_FOLDER_MODE:-hook}" # hook or auto (see above)

mkdir -p "$out/screenshots" "$out/logs"
out="$(cd "$out" && pwd)"
result="$out/result.txt"
: > "$result"
note() { echo "$*"; echo "$*" >> "$result"; }
gh_warning() { echo "::warning::[$kind] $*"; echo "WARNING: $*" >> "$result"; }
gh_error() { echo "::error::[$kind] $*"; echo "ERROR: $*" >> "$result"; }

# --- Pick and boot a simulator ---
# The newest iOS runtime, and on it the last available device whose name starts
# with $kind (the device list goes from older to newer models).
read -r udid name < <(xcrun simctl list devices available -j | python3 -c '
import json, re, sys
kind = sys.argv[1]
devices = json.load(sys.stdin)["devices"]
def version(rt):
    m = re.search(r"iOS-(\d+)-(\d+)(?:-(\d+))?$", rt)
    return tuple(int(x or 0) for x in m.groups()) if m else None
runtimes = sorted((v, rt) for rt in devices if (v := version(rt)))
for _, rt in reversed(runtimes):
    found = [d for d in devices[rt] if d["name"].startswith(kind) and d.get("isAvailable", True)]
    if found:
        d = found[-1]
        print(d["udid"], d["name"].replace(" ", "_"))
        break
' "$kind")
if [[ -z "${udid:-}" ]]; then
	gh_error "no available $kind simulator"
	xcrun simctl list devices available
	exit 1
fi
note "device: $name ($udid)"

# A headless simulator has no hardware keyboard, but in case Simulator.app's
# setting applies: off, so that the on-screen keyboard shows for a text box.
defaults write com.apple.iphonesimulator ConnectHardwareKeyboard -bool false || true

xcrun simctl shutdown "$udid" >/dev/null 2>&1 || true
xcrun simctl erase "$udid" || true
xcrun simctl boot "$udid"
xcrun simctl bootstatus "$udid" -b || { gh_error "simulator did not boot"; exit 1; }

# --- Install the app and prepare its test game folder ---
bundle="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Info.plist")"
executable="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$app/Info.plist")"
xcrun simctl install "$udid" "$app" || { gh_error "simctl install failed"; exit 1; }
data="$(xcrun simctl get_app_container "$udid" "$bundle" data)"
game="$data/Documents/ci-game"
rm -rf "$game"
mkdir -p "$game/ci" "$game/external/mods" "$game/data/ikemen1" "$game/save"
cp "$here/zz_ios_ci.lua" "$game/external/mods/"

# The default screenpack (data/ikemen1/system.def) with the test's sections in
# place of its own: [Touch Controls] as HDBZ sets them, and no attract demo,
# which would start a fight while the test waits at the title screen.
python3 - "$assets/data/ikemen1/system.def" "$game/data/ikemen1/system_ci.def" <<'EOF'
import re, sys
src, dst = sys.argv[1], sys.argv[2]
text = open(src, encoding="utf-8", errors="surrogateescape").read()
# Sections replaced whole.
ours = {
    "touch controls": "[Touch Controls]\nlayout = vewlix\nbuttons = a, b, c, x, y, z, s, m\nstart.slot = d\n"
        "panel.top = x, y, z, d\npanel.bottom = a, b, c, w\n"
        "glyph.x = ^TLP, ^LP, ^X\nglyph.y = ^TMP, ^MP, ^Y\nglyph.z = ^THP, ^HP, ^Z\n"
        "glyph.a = ^TLK, ^LK, ^A\nglyph.b = ^TMK, ^MK, ^B\nglyph.c = ^THK, ^HK, ^C\n"
        "glyph.s = ^TAUNT, ^S\nglyph.m = ^TSTART, ^MENU, ^M\n"
        "glyph.w = ^TTAG, ^TAG, ^W\nglyph.d = ^TAST, ^AST, ^D\n",
    "demo mode": "[Demo Mode]\nenabled = 0\n",
}
# Keys added at the top of a section (keys the screenpack does not set),
# or as a section of their own where the screenpack has none: HDBZ's glyph
# tokens, on the default glyphs.sff's sprites (Start, Menu, W, D and the
# attacks), and HDBZ's Start (m) opening the select screen's pop-up.
extra = {
    "glyphs": "^TAUNT = 51, 0\n^TSTART = 52, 0\n^TTAG = 23, 0\n^TAST = 4, 0\n"
        "^TLP = 57, 0\n^TMP = 58, 0\n^THP = 59, 0\n^TLK = 60, 0\n^TMK = 61, 0\n^THK = 62, 0\n",
    "select info": "menu.key = m\n",
}
lines, skip, added = [], False, set()
for line in text.splitlines(keepends=True):
    m = re.match(r"\s*\[([^\]]+)\]", line)
    if m:
        name = m.group(1).strip().lower()
        skip = name in ours
        if not skip and name in extra and name not in added:
            lines.append(line.rstrip("\r\n") + "\n" + extra[name])
            added.add(name)
            continue
    if not skip:
        lines.append(line)
body = "".join(lines).rstrip("\r\n") + "\n\n; iOS Simulator test (build/ios-simulator-test/run.sh)\n"
body += "\n".join(ours.values())
for name, keys in extra.items():
    if name not in added:
        body += "\n[" + name.title() + "]\n" + keys
open(dst, "w", encoding="utf-8", errors="surrogateescape").write(body)
EOF
[[ -s "$game/data/ikemen1/system_ci.def" ]] || { gh_error "could not write the test screenpack"; exit 1; }
# FirstRun = 0: on a first run main.lua shows the engine's welcome infobox, which
# waits for a key before the title menu, so the test would never reach it.
printf '[Config]\nMotif = data/ikemen1/system_ci.def\nFirstRun = 0\n' > "$game/save/config.ini"
# The marker the app finds the game folder by; only GAME_FOLDER_MODE=auto relies on it.
printf '{"id": "ios-ci", "name": "iOS Simulator test"}\n' > "$game/ikemen-game.json"

# --- Launch ---
# The app's unified log for the whole run. The app's own lines (NSLog: the
# [GameFolder] and [TouchLayout] lines the checks below look for) also go to its
# stderr (game-stderr.txt), which is where the checks read them first: a stream
# can attach a second or more after it says it started, and the app logs its
# game folder within a second of launch. The stream, and the unified log read
# again after the run (app-log.txt), are the fallbacks.
xcrun simctl spawn "$udid" log stream --style compact --level debug \
	--predicate "process == \"$executable\"" > "$out/logs/device-log.txt" 2>&1 &
log_pid=$!
started="$(date +%s)"
touch "$out/logs/.started" # crash reports newer than this are this run's
# Wait for the stream to say it started (its "Filtering the log data" line).
for _ in $(seq 1 15); do
	grep -q 'Filtering the log data' "$out/logs/device-log.txt" 2>/dev/null && break
	sleep 1
done
sleep 2

folder_env=(SIMCTL_CHILD_IKEMEN_TEST_GAME_FOLDER="$game")
if [[ "$folder_mode" == auto ]]; then
	folder_env=()
	note "game folder: found by its marker (GAME_FOLDER_MODE=auto)"
fi
launch="$(env ${folder_env[@]+"${folder_env[@]}"} \
	SIMCTL_CHILD_IKEMEN_TEST_KEEP_TOUCH_CONTROLS=1 \
	xcrun simctl launch --terminate-running-process \
		--stdout="$out/logs/game-stdout.txt" --stderr="$out/logs/game-stderr.txt" \
		"$udid" "$bundle")"
echo "$launch"
pid="${launch##*: }"
if ! [[ "$pid" =~ ^[0-9]+$ ]]; then
	gh_error "simctl launch gave no process ID: $launch"
	pid=""
fi

shot() {
	xcrun simctl io "$udid" screenshot "$out/screenshots/$1.png" >/dev/null 2>&1 \
		&& note "screenshot: $1.png" || gh_warning "screenshot $1 failed"
}

# The simulator's apps are processes of this Mac, so kill -0 sees them.
alive() { [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; }

# Waits for "STEP <name>" from the mod. 0: reached; 1: timed out; 2: the app is gone;
# 3: the mod skipped it ("SKIP <name>": this engine lacks the feature).
wait_step() {
	local step="$1" limit="$2" t=0
	while (( t < limit )); do
		grep -qx "STEP $step" "$game/ci/steps.log" 2>/dev/null && return 0
		grep -qx "SKIP $step" "$game/ci/steps.log" 2>/dev/null && return 3
		alive || return 2
		sleep 1
		t=$((t + 1))
	done
	return 1
}

failed=0
crashed=0
step_done() { touch "$game/ci/ack-$1"; }

# Title screen
wait_step title "$title_timeout"
case $? in
	0)
		note "title screen after $(( $(date +%s) - started )) s"
		sleep "$settle"
		shot 01-title
		# The touch controls stay shown (IKEMEN_TEST_KEEP_TOUCH_CONTROLS); a
		# second shot, once the game has sent its button set (0x8003).
		sleep "$settle"
		shot 02-touch-controls
		step_done title
		;;
	1) gh_error "no title screen within $title_timeout s"; shot 01-no-title; failed=1 ;;
	2) gh_error "the app exited before the title screen"; crashed=1; failed=1 ;;
esac
# (GAME_FOLDER_MODE=auto's folder check is after the run, once all the logs are in.)

# Text box with the on-screen keyboard, the select screen's Start pop-up
# (where the engine has it), then Options > Input Settings > On-screen
# Controls > On-screen Buttons, each On-screen Layout (the screenpack's vewlix first),
# all ten buttons in Grid and Classic, On-screen Sticks On (Classic), and
# Edit On-screen Buttons' layout editor.
shot_name() {
	case "$1" in
		textbox) echo 03-textbox-keyboard ;;
		selectpopup) echo 03b-select-start-popup ;;
		touchbuttons) echo 04-options-onscreen-buttons ;;
		layout-default) echo 05-layout-default-vewlix ;;
		layout-straight) echo 06-layout-straight ;;
		layout-vewlix) echo 07-layout-vewlix ;;
		layout-arch) echo 08-layout-arch ;;
		layout-staggered) echo 09-layout-staggered ;;
		layout-grid) echo 10-layout-grid ;;
		layout-classic) echo 11-layout-classic ;;
		all-grid) echo 11a-all-buttons-grid ;;
		all-classic) echo 11b-all-buttons-classic ;;
		sticks-classic) echo 11c-sticks-classic ;;
		editor) echo 12-layout-editor ;;
		*) echo "step-$1" ;;
	esac
}
if (( ! failed )); then
	for step in textbox selectpopup touchbuttons layout-default layout-straight layout-vewlix layout-arch \
		layout-staggered layout-grid layout-classic all-grid all-classic sticks-classic editor; do
		wait_step "$step" "$step_timeout"
		case $? in
			0)
				note "step $step reached"
				# The keyboard slides in; the buttons move to their new places.
				sleep "$settle"
				shot "$(shot_name "$step")"
				step_done "$step"
				;;
			1) gh_warning "step $step not reached within $step_timeout s"; shot "missing-$step"; [[ "${STRICT:-0}" == 1 ]] && failed=1; break ;;
			2) gh_error "the app exited at step $step"; crashed=1; failed=1; break ;;
			3) note "step $step skipped by the mod (not in this engine)" ;;
		esac
	done
	if ! grep -qx DONE "$game/ci/steps.log" 2>/dev/null; then
		sleep 2
	fi
	grep -qx DONE "$game/ci/steps.log" 2>/dev/null && note "all steps done"
fi

# Still running at the end?
if (( ! crashed )) && [[ -n "$pid" ]] && ! alive; then
	gh_error "the app is no longer running"
	crashed=1
	failed=1
fi
shot 99-last

# --- Collect ---
xcrun simctl terminate "$udid" "$bundle" >/dev/null 2>&1 || true
sleep 2
kill "$log_pid" 2>/dev/null || true

# Runs a command for at most $1 seconds (macOS has no timeout(1)).
with_limit() {
	local limit="$1" p t=0
	shift
	"$@" &
	p=$!
	while kill -0 "$p" 2>/dev/null; do
		if (( t >= limit )); then
			kill "$p" 2>/dev/null
			wait "$p" 2>/dev/null
			return 124
		fi
		sleep 1
		t=$((t + 1))
	done
	wait "$p"
}
# The app's tagged lines ("[GameFolder] ...", "[TouchLayout] ...") from the
# unified log, read back after the run: these do not depend on when a stream
# attached. From a minute before the launch, in the simulator's local time
# (the Mac's).
since="$(python3 -c 'import sys, time; print(time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(int(sys.argv[1]))))' "$((started - 60))")"
with_limit 180 xcrun simctl spawn "$udid" log show --style compact --info --debug --start "$since" \
	--predicate "process == \"$executable\" AND eventMessage BEGINSWITH \"[\"" \
	> "$out/logs/app-log.txt" 2>&1 \
	|| echo "log show: exit $? (app-log.txt may be incomplete)" >> "$out/logs/app-log.txt"

# The first of the app's logs with a line matching the extended regex $1: its
# path in app_log_file, its name in app_log_source. 1 when none has one.
app_log_sources=("$out/logs/game-stderr.txt" "$out/logs/app-log.txt" "$out/logs/device-log.txt")
app_log_file=""
app_log_source=""
app_log_find() {
	local f
	app_log_file=""
	app_log_source=""
	for f in "${app_log_sources[@]}"; do
		if [[ -s "$f" ]] && grep -Eq -- "$1" "$f"; then
			app_log_file="$f"
			app_log_source="$(basename "$f")"
			return 0
		fi
	done
	return 1
}
# The app's lines matching $1, from the match to the end of the line, from
# the first log that has any (app_log_find; call it in this shell, not in
# $(...), for app_log_source).
app_lines() {
	app_log_find "$1" && grep -Eo -- "$1.*" "$app_log_file"
}
cp "$game/ci/steps.log" "$out/logs/steps.txt" 2>/dev/null || true
cp "$game/save/config.ini" "$out/logs/config.ini" 2>/dev/null || true
cp "$game/data/ikemen1/system_ci.def" "$out/logs/system_ci.def" 2>/dev/null || true
[[ -d "$game/save/logs" ]] && cp -R "$game/save/logs" "$out/logs/game-save-logs" 2>/dev/null || true
# Crash reports of simulator apps land in the Mac's own DiagnosticReports.
mkdir -p "$out/logs/crash-reports"
find "$HOME/Library/Logs/DiagnosticReports" -maxdepth 1 -newer "$out/logs/.started" \
	\( -name "${executable}*" -o -name "*${executable}*" \) -exec cp {} "$out/logs/crash-reports/" \; 2>/dev/null || true
if compgen -G "$out/logs/crash-reports/*" >/dev/null; then
	gh_error "crash report(s): $(cd "$out/logs/crash-reports" && ls | tr '\n' ' ')"
	failed=1
fi
grep -h '^FAIL' "$game/ci/steps.log" 2>/dev/null | while read -r line; do gh_warning "mod: $line"; done

# GAME_FOLDER_MODE=auto: did the app find the test folder by its marker? The
# app's "[GameFolder] Using <path>" line says so; failing that, the game side:
# the engine's "sys.baseDir is: <path>" (stderr), or the test mod's steps.log
# in the test folder, which the mod writes by a path relative to the folder
# the game runs from (and the mod is only in the test folder). A failure only
# on evidence: the app chose another folder or asked the player, or the game
# never ran from the test folder.
if [[ "$folder_mode" == auto ]]; then
	chosen=""
	folder_re='\[GameFolder\] (Using|None to use)'
	app_log_find "$folder_re" && chosen="$(grep -Eo -- "$folder_re.*" "$app_log_file" | tail -n 1)"
	if [[ "$chosen" == *"Using "*"/ci-game" ]]; then
		note "game folder found by its marker ([GameFolder] in $app_log_source)"
	elif [[ -n "$chosen" ]]; then
		gh_error "the app did not find the game folder by its marker: $chosen ($app_log_source)"
		failed=1
	elif grep -Eq 'sys\.baseDir is: .*/ci-game/?$' "$out/logs/game-stderr.txt" 2>/dev/null; then
		gh_warning "no [GameFolder] line in the app's logs, but the engine ran from the test folder (sys.baseDir in game-stderr.txt): found by its marker"
	elif grep -q '^LOADED' "$game/ci/steps.log" 2>/dev/null; then
		gh_warning "no [GameFolder] line in the app's logs, but the test mod ran from the test folder (its ci/steps.log): found by its marker"
	else
		gh_error "the app did not find the game folder by its marker: no [GameFolder] line in its logs, and the game never ran from the test folder"
		failed=1
	fi
fi

# Where the app drew each on-screen element in each layout (a simulator-only
# log, TouchOverlayView logPlaces), and the classic and grid layouts checked
# against the Android app's places (check_layout.py).
app_lines '\[TouchLayout\]' > "$out/logs/touch-layout.txt" || true
if [[ -s "$out/logs/touch-layout.txt" ]]; then
	if python3 "$here/check_layout.py" "$out/logs/touch-layout.txt" > "$out/logs/touch-layout-check.txt" 2>&1; then
		checked="$(grep -c '^ok' "$out/logs/touch-layout-check.txt")"
		if (( checked > 0 )); then
			note "classic and grid layouts: as on Android ($checked checked, [TouchLayout] in $app_log_source)"
		else
			gh_warning "no classic or grid layout to check ([TouchLayout] in $app_log_source): $(head -n 1 "$out/logs/touch-layout-check.txt")"
		fi
	else
		gh_warning "classic or grid layout differs from Android's: $(grep -m1 MISMATCH "$out/logs/touch-layout-check.txt")"
	fi
else
	gh_warning "no [TouchLayout] lines in the app's logs (game-stderr.txt, app-log.txt, device-log.txt)"
fi

# The simulator screenshots the screen as it is mounted: an iPhone running
# the game in landscape comes out on its side. Upright copies for looking at.
if [[ "$kind" == iPhone ]]; then
	mkdir -p "$out/screenshots/upright"
	for f in "$out/screenshots"/*.png; do
		[[ -e "$f" ]] || continue
		h="$(sips -g pixelHeight "$f" 2>/dev/null | awk '/pixelHeight/{print $2}')"
		w="$(sips -g pixelWidth "$f" 2>/dev/null | awk '/pixelWidth/{print $2}')"
		if [[ -n "$w" && -n "$h" ]] && (( h > w )); then
			sips --rotate 270 "$f" --out "$out/screenshots/upright/$(basename "$f")" >/dev/null 2>&1 || true
		else
			cp "$f" "$out/screenshots/upright/" 2>/dev/null || true
		fi
	done
fi

xcrun simctl shutdown "$udid" >/dev/null 2>&1 || true
note "result: $([[ $failed == 0 ]] && echo pass || echo FAIL)"
exit "$failed"
