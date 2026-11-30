#!/usr/bin/env python3
"""A window for running IKEMEN GO games' online servers with this kit.

One kit folder runs one server or several: for the same game (other builds,
regions or communities) or for other games. Each has servers/<id>.env; the
server chosen at the top of the window is the one the pages show and change.
The window does with buttons what the files next to it do:
- the <id>-server services, one per server, and the <kit>-caddy and
  <kit>-duckdns services all the servers share (systemctl --user;
  install-services.sh installs them): start, stop, restart, and whether they
  start with this PC;
- add-server.sh and remove-server.sh: a server more or less;
- set-public-host.sh: a server's public name, and the game id, build and
  region players are paired by (kept in servers/<id>.env, which the scripts
  read);
- ddns/duckdns.env: the DuckDNS token and names;
- play-on-this-pc.sh with host-profiles/<id>.json: the game on this PC,
  signed in to a server directly;
- each server's ranked rules (Ranked rules…): the set length and the rules
  of every ranked match, which only you set, never the players; written to
  ranked-rules/<id>.yml (Nakama's runtime.env IKEMEN_RANKED_RULES) and given
  to the server's Nakama with
  server.sh set <id> --nakama-arg=--config --nakama-arg=<that file>, next to
  the --nakama-arg values it had; a server takes them at its next start
  (../README.md, Ranked rules);
- each server's ranking (Ranking…): how ranked sets change the ratings (a
  preset: classic Elo, Elo with the upset rule, Glicko-2 or ladder points,
  tuned field by field), the levels, tiers, placement and titles players
  see, and the repeat limit; written to ranking/<id>.yml (Nakama's
  runtime.env IKEMEN_RANKING) and given to the server's Nakama the same
  way. The form comes from the game folder's Ikemen_GO
  -server-describe-ranking, Check runs its -server-check-ranking (what the
  server will log), and Preview asks the running server what its
  leaderboard would show (ikemen_ranking_preview, with its http_key; it
  writes nothing) (../README.md, Ranking settings);
- the logs.

    python3 server-control.py

It needs Python 3 with PyGObject, GTK 4 and libadwaita 1.5 or newer (Debian
and Ubuntu: python3-gi gir1.2-gtk-4.0 gir1.2-adw-1), and Linux with systemd.
Tests point it at another kit folder with SERVER_KIT_DIR, replace systemctl
and journalctl with SERVER_KIT_SYSTEMCTL and SERVER_KIT_JOURNALCTL, give the
ranking tools a game build with SERVER_KIT_IKEMEN, and open a
page with SERVER_KIT_PAGE (server, public, play or logs).
"""
import glob
import http.client
import json
import os
import re
import shlex
import socket
import ssl
import stat
import subprocess
import tempfile
import threading
import time
import urllib.parse

import gi

gi.require_version("Gtk", "4.0")
gi.require_version("Adw", "1")
from gi.repository import Adw, Gdk, Gio, GLib, GObject, Gtk  # noqa: E402

HERE = os.path.realpath(os.environ.get("SERVER_KIT_DIR")
                        or os.path.dirname(os.path.realpath(__file__)))
SYSTEMCTL = shlex.split(os.environ.get("SERVER_KIT_SYSTEMCTL", "systemctl")) + ["--user"]
JOURNALCTL = shlex.split(os.environ.get("SERVER_KIT_JOURNALCTL", "journalctl")) + ["--user"]

SETTINGS = os.path.join(HERE, "settings.env")
SERVERS_DIR = os.path.join(HERE, "servers")
HOST_PROFILES_DIR = os.path.join(HERE, "host-profiles")
CADDYFILE = os.path.join(HERE, "caddy", "Caddyfile")
SITES_DIR = os.path.join(HERE, "caddy", "sites")
DUCKDNS_ENV = os.path.join(HERE, "ddns", "duckdns.env")
MATCHMAKER_SERVERS = os.path.join(HERE, "config", "servers.json")
UNITS_DIR = (os.environ.get("SYSTEMD_USER_DIR")
             or os.path.join(os.path.expanduser("~"), ".config", "systemd", "user"))
SERVER_SH = os.path.join(HERE, "server.sh")
SET_PUBLIC_HOST_SH = os.path.join(HERE, "set-public-host.sh")
ADD_SERVER_SH = os.path.join(HERE, "add-server.sh")
REMOVE_SERVER_SH = os.path.join(HERE, "remove-server.sh")
UPGRADE_KIT_SH = os.path.join(HERE, "upgrade-kit.sh")
PLAY_SH = os.path.join(HERE, "play-on-this-pc.sh")
# Each server's ranked rules: ranked-rules/<id>.yml, a Nakama settings file.
RANKED_DIR = os.path.join(HERE, "ranked-rules")

# The names set-public-host.sh accepts: lowercase, at least one dot, no IP.
HOST_RE = re.compile(r"^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$")
# A server's id, as the scripts accept it; it names its service and files.
ID_RE = re.compile(r"^[a-z0-9][a-z0-9-]*$")
WORD_RE = re.compile(r"^[A-Za-z0-9._-]{1,64}$")
DUCKDNS_RE = re.compile(r"^[A-Za-z0-9.-]{1,128}$")
LOG_LINES = 400
# Titles and descriptions of rows and groups are Pango markup: & and < in a
# server's title or a folder's name are escaped first.
esc = GLib.markup_escape_text

# Logs show passwords, tokens and keys as dots, in case one ever reaches them.
SECRET_PATTERNS = (
    (re.compile(r"(://[^/\s:@]+:)[^@\s]+@"), r"\1•••@"),
    (re.compile(r"(?i)((?:token|password|passwd|secret|http_key|server_key|signing_key"
                r"|encryption_key)\W{0,3}[=:]\W{0,3})[^\s&\"',}]+"), r"\1•••"),
)


# Ranked rules ---------------------------------------------------------------
#
# The rules of a server's ranked sets and their matches, which only the
# server's runner sets: the modules (ikemen_match_rules.lua) write them into
# every ranked ticket, and the games play by them, whatever the players'
# options say. Field, label, kind, lowest, highest, the modules' default.
RANKED_FIELDS = (
    ("best_of", "Games in a set (odd)", "int", 1, 99, 3),
    ("switch_sides", "Players change sides after each match", "bool", None, None, False),
    ("winner_keeps_selection", "The winner keeps their characters", "bool", None, None, False),
    ("rounds", "Rounds to win a match", "int", 1, 10, 2),
    ("time", "Round time (-1: no limit)", "int", -1, 999, 99),
    ("life", "Life (%)", "int", 10, 300, 100),
    ("game_speed", "Game speed (0 normal, -9 to 9)", "int", -9, 9, 0),
    ("max_draw_games", "Draw games a match allows (-1: any)", "int", -1, 10, 1),
    ("auto_guard", "Auto guard", "bool", None, None, False),
    ("guard_break", "Guard break", "bool", None, None, False),
    ("dizzy", "Dizzy", "bool", None, None, False),
    ("red_life", "Red life", "bool", None, None, True),
)
RANKED_ENV = "IKEMEN_RANKED_RULES"


def ranked_rules_path(server_id):
    return os.path.join(RANKED_DIR, f"{server_id}.yml")


def clamp_ranked_rules(rules):
    """Every field, within its range, as the modules clamp it (the default
    for a field that is missing or not a value of it)."""
    out = {}
    for key, _label, kind, low, high, default in RANKED_FIELDS:
        v = (rules or {}).get(key, default)
        if kind == "bool":
            out[key] = v if isinstance(v, bool) else default
            continue
        try:
            n = int(v)
        except (TypeError, ValueError):
            n = default
        if isinstance(v, bool):
            n = default
        if key == "best_of":
            n = max(1, min(99, n + (1 - n % 2)))
            n = min(n, 99)
        elif key == "time":
            n = -1 if n < 0 else max(10, min(999, n))
        else:
            n = max(low, min(high, n))
        out[key] = n
    return out


def ranked_rules_text(server_id, rules):
    """ranked-rules/<id>.yml: Nakama's runtime.env with IKEMEN_RANKED_RULES."""
    value = json.dumps({"default": clamp_ranked_rules(rules)}, separators=(",", ":"))
    return (f"# The ranked rules of the server {server_id}, written by server-control.py\n"
            "# (Ranked rules…): change them there. Nakama reads them when it starts.\n"
            "runtime:\n  env:\n    - " + json.dumps(f"{RANKED_ENV}={value}") + "\n")


def read_ranked_rules(server_id):
    """The rules ranked-rules/<id>.yml holds, or None without one."""
    try:
        with open(ranked_rules_path(server_id), encoding="utf-8") as f:
            text = f.read()
    except OSError:
        return None
    for line in text.splitlines():
        m = re.match(r'^\s*-\s*(".*")\s*$', line)
        if not m:
            continue
        try:
            item = json.loads(m.group(1))
            if item.startswith(RANKED_ENV + "="):
                value = json.loads(item[len(RANKED_ENV) + 1:])
                return clamp_ranked_rules(value.get("default") or {})
        except (ValueError, AttributeError):
            pass
    return None


def args_with_config(args, path):
    """A server's Nakama arguments with "--config path" once, at the end."""
    out, i = [], 0
    args = list(args or [])
    while i < len(args):
        if args[i] == "--config" and i + 1 < len(args) and args[i + 1] == path:
            i += 2
            continue
        if args[i] == "--config=" + path:
            i += 1
            continue
        out.append(args[i])
        i += 1
    return out + ["--config", path]


def has_config(args, path):
    """Whether a server's Nakama arguments give it the file path."""
    args = list(args or [])
    return "--config=" + path in args or any(
        a == "--config" and b == path for a, b in zip(args, args[1:]))


def ranked_summary(rules):
    if rules is None:
        return "Not set: the built-in rules (best of 3, 2 rounds of 99 s)"
    time = "no time limit" if rules["time"] < 0 else f"{rules['time']} s"
    parts = [f"Best of {rules['best_of']}", f"{rules['rounds']} round{'s' if rules['rounds'] != 1 else ''} to win", time,
             f"life {rules['life']}%"]
    if rules["game_speed"]:
        parts.append(f"speed {rules['game_speed']:+d}")
    for key, label in (("switch_sides", "sides switch"), ("winner_keeps_selection",
                                                           "winner keeps characters"),
                       ("auto_guard", "auto guard"), ("guard_break", "guard break"),
                       ("dizzy", "dizzy")):
        if rules[key]:
            parts.append(label)
    if not rules["red_life"]:
        parts.append("no red life")
    return " · ".join(parts)


# Ranking --------------------------------------------------------------------
#
# A server's ranking settings (the fork's ikemen_ranking.lua, nakama/README.md,
# Ranking settings): how ranked sets change the ratings (a preset: classic
# Elo, Elo with the upset rule, Glicko-2 or ladder points, tuned field by
# field), the levels players see, tiers, placement, titles and the repeat
# limit. Only the server's runner sets them. Written to ranking/<id>.yml
# (Nakama's runtime.env IKEMEN_RANKING) and given to its Nakama like the
# ranked rules (../README.md, Ranking settings). The Ranking dialog builds its form from
# "Ikemen_GO -server-describe-ranking" (the modules' own fields and ranges),
# checks with "Ikemen_GO -server-check-ranking" (what the server will log)
# and previews a change with the running server's ikemen_ranking_preview
# (its http_key; it writes nothing).
RANKING_DIR = os.path.join(HERE, "ranking")
RANKING_PRESETS = (("classic_elo", "Classic Elo"),
                   ("elo_upset_rule", "Elo with the upset rule"),
                   ("glicko2", "Glicko-2"),
                   ("ladder_points", "Ladder points"))
RANKING_TIERS = (("preset", "As the preset"), ("none", "None"), ("metals", "Metal tiers"))
# Game builds whose engine knows the ranking tools (any of these names in a
# game folder), or the one SERVER_KIT_IKEMEN names.
IKEMEN_NAMES = ("Ikemen_GO_Linux", "Ikemen_GO", "Ikemen_GO.x86_64")
RANKING_TOOL_MARK = b"-server-describe-ranking"
# The fields of an entry, for the check when no game build can check: the
# modules' own list comes from -server-describe-ranking.
RANKING_ENTRY_FIELDS = ("preset", "rating", "points", "rank_by", "conservative_factor",
                        "levels", "placement", "leaderboard", "tiers", "titles",
                        "show_tier_as_title", "upset_margin", "matching", "repeat")


RANKING_ENV = "IKEMEN_RANKING"


def env_items(path):
    """The runtime.env values a Nakama settings file written like these
    holds ("NAME=value" texts, in order), or [] without one."""
    try:
        with open(path, encoding="utf-8") as f:
            text = f.read()
    except OSError:
        return []
    out = []
    for line in text.splitlines():
        m = re.match(r'^\s*-\s*(".*")\s*$', line)
        if not m:
            continue
        try:
            item = json.loads(m.group(1))
        except ValueError:
            continue
        if isinstance(item, str) and "=" in item:
            out.append(item)
    return out


def other_env_items(path, name):
    """The values of path other than name's, which saving keeps."""
    return [i for i in env_items(path) if not i.startswith(name + "=")]


def env_lines(items):
    return "".join("    - " + json.dumps(i) + "\n" for i in items)


def ranking_path(server_id):
    return os.path.join(RANKING_DIR, f"{server_id}.yml")


def env_value(path, name):
    """The value of name in a Nakama settings file written like these, as
    JSON (None without it, or when it is not JSON)."""
    for item in env_items(path):
        if item.startswith(name + "="):
            try:
                return json.loads(item[len(name) + 1:])
            except ValueError:
                return None
    return None


def ranking_whole(value):
    """A ranking value as IKEMEN_RANKING takes it: an object with default or
    games as it is, any other object as the default entry."""
    if not isinstance(value, dict):
        return {"default": {}}
    if "default" in value or "games" in value:
        out = dict(value)
        if not isinstance(out.get("default"), dict):
            out["default"] = {}
        return out
    return {"default": dict(value)}


def ranking_json(value):
    return json.dumps(value, separators=(",", ":"), ensure_ascii=False)


def ranking_text(server_id, value, keep=()):
    """ranking/<id>.yml: Nakama's runtime.env with IKEMEN_RANKING, then the
    other values keep (other_env_items)."""
    return (f"# The ranking settings of the server {server_id}, written by server-control.py\n"
            "# (Ranking…): change them there. Nakama reads them when it starts.\n"
            "runtime:\n  env:\n    - " + json.dumps(f"{RANKING_ENV}={ranking_json(value)}")
            + "\n" + env_lines(keep))


def legacy_levels_entry(levels_value):
    """The levels and titles of an IKEMEN_LEVELS value's default entry, as a
    ranking entry's levels and titles ({} without them)."""
    default = (levels_value or {}).get("default") if isinstance(levels_value, dict) else None
    if not isinstance(default, dict):
        return {}
    out = {}
    lv = {k: default[k] for k in ("label", "start", "top") if k in default}
    if lv:
        out["levels"] = lv
    if isinstance(default.get("titles"), list) and default["titles"]:
        out["titles"] = [t for t in default["titles"] if isinstance(t, dict)]
    return out


def current_ranking(server):
    """The ranking settings the dialog starts from: ranking/<id>.yml's
    IKEMEN_RANKING, else the server's own levels (add-server.sh --level-*)
    as the default entry's, so that saving keeps what players see."""
    value = env_value(ranking_path(server["id"]), RANKING_ENV)
    if value is None:
        value = ranking_whole(None)
        for key, v in legacy_levels_entry(server.get("levels")).items():
            value["default"].setdefault(key, v)
        return value
    return ranking_whole(value)


def number_text(v):
    if isinstance(v, float) and v.is_integer():
        v = int(v)
    if isinstance(v, int) and abs(v) >= 1000:
        return f"{v:,}"
    return str(v)


def ranking_summary(value):
    """The settings in a few words, for the Ranking row."""
    if value is None:
        return "Not set: classic Elo, the plain ratings, no titles"
    entry = ranking_whole(value)["default"]
    names = dict(RANKING_PRESETS)
    parts = [names.get(entry.get("preset"), "Classic Elo")]
    lv = entry.get("levels") if isinstance(entry.get("levels"), dict) else {}
    if "start" in lv and "top" in lv:
        parts.append(f"{lv.get('label', 'Rating')} {number_text(lv['start'])} to {number_text(lv['top'])}")
    elif lv.get("label"):
        parts.append(f"levels labelled {lv['label']}")
    tiers = entry.get("tiers")
    if tiers is False:
        parts.append("no tiers")
    elif isinstance(tiers, dict):
        preset = tiers.get("preset")
        parts.append("metal tiers" if preset in ("metals", "metals_points") and len(tiers) == 1
                     else "tiers of its own")
    elif entry.get("preset") == "ladder_points":
        parts.append("metal tiers")
    titles = entry.get("titles") if isinstance(entry.get("titles"), list) else []
    if titles:
        parts.append(", ".join(f"“{t.get('name', '?')}”" for t in titles[:3])
                     + (f" and {len(titles) - 3} more" if len(titles) > 3 else ""))
    games = value.get("games") if isinstance(value, dict) else None
    if isinstance(games, dict) and games:
        parts.append(f"{len(games)} game{'s' if len(games) != 1 else ''} of their own")
    return " · ".join(parts)


def ranking_shape_problems(value, describe=None):
    """What is plainly wrong with a ranking value, for when no game build
    can check it: not an object, keys other than default and games, entry
    fields the modules do not know."""
    if not isinstance(value, dict):
        return ["It is not a JSON object."]
    known = ([f["name"] for f in describe.get("schema", [])] if describe
             else list(RANKING_ENTRY_FIELDS))
    problems = [f"{k}: not default or games" for k in value if k not in ("default", "games")]
    entries = [("default", value.get("default"))]
    games = value.get("games")
    if games is not None and not isinstance(games, dict):
        problems.append("games: not an object")
    elif isinstance(games, dict):
        entries += [(f"games[{json.dumps(g)}]", e) for g, e in games.items()]
    for where, entry in entries:
        if entry is None:
            continue
        if not isinstance(entry, dict):
            problems.append(f"{where}: not an object")
            continue
        problems += [f"{where}.{k}: unknown field" for k in entry if k not in known]
    return problems


def ranking_modules(server):
    """The server's modules folder with the ranking settings
    (ikemen_ranking.lua): its own modules, else the installed ones; None when
    neither has them (older modules)."""
    for folder in (server.get("extra_modules"), os.path.join(server["data_dir"], "modules")):
        if folder and os.path.exists(os.path.join(folder, "ikemen_ranking.lua")):
            return folder
    return None


_ranking_tools = {}


def ranking_tool(game_dir):
    """A game build that knows -server-check-ranking and
    -server-describe-ranking: SERVER_KIT_IKEMEN, else one in the game
    folder; None without one (older builds would start the game)."""
    candidates = [os.environ.get("SERVER_KIT_IKEMEN", "")]
    if game_dir:
        candidates += [os.path.join(game_dir, n) for n in IKEMEN_NAMES]
    for path in candidates:
        if not path or not os.path.isfile(path) or not os.access(path, os.X_OK):
            continue
        try:
            st = os.stat(path)
        except OSError:
            continue
        key = (path, st.st_mtime_ns, st.st_size)
        if key not in _ranking_tools:
            found = False
            try:
                with open(path, "rb") as f:
                    tail = b""
                    while True:
                        chunk = f.read(1 << 20)
                        if not chunk:
                            break
                        if RANKING_TOOL_MARK in tail + chunk:
                            found = True
                            break
                        tail = chunk[-len(RANKING_TOOL_MARK):]
            except OSError:
                pass
            _ranking_tools[key] = found
        if _ranking_tools[key]:
            return path
    return None


def run_ranking_tool(tool, args, timeout=60):
    """Runs the game build with args in a folder of its own (it makes save/
    where it runs), with its lib/ for its libraries and no display (it
    opens no window): (code, output, errors)."""
    env = {k: v for k, v in os.environ.items()
           if k not in ("DISPLAY", "WAYLAND_DISPLAY", "GDK_BACKEND")}
    lib = os.path.join(os.path.dirname(tool), "lib")
    if os.path.isdir(lib):
        env["LD_LIBRARY_PATH"] = lib + (":" + env["LD_LIBRARY_PATH"]
                                        if env.get("LD_LIBRARY_PATH") else "")
    with tempfile.TemporaryDirectory(prefix="server-kit-ranking-") as work:
        try:
            p = subprocess.run([tool] + args, cwd=work, env=env, capture_output=True,
                               text=True, timeout=timeout)
            return p.returncode, p.stdout.strip(), p.stderr.strip()
        except (OSError, subprocess.TimeoutExpired) as e:
            return 2, "", str(e)


def describe_ranking(tool, modules):
    """The modules' ranking fields, presets and tier presets
    (-server-describe-ranking), or None."""
    if not tool or not modules:
        return None
    code, out, _errors = run_ranking_tool(tool, ["-server-describe-ranking", modules], 30)
    if code != 0:
        return None
    try:
        data = json.loads(out)
    except ValueError:
        return None
    return data if isinstance(data, dict) and data.get("schema") else None


def check_ranking(tool, modules, value, describe=None):
    """The check of a ranking value: (ok, text, full). With a game build that
    knows it and the server's modules (full), what the server will log; else
    a check of the JSON's shape only."""
    if tool and modules:
        with tempfile.TemporaryDirectory(prefix="server-kit-ranking-check-") as d:
            path = os.path.join(d, "ranking.json")
            with open(path, "w", encoding="utf-8") as f:
                f.write(ranking_json(value))
            code, out, errors = run_ranking_tool(tool, ["-server-check-ranking", path,
                                                        "-server-modules", modules])
        out = "\n".join(x for x in (out, errors) if x)
        out = out.replace(f"Ranking settings of {path}, checked", "These settings, checked")
        return code == 0, out, True
    problems = ranking_shape_problems(value, describe)
    why = ("no game build that can check ranking settings (Ikemen_GO with "
           "-server-check-ranking) in the server's game folder" if not tool
           else "the server's modules are older than the ranking settings")
    text = f"Only the JSON's shape was checked: {why}.\n"
    text += ("\n".join(problems) if problems else "No problems in its shape.")
    return not problems, text, False


def server_secret(server_id, key):
    """A server's own value from config/servers.json (its http_key), read only
    when needed and never shown."""
    try:
        with open(MATCHMAKER_SERVERS, encoding="utf-8") as f:
            for s in json.load(f).get("servers", []):
                if isinstance(s, dict) and s.get("id") == server_id:
                    return str(s.get(key) or "")
    except (OSError, ValueError, AttributeError):
        pass
    return ""


def preview_ranking(port, http_key, game, value, timeout=30):
    """Asks the running server what its leaderboard would show with value
    (ikemen_ranking_preview, with its http_key; it writes nothing). Returns
    (answer, None) or (None, the problem in words)."""
    if not http_key:
        return None, "The server's http_key is not in config/servers.json."
    body = json.dumps({"game": game, "ranking": ranking_json(value)})
    path = ("/v2/rpc/ikemen_ranking_preview?unwrap&http_key="
            + urllib.parse.quote(http_key, safe=""))
    try:
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
        conn.request("POST", path, body=body, headers={"Content-Type": "application/json"})
        resp = conn.getresponse()
        text = resp.read().decode("utf-8", "replace")
        conn.close()
    except OSError as e:
        return None, f"The server does not answer on 127.0.0.1:{port} ({e}): start it first."
    try:
        data = json.loads(text)
    except ValueError:
        data = None
    if resp.status != 200 or not isinstance(data, dict):
        message = data.get("message") if isinstance(data, dict) else text[:200]
        if resp.status == 404 or "not found" in str(message).lower():
            return None, ("The server's modules have no ikemen_ranking_preview: they are older "
                          "than the ranking tools.")
        return None, f"The server answered {resp.status}: {message}"
    return data, None


def preview_text(answer):
    """A preview's answer in words: what needs a reset, the problems, the
    settings' line, the top players now and after, and the tiers."""
    lines = []
    for w in answer.get("warnings") or []:
        lines.append("WARNING: " + w)
    for p in answer.get("problems") or []:
        lines.append("Problem: " + p)
    if lines:
        lines.append("")
    for s in answer.get("summary") or []:
        lines.append("New: " + s)
    for s in answer.get("summary_before") or []:
        lines.append("Now: " + s)
    scanned = answer.get("scanned", 0)
    lines.append("")
    lines.append(f"{scanned} player{'s' if scanned != 1 else ''} with ranked records"
                 + (" (more not read)" if answer.get("more") else "") + ": "
                 f"{answer.get('listed_before', 0)} listed now, {answer.get('listed_after', 0)} after; "
                 f"{answer.get('placing_before', 0)} placing now, {answer.get('placing_after', 0)} after.")

    def board(title, rows):
        lines.append("")
        lines.append(title)
        if not rows:
            lines.append("  (nobody)")
        for r in rows:
            extra = " · ".join(x for x in (r.get("tier"), r.get("title")) if x)
            lines.append(f"  {r.get('rank', 0):>3}. {r.get('name') or '?':<16} "
                         f"{r.get('level_text', ''):>14}  {r.get('wins', 0)}-{r.get('losses', 0)}"
                         + (f"  {extra}" if extra else ""))
    board("Top now:", answer.get("before") or [])
    board("Top after:", answer.get("after") or [])
    for label, key in (("Tiers now", "tiers_before"), ("Tiers after", "tiers_after")):
        tiers = answer.get(key) or {}
        if tiers:
            lines.append("")
            lines.append(label + ": " + ", ".join(f"{k} {n}" for k, n in
                                                  sorted(tiers.items(), key=lambda kv: -kv[1])))
    return "\n".join(lines)


# The tuning form: a row per field of the modules' schema, empty for the
# preset's value. The fields of one system show only for it.
RANKING_FORM_GROUPS = ("rating", "points", "placement", "leaderboard", "matching", "repeat")
RANKING_FORM_SCALARS = ("rank_by", "conservative_factor", "show_tier_as_title", "upset_margin")


def ranking_system(entry, describe):
    """The systems an entry's fields show for: elo or glicko2, and points
    when it tracks ladder points."""
    presets = (describe or {}).get("presets") or {}
    base = presets.get(entry.get("preset") or "classic_elo") or {}
    rating = entry.get("rating") if isinstance(entry.get("rating"), dict) else {}
    system = rating.get("system") or (base.get("rating") or {}).get("system") or "elo"
    points = entry.get("points", base.get("points"))
    out = {system}
    if isinstance(points, dict):
        out.add("points")
    return out


def preset_value(describe, preset, path):
    """A preset's value of a field ("rating.k_factor"), or None."""
    v = ((describe or {}).get("presets") or {}).get(preset or "classic_elo")
    for part in path.split("."):
        if not isinstance(v, dict):
            return None
        v = v.get(part)
    return v


def parse_field(field, text):
    """A form row's text as a field's value: (value, None), (None, None) for
    empty (the preset's), or (None, what is wrong)."""
    text = text.strip()
    if text == "":
        return None, None
    kind = field.get("kind")
    if kind in ("number", "whole"):
        try:
            v = float(text.replace(",", ""))
        except ValueError:
            return None, f"{field.get('label') or field['name']}: not a number"
        if kind == "whole" and not v.is_integer():
            return None, f"{field.get('label') or field['name']}: a whole number"
        lo, hi = field.get("min"), field.get("max")
        if (lo is not None and v < lo) or (hi is not None and v > hi):
            return None, (f"{field.get('label') or field['name']}: {number_text(v)} is not "
                          f"{number_text(lo)} to {number_text(hi)}")
        return (int(v) if v.is_integer() else v), None
    return text, None


# Files ----------------------------------------------------------------------

def read_env(path):
    """KEY=value lines, as the scripts read them (the last one wins)."""
    values = {}
    try:
        with open(path, encoding="utf-8") as f:
            for line in f:
                line = line.rstrip("\r\n")
                if "=" in line and not line.lstrip().startswith("#"):
                    key, value = line.split("=", 1)
                    values[key.strip()] = value
    except OSError:
        pass
    return values


def unquote(value):
    """A value as duckdns-update.sh reads it: no spaces or quotes around it."""
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "'\"":
        value = value[1:-1]
    return value


def write_file(path, text, mode):
    """Replaces a file in one step, with exactly this mode. The new file is
    made private first (mkstemp), so a secret is never readable by others."""
    fd, tmp = tempfile.mkstemp(dir=os.path.dirname(path), prefix=".server-control-")
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(text)
        os.chmod(tmp, mode)
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def update_env(path, updates):
    """Sets KEY=value lines in a settings file, keeping its other lines."""
    try:
        with open(path, encoding="utf-8") as f:
            lines = f.read().splitlines()
    except FileNotFoundError:
        lines = []
    out, done = [], set()
    for line in lines:
        key = (line.split("=", 1)[0].strip()
               if "=" in line and not line.lstrip().startswith("#") else None)
        if key in updates:
            if key not in done:  # one line per key: the scripts take the last
                out.append(f"{key}={updates[key]}")
                done.add(key)
        else:
            out.append(line)
    out += [f"{key}={value}" for key, value in updates.items() if key not in done]
    mode = stat.S_IMODE(os.stat(path).st_mode) if os.path.exists(path) else 0o644
    write_file(path, "\n".join(out) + "\n", mode)


def load_profiles(path):
    """An IKEMEN GO server profile file ({"default", "servers"}), or None."""
    try:
        with open(path, encoding="utf-8") as f:
            profiles = json.load(f)
        return profiles if isinstance(profiles.get("servers"), list) else None
    except (OSError, ValueError, AttributeError):
        return None


def find_profile(path, server_id=None):
    """The profile for this server in a profile file (ikemen-profile names it
    after the server's id), or the file's default one; None without either."""
    profiles = load_profiles(path)
    if not profiles:
        return None
    wanted = server_id if server_id is not None else profiles.get("default")
    for server in profiles["servers"]:
        if isinstance(server, dict) and server.get("id") == wanted:
            return server
    return None


def shared_profile_path(game_dir):
    return os.path.join(game_dir, "data", "online", "servers.json")


def kit_settings():
    return read_env(SETTINGS)


def kit_id():
    """KIT_ID names the services all the servers share: <kit>-caddy and
    <kit>-duckdns. add-server.sh sets it to the first server's id."""
    kid = kit_settings().get("KIT_ID", "")
    if kid:
        # As settings.sh: anything else is no id (the scripts refuse it).
        return kid if ID_RE.match(kid) else ""
    ids = server_ids()
    return ids[0] if ids else ""


def kit_title():
    kid = kit_id()
    return (kit_settings().get("TITLE", "").strip()
            or (f"{kid} servers" if kid else "Game servers"))


def server_ids():
    """The servers of this kit: servers/<id>.env, sorted."""
    ids = []
    for path in glob.glob(os.path.join(SERVERS_DIR, "*.env")):
        name = os.path.basename(path)[:-len(".env")]
        if ID_RE.match(name):
            ids.append(name)
    return sorted(ids)


def legacy_layout():
    """A kit from before servers/: settings.env names its one server. As in
    settings.sh: upgrade-kit.sh comments SERVER_ID out last, so an upgrade
    that stopped halfway (servers/ made already) goes on too."""
    return bool(kit_settings().get("SERVER_ID", "").strip())


def app_id_for(kid):
    """As install-services.sh names the launcher."""
    part = re.sub(r"[^A-Za-z0-9]", "_", kid) or "unset"
    return "local.IkemenServer." + ("s_" + part if part[0].isdigit() else part)


def matchmaker_servers():
    """The servers in config/servers.json, by id: their ports, console user,
    folder, own modules and levels. The file holds their keys too; only these
    fields are kept."""
    try:
        with open(MATCHMAKER_SERVERS, encoding="utf-8") as f:
            servers = json.load(f).get("servers", [])
    except (OSError, ValueError, AttributeError):
        return {}
    found = {}
    for s in servers if isinstance(servers, list) else []:
        if isinstance(s, dict) and s.get("id"):
            found[s["id"]] = {key: s.get(key) for key in
                              ("port", "console_port", "console_user", "data_dir", "title",
                               "extra_modules", "ikemen_levels")}
            args = s.get("extra_args")
            found[s["id"]]["extra_args"] = [str(a) for a in args if isinstance(a, str)] \
                if isinstance(args, list) else []
    return found


def site_files():
    return sorted(glob.glob(os.path.join(SITES_DIR, "*.caddy")))


def unit_elsewhere(unit):
    """As settings.sh: a unit file of that name that runs a program outside
    this folder (a timer: its service does), or no name at all (a KIT_ID
    that is no id). Every folder of the same user shares unit names."""
    if unit.startswith("-"):
        return True
    if unit.endswith(".timer"):
        unit = unit[:-len(".timer")] + ".service"
    try:
        with open(os.path.join(UNITS_DIR, unit), encoding="utf-8") as f:
            start = next((line[len("ExecStart="):] for line in f
                          if line.startswith("ExecStart=")), "")
    except OSError:
        return False
    return not start.startswith(HERE + "/")


def caddy_unit():
    return f"{kit_id()}-caddy.service"


def duckdns_unit():
    return f"{kit_id()}-duckdns.service"


def duckdns_timer():
    return f"{kit_id()}-duckdns.timer"


def duckdns_label(host):
    """The DuckDNS name in a public name (game.duckdns.org: game), or ""."""
    if host.endswith(".duckdns.org"):
        return host[:-len(".duckdns.org")].rsplit(".", 1)[-1]
    return ""


class Server:
    """One server of the kit: servers/<id>.env, its service, its files, and
    its ports in config/servers.json."""

    def __init__(self, server_id):
        self.id = server_id
        self.env_path = os.path.join(SERVERS_DIR, server_id + ".env")
        self.unit = f"{server_id}-server.service"
        self.host_profile = os.path.join(HOST_PROFILES_DIR, server_id + ".json")
        self.load()

    def load(self):
        env = read_env(self.env_path)
        self.saved = env
        self.title = env.get("TITLE", "").strip() or self.id
        self.game_dir = env.get("GAME_DIR", "")
        self.public_host = env.get("PUBLIC_HOST", "").strip()
        mm = matchmaker_servers().get(self.id, {})
        self.port = mm.get("port") or None
        self.console_port = mm.get("console_port") or None
        self.console_user = mm.get("console_user") or None
        self.extra_args = mm.get("extra_args") or []
        folder = mm.get("data_dir") or os.path.join("servers", self.id)
        if not os.path.isabs(folder):
            folder = os.path.join(HERE, "config", folder)
        self.data_dir = folder
        self.extra_modules = mm.get("extra_modules") or ""
        self.levels = mm.get("ikemen_levels") if isinstance(mm.get("ikemen_levels"), dict) else {}
        self.nakama_log = os.path.join(folder, "server.log")

    def settings(self):
        """The game folder, game id, build and region in use: servers/<id>.env's,
        else those the game folder's profile was made with, else the scripts'."""
        shared = find_profile(shared_profile_path(self.game_dir), self.id) or {}
        return {
            "GAME_DIR": self.game_dir,
            "GAME": self.saved.get("GAME") or shared.get("game") or self.id,
            "BUILD": self.saved.get("BUILD") or shared.get("build") or "",
            "REGION": self.saved.get("REGION") or shared.get("region") or "us-west",
        }

    def shared_profile(self):
        return find_profile(shared_profile_path(self.game_dir), self.id)

    def ranking_info(self):
        """What the Ranking dialog needs of the server, without its keys."""
        return {"id": self.id, "title": self.title, "port": self.port,
                "game_dir": self.game_dir, "extra_args": list(self.extra_args),
                "extra_modules": self.extra_modules, "data_dir": self.data_dir,
                "levels": self.levels, "game": self.settings()["GAME"]}

    def has_site(self):
        return os.path.exists(os.path.join(SITES_DIR, self.id + ".caddy"))


def caddy_https_port():
    try:
        with open(CADDYFILE, encoding="utf-8") as f:
            m = re.search(r"^\s*https_port\s+(\d+)", f.read(), re.M)
        return int(m.group(1)) if m else 443
    except OSError:
        return 443


def mask(text):
    for pattern, replacement in SECRET_PATTERNS:
        text = pattern.sub(replacement, text)
    return text


def tail(path, lines):
    try:
        with open(path, "rb") as f:
            f.seek(0, os.SEEK_END)
            size = f.tell()
            f.seek(max(0, size - 512 * 1024))
            data = f.read().decode("utf-8", "replace")
    except OSError as e:
        return f"Cannot read {path}: {e.strerror}"
    return "\n".join(data.splitlines()[-lines:])


# Commands -------------------------------------------------------------------

def run(argv, timeout=60):
    """Runs a command and returns (exit code, output); never raises."""
    try:
        p = subprocess.run(argv, capture_output=True, text=True, timeout=timeout,
                           stdin=subprocess.DEVNULL, cwd=HERE)
        return p.returncode, (p.stdout + p.stderr).strip()
    except subprocess.TimeoutExpired:
        return -1, f"{os.path.basename(argv[0])} did not finish in {timeout} s"
    except OSError as e:
        return -1, f"{argv[0]}: {e.strerror}"


def unit_states(names):
    """systemctl show for these units: {unit: {property: value}}."""
    props = ("Id,LoadState,ActiveState,SubState,Result,ActiveEnterTimestamp,ExecMainExitTimestamp,"
             "ExecMainStatus,UnitFileState,LastTriggerUSec")
    code, out = run(SYSTEMCTL + ["show", "--timestamp=unix", "-p", props, *names], timeout=15)
    units = {}
    for block in out.split("\n\n"):
        values = dict(line.split("=", 1) for line in block.splitlines() if "=" in line)
        if "Id" in values:
            units[values["Id"]] = values
    return units, (None if code == 0 else out)


def check_nakama(port):
    try:
        c = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
        c.request("GET", "/healthcheck")
        status = c.getresponse().status
        c.close()
        return status == 200, f"HTTP {status}"
    except OSError as e:
        return False, e.strerror or str(e)


def check_https(host, port):
    """Asks Caddy on this PC for a server's health under its public name,
    checking its certificate for that name as players' games do."""
    try:
        context = ssl.create_default_context()
        with socket.create_connection(("127.0.0.1", port), timeout=4) as raw:
            with context.wrap_socket(raw, server_hostname=host) as s:
                s.settimeout(4)
                s.sendall(f"GET /healthcheck HTTP/1.1\r\nHost: {host}\r\n"
                          "Connection: close\r\n\r\n".encode())
                answer = s.recv(256).decode("latin-1")
        status = answer.split(" ", 2)[1] if answer.startswith("HTTP/") else "?"
        return status == "200", f"HTTP {status}"
    except ssl.SSLCertVerificationError as e:
        return False, f"certificate: {e.verify_message}"
    except (OSError, IndexError) as e:
        return False, getattr(e, "strerror", None) or str(e)


def when(timestamp):
    """A systemd --timestamp=unix value ("@1762215574") for people."""
    try:
        seconds = int(timestamp.strip().lstrip("@").split()[0])
    except (ValueError, IndexError):
        return ""
    if seconds <= 0:
        return ""
    t, now = time.localtime(seconds), time.localtime()
    clock = time.strftime("%-I:%M %p", t)
    if (t.tm_year, t.tm_yday) == (now.tm_year, now.tm_yday):
        return clock
    return time.strftime("%a %b %-d, ", t) + clock


def describe(unit):
    """A unit's state for people: (ok, warning, error or off; words)."""
    active = unit.get("ActiveState", "")
    since = when(unit.get("ActiveEnterTimestamp", ""))
    if active == "active":
        return "ok", "Running" + (f" since {since}" if since else "")
    if active in ("activating", "reloading"):
        return "warning", "Starting…"
    if active == "deactivating":
        return "warning", "Stopping…"
    if active == "failed":
        return "error", f"Failed ({unit.get('Result', '?')}): see Logs"
    if unit.get("LoadState") == "not-found":
        return "off", "Not installed"
    if not active:
        return "error", "Unknown: systemctl did not report it"
    return "off", "Stopped"


def running(unit):
    return unit.get("ActiveState") in ("active", "activating", "reloading")


def in_background(work, done):
    """Runs work() in a thread, then done(its result) in the window's thread."""
    def finish(result):
        done(result)
        return False

    def thread():
        GLib.idle_add(finish, work())
    threading.Thread(target=thread, daemon=True).start()


# Widgets --------------------------------------------------------------------

STATE_ICONS = {"ok": "object-select-symbolic", "warning": "dialog-warning-symbolic",
               "error": "dialog-error-symbolic", "off": "media-playback-stop-symbolic"}
STATE_CSS = {"ok": "success", "warning": "warning", "error": "error", "off": "dim-label"}


def show_state(icon, state):
    icon.set_from_icon_name(STATE_ICONS[state])
    for css in STATE_CSS.values():
        icon.remove_css_class(css)
    icon.add_css_class(STATE_CSS[state])


def icon_button(icon, tooltip, callback, label=None):
    button = Gtk.Button(valign=Gtk.Align.CENTER, tooltip_text=tooltip)
    if label:
        button.set_child(Adw.ButtonContent(icon_name=icon, label=label))
    else:
        button.set_icon_name(icon)
        button.add_css_class("flat")
        button.update_property([Gtk.AccessibleProperty.LABEL], [tooltip])
    button.connect("clicked", lambda _b: callback())
    return button


class ServiceRow(Adw.ActionRow):
    """A service's state, with start, stop and restart buttons."""

    def __init__(self, title, on_start, on_stop, on_restart):
        super().__init__(title=title, subtitle="…")
        self.icon = Gtk.Image(icon_name="content-loading-symbolic")
        self.add_prefix(self.icon)
        self.start = icon_button("media-playback-start-symbolic", "Start", on_start)
        self.stop = icon_button("media-playback-stop-symbolic", "Stop", on_stop)
        self.restart = icon_button("view-refresh-symbolic", "Restart", on_restart)
        for button in (self.start, self.stop, self.restart):
            self.add_suffix(button)

    def show(self, state, text, is_running):
        """state: ok, warning, error or off."""
        show_state(self.icon, state)
        self.set_subtitle(text)
        self.start.set_visible(not is_running)
        self.stop.set_visible(is_running)
        self.restart.set_visible(is_running)

    def set_busy(self, busy):
        for button in (self.start, self.stop, self.restart):
            button.set_sensitive(not busy)


def info_row(title, subtitle="", copy_text=None, window=None):
    row = Adw.ActionRow(title=title, subtitle=subtitle)
    row.add_css_class("property")
    row.set_subtitle_selectable(True)
    if copy_text is not None:
        row.copy_button = icon_button("edit-copy-symbolic", f"Copy the {title.lower()}",
                                      lambda: window.copy(row.copy_value, f"{title} copied"))
        row.copy_value = copy_text
        row.add_suffix(row.copy_button)
    return row


class Dialogs:
    """What both windows show: toasts, questions, command output, and the
    dialog that adds a server. The window has self.toasts (Adw.ToastOverlay)."""

    def toast(self, text):
        toast = Adw.Toast.new(text)
        toast.set_timeout(4)
        self.toasts.add_toast(toast)

    def confirm(self, heading, body, action, on_yes, destructive=False):
        dialog = Adw.AlertDialog.new(heading, body)
        dialog.add_response("cancel", "Cancel")
        dialog.add_response("ok", action)
        dialog.set_response_appearance(
            "ok", Adw.ResponseAppearance.DESTRUCTIVE if destructive
            else Adw.ResponseAppearance.SUGGESTED)
        dialog.set_default_response("cancel" if destructive else "ok")
        dialog.set_close_response("cancel")
        dialog.connect("response", lambda _d, response: on_yes() if response == "ok" else None)
        dialog.present(self)

    def report(self, heading, text):
        """A dialog with a command's output."""
        dialog = Adw.AlertDialog.new(heading, None)
        view = Gtk.TextView(editable=False, monospace=True, wrap_mode=Gtk.WrapMode.WORD_CHAR,
                            top_margin=8, bottom_margin=8, left_margin=8, right_margin=8)
        view.get_buffer().set_text(mask(text) or "(no output)")
        scroll = Gtk.ScrolledWindow(child=view, min_content_height=160,
                                    max_content_height=360, propagate_natural_height=True)
        scroll.add_css_class("card")
        dialog.set_extra_child(scroll)
        dialog.add_response("close", "Close")
        dialog.present(self)

    def ask_add_server(self, on_added, game_dir=""):
        """Asks for a new server's id and settings, then runs add-server.sh;
        on_added(id) once it has worked."""
        dialog = Adw.AlertDialog.new(
            "Add a server",
            "A server of its own: its own accounts, matches and port. For another "
            "game, or for the same game with another build, region or community. The "
            "public name comes after, on the Public name page.")
        rows = Gtk.ListBox(selection_mode=Gtk.SelectionMode.NONE)
        rows.add_css_class("boxed-list")
        id_entry = Adw.EntryRow(title="Id: lowercase letters, digits and dashes, such as mygame")
        title_entry = Adw.EntryRow(title="Title, such as My Game Online")
        game_entry = Adw.EntryRow(title="Game id (empty: the id)")
        build_entry = Adw.EntryRow(title="Build, such as mygame-1.0")
        region_entry = Adw.EntryRow(title="Region (empty: us-west)")
        folder = {"path": game_dir}
        folder_row = Adw.ActionRow(title="Game folder",
                                   subtitle=esc(game_dir) if game_dir else "Not chosen yet")
        folder_row.set_subtitle_selectable(True)

        def choose():
            chooser = Gtk.FileDialog(title="The game folder you share")
            if os.path.isdir(folder["path"]):
                chooser.set_initial_folder(Gio.File.new_for_path(folder["path"]))

            def chosen(_chooser, result):
                try:
                    picked = chooser.select_folder_finish(result)
                except GLib.Error:
                    return  # cancelled
                path = picked.get_path() if picked else None
                if path and "\n" not in path and "\r" not in path:
                    folder["path"] = path
                    folder_row.set_subtitle(esc(path))
            chooser.select_folder(self, None, chosen)
        folder_row.add_suffix(icon_button("folder-open-symbolic", "Choose the game folder",
                                          choose, "Choose…"))
        for row in (id_entry, title_entry, folder_row, game_entry, build_entry, region_entry):
            rows.append(row)
        dialog.set_extra_child(rows)
        dialog.add_response("cancel", "Cancel")
        dialog.add_response("add", "Add")
        dialog.set_response_appearance("add", Adw.ResponseAppearance.SUGGESTED)
        dialog.set_default_response("add")
        dialog.set_close_response("cancel")
        taken = set(server_ids())

        def check(*_):
            sid = id_entry.get_text().strip()
            words = [e.get_text().strip() for e in (game_entry, build_entry, region_entry)]
            ok = (bool(ID_RE.match(sid)) and sid not in taken
                  and all(not w or WORD_RE.match(w) for w in words)
                  and "\n" not in title_entry.get_text())
            dialog.set_response_enabled("add", ok)
            if sid and not ID_RE.match(sid):
                id_entry.add_css_class("error")
            elif sid in taken:
                id_entry.add_css_class("error")
            else:
                id_entry.remove_css_class("error")
        for entry in (id_entry, title_entry, game_entry, build_entry, region_entry):
            entry.connect("changed", check)
        check()

        def response(_dialog, answer):
            if answer != "add":
                return
            sid = id_entry.get_text().strip()
            argv = [ADD_SERVER_SH, sid]
            for flag, value in (("--title", title_entry.get_text().strip()),
                                ("--game-dir", folder["path"]),
                                ("--game", game_entry.get_text().strip()),
                                ("--build", build_entry.get_text().strip()),
                                ("--region", region_entry.get_text().strip())):
                if value:
                    argv += [flag, value]
            self.toast(f"Adding {sid}…")

            def done(result):
                code, out = result
                if code != 0:
                    self.report(f"Could not add the server {sid}", out)
                else:
                    self.toast(f"Added the server {sid}")
                    on_added(sid)
            # Its first start makes its database: give the program the time.
            in_background(lambda: run(argv, timeout=300), done)
        dialog.connect("response", response)
        dialog.present(self)


# The window -----------------------------------------------------------------

def title_conditions_text(t):
    """A title's conditions in words: "top 10 · 100 wins · kept"."""
    words = {"top": "top {}", "min_wins": "{} wins", "min_sets": "{} sets",
             "min_level": "level {}+", "min_peak_level": "peak level {}+",
             "min_streak": "streak {}", "min_best_streak": "best streak {}",
             "min_upsets": "{} upsets", "min_best_upset": "an upset of {}",
             "min_opponents": "{} opponents", "min_win_rate": "{}% wins",
             "max_idle_days": "played within {} days", "min_tier": "tier {}+"}
    parts = [w.format(number_text(t[k])) for k, w in words.items() if k in t]
    if t.get("keep"):
        parts.append("kept for good")
    if t.get("hidden"):
        parts.append("hidden")
    return " · ".join(parts) or "no conditions"


class RankingDialog(Adw.Dialog):
    """The Ranking dialog of one server: a preset, the levels, tiers, titles
    and the tuning form from the modules' schema; Advanced (JSON), Check,
    Preview and Save. It edits the default entry; games of their own stay
    as they are (Advanced shows them)."""

    def __init__(self, win, server, value, tool, modules, describe):
        super().__init__(title=f"Ranking of {server['title']}", content_width=660,
                         content_height=760)
        self.win, self.server, self.value = win, server, value
        self.tool, self.modules, self.describe = tool, modules, describe
        self.entry = json.loads(json.dumps(value.get("default") or {}))
        self.titles = [dict(t) for t in self.entry.get("titles") or [] if isinstance(t, dict)]
        self.fields = {}
        self.preset_keys = [k for k, _ in RANKING_PRESETS]
        self.original_preset = self.entry.get("preset") or "classic_elo"
        self.texts = []

        page = Adw.PreferencesPage()
        intro = Adw.PreferencesGroup(description=esc(
            "Only you set these: players cannot change how ranked play is rated. Saved to "
            f"ranking/{server['id']}.yml and given to the server's Nakama, which takes them at "
            "its next start. An empty field keeps the preset's value. Changing the rating "
            "system, the start rating or the scale, or turning ladder points on, needs a reset "
            "of the ranked data (Preview says so)."))
        notes = []
        if modules is None:
            notes.append("This server's modules are older than the ranking settings: they "
                         "ignore what you save here until they are updated.")
        if not tool:
            notes.append("No game build in the server's game folder knows the ranking tools, "
                         "so the tuning form and the full check are missing: Advanced (JSON) "
                         "still edits everything.")
        if isinstance(value.get("games"), dict) and value["games"]:
            n = len(value["games"])
            notes.append(f"{n} game{' has' if n == 1 else 's have'} settings of "
                         f"{'its' if n == 1 else 'their'} own: Advanced (JSON) shows them.")
        for n in notes:
            intro.add(Adw.ActionRow(title=esc(n), css_classes=["property"]))
        page.add(intro)

        base = Adw.PreferencesGroup(title="Rating")
        self.preset_row = Adw.ComboRow(title="Preset", model=Gtk.StringList.new(
            [name for _, name in RANKING_PRESETS]))
        if self.original_preset in self.preset_keys:
            self.preset_row.set_selected(self.preset_keys.index(self.original_preset))
        self.preset_row.connect("notify::selected", lambda *_: self.preset_changed())
        base.add(self.preset_row)
        page.add(base)

        levels = Adw.PreferencesGroup(
            title="Levels", description="What players see for their rating, such as Power "
                                        "level 9,001. Empty start and top: the plain ratings.")
        lv = self.entry.get("levels") if isinstance(self.entry.get("levels"), dict) else {}
        self.label_row = Adw.EntryRow(title="Label (empty: the preset's)")
        self.label_row.set_text(str(lv.get("label", "")))
        self.start_row = Adw.EntryRow(title="Level of a new player")
        self.start_row.set_text(number_text(lv["start"]).replace(",", "") if "start" in lv else "")
        self.top_row = Adw.EntryRow(title="Level 1000 rating points higher")
        self.top_row.set_text(number_text(lv["top"]).replace(",", "") if "top" in lv else "")
        for row in (self.label_row, self.start_row, self.top_row):
            levels.add(row)
        page.add(levels)

        tiers = Adw.PreferencesGroup(
            title="Tiers", description="Skill tiers with divisions (Gold II). Metal tiers: "
                                       "Bronze to Master, by points under ladder points.")
        self.tier_keys = [k for k, _ in RANKING_TIERS]
        names = [n for _, n in RANKING_TIERS]
        current = self.tier_choice()
        if current == "custom":
            self.tier_keys.append("custom")
            names.append("Tiers of its own (Advanced)")
        self.tiers_row = Adw.ComboRow(title="Tiers", model=Gtk.StringList.new(names))
        self.tiers_row.set_selected(self.tier_keys.index(current))
        tiers.add(self.tiers_row)
        page.add(tiers)

        self.titles_group = Adw.PreferencesGroup(
            title="Titles", description="Hardest first: a player shows the first they hold.")
        self.titles_group.set_header_suffix(icon_button(
            "list-add-symbolic", "Add a title", lambda: self.edit_title(None), "Add"))
        self.title_rows = []
        page.add(self.titles_group)
        self.show_titles()

        tuning = Adw.PreferencesGroup(title="Tuning", description="The modules' own fields "
                                      "and ranges. Fields of another rating system are hidden.")
        if describe is None:
            tuning.add(Adw.ActionRow(title="Not available", subtitle=esc(
                "It needs a game build with -server-describe-ranking and the server's "
                "modules. Use Advanced (JSON).")))
        else:
            schema = {f["name"]: f for f in describe.get("schema", [])}
            for group in RANKING_FORM_GROUPS:
                f = schema.get(group)
                if not f:
                    continue
                expander = Adw.ExpanderRow(title=esc(f.get("label") or group),
                                           subtitle=esc(f.get("help") or ""))
                for sub in f.get("fields") or []:
                    expander.add_row(self.field_row(f"{group}.{sub['name']}", sub))
                self.fields[group] = (f, expander)
                tuning.add(expander)
            other = Adw.ExpanderRow(title="Other", subtitle="The score, the upset margin, the "
                                                            "tier as a title")
            for name in RANKING_FORM_SCALARS:
                if name in schema:
                    other.add_row(self.field_row(name, schema[name]))
            tuning.add(other)
        page.add(tuning)
        self.preset_changed()

        buttons = Gtk.Box(spacing=6, margin_top=6, margin_bottom=6, margin_start=12,
                          margin_end=12, homogeneous=True)
        for label, tip, callback in (
                ("Advanced…", "Edit the whole value as JSON", self.advanced),
                ("Check", "What the server will log with these settings", self.check),
                ("Preview", "The running server's leaderboard now and with these settings",
                 self.preview)):
            b = Gtk.Button(label=label, tooltip_text=tip)
            b.connect("clicked", lambda _b, c=callback: c())
            buttons.append(b)
        save = Gtk.Button(label="Save", css_classes=["suggested-action"])
        save.connect("clicked", lambda _b: self.save())
        buttons.append(save)
        view = Adw.ToolbarView()
        view.add_top_bar(Adw.HeaderBar())
        view.set_content(page)
        view.add_bottom_bar(buttons)
        self.set_child(view)

    # The form ---------------------------------------------------------------

    def preset(self):
        i = self.preset_row.get_selected()
        return self.preset_keys[i] if 0 <= i < len(self.preset_keys) else "classic_elo"

    def tier_choice(self):
        t = self.entry.get("tiers", None)
        if "tiers" not in self.entry:
            return "preset"
        if t is False:
            return "none"
        if isinstance(t, dict) and len(t) == 1 and t.get("preset") in ("metals", "metals_points"):
            return "metals"
        return "custom"

    def field_row(self, path, f):
        label = f.get("label") or f["name"]
        obj, _, name = path.rpartition(".")
        current = self.entry.get(obj) if obj else self.entry
        current = current.get(name) if isinstance(current, dict) else None
        if f.get("kind") in ("bool", "enum"):
            options = ["true", "false"] if f["kind"] == "bool" else list(f.get("values") or [])
            words = ["On", "Off"] if f["kind"] == "bool" else options
            row = Adw.ComboRow(title=label, use_markup=False,
                               model=Gtk.StringList.new(["The preset's"] + words))
            value = (("true" if current else "false") if isinstance(current, bool)
                     else current)
            row.set_selected(options.index(value) + 1 if value in options else 0)
            row.options = options
        else:
            row = Adw.EntryRow(use_markup=False)
            if current is not None and not isinstance(current, (dict, list, bool)):
                row.set_text(number_text(current).replace(",", "") if f.get("kind") in
                             ("number", "whole") else str(current))
        row.set_tooltip_text(f.get("help") or "")
        row.field, row.path = f, path
        self.fields[path] = (f, row)
        return row

    def preset_changed(self):
        """Shows the fields of the chosen system, with the preset's values."""
        entry = dict(self.entry, preset=self.preset())
        systems = ranking_system(entry, self.describe)
        for path, (f, row) in self.fields.items():
            only = f.get("only")
            row.set_visible(only is None or only in systems)
            if "." not in path and f.get("kind") == "object":
                continue
            pv = preset_value(self.describe, self.preset(), path)
            label = f.get("label") or f["name"]
            if isinstance(row, Adw.ComboRow):
                shown = "none" if pv is None else ("on" if pv is True else "off" if pv is False
                                                   else str(pv))
                row.set_subtitle(f"The preset's: {shown}")
                continue
            rng = ""
            if f.get("min") is not None and f.get("max") is not None:
                rng = f"{number_text(f['min'])} to {number_text(f['max'])}; "
            shown = "none" if pv is None else number_text(pv) if isinstance(pv, (int, float)) else pv
            row.set_title(f"{label} ({rng}preset {shown})")

    def show_titles(self):
        for row in self.title_rows:
            self.titles_group.remove(row)
        self.title_rows = []
        if not self.titles:
            row = Adw.ActionRow(title="No titles")
            self.titles_group.add(row)
            self.title_rows.append(row)
        for i, t in enumerate(self.titles):
            row = Adw.ActionRow(title=esc(str(t.get("name", "?"))),
                                subtitle=esc(title_conditions_text(t)))
            if i > 0:
                row.add_suffix(icon_button("go-up-symbolic", "Move up (harder)",
                                           lambda i=i: self.move_title(i)))
            row.add_suffix(icon_button("document-edit-symbolic", "Edit",
                                       lambda i=i: self.edit_title(i)))
            row.add_suffix(icon_button("user-trash-symbolic", "Remove",
                                       lambda i=i: self.remove_title(i)))
            self.titles_group.add(row)
            self.title_rows.append(row)

    def move_title(self, i):
        self.titles[i - 1], self.titles[i] = self.titles[i], self.titles[i - 1]
        self.show_titles()

    def remove_title(self, i):
        del self.titles[i]
        self.show_titles()

    def edit_title(self, i):
        """A title's name, rank, wins and sets; its other conditions (Advanced)
        stay."""
        t = dict(self.titles[i]) if i is not None else {}
        dialog = Adw.AlertDialog.new("Title" if i is None else f"Title “{t.get('name', '')}”",
                                     "A player holds it while they meet every condition. "
                                     "Other conditions (streaks, upsets, tiers, kept for good) "
                                     "are in Advanced (JSON).")
        rows = Gtk.ListBox(selection_mode=Gtk.SelectionMode.NONE, css_classes=["boxed-list"])
        name = Adw.EntryRow(title="Name (1 to 32 characters)")
        name.set_text(str(t.get("name", "")))
        spins = {}
        for key, label, hi in (("top", "Leaderboard top places (0: any)", 1000),
                               ("min_wins", "Ranked set wins (0: any)", 1000000),
                               ("min_sets", "Ranked sets played (0: any)", 1000000)):
            spin = Adw.SpinRow.new_with_range(0, hi, 1)
            spin.set_title(label)
            spin.set_value(int(t.get(key) or 0))
            spins[key] = spin
        rows.append(name)
        for spin in spins.values():
            rows.append(spin)
        dialog.set_extra_child(rows)
        dialog.add_response("cancel", "Cancel")
        dialog.add_response("ok", "OK")
        dialog.set_response_appearance("ok", Adw.ResponseAppearance.SUGGESTED)
        dialog.set_close_response("cancel")

        def response(_d, answer):
            if answer != "ok":
                return
            text = name.get_text().strip()
            if not 1 <= len(text) <= 32 or any(ord(c) < 32 or 127 <= ord(c) <= 159 for c in text):
                self.win.toast("A title has 1 to 32 characters, none of them a control character")
                return
            t["name"] = text
            for key, spin in spins.items():
                n = int(spin.get_value())
                if n > 0:
                    t[key] = n
                else:
                    t.pop(key, None)
            if not any(k.startswith("min_") or k in ("top", "max_idle_days") for k in t):
                self.win.toast("A title needs at least one condition")
                return
            if i is None:
                self.titles.append(t)
            else:
                self.titles[i] = t
            self.show_titles()
        dialog.connect("response", response)
        dialog.present(self)

    def collect(self):
        """The whole ranking value of the form: (value, problems)."""
        entry = json.loads(json.dumps(self.entry))
        problems = []
        preset = self.preset()
        if preset != self.original_preset or "preset" in entry:
            entry["preset"] = preset
        lv = dict(entry["levels"]) if isinstance(entry.get("levels"), dict) else {}
        label = self.label_row.get_text().strip()
        if label:
            lv["label"] = label
        else:
            lv.pop("label", None)
        start_text, top_text = self.start_row.get_text().strip(), self.top_row.get_text().strip()
        if start_text or top_text:
            try:
                start, top = float(start_text.replace(",", "")), float(top_text.replace(",", ""))
                if not 1 <= start < top <= 9e15:
                    raise ValueError
                lv["start"] = int(start) if start.is_integer() else start
                lv["top"] = int(top) if top.is_integer() else top
            except ValueError:
                problems.append("Levels: give both the level of a new player (at least 1) and "
                                "a higher one, at most 9e15, or neither")
        else:
            lv.pop("start", None)
            lv.pop("top", None)
        if lv:
            entry["levels"] = lv
        else:
            entry.pop("levels", None)
        choice = self.tier_keys[self.tiers_row.get_selected()]
        presets = (self.describe or {}).get("presets") or {}
        preset_tiers = (presets.get(preset) or {}).get("tiers") if presets else (
            {"preset": "metals_points"} if preset == "ladder_points" else None)
        by_points = entry.get("rank_by", (presets.get(preset) or {}).get("rank_by")) == "points" \
            or preset == "ladder_points"
        if choice == "preset":
            entry.pop("tiers", None)
        elif choice == "none":
            if preset_tiers:
                entry["tiers"] = False
            else:
                entry.pop("tiers", None)
        elif choice == "metals":
            if preset == "ladder_points":
                entry.pop("tiers", None)
            else:
                entry["tiers"] = {"preset": "metals_points" if by_points else "metals"}
        if self.titles:
            entry["titles"] = self.titles
        elif "titles" in entry:
            entry["titles"] = []
        for path, (f, row) in self.fields.items():
            if "." not in path and f.get("kind") == "object":
                continue
            if not row.get_visible():
                continue
            if isinstance(row, Adw.ComboRow):
                i = row.get_selected()
                v = None if i == 0 else row.options[i - 1]
                if f.get("kind") == "bool" and v is not None:
                    v = v == "true"
            else:
                v, problem = parse_field(f, row.get_text())
                if problem:
                    problems.append(problem)
                    continue
            obj, _, name = path.rpartition(".")
            target = entry
            if obj:
                target = entry.get(obj) if isinstance(entry.get(obj), dict) else {}
            if v is None:
                target.pop(name, None)
            else:
                target[name] = v
            if obj:
                if target:
                    entry[obj] = target
                else:
                    entry.pop(obj, None)
        value = dict(self.value)
        value["default"] = entry
        return value, problems

    # The buttons ------------------------------------------------------------

    def advanced(self):
        """The whole value as JSON, games of their own included; Apply opens
        the form again with it."""
        value, _problems = self.collect()
        dialog = Adw.Dialog(title="Ranking settings as JSON", content_width=760,
                            content_height=640)
        intro = Gtk.Label(wrap=True, xalign=0, margin_start=12, margin_end=12, margin_top=6,
                          label="The whole IKEMEN_RANKING value: {\"default\": {...}, \"games\": "
                                "{\"<game id>\": {...}}}. The fields are in the fork's "
                                "nakama/README.md, Ranking settings.")
        view = Gtk.TextView(monospace=True, wrap_mode=Gtk.WrapMode.WORD_CHAR, top_margin=8,
                            bottom_margin=8, left_margin=8, right_margin=8)
        view.get_buffer().set_text(json.dumps(value, indent=2, ensure_ascii=False))
        scroll = Gtk.ScrolledWindow(child=view, vexpand=True, margin_start=12, margin_end=12,
                                    margin_top=6, css_classes=["card"])
        content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        content.append(intro)
        content.append(scroll)
        buttons = Gtk.Box(spacing=6, margin_top=6, margin_bottom=6, margin_start=12,
                          margin_end=12, homogeneous=True)
        cancel = Gtk.Button(label="Cancel")
        cancel.connect("clicked", lambda _b: dialog.close())
        apply = Gtk.Button(label="Apply", css_classes=["suggested-action"])

        def applied(_b):
            buf = view.get_buffer()
            if self.apply_advanced(buf.get_text(buf.get_start_iter(), buf.get_end_iter(), False)):
                dialog.close()
        apply.connect("clicked", applied)
        buttons.append(cancel)
        buttons.append(apply)
        box = Adw.ToolbarView()
        box.add_top_bar(Adw.HeaderBar())
        box.set_content(content)
        box.add_bottom_bar(buttons)
        dialog.set_child(box)
        dialog.present(self)
        self.advanced_dialog = dialog
        self.advanced_view = view

    def apply_advanced(self, text):
        """Opens the form again with the JSON text; False when it is not a
        JSON object."""
        try:
            parsed = json.loads(text)
        except ValueError as e:
            self.win.toast(f"Not JSON: {e}")
            return False
        if not isinstance(parsed, dict):
            self.win.toast("The settings are a JSON object")
            return False
        self.close()
        self.win.ask_ranking(self.server["id"], parsed)
        return True

    def check(self):
        value, problems = self.collect()
        if problems:
            self.win.report("Fix these first", "\n".join(problems))
            return

        def done(result):
            ok, text, full = result
            heading = ("No problems" if ok else "Problems found") if full else (
                "Only the shape was checked: " + ("no problems" if ok else "problems found"))
            self.show_text(heading, text)
        in_background(lambda: check_ranking(self.tool, self.modules, value, self.describe), done)

    def preview(self):
        value, problems = self.collect()
        if problems:
            self.win.report("Fix these first", "\n".join(problems))
            return
        s = self.server
        game = self.preview_game()

        def work():
            return preview_ranking(s["port"], server_secret(s["id"], "http_key"), game, value)

        def done(result):
            answer, problem = result
            if problem:
                self.show_text("No preview", problem)
            else:
                self.show_text(f"Preview of {game} on {s['title']}", preview_text(answer))
        in_background(work, done)

    def show_text(self, heading, text):
        """A wide dialog with a check's or a preview's text."""
        self.texts.append((heading, text))
        dialog = Adw.Dialog(title=heading, content_width=860, content_height=680)
        view = Gtk.TextView(editable=False, monospace=True, wrap_mode=Gtk.WrapMode.WORD_CHAR,
                            top_margin=12, bottom_margin=12, left_margin=12, right_margin=12)
        view.get_buffer().set_text(mask(text) or "(no output)")
        box = Adw.ToolbarView()
        box.add_top_bar(Adw.HeaderBar())
        box.set_content(Gtk.ScrolledWindow(child=view, vexpand=True))
        dialog.set_child(box)
        dialog.present(self)
        self.text_dialog = dialog
        return dialog

    def preview_game(self):
        return self.server.get("game") or self.server["id"]

    def save(self):
        value, problems = self.collect()
        if problems:
            self.win.report("Fix these first", "\n".join(problems))
            return
        self.close()
        self.win.save_ranking(self.server, value)


class Window(Dialogs, Adw.ApplicationWindow):
    def __init__(self, app, select=None):
        super().__init__(application=app, title=kit_title(), default_width=780,
                         default_height=760)
        self.set_size_request(360, 400)
        self.refreshing = False
        self.refresh_again = False
        self.units = {}
        self.server_running = False
        self.server = None
        self.ids = []
        self.server_rows = {}
        self.choice_syncing = False

        self.toasts = Adw.ToastOverlay()
        self.stack = Adw.ViewStack()
        self.toasts.set_child(self.stack)
        header = Adw.HeaderBar()
        switcher = Adw.ViewSwitcher(stack=self.stack, policy=Adw.ViewSwitcherPolicy.WIDE)
        header.set_title_widget(switcher)
        # Which server the pages are for.
        self.server_names = Gtk.StringList()
        self.server_choice = Gtk.DropDown(model=self.server_names, valign=Gtk.Align.CENTER,
                                          tooltip_text="The server these pages are for")
        self.server_choice.update_property([Gtk.AccessibleProperty.LABEL], ["Server"])
        self.server_choice.connect("notify::selected", lambda *_: self.server_chosen())
        header.pack_start(self.server_choice)
        menu = Gio.Menu()
        menu.append("Add server…", "win.add-server")
        menu.append("Remove server…", "win.remove-server")
        header.pack_end(Gtk.MenuButton(icon_name="open-menu-symbolic", menu_model=menu,
                                       primary=True, tooltip_text="Servers"))
        for name, callback in (("add-server", self.add_server),
                               ("remove-server", self.ask_remove_server)):
            action = Gio.SimpleAction.new(name, None)
            action.connect("activate", lambda *_a, c=callback: c())
            self.add_action(action)
        bottom = Adw.ViewSwitcherBar(stack=self.stack)
        view = Adw.ToolbarView()
        view.add_top_bar(header)
        view.set_content(self.toasts)
        view.add_bottom_bar(bottom)
        self.set_content(view)
        # Narrow windows move the page buttons to the bottom.
        narrow = Adw.Breakpoint.new(Adw.BreakpointCondition.parse("max-width: 560sp"))
        no_widget = GObject.Value(Gtk.Widget)
        no_widget.set_object(None)
        narrow.add_setter(header, "title-widget", no_widget)
        narrow.add_setter(bottom, "reveal", True)
        self.add_breakpoint(narrow)

        self.stack.add_titled_with_icon(self.server_page(), "server", "Server",
                                        "network-server-symbolic")
        self.stack.add_titled_with_icon(self.public_page(), "public", "Public name",
                                        "network-workgroup-symbolic")
        self.stack.add_titled_with_icon(self.play_page(), "play", "Play on this PC",
                                        "input-gaming-symbolic")
        self.stack.add_titled_with_icon(self.logs_page(), "logs", "Logs",
                                        "utilities-terminal-symbolic")
        page = os.environ.get("SERVER_KIT_PAGE")
        if page:
            self.stack.set_visible_child_name(page)
        self.stack.connect("notify::visible-child-name", lambda *_: self.page_changed())

        self.reload_servers(select)
        GLib.timeout_add_seconds(4, self.tick)

    # Helpers ---------------------------------------------------------------

    def copy(self, text, what):
        Gdk.Display.get_default().get_clipboard().set(text)
        self.toast(what)

    def command(self, argv, done, busy=None, timeout=120):
        """Runs a command in the background; done(code, output) afterwards."""
        if busy:
            busy(True)

        def finished(result):
            if busy:
                busy(False)
            done(*result)
            self.refresh()
        in_background(lambda: run(argv, timeout), finished)

    # The servers -------------------------------------------------------------

    def reload_servers(self, select=None):
        """Reads servers/ again: the server list, the switcher, and the server
        the pages show (select, else the one shown, else the first)."""
        ids = server_ids()
        if not ids:
            self.get_application().show_setup()
            self.close()
            return
        current = self.server.id if self.server else None
        wanted = select if select in ids else current if current in ids else ids[0]
        servers = {sid: Server(sid) for sid in ids}
        titles = [servers[sid].title for sid in ids]
        names = [t if titles.count(t) == 1 and t != sid else
                 (sid if t == sid else f"{t} ({sid})") for sid, t in zip(ids, titles)]
        self.ids = ids
        self.choice_syncing = True
        self.server_names.splice(0, self.server_names.get_n_items(), names)
        self.server_choice.set_selected(ids.index(wanted))
        self.choice_syncing = False
        self.rebuild_server_rows(servers)
        if wanted != current:
            self.select_server(wanted)
        else:
            self.server.load()
            self.show_server()

    def server_chosen(self):
        if self.choice_syncing:
            return
        index = self.server_choice.get_selected()
        if 0 <= index < len(self.ids) and (not self.server or self.ids[index] != self.server.id):
            self.select_server(self.ids[index])

    def select_server(self, sid):
        self.server = Server(sid)
        if sid in self.ids and self.server_choice.get_selected() != self.ids.index(sid):
            self.choice_syncing = True
            self.server_choice.set_selected(self.ids.index(sid))
            self.choice_syncing = False
        for row_id, (_row, _icon, check) in self.server_rows.items():
            check.set_visible(row_id == sid)
        self.show_server()
        self.load_settings()
        self.load_console()
        if self.stack.get_visible_child_name() == "logs":
            self.log_view.get_buffer().set_text("")
            self.load_log()
        self.refresh()

    def show_server(self):
        """The selected server's names on the pages."""
        s = self.server
        self.this_server.set_title(esc(s.title))
        self.this_server.set_description(
            f"Server {s.id}: Nakama and its database"
            + (f", on port {s.port}" if s.port else "")
            + ". It runs in the background, also with this window closed.")
        self.name_group.set_title(esc(f"Public name of {s.title}"))
        self.profile_row.set_title(f"This PC's profile (host-profiles/{s.id}.json)")
        self.show_ranked()
        self.show_ranking()

    def show_ranked(self):
        s = self.server
        rules = read_ranked_rules(s.id)
        text = ranked_summary(rules)
        if rules is not None and not has_config(s.extra_args, ranked_rules_path(s.id)):
            text += " · not given to its Nakama yet: Edit… and Save"
        self.ranked_row.set_subtitle(esc(text))

    def ask_ranked_rules(self):
        """Ranked rules: the set length and the rules of every ranked match of
        the server shown, which players cannot change."""
        s = self.server
        current = read_ranked_rules(s.id) or clamp_ranked_rules({})
        dialog = Adw.AlertDialog.new(
            f"Ranked rules of {s.title}",
            "Only you set these: players' own options never change ranked play. "
            "Quick matches, lobbies and Host/Join keep their host's rules. Saved to "
            f"ranked-rules/{s.id}.yml and given to the server's Nakama, which takes them "
            "at its next start.")
        rows = Gtk.ListBox(selection_mode=Gtk.SelectionMode.NONE)
        rows.add_css_class("boxed-list")
        widgets = {}
        for key, label, kind, low, high, _default in RANKED_FIELDS:
            if kind == "bool":
                row = Adw.SwitchRow(title=label, active=current[key])
            else:
                row = Adw.SpinRow.new_with_range(low, high, 2 if key == "best_of" else 1)
                row.set_title(label)
                row.set_value(current[key])
            widgets[key] = row
            rows.append(row)
        dialog.set_extra_child(Gtk.ScrolledWindow(child=rows, min_content_height=320,
                                                  max_content_height=520,
                                                  propagate_natural_height=True))
        dialog.add_response("cancel", "Cancel")
        dialog.add_response("defaults", "Built-in rules")
        dialog.add_response("save", "Save")
        dialog.set_response_appearance("save", Adw.ResponseAppearance.SUGGESTED)
        dialog.set_default_response("save")
        dialog.set_close_response("cancel")

        def response(_dialog, answer):
            if answer == "defaults":
                self.save_ranked_rules(s, clamp_ranked_rules({}))
            elif answer == "save":
                self.save_ranked_rules(s, clamp_ranked_rules({
                    key: widgets[key].get_active() if kind == "bool"
                    else int(widgets[key].get_value())
                    for key, _label, kind, *_ in RANKED_FIELDS}))
        dialog.connect("response", response)
        dialog.present(self)
        return dialog

    def save_ranked_rules(self, s, rules):
        """Writes ranked-rules/<id>.yml and, when the server's Nakama does not
        read it yet, adds it to its arguments (server.sh set); then offers to
        restart a running server."""
        path = ranked_rules_path(s.id)
        args = s.extra_args if has_config(s.extra_args, path) else args_with_config(
            s.extra_args, path)

        def work():
            try:
                os.makedirs(RANKED_DIR, exist_ok=True)
                write_file(path, ranked_rules_text(s.id, rules), 0o644)
            except OSError as e:
                return 1, f"Could not write ranked-rules/{s.id}.yml: {e}"
            if args != s.extra_args:
                return run([SERVER_SH, "set", s.id] + [f"--nakama-arg={a}" for a in args], 60)
            return 0, ""

        def done(result):
            code, out = result
            if self.server is s or (self.server and self.server.id == s.id):
                self.server.load()
                self.show_ranked()
            if code != 0:
                self.report(f"Saving the ranked rules of {s.id} did not fully work", out)
            elif self.server_row.restart.get_visible() and self.server.id == s.id:
                self.confirm(
                    f"Restart {s.title} now?",
                    "Its Nakama reads the ranked rules when it starts. Restarting disconnects "
                    "its players online now for a few seconds; Later keeps the old rules until "
                    "the next start.",
                    "Restart", lambda: self.service("restart", s.unit, self.server_row))
            else:
                self.toast(f"Saved the ranked rules of {s.title}: it takes them when it starts")
        in_background(work, done)

    def show_ranking(self):
        s = self.server
        info = s.ranking_info()
        path = ranking_path(s.id)
        value = env_value(path, RANKING_ENV) if os.path.exists(path) else None
        text = ranking_summary(value)
        if ranking_modules(info) is None:
            text += " · its modules are older than the ranking settings"
        elif value is not None and not has_config(s.extra_args, path):
            text += " · not given to its Nakama yet: Edit… and Save"
        self.ranking_row.set_subtitle(esc(text))

    def ask_ranking(self, sid=None, value=None):
        """Ranking: how ranked sets change the ratings of the server shown, and
        the levels, tiers and titles its players see (RankingDialog)."""
        s = self.server
        if s is None or (sid is not None and sid != s.id):
            return
        info = s.ranking_info()
        value = ranking_whole(value if value is not None else current_ranking(info))
        modules = ranking_modules(info)
        tool = ranking_tool(s.game_dir)

        def loaded(describe):
            dialog = RankingDialog(self, info, value, tool, modules, describe)
            dialog.present(self)
            self.ranking_dialog = dialog
        in_background(lambda: describe_ranking(tool, modules), loaded)

    def save_ranking(self, info, value):
        """Writes ranking/<id>.yml (with the other values it held) and, when the
        server's Nakama does not read it yet, adds it to its arguments
        (server.sh set); then offers to restart a running server."""
        sid = info["id"]
        path = ranking_path(sid)
        args = info["extra_args"] if has_config(info["extra_args"], path) else args_with_config(
            info["extra_args"], path)

        def work():
            try:
                os.makedirs(RANKING_DIR, exist_ok=True)
                write_file(path, ranking_text(sid, value, other_env_items(path, RANKING_ENV)), 0o644)
            except OSError as e:
                return 1, f"Could not write ranking/{sid}.yml: {e}"
            if args != info["extra_args"]:
                return run([SERVER_SH, "set", sid] + [f"--nakama-arg={a}" for a in args], 60)
            return 0, ""

        def done(result):
            code, out = result
            if self.server and self.server.id == sid:
                self.server.load()
                self.show_ranking()
            if code != 0:
                self.report(f"Saving the ranking of {sid} did not fully work", out)
            elif self.server_row.restart.get_visible() and self.server.id == sid:
                self.confirm(
                    f"Restart {info['title']} now?",
                    "Its Nakama reads the ranking settings when it starts. Restarting disconnects "
                    "its players online now for a few seconds; Later keeps the old settings until "
                    "the next start.",
                    "Restart", lambda: self.service("restart", self.server.unit, self.server_row))
            else:
                self.toast(f"Saved the ranking of {info['title']}: it takes it when it starts")
        in_background(work, done)

    def rebuild_server_rows(self, servers):
        if list(self.server_rows) == list(servers) and all(
                self.server_rows[sid][0].get_title() == esc(s.title) for sid, s in servers.items()):
            return
        for row, _icon, _check in self.server_rows.values():
            self.all_servers.remove(row)
        self.server_rows = {}
        for sid, s in servers.items():
            row = Adw.ActionRow(title=esc(s.title), subtitle=sid, activatable=True)
            icon = Gtk.Image(icon_name="content-loading-symbolic")
            row.add_prefix(icon)
            check = Gtk.Image(icon_name="object-select-symbolic",
                              tooltip_text="Shown on these pages")
            check.set_visible(self.server is not None and sid == self.server.id)
            row.add_suffix(check)
            row.connect("activated", lambda _r, i=sid: self.select_server(i))
            self.all_servers.add(row)
            self.server_rows[sid] = (row, icon, check)

    def add_server(self):
        self.ask_add_server(lambda sid: self.reload_servers(sid),
                            self.server.game_dir if self.server else "")

    def ask_remove_server(self):
        s = self.server
        if not s:
            return
        dialog = Adw.AlertDialog.new(
            f"Remove the server {s.title}?",
            f"This stops {s.id} and removes its service, its public name in Caddy, its "
            "profile in the game folder's data/online/servers.json and this PC's profile, "
            "and the server itself from config/. Players cannot sign in to it anymore. "
            "Its database stays in its folder unless you delete it too.")
        delete = Gtk.CheckButton(label="Also delete its folder: its database (accounts, "
                                       "ratings), logs and settings. This cannot be undone.")
        dialog.set_extra_child(delete)
        dialog.add_response("cancel", "Cancel")
        dialog.add_response("remove", "Remove")
        dialog.set_response_appearance("remove", Adw.ResponseAppearance.DESTRUCTIVE)
        dialog.set_default_response("cancel")
        dialog.set_close_response("cancel")

        def response(_dialog, answer):
            if answer != "remove":
                return
            argv = [REMOVE_SERVER_SH, s.id] + (["--delete-data"] if delete.get_active() else [])

            def done(code, out):
                if code != 0:
                    self.report(f"Could not remove the server {s.id}", out)
                else:
                    self.toast(f"Removed the server {s.id}")
                self.reload_servers()
            self.toast(f"Removing {s.id}…")
            self.command(argv, done, timeout=180)
        dialog.connect("response", response)
        dialog.present(self)

    # Server page -------------------------------------------------------------

    def server_page(self):
        page = Adw.PreferencesPage()
        self.banner = Adw.Banner(revealed=False)
        self.this_server = Adw.PreferencesGroup(title="…")
        self.server_row = ServiceRow(
            "Game server",
            lambda: self.service("start", self.server.unit, self.server_row),
            lambda: self.confirm(
                f"Stop {self.server.title}?",
                "Players online now are disconnected, and nobody can sign in or find "
                "matches until you start it again.",
                "Stop", lambda: self.service("stop", self.server.unit, self.server_row), True),
            lambda: self.confirm(
                f"Restart {self.server.title}?",
                "Players online now are disconnected for a few seconds. Matches between "
                "players connected directly go on; matches through the server's relay end.",
                "Restart", lambda: self.service("restart", self.server.unit, self.server_row)))
        self.https_row = Adw.ActionRow(title="Public name", subtitle="…")
        self.https_row.set_subtitle_selectable(True)
        self.https_icon = Gtk.Image(icon_name="content-loading-symbolic")
        self.https_row.add_prefix(self.https_icon)
        self.server_boot_row = Adw.SwitchRow(
            title="Start with this PC",
            subtitle="This server starts when the PC does, before anyone signs in")
        self.server_boot_handler = self.server_boot_row.connect(
            "notify::active", lambda *_: self.set_boot(
                self.server_boot_row, [self.server.unit], "This server"))
        self.ranked_row = Adw.ActionRow(title="Ranked rules", subtitle="…")
        self.ranked_row.add_suffix(icon_button(
            "document-edit-symbolic",
            "The set length and match rules of ranked play, which only you set",
            self.ask_ranked_rules, "Edit…"))
        self.ranking_row = Adw.ActionRow(title="Ranking", subtitle="…")
        self.ranking_row.add_suffix(icon_button(
            "document-edit-symbolic",
            "How ranked sets change the ratings, and the levels, tiers and titles players see",
            lambda: self.ask_ranking(), "Edit…"))
        for row in (self.server_row, self.https_row, self.server_boot_row, self.ranked_row,
                    self.ranking_row):
            self.this_server.add(row)

        players = Adw.PreferencesGroup(
            title="What players' games use",
            description="From this server's profile in the game folder's "
                        "data/online/servers.json, which every copy you share carries. "
                        "Change it on the Public name page.")
        self.address_row = info_row("Address")
        self.key_row = info_row("Server key", copy_text="", window=self)
        self.pools_row = info_row("Paired by")
        for row in (self.address_row, self.key_row, self.pools_row):
            players.add(row)

        console = Adw.PreferencesGroup(
            title="Nakama console",
            description="The server's admin pages: accounts, storage, matches. Only this PC "
                        "can open them.")
        self.console_row = Adw.ActionRow(title="Console", subtitle="…")
        self.console_row.add_suffix(icon_button("dialog-password-symbolic",
                                                "Copy the console password",
                                                self.copy_console_password, "Password"))
        self.console_row.add_suffix(icon_button("web-browser-symbolic", "Open in the browser",
                                                self.open_console, "Open"))
        console.add(self.console_row)

        shared = Adw.PreferencesGroup(
            title="Shared by all the servers",
            description="One Caddy answers for every server's public name, and one updater "
                        "keeps the DuckDNS names pointing at this PC.")
        self.caddy_row = ServiceRow(
            "HTTPS (Caddy)",
            lambda: self.service("start", caddy_unit(), self.caddy_row),
            lambda: self.confirm(
                "Stop Caddy?",
                "Players' games cannot reach any of the servers through their public names "
                "until you start it again. Play on this PC still works.",
                "Stop", lambda: self.service("stop", caddy_unit(), self.caddy_row), True),
            lambda: self.service("restart", caddy_unit(), self.caddy_row))
        self.duckdns_row = Adw.ActionRow(title="DuckDNS names", subtitle="…")
        self.duckdns_icon = Gtk.Image(icon_name="content-loading-symbolic")
        self.duckdns_row.add_prefix(self.duckdns_icon)
        self.duckdns_now = icon_button("view-refresh-symbolic",
                                       "Point the names at this network's address now",
                                       self.update_duckdns)
        self.duckdns_row.add_suffix(self.duckdns_now)
        self.shared_boot_row = Adw.SwitchRow(
            title="Start with this PC",
            subtitle="Caddy and the DuckDNS updater start when the PC does")
        self.shared_boot_handler = self.shared_boot_row.connect(
            "notify::active", lambda *_: self.set_boot(
                self.shared_boot_row, [caddy_unit(), duckdns_timer()], "Caddy and DuckDNS"))
        for row in (self.caddy_row, self.duckdns_row, self.shared_boot_row):
            shared.add(row)

        self.all_servers = Adw.PreferencesGroup(
            title="All the servers",
            description="Each has its own service, port and players. Choose one to show it "
                        "on these pages; add or remove them in the menu (☰).")

        for group in (self.this_server, players, console, shared, self.all_servers):
            page.add(group)
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        box.append(self.banner)
        box.append(page)
        page.set_vexpand(True)
        return box

    def refuse_foreign(self, units):
        """Whether one of the units is another folder's (then it says so)."""
        foreign = [u for u in units if unit_elsewhere(u)]
        if foreign:
            self.report("Not this folder's service",
                        f"{', '.join(foreign)} belongs to another folder, or settings.env's "
                        "KIT_ID is not an id (lowercase letters, digits and dashes). "
                        "Give this folder its own KIT_ID.")
        return bool(foreign)

    def service(self, verb, unit, row):
        if self.refuse_foreign([unit]):
            return

        def done(code, out):
            if code != 0:
                self.report(f"Could not {verb} {unit}", out)
            else:
                self.toast({"start": "Started", "stop": "Stopped", "restart": "Restarted"}[verb]
                           + " " + unit.removesuffix(".service"))
        self.command(SYSTEMCTL + [verb, unit], done, busy=row.set_busy, timeout=90)

    def set_boot(self, row, units, what):
        on = row.get_active()
        if self.refuse_foreign(units):
            return

        def done(code, out):
            if code != 0:
                self.report("Could not change what starts with this PC", out)
            else:
                self.toast(f"{what}: {'starts' if on else 'no longer starts'} with this PC")
        self.command(SYSTEMCTL + ["enable" if on else "disable", *units], done,
                     busy=lambda b: row.set_sensitive(not b))

    def update_duckdns(self):
        if not os.path.exists(DUCKDNS_ENV):
            self.toast("Save a DuckDNS token on the Public name page first")
            return
        if self.refuse_foreign([duckdns_unit()]):
            return

        def done(code, out):
            if code != 0:
                self.report("The DuckDNS update failed", out + "\n\n" + self.duckdns_log())
            else:
                self.toast(self.duckdns_last_line() or "DuckDNS updated")
        self.command(SYSTEMCTL + ["start", duckdns_unit()], done,
                     busy=lambda b: self.duckdns_now.set_sensitive(not b), timeout=60)

    def duckdns_log(self, lines=8):
        return mask(run(JOURNALCTL + ["-u", duckdns_unit(), "-n", str(lines), "--no-pager", "-q",
                                      "-o", "cat"], timeout=10)[1])

    def duckdns_last_line(self):
        lines = [line for line in self.duckdns_log(20).splitlines()
                 if line and not line.startswith(("Starting ", "Finished ", "Started ",
                                                  kit_id() + "-"))]
        return lines[-1] if lines else ""

    def load_console(self):
        """The console's port and user: from config/servers.json, else from
        the server's settings (show, without --secrets)."""
        s = self.server
        if s.console_port:
            self.console_row.set_subtitle(f"http://127.0.0.1:{s.console_port} · user "
                                          f"{s.console_user or '?'}")
            return

        def work():
            code, out = run([SERVER_SH, "show", s.id], timeout=30)
            listen = re.search(r"Listens on:.*?port (\d+)", out)
            m = re.search(r"Console:\s+port (\d+).*?user (\S+?),", out)
            return ((int(listen.group(1)) if code == 0 and listen else None),
                    (int(m.group(1)), m.group(2)) if code == 0 and m else (None, None))

        def done(result):
            port, (console, user) = result
            s.port = s.port or port
            s.console_port, s.console_user = console, user
            if s is not self.server:
                return
            self.refresh()
            if console:
                self.console_row.set_subtitle(f"http://127.0.0.1:{console} · user {user}")
            else:
                self.console_row.set_subtitle(f"Not found: ./server.sh show {s.id} says where")
        in_background(work, done)

    def open_console(self):
        if not self.server.console_port:
            self.toast("The console's port is not known")
            return
        Gtk.UriLauncher.new(f"http://127.0.0.1:{self.server.console_port}").launch(
            self, None, None)

    def copy_console_password(self):
        sid = self.server.id

        def work():
            code, out = run([SERVER_SH, "show", sid, "--secrets"], timeout=30)
            m = re.search(r"^\s*Console:.*\bpassword (\S+)\s*$", out, re.M)
            return m.group(1) if code == 0 and m else None

        def done(password):
            if password:
                self.copy(password, f"Console password of {sid} copied")
            else:
                self.toast(f"The password was not found: ./server.sh show {sid} --secrets")
        in_background(work, done)

    # Public name page ----------------------------------------------------------

    def public_page(self):
        page = Adw.PreferencesPage()
        self.public_banner = Adw.Banner(revealed=False)

        self.name_group = Adw.PreferencesGroup(
            title="Public name",
            description=f"The name players' games connect to, on port 443 with TLS. Your "
                        f"router forwards port 443 to this PC's port {caddy_https_port()}, where "
                        "Caddy answers with a Let's Encrypt certificate for this name. Each "
                        "server has a name of its own.")
        self.host_entry = Adw.EntryRow(title="Public name, such as mygame.duckdns.org")
        self.name_group.add(self.host_entry)

        pools = Adw.PreferencesGroup(
            title="Who plays together",
            description="Players are only paired with the same game id and build. Change the "
                        "build whenever the game you share changes: characters, stages, "
                        "screenpack, save/config.ini's [Common] section, or the engine (a new "
                        "Ikemen_GO program). Otherwise old and new copies are paired, and their "
                        "matches fail or desync.")
        self.build_entry = Adw.EntryRow(title="Build")
        self.game_entry = Adw.EntryRow(title="Game id")
        self.region_entry = Adw.EntryRow(title="Region")
        for row in (self.build_entry, self.game_entry, self.region_entry):
            pools.add(row)

        folder = Adw.PreferencesGroup(
            title="Game folder",
            description="The folder you share with this server's players. Applying writes "
                        "this server's profile into its data/online/servers.json, next to "
                        "the profiles of other servers there.")
        self.folder_row = Adw.ActionRow(title="Folder", subtitle="…")
        self.folder_row.set_subtitle_selectable(True)
        self.folder_row.add_suffix(icon_button("folder-open-symbolic", "Choose the game folder",
                                               self.choose_folder, "Choose…"))
        folder.add(self.folder_row)

        apply = Adw.PreferencesGroup()
        self.apply_button = Gtk.Button(label="Apply", halign=Gtk.Align.CENTER)
        self.apply_button.add_css_class("pill")
        self.apply_button.add_css_class("suggested-action")
        self.apply_button.connect("clicked", lambda _b: self.ask_apply())
        apply.add(self.apply_button)

        self.duckdns_group = Adw.PreferencesGroup(
            title="DuckDNS, for all the servers",
            description="…")
        self.duckdns_entry = Adw.EntryRow(
            title="Other DuckDNS names, comma-separated (without .duckdns.org)")
        self.token_entry = Adw.PasswordEntryRow(title="Token")
        save = Gtk.Button(label="Save", halign=Gtk.Align.CENTER)
        save.add_css_class("pill")
        save.connect("clicked", lambda _b: self.save_duckdns())
        self.duckdns_group.add(self.token_entry)
        self.duckdns_group.add(self.duckdns_entry)
        self.token_hint = Gtk.Label(xalign=0, wrap=True, margin_top=6)
        self.token_hint.add_css_class("dim-label")
        self.token_hint.add_css_class("caption")
        self.duckdns_group.add(self.token_hint)
        duckdns_save = Adw.PreferencesGroup()
        duckdns_save.add(save)

        for group in (self.name_group, pools, folder, apply, self.duckdns_group, duckdns_save):
            page.add(group)
        for entry in (self.host_entry, self.build_entry, self.game_entry, self.region_entry):
            entry.connect("changed", lambda *_: self.check_unapplied())
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        box.append(self.public_banner)
        box.append(page)
        page.set_vexpand(True)
        return box

    def auto_duckdns_names(self):
        """The DuckDNS names the updater keeps up to date by itself: the
        servers' public names that end in .duckdns.org."""
        names = []
        for sid in server_ids():
            label = duckdns_label(read_env(os.path.join(SERVERS_DIR, sid + ".env"))
                                  .get("PUBLIC_HOST", "").strip())
            if label and label not in names:
                names.append(label)
        return names

    def load_settings(self):
        """Fills the Public name and Play pages from the files."""
        s = self.server
        s.load()
        settings = s.settings()
        self.game_dir = settings["GAME_DIR"]
        self.host_entry.set_text(s.public_host)
        self.build_entry.set_text(settings["BUILD"])
        self.game_entry.set_text(settings["GAME"])
        self.region_entry.set_text(settings["REGION"])
        self.show_folder()
        self.load_duckdns()
        self.show_profiles()
        self.check_unapplied()

    def load_duckdns(self):
        duckdns = read_env(DUCKDNS_ENV)
        names = [n.strip().removesuffix(".duckdns.org")
                 for n in unquote(duckdns.get("DUCKDNS_DOMAIN", "")).split(",") if n.strip()]
        self.duckdns_entry.set_text(",".join(names))
        self.token_entry.set_text("")
        auto = self.auto_duckdns_names()
        self.duckdns_group.set_description(
            "Keeps the names pointing at your home's address when your internet provider "
            "changes it: every 5 minutes, ddns/duckdns-update.sh tells DuckDNS, for all the "
            "names in one go. The servers' public names that end in .duckdns.org are "
            "updated by themselves"
            + (f" (now: {', '.join(n + '.duckdns.org' for n in auto)})" if auto else "")
            + "; add any other names below. The token is on duckdns.org once you sign in; "
            "it is saved only on this PC (ddns/duckdns.env, readable by you alone) and never "
            "shown here.")
        self.token_hint.set_label(
            "A token is saved. Leave Token empty to keep it, or type a new one to replace it."
            if unquote(duckdns.get("DUCKDNS_TOKEN", "")) else "No token saved yet.")

    def show_folder(self):
        if not self.game_dir:
            self.folder_row.set_subtitle("Not chosen yet")
            return
        ok = os.path.isdir(os.path.join(self.game_dir, "data", "online"))
        self.folder_row.set_subtitle(esc(self.game_dir + ("" if ok else "  (no data/online folder here)")))

    def choose_folder(self):
        dialog = Gtk.FileDialog(title="The game folder you share")
        if os.path.isdir(self.game_dir):
            dialog.set_initial_folder(Gio.File.new_for_path(self.game_dir))
        server = self.server

        def chosen(_dialog, result):
            try:
                folder = dialog.select_folder_finish(result)
            except GLib.Error:
                return  # cancelled
            path = folder.get_path() if folder else None
            if not path or server is not self.server:
                return
            if "\n" in path or "\r" in path:
                self.toast("That folder's name cannot be used")
                return
            self.game_dir = path
            self.show_folder()
            self.check_unapplied()
        dialog.select_folder(self, None, chosen)

    def pending(self):
        """What Apply would change, in words; empty when nothing would."""
        shared = find_profile(shared_profile_path(self.game_dir), self.server.id)
        if not shared:
            # No profile yet: only what differs from servers/<id>.env counts.
            saved = self.server.settings()
            shared = {"host": "", "build": saved["BUILD"], "game": saved["GAME"],
                      "region": saved["REGION"]}
        changes = []
        if self.host_entry.get_text().strip() != shared.get("host", ""):
            changes.append("public name")
        for key, entry in (("build", self.build_entry), ("game", self.game_entry),
                           ("region", self.region_entry)):
            if entry.get_text().strip() != shared.get(key, ""):
                changes.append({"game": "game id"}.get(key, key))
        if self.game_dir != self.server.game_dir:
            changes.append("game folder")
        return changes

    def check_unapplied(self):
        if not self.server:
            return
        changes = self.pending()
        if changes:
            self.public_banner.set_title(esc(f"Not applied yet for {self.server.title}: "
                                             + ", ".join(changes)))
        self.public_banner.set_revealed(bool(changes))

    def ask_apply(self):
        s = self.server
        host = self.host_entry.get_text().strip()
        values = {"BUILD": self.build_entry.get_text().strip(),
                  "GAME": self.game_entry.get_text().strip(),
                  "REGION": self.region_entry.get_text().strip()}
        if not HOST_RE.match(host) or re.fullmatch(r"[0-9.]+", host):
            self.toast("The public name is a full host name: lowercase letters, digits, dots, dashes")
            return
        for key, value in values.items():
            if not WORD_RE.match(value):
                self.toast(f"{key.title()}: letters, digits, dots, dashes and underscores only")
                return
        for other in server_ids():
            if other != s.id and read_env(os.path.join(SERVERS_DIR, other + ".env")).get(
                    "PUBLIC_HOST", "").strip() == host:
                self.toast(f"The server {other} has this public name already: each server "
                           "needs a name of its own")
                return
        if not os.path.isdir(os.path.join(self.game_dir, "data", "online")):
            self.toast("Choose the game folder: it has no data/online folder")
            return
        shared = find_profile(shared_profile_path(self.game_dir), s.id) or {}
        build_note = ""
        if shared.get("build") and shared["build"] != values["BUILD"]:
            build_note = (f"\n\nThe build changes from {shared['build']} to {values['BUILD']}: "
                          "copies with the old build are no longer paired with the new ones.")
        self.confirm(
            f"Apply these settings to {s.title}?",
            f"This writes {host}, build {values['BUILD']}, game id {values['GAME']} and region "
            f"{values['REGION']} into {s.id}'s profile in the game folder's "
            f"data/online/servers.json and into host-profiles/{s.id}.json, gives the server "
            "its new public address, and restarts Caddy (shared by all the servers), which "
            "then gets a certificate for the name if it has none."
            f"{build_note}\n\nPlayers only get the change in a new copy of the game folder: "
            "rebuild the zips (package-game-zip.py) and share them again.",
            "Apply", lambda: self.apply(s, host, values))

    def apply(self, server, host, values):
        # servers/<id>.env first: set-public-host.sh reads it.
        try:
            update_env(server.env_path, dict(values, GAME_DIR=self.game_dir))
        except OSError as e:
            self.report(f"Could not save servers/{server.id}.env", str(e))
            return

        def busy(b):
            self.apply_button.set_sensitive(not b)
            self.apply_button.set_label("Applying…" if b else "Apply")

        def done(code, out):
            if code != 0:
                self.report("set-public-host.sh failed", out)
            else:
                self.toast(f"Applied to {server.title}. Rebuild the zips before you share "
                           "the game folder.")
            if server.id == self.server.id:
                self.load_settings()
        self.command([SET_PUBLIC_HOST_SH, server.id, host], done, busy=busy, timeout=180)

    def save_duckdns(self):
        names = []
        for name in self.duckdns_entry.get_text().split(","):
            name = name.strip().removesuffix(".duckdns.org")
            if not name:
                continue
            if not DUCKDNS_RE.match(name):
                self.toast(f"The DuckDNS name {name}: letters, digits, dots and dashes")
                return
            if name not in names:
                names.append(name)
        token = self.token_entry.get_text().strip()
        saved = read_env(DUCKDNS_ENV)
        if not token:
            token = unquote(saved.get("DUCKDNS_TOKEN", ""))
        if not token or not DUCKDNS_RE.match(token):
            self.toast("The token: letters, digits, dots and dashes, as duckdns.org shows it")
            return
        if not names and not self.auto_duckdns_names():
            self.toast("No DuckDNS name yet: give a server a .duckdns.org public name, or "
                       "add a name here")
            return
        text = ("# The DuckDNS token (ddns/duckdns-update.sh), and the names it updates\n"
                "# besides the servers' .duckdns.org public names. Keep this file\n"
                "# readable by you alone: the token lets anyone move the names.\n"
                f"DUCKDNS_DOMAIN={','.join(names)}\nDUCKDNS_TOKEN={token}\n")
        try:
            os.makedirs(os.path.dirname(DUCKDNS_ENV), exist_ok=True)
            write_file(DUCKDNS_ENV, text, 0o600)
        except OSError as e:
            self.report("Could not save ddns/duckdns.env", str(e))
            return
        self.load_duckdns()
        self.toast("Saved. Updating DuckDNS…")
        self.update_duckdns()

    # Play page -----------------------------------------------------------------

    def play_page(self):
        page = Adw.PreferencesPage()
        intro = Adw.PreferencesGroup(
            title="Play on this PC",
            description="Starts the game from the server's game folder signed in to the "
                        "server on this PC directly (127.0.0.1, no TLS), with its "
                        "host-profiles/&lt;id&gt;.json. Your router cannot reach its own public "
                        "address from inside your network, so the public name does not work "
                        "here. Your account, matches and lobbies are the same as everyone "
                        "else's.")
        self.profile_row = Adw.ActionRow(title="This PC's profile", subtitle="…")
        self.profile_row.set_subtitle_selectable(True)
        self.profile_icon = Gtk.Image(icon_name="object-select-symbolic")
        self.profile_row.add_prefix(self.profile_icon)
        self.play_folder_row = Adw.ActionRow(title="Game folder", subtitle="…")
        self.play_folder_row.set_subtitle_selectable(True)
        intro.add(self.profile_row)
        intro.add(self.play_folder_row)
        play = Adw.PreferencesGroup()
        self.play_button = Gtk.Button(halign=Gtk.Align.CENTER)
        self.play_button.set_child(Adw.ButtonContent(icon_name="media-playback-start-symbolic",
                                                     label="Play"))
        self.play_button.add_css_class("pill")
        self.play_button.add_css_class("suggested-action")
        self.play_button.connect("clicked", lambda _b: self.ask_play())
        play.add(self.play_button)
        page.add(intro)
        page.add(play)
        return page

    def show_profiles(self):
        """The two profiles: the shared one (Server page) and this PC's."""
        s = self.server
        shared = s.shared_profile()
        if shared:
            port = shared.get("port", "?")
            tls = "TLS" if shared.get("ssl") else "no TLS"
            self.address_row.set_subtitle(f"{shared.get('host', '?')}, port {port}, {tls}")
            self.key_row.set_subtitle(shared.get("server_key", ""))
            self.key_row.copy_value = shared.get("server_key", "")
            self.pools_row.set_subtitle(f"game id {shared.get('game', '?')}, build "
                                        f"{shared.get('build', '?')}, region "
                                        f"{shared.get('region', '?')}")
        else:
            self.address_row.set_subtitle(f"No profile for {s.id} in the game folder's "
                                          "data/online/servers.json yet")
            self.key_row.set_subtitle("")
            self.key_row.copy_value = ""
            self.pools_row.set_subtitle("")
        self.play_folder_row.set_subtitle(esc(s.game_dir) if s.game_dir else "Not chosen yet")
        mine = find_profile(s.host_profile)
        problem = self.play_problem(mine, shared)
        if mine:
            self.profile_row.set_subtitle(
                f"{mine.get('host')}:{mine.get('port')}, {'TLS' if mine.get('ssl') else 'no TLS'}"
                f", game id {mine.get('game')}, build {mine.get('build')}"
                + (f"\n{problem}" if problem else ""))
        else:
            self.profile_row.set_subtitle(problem)
        self.profile_icon.set_from_icon_name("dialog-warning-symbolic" if problem
                                             else "object-select-symbolic")
        for css in ("success", "warning"):
            self.profile_icon.remove_css_class(css)
        self.profile_icon.add_css_class("warning" if problem else "success")

    def play_problem(self, mine, shared):
        s = self.server
        if not s.game_dir:
            return "Choose the game folder on the Public name page, and apply."
        if not mine:
            return (f"There is no host-profiles/{s.id}.json: apply the public name once "
                    "to make it.")
        if not shared:
            return f"The game folder's data/online/servers.json has no profile for {s.id}."
        if mine.get("build") != shared.get("build") or mine.get("game") != shared.get("game"):
            return (f"It is for build {mine.get('build')}, the game folder for "
                    f"{shared.get('build')}: apply the public name again.")
        if not os.path.exists(os.path.join(s.game_dir, "Ikemen_GO_Linux")):
            return "The game folder has no Ikemen_GO_Linux."
        return ""

    def ask_play(self):
        s = self.server
        s.load()
        problem = self.play_problem(find_profile(s.host_profile), s.shared_profile())
        if problem:
            self.toast(problem)
            return
        if not self.server_running:
            self.confirm(f"{s.title} is not running",
                         "The game starts, but cannot sign in until you start the server.",
                         "Play anyway", self.play)
            return
        self.play()

    def play(self):
        s = self.server
        log_dir = os.path.join(GLib.get_user_cache_dir(), "server-control", kit_id(), s.id)
        os.makedirs(log_dir, exist_ok=True)
        log = os.path.join(log_dir, "play-on-this-pc.log")
        try:
            with open(log, "w", encoding="utf-8") as out:
                game = subprocess.Popen([PLAY_SH, s.id], stdin=subprocess.DEVNULL,
                                        stdout=out, stderr=subprocess.STDOUT, cwd=HERE,
                                        start_new_session=True)
        except OSError as e:
            self.report("Could not start the game", str(e))
            return
        self.play_button.set_sensitive(False)
        result = {}

        def wait():
            result["code"] = game.wait()  # also reaps it when the game ends
        threading.Thread(target=wait, daemon=True).start()

        def check():
            self.play_button.set_sensitive(True)
            code = result.get("code")
            if code not in (None, 0):
                self.report("The game did not start", tail(log, 40))
            elif code is None:
                self.toast("The game is starting")
            return False
        GLib.timeout_add(2000, check)

    # Logs page -----------------------------------------------------------------

    def journal(self, unit):
        return run(JOURNALCTL + ["-u", unit, "-n", str(LOG_LINES), "--no-pager", "-q",
                                 "-o", "short"], timeout=15)[1]

    def logs_page(self):
        # Each reads the server shown when it runs.
        self.log_sources = [
            lambda s: self.journal(s.unit),
            lambda s: tail(s.nakama_log, LOG_LINES),
            lambda s: self.journal(caddy_unit()),
            lambda s: self.journal(duckdns_unit()),
        ]
        self.log_names = Gtk.StringList.new(["Game server", "Nakama's own log",
                                             "HTTPS (Caddy, all the servers)",
                                             "DuckDNS (all the names)"])
        bar = Gtk.Box(spacing=12, margin_top=12, margin_bottom=6, margin_start=12, margin_end=12)
        self.log_choice = Gtk.DropDown(model=self.log_names)
        self.log_choice.connect("notify::selected", lambda *_: self.load_log())
        self.follow = Gtk.Switch(valign=Gtk.Align.CENTER, active=True,
                                 tooltip_text="Refresh every few seconds")
        follow_label = Gtk.Label(label="Follow")
        refresh = icon_button("view-refresh-symbolic", "Refresh", self.load_log)
        spacer = Gtk.Box(hexpand=True)
        for widget in (self.log_choice, spacer, follow_label, self.follow, refresh):
            bar.append(widget)
        self.log_view = Gtk.TextView(editable=False, monospace=True, cursor_visible=False,
                                     wrap_mode=Gtk.WrapMode.WORD_CHAR, top_margin=8,
                                     bottom_margin=8, left_margin=10, right_margin=10)
        self.log_scroll = Gtk.ScrolledWindow(child=self.log_view, vexpand=True,
                                             margin_start=12, margin_end=12, margin_bottom=12)
        self.log_scroll.add_css_class("card")
        self.log_loading = False
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        box.append(bar)
        box.append(self.log_scroll)
        return box

    def load_log(self):
        if self.log_loading or not self.server:
            return
        self.log_loading = True
        index = self.log_choice.get_selected()
        source = self.log_sources[index]
        server = self.server

        def done(text):
            self.log_loading = False
            if index != self.log_choice.get_selected() or server is not self.server:
                # Another log was asked for meanwhile: load_log() gave up then.
                if self.stack.get_visible_child_name() == "logs":
                    self.load_log()
                return
            adj = self.log_scroll.get_vadjustment()
            at_end = adj.get_value() >= adj.get_upper() - adj.get_page_size() - 40
            buffer = self.log_view.get_buffer()
            text = mask(text) or "(empty)"
            if buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False) == text:
                return
            buffer.set_text(text)
            if at_end:
                GLib.idle_add(lambda: adj.set_value(adj.get_upper()) and False)
        in_background(lambda: source(server), done)

    def page_changed(self):
        # The Public name page keeps what was typed until Apply.
        if self.stack.get_visible_child_name() == "logs":
            self.load_log()
        elif self.stack.get_visible_child_name() == "play":
            self.show_profiles()

    # Status ------------------------------------------------------------------

    def tick(self):
        if server_ids() != self.ids:
            self.reload_servers()  # added or removed by the scripts
            if not self.ids or not self.get_application():
                return False
        self.refresh()
        if self.stack.get_visible_child_name() == "logs" and self.follow.get_active():
            self.load_log()
        return True

    def refresh(self):
        """Reads the services' states and health in the background."""
        if self.refreshing:
            self.refresh_again = True  # after this one: something just changed
            return
        if not self.server:
            return
        self.refreshing = True
        self.refresh_again = False
        servers = [Server(sid) for sid in self.ids]
        selected = self.server
        for s in servers:
            if s.id == selected.id and not s.port:
                s.port = selected.port  # from "show <id>"
        kit_units = [caddy_unit(), duckdns_unit(), duckdns_timer()]
        https_port = caddy_https_port()

        def work():
            units, error = unit_states([s.unit for s in servers] + kit_units)
            health = {}
            for s in servers:
                if s.port and units.get(s.unit, {}).get("ActiveState") == "active":
                    health[s.id] = check_nakama(s.port)
            if units.get(kit_units[0], {}).get("ActiveState") == "active":
                for s in servers:
                    if s.public_host and s.has_site():
                        health["https:" + s.public_host] = check_https(s.public_host, https_port)
            return servers, units, error, health

        def done(result):
            self.refreshing = False
            if self.server:
                self.show_status(*result)
            if self.refresh_again:
                self.refresh()
        in_background(work, done)

    def server_state(self, s, units, health):
        """(state, words, problem or None) for one server."""
        unit = units.get(s.unit, {})
        state, text = describe(unit)
        problem = None
        if unit.get("ActiveState") == "active":
            ok, msg = health.get(s.id, (False, "checking"))
            if ok:
                text += " · answers on this PC"
            elif msg == "checking":
                text += " · checking…"
            else:
                state, text = "warning", text + f" · not answering yet ({msg})"
                problem = "is not answering"
        elif state == "error":
            problem = "failed"
        elif not running(unit):
            problem = "is stopped"
        return state, text, problem

    def show_status(self, servers, units, error, health):
        self.units = units
        s = next((x for x in servers if x.id == self.server.id), self.server)
        caddy = units.get(caddy_unit(), {})
        duck = units.get(duckdns_unit(), {})
        timer = units.get(duckdns_timer(), {})
        problems = []
        caddy_running = running(caddy)

        # Every server in the list.
        for other in servers:
            entry = self.server_rows.get(other.id)
            state, text, problem = self.server_state(other, units, health)
            if entry:
                row, icon, _check = entry
                show_state(icon, state)
                row.set_subtitle(" · ".join(
                    part for part in (other.id, f"port {other.port}" if other.port else "",
                                      other.public_host, text) if part))
            if problem and other.id != s.id and state == "error":
                problems.append(f"{other.id} failed")

        # The server shown.
        server_unit = units.get(s.unit, {})
        self.server_running = running(server_unit)
        state, text, problem = self.server_state(s, units, health)
        if problem:
            problems.insert(0, f"{s.id} {problem}")
        self.server_row.show(state, text, self.server_running)

        if not s.public_host or not s.has_site():
            self.https_row.set_subtitle("None yet: set it on the Public name page")
            show_state(self.https_icon, "warning")
            problems.append(f"{s.id} has no public name")
        elif not caddy_running:
            self.https_row.set_subtitle(f"https://{s.public_host} · Caddy is not running")
            show_state(self.https_icon, "warning")
        else:
            ok, msg = health.get("https:" + s.public_host, (False, "checking"))
            if ok:
                self.https_row.set_subtitle(f"https://{s.public_host} answers")
                show_state(self.https_icon, "ok")
            else:
                self.https_row.set_subtitle(f"https://{s.public_host} does not answer yet ({msg})")
                show_state(self.https_icon, "warning")
                if msg != "checking":
                    problems.append(f"{s.public_host} is not answering")

        # Caddy, for all the names.
        state, text = describe(caddy)
        named = [x for x in servers if x.public_host and x.has_site()]
        if not site_files():
            state, text = "warning", "Waiting for a public name (Public name page)"
        elif caddy.get("ActiveState") == "active":
            failing = [x.public_host for x in named
                       if not health.get("https:" + x.public_host, (False, ""))[0]]
            if not named:
                pass
            elif not failing:
                text += (f" · https://{named[0].public_host} answers" if len(named) == 1
                         else f" · all {len(named)} names answer")
            else:
                state = "warning"
                text += " · not answering yet: " + ", ".join(failing)
        elif not caddy_running:
            problems.append("Caddy is stopped")
        self.caddy_row.show(state, text, caddy_running)

        if not os.path.exists(DUCKDNS_ENV):
            self.show_duckdns("warning", "No DuckDNS token yet (Public name page)")
        elif timer.get("ActiveState") != "active":
            self.show_duckdns("warning", "The updater is off: it runs only when you press ↻")
        else:
            last = when(duck.get("ExecMainExitTimestamp", "")) or when(timer.get("LastTriggerUSec", ""))
            if duck.get("Result", "success") != "success" or duck.get("ExecMainStatus", "0") not in ("0", ""):
                self.show_duckdns("error", f"The last update failed{' at ' + last if last else ''}: see Logs")
                problems.append("the DuckDNS update failed")
            else:
                self.show_duckdns("ok", "Updated every 5 minutes"
                                  + (f", last at {last}" if last else ""))

        for row, handler, names in (
                (self.server_boot_row, self.server_boot_handler, [s.unit]),
                (self.shared_boot_row, self.shared_boot_handler, [caddy_unit(), duckdns_timer()])):
            row.handler_block(handler)
            row.set_active(all(units.get(u, {}).get("UnitFileState") == "enabled" for u in names))
            row.handler_unblock(handler)

        if server_unit.get("LoadState") == "not-found":
            problems = [f"the services of {s.id} are not installed (./install-services.sh, "
                        "README.md)"]
        if error:
            self.banner.set_title(esc("systemctl did not answer: " + error.splitlines()[-1][:120]))
        elif problems:
            self.banner.set_title(esc("Players cannot play right now: " + "; ".join(problems)))
        self.banner.set_revealed(bool(error or problems))
        self.show_profiles()

    def show_duckdns(self, state, text):
        self.duckdns_row.set_subtitle(text)
        show_state(self.duckdns_icon, state)


class SetupWindow(Dialogs, Adw.ApplicationWindow):
    """Shown while the kit has no server: makes the first one."""

    def __init__(self, app, problem=None):
        super().__init__(application=app, title=kit_title(), default_width=560,
                         default_height=480)
        view = Adw.ToolbarView()
        view.add_top_bar(Adw.HeaderBar())
        self.toasts = Adw.ToastOverlay()
        add = Gtk.Button(label="Add a server…", halign=Gtk.Align.CENTER)
        add.add_css_class("pill")
        add.add_css_class("suggested-action")
        add.connect("clicked", lambda _b: self.ask_add_server(self.added))
        description = (
            "This folder has no server yet. Add one: it gets an id, its own port and "
            "database, and a game folder. You can add more later, for other games or "
            "builds. Put the programs in place first (README.md, next to this program, "
            f"says how): {HERE}")
        if problem:
            description = ("The kit could not be brought up to date (upgrade-kit.sh):\n"
                           + mask(problem)[-600:] + "\n\n" + description)
        status = Adw.StatusPage(icon_name="network-server-symbolic",
                                title="Add the first server", description=description,
                                child=add)
        self.toasts.set_child(status)
        view.set_content(self.toasts)
        self.set_content(view)

    def added(self, sid):
        self.get_application().show_main(sid)
        self.close()


class App(Adw.Application):
    def __init__(self, app_id, upgrade_problem=None):
        super().__init__(application_id=app_id, flags=Gio.ApplicationFlags.DEFAULT_FLAGS)
        self.upgrade_problem = upgrade_problem

    def do_activate(self):
        window = self.get_active_window() or (
            Window(self) if server_ids() else SetupWindow(self, self.upgrade_problem))
        window.present()

    def show_main(self, select=None):
        Window(self, select).present()

    def show_setup(self):
        SetupWindow(self, self.upgrade_problem).present()


def upgrade():
    """Brings a kit from before servers/ (settings.env with SERVER_ID) to
    servers/<id>.env; upgrade-kit.sh keeps its service names. The problem in
    words, or None."""
    if not legacy_layout():
        return None
    code, out = run([UPGRADE_KIT_SH], timeout=120)
    return None if code == 0 else (out or f"upgrade-kit.sh ended with {code}")


if __name__ == "__main__":
    problem = upgrade()
    raise SystemExit(App(app_id_for(kit_id()), problem).run(None))
