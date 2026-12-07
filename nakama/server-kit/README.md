# Server kit

**For a new server, use IKEMEN Server Host instead** ([hosting.md](../hosting.md)):
one program for Windows, macOS and Linux that downloads and runs everything,
guides you through the router and the game's profile in your browser, and
adds servers in other regions with a signed server list. This kit stays as
the Linux alternative, for servers already set up with it and for those who
prefer its scripts. A kit server can still get regional servers: run IKEMEN
Server Host next to it in list-only mode
([hosting.md, section 8](../hosting.md#8-already-run-a-server-list-only-mode)),
which starts no server of its own.

Ready-made files for running your game's online server on a Linux PC or a
Linux VPS: the scripts, the systemd services, the HTTPS setup and a window
with buttons for all of it, around [Nakama Matchmaker](https://github.com/RollinJay/Nakama-Matchmaker)'s
`nakama-matchmaker-server`. They come from the setup that runs a real
community (Hyper DBZ).

Copy this folder somewhere of your own, such as `~/mygame-server`, and keep
that copy private: once running, it holds the server's keys, its database and
your DuckDNS token. Its `.gitignore` keeps them out of git.

Linux only: the services are systemd's, and the window needs GTK 4 and
libadwaita. On Windows and macOS, use IKEMEN Server Host.

| File | What it does |
|---|---|
| `settings.env.example` | copy it to `settings.env`: the folder's id (`KIT_ID`, the name of the shared services), the window's title, where the programs are |
| `add-server.sh` | adds a server: its own ports, database and `servers/<id>.env` (title, game folder, game id, build, region: `us-west`, `us-east`, `latam`, `sa`, `eu`, `me`, `af`, `sas`, `sea`, `asia`, `oce`, or another id) |
| `remove-server.sh` | removes a server, its service, its public name and its profile in the game folder; `--delete-data` also deletes its database |
| `server.sh` | runs Nakama Matchmaker's `nakama-matchmaker-server` with this folder's `config/` |
| `set-public-host.sh` | sets a server's public name in its game folder's `data/online/servers.json`, in `host-profiles/<id>.json`, in the server and in Caddy |
| `run-caddy.sh`, `caddy/Caddyfile` | HTTPS in front of every server, with free Let's Encrypt certificates; each server's site is `caddy/sites/<id>.caddy` |
| `ddns/duckdns-update.sh` | points every server's DuckDNS name at your home's address (token in `ddns/duckdns.env`) |
| `install-services.sh` | installs a service `<id>-server` per server, the shared `<KIT_ID>-caddy` and `<KIT_ID>-duckdns`, and the window in the app menu; `--remove` removes them |
| `server-control.py` | the window: every server, its public name, build and region, its ranked rules and ranking, DuckDNS, playing on this PC, the logs |
| `play-on-this-pc.sh` | starts the game signed in to a server directly (127.0.0.1), with `host-profiles/<id>.json` |
| `package-game-zip.py` | builds the zip you share, without your own account and other per-PC files; `--server <id>` picks the server, `--android <apk>` builds the Android one |
| `upgrade-kit.sh` | turns a folder from the one-server kit into this layout; the other scripts run it when they need to |
| `settings.sh` | how the scripts read `settings.env` and `servers/*.env` |

## Setting it up

Run everything as an ordinary user, not root.

1. Choose where it runs ([hosting.md, section 1](../hosting.md#1-what-you-need))
   and give it a name: a domain of yours with an `A` record pointing at your
   public IPv4 address, or a free DuckDNS name (step 8 keeps it updated).
   Open one port ([hosting.md, section 4](../hosting.md#4-open-the-ports-on-your-router)):
   at home, forward the router's TCP 443 to this PC's port 8443, where Caddy
   listens, and nothing else; on a VPS, allow TCP 443 in its firewall.
2. Copy this folder, and work in the copy:
   ```bash
   cp -r nakama/server-kit ~/mygame-server
   ```
   ```bash
   cd ~/mygame-server
   ```
3. Get the programs:
   - **Nakama**: `nakama-3.41.0-linux-amd64.tar.gz` from
     [Nakama's releases](https://github.com/heroiclabs/nakama/releases);
     unpack the `nakama` program, for example to `~/server/nakama/nakama`.
   - **PostgreSQL**: your distribution's package (`sudo apt install postgresql`
     on Debian and Ubuntu). Only its programs are used (`initdb`, `postgres`,
     `pg_ctl`, `pg_isready`); each server runs a database of its own, so the
     system's PostgreSQL service can stay off.
   - **Nakama Matchmaker's server program**:
     `nakama-matchmaker-server-linux-x86_64.tar.gz` from
     [Nakama Matchmaker's releases](https://github.com/RollinJay/Nakama-Matchmaker/releases).
     It brings this fork's server modules and the community module, which
     stops players from writing the records the modules keep (such as their
     own rating).
   - **Caddy**: `caddy_<version>_linux_amd64.tar.gz` from
     [Caddy's releases](https://github.com/caddyserver/caddy/releases).

   Put the last two in `programs/` here
   (`programs/matchmaker/bin/nakama-matchmaker-server`, `programs/caddy/caddy`),
   or name them in `settings.env` (`MATCHMAKER=`, `CADDY=`).
4. Make `settings.env` from `settings.env.example` (it can stay as it is):
   ```bash
   cp settings.env.example settings.env
   ```
5. Tell the server program where Nakama is, then add the server. Its id is
   lowercase letters, digits and dashes; the first server's id also names the
   shared services unless `settings.env` sets `KIT_ID`. The ports are picked
   for you (7350, then 7360, 7370… for more servers).
   ```bash
   ./server.sh programs --nakama ~/server/nakama/nakama
   ```
   ```bash
   ./add-server.sh mygame --title "My Game Online" --game-dir ~/MyGame --build 1.0
   ```
6. Install the services and the window, and start the server:
   ```bash
   ./install-services.sh
   ```
   To keep them running while you are logged out (some systems ask for an
   administrator's password):
   ```bash
   loginctl enable-linger $USER
   ```
7. Give the server its public name: on the window's **Public name** page, or
   ```bash
   ./set-public-host.sh mygame mygame.example.org
   ```
   It writes the game folder's `data/online/servers.json` and starts Caddy,
   which gets the certificate.
8. With a DuckDNS name, save your token on the same page (or in
   `ddns/duckdns.env`, readable by you alone; see `ddns/duckdns-update.sh`).
   Every server's public name ending in `.duckdns.org` is updated.
9. Test it: from a phone on mobile data, `https://<your name>/healthcheck`
   shows `{}`; then play a Quick Match and a lobby match between two copies
   on different networks ("Test before you share it" in
   [hosting.md, section 3](../hosting.md#3-make-a-server-for-your-game)).
   Then build the zip you share:
   ```bash
   python3 package-game-zip.py
   ```

## The window

`server-control.py` opens from the app menu under your `TITLE` once
`install-services.sh` has run, or with `python3 server-control.py`. It needs
Python 3 with PyGObject, GTK 4 and libadwaita 1.5 or newer; on Debian and
Ubuntu, `sudo apt install python3-gi gir1.2-gtk-4.0 gir1.2-adw-1`.

The menu at the top left picks the server the pages show; the ☰ menu adds and
removes servers.

- **Server**: whether the server, Caddy and the DuckDNS updater run and
  answer, with start, stop and restart buttons, and whether they start with
  this PC; what players' games use; Nakama's console (**Password** copies its
  password, **Open** opens it in the browser).
- **Public name**: the public name, build, game id, region and game folder.
  **Apply** saves them in `servers/<id>.env` and runs `set-public-host.sh`. The
  DuckDNS name and token go into `ddns/duckdns.env`; the token is never shown.
- **Play on this PC**: runs `play-on-this-pc.sh`. Many home routers cannot
  reach their own public address from inside the network, so the server's PC
  plays through 127.0.0.1 instead.
- **Logs**: the server's, Nakama's, Caddy's and DuckDNS's, with passwords and
  tokens shown as dots.

Closing the window leaves the server running. A change on the Public name page
reaches players only in a new copy of the game: build and share the zip again.

## More than one server

One folder runs as many servers as you like: servers for different games, or
several for the same game (another build, a test server, another community).
Each has its own service, ports, database, accounts and ratings.

- Add one with `./add-server.sh <id> ...` or the window's ☰ menu, then give it
  a public name of its own. Two servers cannot share a name: one Caddy on
  port 8443 tells them apart by name, so the router still forwards only 443.
  A free DuckDNS account has five names, all pointing at the same PC.
- Servers for the same game folder each add their profile to its
  `data/online/servers.json`; the first one stays the default. Games use the
  default server unless started with `-nakama-server <id>`.
- Changing a public name restarts the shared Caddy, which briefly drops every
  server's connections from the internet.
- A folder from the one-server kit (`SERVER_ID=` in `settings.env`) is
  upgraded the first time a script or the window runs; its services keep
  their names. `settings.env.before-upgrade` keeps the old settings.

## Day to day

- **A new release** that cannot play the one before it: change the build on
  the Public name page and Apply (or `BUILD=` in `servers/<id>.env`, then
  `./set-public-host.sh <id> <name>` again), then build and share a new zip. Keep the game
  id: ratings and leaderboards are kept per game id.
- **Logs**: the window's Logs page, `journalctl --user -u mygame-server`, or
  `config/servers/mygame/server.log`.
- **After a crash or a reboot**: `./server.sh run` moves aside a PostgreSQL
  lock (`config/servers/mygame/postgres/postmaster.pid`) that no longer
  belongs to this server's database, renamed `postmaster.pid.stale-<time>`,
  so the service does not restart over and over on it. A lock held by the
  server's running database is kept.
- **Moderation**: the console (the window's Open and Password buttons, or
  `./server.sh show mygame --secrets`), and the ranked sets:
  `./server.sh ranked mygame`, `ranked-replay` and `ranked-settle`
  ([IKEMEN GO's ranked sets](https://github.com/RollinJay/Nakama-Matchmaker/blob/main/docs/hosting.md#ikemen-gos-ranked-sets)).
- **Updates**: keep the system, Nakama, PostgreSQL and Caddy up to date. A
  new release of Nakama Matchmaker brings this fork's server modules as they
  are then: update the server before you ship a game build that needs newer
  modules.
- **Backups**: stop the services, then keep an archive of this folder that
  keeps its permissions (PostgreSQL refuses a database folder others can
  read): `tar -C ~ -czf ~/mygame-backup.tgz mygame-server`. The archive is
  as private as the folder.
- **Security**: [hosting.md, section 12](../hosting.md#12-security-checklist).

## Ranked rules

The rules of ranked play are yours, never the players': the set length, side
switching, winner keeps characters, and the rules of every ranked match
(rounds, time, life, game speed, draw games, auto guard, guard break, dizzy,
red life). Players' own options do not change them
([Ranked rules](../README.md#ranked-rules)). In the window, the server's
**Ranked rules** row shows them; **Edit…** changes them. Saving writes
`ranked-rules/<id>.yml`, a Nakama settings file with
`IKEMEN_RANKED_RULES`, and, the first time, gives it to the server's Nakama
(`./server.sh set <id> --nakama-arg=--config --nakama-arg=<that file>`, with the
`--nakama-arg` values the server had). The server takes them at its next start;
the window offers to restart a running one. Without the file, ranked sets are
best of 3, with 2 rounds of 99 seconds.

## Ranking

How ranked sets change the ratings is yours to set too: the preset (classic
Elo, Elo with the upset rule, Glicko-2 or ladder points), the levels players
see (such as Power level 9,001), tiers, placement, titles and the repeat
limit ([Ranking settings](../README.md#ranking-settings)). In the window, the
server's **Ranking** row shows them; **Edit…** opens a form:

- the preset, the levels (label, the level of a new player and the level
  1000 rating points higher; empty for the plain ratings), the tiers (as the
  preset, none or the metal tiers) and the titles (name, leaderboard places,
  wins and sets);
- **Tuning**: every field of the settings, with its range and the preset's
  value. An empty field keeps the preset's value. Fields of another rating
  system are hidden. The form comes from the game folder's
  `Ikemen_GO -server-describe-ranking`, so it needs a game build with the
  ranking tools in the server's game folder (or one that `SERVER_KIT_IKEMEN`
  names);
- **Advanced…**: the whole value as JSON, settings for other games of the
  server included;
- **Check**: what the server will log with these settings
  (`Ikemen_GO -server-check-ranking`, with the server's own modules). Without
  a game build that has it, only the JSON's shape is checked;
- **Preview**: asks the running server what its leaderboard would show with
  these settings (`ikemen_ranking_preview`, with its HTTP key; it writes
  nothing): the top 20 now and after, the players in each tier, and warnings.
  A warning about the rating system, the start rating, the scale or ladder
  points means the game's ranked data needs a reset with the change
  ([Set up your ranking](../hosting.md#set-up-your-ranking));
- **Save**: writes `ranking/<id>.yml`, a Nakama settings file with
  `IKEMEN_RANKING` (other values in it stay), and gives it to the server's
  Nakama like the ranked rules. The server takes it at its next start.

Without the file, the server runs classic Elo with the levels of its
`--level-*` options and no tiers or titles. The form starts from those levels,
so saving keeps what players see.
