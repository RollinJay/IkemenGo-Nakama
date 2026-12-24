# Running servers for your game with IKEMEN Server Host

This guide is for a developer who ships a game built on this fork and wants its players to play online, and for the people who help them by running a server in another region. By the end, your players sign in to your server at a name such as `mygame.example.org` over HTTPS, find each other in Quick Match and lobbies, and play; servers that friends run in other regions appear in the game's server menu, and each player's game picks the nearest one by itself.

**IKEMEN Server Host** (`ikemen-host`) is one program for Windows, macOS and Linux that does all of it. It downloads and runs [Nakama](https://heroiclabs.com/nakama/) (the game server), PostgreSQL (its database) and [Caddy](https://caddyserver.com/) (HTTPS with a free Let's Encrypt certificate), and it guides you through every step in your web browser: the public name, the router, the game's server profile, the zip you share. It needs no administrator rights.

New to servers? Read [The short version](#the-short-version) first: it is the whole job in short steps, with what to type on each page.

The server keeps the accounts, online names, matchmaking, lobbies, chat, ratings and the ranked sets' records. It does not run the fights: the two players' games connect to each other (see [The connection ladder](README.md#the-connection-ladder)), and when no direct connection works, the fight runs through the server over the connection the game already has.

**Regions.** Players far from your server can ask a friend to run one near them. Each regional server is a full, separate server with your game's exact settings: its own accounts and its own ladder. You approve every regional host, and your game downloads a list of approved servers that only you can sign. The game side of this (the server menu, the automatic choice, what players are asked) is in [Regional servers: the signed server list](README.md#regional-servers-the-signed-server-list).

**Regional hosts or region rows.** A regional host's server is another server, with its own accounts and ladder, near players who are far from yours. One server can also serve players of several regions on the same accounts and ladder: give it a row per region in `data/online/servers.json` (the same address and key, another `region`; see [Region rows of one server](README.md#regional-servers-the-signed-server-list)). Either way, quick match and ranked searches look in the player's region first, then nearby regions, then worldwide, unless the player chooses OPEN. How long each stage lasts, and whether players may choose OPEN, is the server's `IKEMEN_REGION_MATCHING` setting (see [Region priority](README.md#region-priority)); IKEMEN Server Host has no page for it yet, and the defaults (20 seconds of own region, 20 more with nearby regions) suit most servers.

**Tournaments and LAN parties.** A server you run for one event does not need to be in your list. Give the players its address and server key, which they type in ADD SERVER, or a profiles file (the shape of `data/online/servers.json`) to put in their game's `save/online_servers/` folder. The game shows such a server as UNOFFICIAL: its ladder is its own, not the game's, and the game signs in there with a device ID made for that server only (see [Official and unofficial servers](README.md#regional-servers-the-signed-server-list)).

Contents:

- [The short version](#the-short-version)
1. [What you need](#1-what-you-need)
2. [Download and start IKEMEN Server Host](#2-download-and-start-ikemen-server-host)
3. [Make a server for your game](#3-make-a-server-for-your-game)
4. [Open the ports on your router](#4-open-the-ports-on-your-router)
5. [Keep the server online](#5-keep-the-server-online)
6. [Invite regional hosts](#6-invite-regional-hosts)
7. [Run a regional server](#7-run-a-regional-server)
8. [Already run a server? List-only mode](#8-already-run-a-server-list-only-mode)
9. [Your keys, in plain words](#9-your-keys-in-plain-words)
10. [Day to day](#10-day-to-day)
11. [Backups](#11-backups)
12. [Security checklist](#12-security-checklist)
- [Set up your ranking](#set-up-your-ranking)
- [Commands and headless servers](#commands-and-headless-servers)
- [The Linux alternative: the server kit](#the-linux-alternative-the-server-kit)
- [Troubleshooting](#troubleshooting)

## The short version

The rest of this guide explains every step; this part is the whole job in short steps. Words in **bold** are what you see on the page.

### You made a game and want online play

1. **Download** IKEMEN Server Host for your computer from the fork's [Releases page](https://github.com/RollinJay/IkemenGo-Nakama/releases): `ikemen-host-<version>-windows-amd64.zip` for an ordinary Windows PC ([which file?](#2-download-and-start-ikemen-server-host)).
2. **Unzip it** into a folder of its own and **double-click `ikemen-host.exe`**. If Windows says "Windows protected your PC", click **More info**, then **Run anyway**. A page opens in your browser. Leave the black window open.
3. Click **Make a server for my game**. The page walks you through 12 steps. On each one, fill in what it asks and press **Next**; a list of checks turns green when the step is right. A red cross says what to fix.

| Step | What it asks | What to do |
|---|---|---|
| 1. This computer | where to keep the server's files | Nothing, usually: press **Next**. If it says your provider shares one address among many homes (CGNAT), a server at home cannot work: see [CGNAT](#cgnat-and-double-nat). |
| 2. Programs | the three programs a server needs | Click **Download what is missing** and wait. |
| 3. Your game folder | your game | Choose **I already have a game folder**, pick the folder, click **Look at this folder**. |
| 4. Game identity | your game's names | **Game id**: a short name such as `mygame` (keep it forever). **Build**: a version name such as `MyGameOnline1`. **Title**: the name players see. **Your name as the game's creator**. **Your server's region**. The **Server id** fills itself in. |
| 5. Ranking | how ranked matches change ratings | Keep the suggestion, or pick another **Ranking style**. You can change it later. |
| 6. Public name (HTTPS) | the name players' games connect to | Keep **Free DuckDNS name**. Open [duckdns.org](https://www.duckdns.org/), sign in, type a name in "sub domain", press "add domain". Copy the **token** shown at the top of that page into **DuckDNS token**, and the name into **Your DuckDNS name**. |
| 7. Ports and router | the one setting your router needs | Set up the forward the page shows ([below](#the-one-router-setting)). |
| 8. Start the server | — | Click **Start the server**. Wait until every line is green; the certificate line can take a few minutes. |
| 9. Start with this computer | — | Tick **Start the server when I log in to this computer**. |
| 10. Your keys | two passphrases | Type a **Root key passphrase** and a **Recovery key passphrase** (12 characters or more each; write them down). Click **Make my keys**, then **Download the root key** and **Download the recovery file**, and tick the two boxes. Copy the recovery file to a USB stick or another computer. Note your **fingerprint** (such as `K7QX-M2PA-5DFE-WJ3R`). |
| 11. Add multiplayer to your game | — | Your list is already online; **Publish my server list again** is only needed after a problem. Click **Write the game's server file**, then **Add the missing items** if the page offers it. |
| 12. Make the zip | which systems | Tick Windows, Linux, macOS as you like, click **Make the zip**, then **Go to the dashboard**. |

4. **Share the zip.** The last step names the folder it wrote the zips into. Send those to your players.
5. **Test it** from a phone on mobile data (not your Wi-Fi): open `https://<your name>/healthcheck`. It shows `{}` when the server is reachable.

#### The one router setting

Your router must send one kind of connection to this computer. The **Ports and router** page shows the exact values for your computer; usually:

| Type | Outside port | Send to |
|---|---|---|
| TCP | 443 | this computer's address (shown on the page), port 8443 |
| UDP | 17360 | the same address, port 17360 (only for the **UDP relay**, which is on by default; nothing breaks without it) |

Open your router's settings page (the Ports page links to it; the password is often on a sticker on the router), find **Port Forwarding** (or *Virtual Server*, *NAT*), and add those rules. Also reserve this computer's address in the router's **DHCP reservation**, so it keeps the same one. [Section 4](#4-open-the-ports-on-your-router) has the details and where the settings are on common routers.

### Let a friend run a server in another region

1. In IKEMEN Server Host, open **Regional hosts** (at the top of the page) and click **Host codes**.
2. Add a **Private note (only you see it)** such as their name, and click **Make a host code**. You get a short code such as `HOST-7K2M-QX4P-9DFA`.
3. Click **Copy the message** and send it to your friend (a chat or an e-mail). It holds the host code. There is no fingerprint to tell them.
4. When they have set up their server, their request shows up under **Regional hosts** → **Requests** (the Dashboard says so too). Click **Check**, read the report, and click **Add to the list**, or **Decline**. Players' games find the new server by themselves; no new zip is needed.

The other way is an invite code (**Invite a host**): a long code for one host, plus your fingerprint, which you tell them another way. Use it when your list is uploaded to another web host (see [section 8](#8-already-run-a-server-list-only-mode)), or when your friend can't reach your server. [Section 6](#6-invite-regional-hosts) has both.

### A friend invited you to run a server

You need a computer that stays on and a router you can set up, as above, and a copy of the game.

1. Download and start IKEMEN Server Host (steps 1 and 2 above), and click **Host for a game (I have a host code)**.
2. **Your game folder**: pick the game's folder (the one the creator's zip unpacks to). **Host code**: type the code the creator sent you (`HOST-…`; small letters and missing dashes are fine). Click **Check this code**. Read what the page shows about the game, then press **Next**.
3. **This computer**: press **Next** (it warns you if a server at home cannot work).
4. **Programs**: click **Download what is missing**.
5. **Your server**: choose your **Region** and type **Your name (operator)**, which players see. Keep the rest.
6. **Public name (HTTPS)** and **Ports and router**: the same as for the creator above (your own DuckDNS name, your own router).
7. **Start the server**, then **Start with this computer**.
8. **Send my request**: tick the box that agrees your server's address is listed for the game's players and click **Send my request**. The **Dashboard** says "Waiting for approval" until the creator adds you, or "Declined by the creator" with their reason.

Got a long invite code (`IKH1-INV-…`) instead? Choose **I have an invite code** and follow [section 7](#7-run-a-regional-server), "With an invite code".

## 1. What you need

**A computer that stays on.** The server is online only while its computer is on and awake.

| Computer | Works? |
|---|---|
| Windows 10 or 11, 64-bit (x64) | yes |
| Windows 11 on Arm | yes; Nakama and PostgreSQL run through Windows' x64 emulation |
| macOS 13 or newer, Apple silicon or Intel | yes |
| Linux, 64-bit (x86-64 or arm64, such as a Raspberry Pi 4 or 5 with the 64-bit OS) | yes |
| Raspberry Pi OS 32-bit, or any 32-bit system | no: Nakama has no 32-bit build |
| Phones and tablets (Android, iOS) | no: they cannot run Nakama or PostgreSQL. A phone can play, not host. |

You also need about 2 GB of free disk space.

**Where it runs.**

- **A PC at home** costs nothing more, but:
  - your internet connection needs a public IPv4 address. Many providers share one address among many homes (CGNAT); then nobody can reach a server at your home. IKEMEN Server Host checks this on its first page, before it downloads anything ([CGNAT and double NAT](#cgnat-and-double-nat));
  - you must be able to forward a port on your router ([section 4](#4-open-the-ports-on-your-router));
  - your server's name points at your home connection, so its players can see your home's IP address, and an attack on the server is an attack on your home internet.
- **A rented server (VPS)** is always on, has a fixed address that is not your home's, and has no router to set up. A small Linux one is enough to start. Watch its memory and disk as the community grows: lobbies being watched keep their matches' streams (up to 8 MB each), and the ranked sets' replays are kept for 30 days by default.

**A name.** Players reach the server by a name, never by an address. The wizard offers a free [DuckDNS](https://www.duckdns.org/) name (a name ending in `.duckdns.org`), which follows your home address when your provider changes it, or a domain of your own.

## 2. Download and start IKEMEN Server Host

Download the file for your computer from the fork's [Releases page](https://github.com/RollinJay/IkemenGo-Nakama/releases): `ikemen-host-<version>-<os>-<arch>`, where `<os>` is `windows`, `macos` or `linux` and `<arch>` is `amd64` (Intel and AMD) or `arm64` (Apple silicon, Windows on Arm, Raspberry Pi). Choose a tagged release; `nightly` (files named `ikemen-host-dev-…`) changes after merges to `main`.

Every release lists the SHA-256 of each file in `SHA256SUMS.txt`, and `SHA256SUMS.txt.sig` signs that list with the fork's release key. IKEMEN Server Host itself checks that signature before it uses any game file from the fork. To check the file you downloaded against `SHA256SUMS.txt`: on Windows, run `Get-FileHash <file>` in PowerShell and compare the hash with the file's line; on Linux, `sha256sum <file>`; on macOS, see below.

The program is not code-signed, so Windows and macOS warn the first time. The steps below get past the warning; they are the same for every unsigned program.

When it starts, IKEMEN Server Host opens a page in your browser at `http://127.0.0.1:7380`. The page is only reachable from this computer. Closing the browser changes nothing; run `ikemen-host` again (or double-click it) to open the page again.

### Windows

1. Unzip the file into a folder of its own. Keep the DLL files next to `ikemen-host.exe`: PostgreSQL needs them on PCs without the Microsoft Visual C++ runtime.
2. Double-click `ikemen-host.exe`.
3. **"Windows protected your PC"** (SmartScreen): click **More info**, then **Run anyway**. Windows asks this once per downloaded version.
4. A console window opens and says to keep it open while your server runs: closing it stops the server. With **Start with this computer** on ([section 5](#5-keep-the-server-online)), the background copy, `ikemen-host-bg.exe`, runs the server with no window from your next logon; until then, keep this window open.

**Smart App Control.** On a Windows 11 PC where Smart App Control is on, Windows blocks unsigned programs with no way to allow them, and that includes Nakama and PostgreSQL. The first page of the wizard reads its state and says so. Smart App Control can be turned off in Windows Security → App & browser control → Smart App Control; read Windows' note there first, since on some Windows versions it cannot simply be turned back on. A VPS is the other way.

**A user name with letters outside English** (`C:\Users\Jürgen`): PostgreSQL may fail in such a folder. The wizard says so and offers `C:\IkemenHost` as the data folder instead. Let ikemen-host make that folder itself: a folder made by hand under `C:\` lets every user on the PC change it, so ikemen-host refuses it.

The **Windows firewall** asks once whether Caddy and ikemen-host may use the network: see [Firewalls](#firewalls).

### macOS

The simplest way avoids Gatekeeper's warning altogether, because files downloaded with `curl` are not marked as downloaded from the internet. In Terminal, with the version and the architecture you want (`arm64` for Apple silicon, `amd64` for Intel):

```bash
mkdir -p ~/ikemen-host && cd ~/ikemen-host
```

```bash
v=v1.2.3; f=ikemen-host-$v-macos-arm64.tar.gz
curl -fLO https://github.com/RollinJay/IkemenGo-Nakama/releases/download/$v/$f
curl -fLO https://github.com/RollinJay/IkemenGo-Nakama/releases/download/$v/SHA256SUMS.txt
grep " $f\$" SHA256SUMS.txt | shasum -a 256 -c
```

The last line must print `<file>: OK`. Then unpack and start it:

```bash
tar xf "$f" && ./ikemen-host
```

If you downloaded the file with a browser instead, macOS blocks it the first time: open it once (double-click), click **Done**, then go to System Settings → Privacy & Security, scroll down to the message about `ikemen-host` and click **Open Anyway**. Double-clicking the program opens a Terminal window, which is expected: leave it open while the server runs, or turn on **Start with this computer**.

macOS may also ask:
- whether `caddy` and `ikemen-host` may **accept incoming network connections** (when the macOS firewall is on): click **Allow**;
- whether `ikemen-host` may **find devices on your local network** (it asks the router for its public address and for port mappings): click **Allow**. If you denied it, the public-address check asks you to type the router's address by hand instead.

Keep the game folder out of Desktop, Documents and Downloads if you can: macOS asks for permission before a program writes there, and the background copy that starts at login cannot ask.

### Linux

```bash
mkdir -p ~/ikemen-host && cd ~/ikemen-host
```

```bash
tar xf ~/Downloads/ikemen-host-v1.2.3-linux-amd64.tar.gz && ./ikemen-host
```

Run it as your ordinary user, never as root: PostgreSQL refuses to run as root, and so does IKEMEN Server Host. On a VPS where you log in as root, create a user first (the wizard shows these commands too) and log in as that user:

```bash
adduser ikemen && loginctl enable-linger ikemen
```

File managers such as Files (Nautilus) do not start programs on a double-click. `./ikemen-host install-desktop` installs the bundled `ikemen-host.desktop` so the program appears in your app menu (it opens in a terminal window).

**On a computer without a screen** (a VPS or a home server you reach by SSH), start it in the background, so it keeps running when you end the SSH session, and open the page through an SSH tunnel from your own computer:

```bash
~/ikemen-host/ikemen-host run --background --no-browser
```

```bash
ssh -L 7380:127.0.0.1:7380 you@your-server
```

Then run `~/ikemen-host/ikemen-host open --print` on the server and open the address it prints in your own browser. Every step also has a command ([Commands and headless servers](#commands-and-headless-servers)).

### The data folder

Everything IKEMEN Server Host makes (the programs it downloads, the databases, the keys, the logs) goes into one data folder:

| OS | Data folder |
|---|---|
| Windows | `%LOCALAPPDATA%\ikemen-host` |
| macOS | `~/Library/Application Support/ikemen-host` |
| Linux | `~/.local/share/ikemen-host` (or `$XDG_DATA_HOME/ikemen-host`) |

The wizard's first page shows the folder in use. To use another one, close the app and start it again with `--data <folder>` (Settings shows the folder too). **Start with this computer** remembers the folder you started with.

- **Windows**: right-click `ikemen-host.exe` and choose **Create shortcut** (on Windows 11, **Show more options** first). Right-click the new shortcut, choose **Properties**, and at the end of **Target** add a space and `--data "D:\IkemenHost"` (your folder, in quotes). Start the app with that shortcut from now on.
- **macOS and Linux**: in Terminal, in the folder with the program, run `./ikemen-host --data ~/IkemenHost` (your folder).

 The folder must be on a drive that keeps file permissions: a USB stick or SD card formatted FAT32 or exFAT is refused, because the keys and passwords in it must be readable by you alone. Never put it inside your game folder.

## 3. Make a server for your game

On the first page, choose **Make a server for my game**. The wizard saves after every step, so closing the browser loses nothing (the first page then offers **Continue where you left off**). Each step has a short "Why this step" and a list of checks, each green, yellow (a warning) or red; **Next** goes on once nothing is red. **Back** goes to the step before, and **All steps** lists them all; the steps you finished are links you can jump back to.

1. **This computer.** The computer, its free disk space, whether you started the program as an administrator, the **Data folder**, and **Can people reach this computer?**: IKEMEN Server Host asks your router for its internet address (it only reads; nothing on the router changes, and nothing is sent to any website) and warns about CGNAT or double NAT before you download anything. If the router does not answer, that is fine: you can copy the "WAN IP" or "Internet IP" from the router's status page into the router field, or carry on. When a home server cannot work, the page offers **Use a rented server (VPS) instead**, with the steps.
2. **Programs.** Nakama, PostgreSQL and Caddy, with their size, source and license. **Download what is missing** fetches them and checks each against a fingerprint built into the program. **Use a copy I already have…** uses programs you already have instead.
3. **Your game folder.**
   - **I already have a game folder**: choose the **Game folder** (**Browse…** opens a folder picker) and click **Look at this folder**. The page says what it found: the engine programs, whether the engine is a fork build with online play, the screenpack, its online menu items, and whether a server file (`data/online/servers.json`) is there yet. An engine that is not a fork build can be updated with **Update the engine files from the fork…**: it lists the files it would replace and, after **Back up and replace**, makes a backup zip first.
   - **Start a new game folder from the IKEMEN GO fork**: choose **Which release** (**The latest release (recommended)**, the **Nightly build**, which changes after merges to `main`, or **A release I name**), the systems to include, and **Make the game folder here** (a new, empty folder), then click **Download and unpack**. Every file is checked against the release's signed checksums.
4. **Game identity.**
   - **Game id** (lowercase letters, digits and `_`): your game's name for ratings and leaderboards. Keep it for the game's whole life: changing it starts every rating over.
   - **Build** (letters, digits, `.`, `_` and `-`): only copies of the same build are matched or join the same lobby. Change it whenever two versions could not play each other: new characters, stages or screenpack, `save/config.ini`'s `[Common]` section, the scripts, or the engine.
   - **Title**: the game's name as players see it. **Your name as the game's creator**: shown to regional hosts and in the server menu.
   - **Your server's region**: NA West (`us-west`), NA East (`us-east`), Central America (`latam`), South America (`sa`), Europe (`eu`), Middle East (`me`), Africa (`af`), South Asia (`sas`), Southeast Asia (`sea`), East Asia (`asia`), Oceania (`oce`), or **Other (type it)** with a **Region id** and **Region name**. The **Server id** is filled in as `<game>-<region>`. The region is where your server's players search first (see [Region priority](README.md#region-priority)); a region outside the list has no nearby regions.
5. **Ranking.** How ranked sets change ratings (the **Ranking style**), the numbers, levels, ranks and titles players see, and the **Ranked match rules** of every ranked set ([Set up your ranking](#set-up-your-ranking)). **Check** shows what the server will log; like every **Check** button in the wizard, it changes nothing. You can change all of this later.
6. **Public name (HTTPS).** **How players find your server**:
   - **Free DuckDNS name** (recommended): go to www.duckdns.org, sign in (with a Google, GitHub or other account), type a name in "sub domain" and press "add domain". Paste the "token" shown at the top of that page into **DuckDNS token**, and type the name, without `.duckdns.org`, into **Your DuckDNS name**. **Put this server under a sub-name** lets one DuckDNS name serve several servers. The page shows **Players will connect to:** the full name. The token stays in a protected file on this computer and is only ever sent to DuckDNS.
   - **My own domain**: type the full **Server name (host)**, such as `play.example.org`, and add an `A` record for it pointing at your public IPv4 address; the page shows that address when the router told it.
   - **A rented server (VPS)**: the same, with a name whose `A` record points at the VPS; the Ports step then shows the VPS firewall steps instead of the router's.
   - **My internet provider blocks incoming port 443** (with DuckDNS): see [The alternate port](#the-alternate-port).
7. **Ports and router.** **This computer on your network** (its address, hardware address and router), **Forward this port on your router** (the table of [section 4](#4-open-the-ports-on-your-router), with your values), where to find it on common routers, and the firewall. Under **Options**, **UDP relay** is on by default: it helps players whose connections can't reach each other directly, and needs one more forward. **Try automatic (UPnP/NAT-PMP)** asks the router to forward by itself.
8. **Start the server.** Click **Start the server**. A live checklist: "Database folder created and started", "Nakama running and healthy", "Caddy running; a local secure request works", "UDP relay listening", and then "The internet reached this computer (certificate obtained)", which turns green when Let's Encrypt has reached your computer through the router and issued the certificate. Until then the page says what to check. The last line, "Players on your own network can reach it", is explained in [Hairpin NAT](#hairpin-nat-playing-on-the-servers-own-network).
9. **Start with this computer.** Tick **Start the server when I log in to this computer** ([section 5](#5-keep-the-server-online)).
10. **Your keys.**
    - **Root key passphrase**: your game's master key is locked with it. 12 characters or more; a few unrelated words work well. Type it twice. **Don't keep the root key on this computer** keeps it only in the backup file; renewing the publishing key then asks for that file.
    - **Recovery key passphrase**: a second key for emergencies, with its own passphrase (it may be the same, but a different one is safer). **Skip the recovery key** is possible after ticking that you understand what it means.
    - Click **Make my keys**. The page shows **Your key fingerprint**, such as `K7QX-M2PA-5DFE-WJ3R`, then **Download the root key** (`root.ikkey`) and **Download the recovery file**. **Download them now**: they are offered only on this page. Tick **I downloaded the root key file and keep a copy outside this computer** and **I saved the recovery file somewhere other than this computer** (a USB stick in a drawer, a password manager). This computer forgets the recovery key.
    - The **publishing key** is made too: it signs your server list whenever it changes (and at least once a week), without asking for a passphrase. The root key allows it for 120 days at a time.

    [Section 9](#9-your-keys-in-plain-words) explains the keys.
11. **Add multiplayer to your game.**
    - **Your server list**: your signed list went online when your keys were made, with your own server in it. **Publish my server list again** sends it again (only needed if it failed).
    - **Write the game's server file**: writes `data/online/servers.json` in your game folder: your server, plus the list's address and your public keys, so every copy of the game checks that a list really comes from you. The old file is kept as a backup.
    - **Online menu items**: the ones your screenpack has (QUICK MATCH (ONLINE), RANKED MATCH (ONLINE), ONLINE LOBBIES, ONLINE RANKINGS, TOURNAMENTS, and ONLINE SERVER for the server menu). **Add the missing items** adds them to the screenpack's online submenu, before its Back item, after a backup. See [Screenpack integration](README.md#screenpack-integration).
12. **Make the zip.** Tick the **Systems** (Windows, Linux, macOS) and, for an Android zip too, give **Android: the fork's APK file**. **Make the zip** builds one zip per system in the data folder's `dist/` and lists them. It leaves out everything that belongs to your own PC (your own sign-in `save/nakama_device_id`, logs, replays, caches) and refuses to build a zip that would contain a key, a password or the data folder. Then **Go to the dashboard** opens the Dashboard.

The **Dashboard** is described in [section 10](#10-day-to-day).

**Test before you share it.**

1. Give a copy of the game to someone on another network, or put a second PC on a phone's hotspot. On a phone on mobile data, `https://<your name>/healthcheck` shows `{}`.
2. Both sign in and choose online names.
3. Quick Match: both get matched, play a fight, and see the same result.
4. Lobbies: one creates a lobby, the other joins it by its room ID, and they play.
5. The game's log names the way each fight connected: `Nakama P2P: connected to the other player over direct ...` (or `ipv6`, or `relay`).

## 4. Open the ports on your router

Players, Let's Encrypt and the regional hosts' checks all come in through one TCP port. The fights need no port on the server: they go between the players' games, or through the server's HTTPS port when nothing else works.

### What to forward

The Ports page shows this table with your computer's own addresses and ports filled in:

| Protocol | Router (outside) port | To this computer's LAN address, port | Needed? |
|---|---|---|---|
| TCP | 443 | 8443 | yes |
| UDP | 17360 | 17360 | only with the UDP relay on |

- `8443` is where Caddy listens. If another program on this computer already uses 8443, IKEMEN Server Host picks the next free port (8444, …) and the page shows it: forward to that one.
- **Never forward 7350, 7351 or the database's port.** Nakama, its console and the database listen on this computer only; players reach Nakama through Caddy.
- Without the UDP forward, fights that cannot connect directly fall back to the relay over port 443. Nothing breaks.

### How to forward a port, on any router

1. **Give this computer a fixed address on your network.** In the router's settings, find **DHCP reservation** (also called *Static lease*, *Address reservation* or *Manually assigned IP*) and reserve the LAN address the Ports page shows for this computer's network card (its MAC address is on the page too). Without it, the forward breaks the day the computer gets another address.
2. **Open the router's settings.** The Ports page links to your router (`http://<gateway address>/`). The password is often on a sticker on the router, or set in your provider's app.
3. **Find the forwarding page.** Its name varies: *Port Forwarding*, *Virtual Server*, *NAT*, *Port Mapping*, *Applications & Gaming*, or under *Firewall*.
4. **Add a rule**: a name (such as `game server`), protocol **TCP**, outside (external, public, WAN) port **443**, the computer's LAN address, inside (internal, private, LAN) port **8443**. If the router asks for a range, give the same port as start and end. Save.
5. With the UDP relay on, add a second rule: protocol **UDP**, outside port **17360**, the same LAN address, inside port **17360**.
6. Back in IKEMEN Server Host, start the server and watch **The internet reached this computer**. Then check from outside, on a phone on mobile data: `https://<your name>/healthcheck` shows `{}`.

Where the forwarding page usually is (menus change between models and firmware):

| Router | Port forwarding | Address reservation |
|---|---|---|
| Netgear | Advanced > Advanced Setup > Port Forwarding / Port Triggering | Advanced > Setup > LAN Setup > Address Reservation |
| TP-Link | Advanced > NAT Forwarding > Virtual Servers (or Port Forwarding) | Advanced > Network > DHCP Server > Address Reservation |
| ASUS | WAN > Virtual Server / Port Forwarding | LAN > DHCP Server > Manually Assigned IP |
| Linksys | Security > Apps and Gaming > Single Port Forwarding | Connectivity > Local Network > DHCP Reservations |
| Xfinity | Xfinity app > WiFi > View WiFi equipment > Advanced settings > Port forwarding | the app reserves the address when you forward |
| AT&T | Firewall > NAT/Gaming (add a Custom Service for the port) | Home Network > IP Allocation |
| Fritz!Box | Internet > Permit Access > Port Sharing | Home Network > Network > the device > "Always assign this network device the same IPv4 address" |
| Huawei | Advanced > NAT > Port Mapping (or Forward Rules > Port Mapping) | LAN > DHCP Server > Static IP / Address reservation |

**Automatic forwarding (UPnP / NAT-PMP).** The Ports page can ask the router to open the ports by itself (**Try automatic**, off by default). Most routers refuse to open port 443 this way, so you will probably need the steps above anyway. IKEMEN Server Host never replaces a forward that another computer already has, and refuses a router that offers another port than the one asked for. The automatic forwards last while the program runs.

### On a VPS

There is no router: players reach Caddy on port 443 directly. Open TCP 443 (and UDP 17360 with the relay) in the provider's firewall, and nothing else. An ordinary Linux user may not listen on ports below 1024; the wizard shows one of these commands to run once, as an administrator:

```bash
echo 'net.ipv4.ip_unprivileged_port_start=443' | sudo tee /etc/sysctl.d/50-ikemen-host.conf && sudo sysctl --system
```

This lets every program of every user on the VPS listen on 443 and above. Or, for Caddy alone:

```bash
sudo setcap cap_net_bind_service=+ep ~/.local/share/ikemen-host/programs/caddy/caddy
```

This one has to be run again after every Caddy update (the dashboard shows the command again when Caddy cannot listen). IKEMEN Server Host never runs `sudo` itself.

### The alternate port

Some internet providers block incoming port 443 at home. Let's Encrypt then cannot reach your computer, and neither can players. With a DuckDNS name, choose **My internet provider blocks incoming port 443** on the Public name page:

- forward the outside port **8443** (or another between 1024 and 65535 that you choose) instead of 443, to the same inside port as before (Caddy's, 8443 unless the Ports page names another);
- the certificate then comes through DuckDNS (a DNS check). That needs Caddy with the DuckDNS add-on, which IKEMEN Server Host does not download: get the `caddy-duckdns-…` file for your system from the IKEMEN release page, unpack it and run `ikemen-host programs use caddy <the caddy program from it>` first. The Public name page refuses the alternate port until the installed Caddy has the add-on;
- the game's server profile carries the port, so players need nothing extra; regional hosts' approval checks mark the port as unusual, which is expected.

With your own domain and a provider that blocks 443, use a VPS.

### CGNAT and double NAT

IKEMEN Server Host compares the public address your router reports with the one your name points to:

- **CGNAT**: the router's public address is in 100.64.0.0 to 100.127.255.255. Your provider shares one public address among many homes, so nobody can reach a server at your home. Ask your provider for a public IPv4 address (some give one on request, some for a fee), or use a VPS.
- **Double NAT**: the router's public address is a private one (192.168.x.x, 10.x.x.x, 172.16-31.x.x): your router sits behind another router or the provider's modem. Put the modem in bridge mode, or forward the ports on both devices, or use a VPS.
- **Mismatch**: your name points somewhere else. Wait a few minutes after a change; a VPN on the computer or the router also causes this.

### Hairpin NAT: playing on the server's own network

Many home routers cannot reach their own public address from inside the home ("hairpin" or "NAT loopback"). Players outside are fine, but your own copy of the game, on the same network as the server, cannot connect by the public name. The Start page checks this. When it fails, **Write a local profile for my copy** writes `data/online/servers-local.json` in your game folder, which connects straight to the server on this computer; start your game with `-nakama-config data/online/servers-local.json`. The zips never include that file. For other PCs in your home, add a line `<server's LAN address> <your name>` to their hosts file (this needs an administrator), or play from a phone hotspot.

### Firewalls

- **Windows Defender Firewall** asks the first time whether `caddy` and `ikemen-host` may use the network. Tick the network type and click **Allow**; Windows asks for an administrator's approval this one time. If you click **Cancel**, Windows adds a rule that **blocks** them and does not ask again: the Ports page then shows the commands that fix it, or use Windows Security → Firewall & network protection → Allow an app through firewall.
- **Windows' network profile.** If Windows treats your network as **Public**, it blocks your server even when you allowed it for private networks. The Ports page reads the profile; to change it, go to Settings → Network & internet → your connection → **Private network**. Do this only on your home network.
- The firewall rules point at fixed paths in the data folder (`programs\caddy\caddy.exe`, `bin\ikemen-host*.exe`), so updates neither ask again nor leave old rules behind. Until autostart copies ikemen-host into `bin`, the relay runs from wherever you started ikemen-host (for example your Downloads folder), so Windows asks about that copy; the firewall check looks at it too and shows the fix if it is blocked.
- **macOS**: the firewall is off by default; when on, it asks to allow incoming connections for `caddy` and `ikemen-host`.
- **Linux**: with `ufw` or `firewalld` on, the Ports page shows the commands to run, such as `sudo ufw allow 8443/tcp` and `sudo ufw allow 17360/udp`.

## 5. Keep the server online

**Start with this computer.** **Start the server when I log in to this computer** in the wizard, or **Settings** → **Start with this computer**, starts IKEMEN Server Host in the background when you log in. It first copies the program into the data folder's `bin/` (on Windows with `ikemen-host-bg.exe` and the DLL files next to it), so you can delete the downloaded copy. No administrator rights are needed:

- **Windows**: a Task Scheduler task at your logon (or, on PCs that forbid it, a "Run" entry), with the no-window `ikemen-host-bg.exe`. It starts when you log in, not at boot; for a boot start, set Windows to log you in automatically.
- **macOS**: a LaunchAgent at your login.
- **Linux**: a systemd user service. It runs without a login once lingering is on (`loginctl enable-linger $USER`, which the app tries and shows); without systemd, an autostart entry that needs a desktop login.

Turning it on starts nothing new right away: the copy you are using keeps running the server until you close it, and the background copy takes over at your next login or restart. Closing the window (or ending the SSH session) before then takes the server offline. To switch at once, close it and run `ikemen-host run --background`.

When it starts in the background, open the page with `ikemen-host` (or `ikemen-host open`) from a terminal or by double-clicking the program.

**Keeping the computer awake.** Windows and macOS put a PC to sleep after a while by default, and a sleeping PC is an offline server. While a server runs, IKEMEN Server Host keeps the computer from sleeping by itself (the screen may still turn off); the Dashboard says "Kept awake" or why it could not. Closing a laptop's lid or choosing Sleep still stops the server. **Settings** → **Keep this computer awake while a server runs** turns this off.

## 6. Invite regional hosts

A regional host is a friend who runs a server for your game near players in another region. You stay in charge: nobody is listed until you approve them, and you can pause or remove them at any time.

There are two ways to invite a host. A **host code** is the easy one: a short code that your friend types with your game's folder, and their request comes to you by itself. An **invite code** is the other way: a long code, your key fingerprint told another way, and a reply code sent back by hand. Both end in the same **Approval report** and **Add to the list**.

### With a host code

1. On **Regional hosts**, click **Host codes**. Add a **Private note (only you see it)** (such as who you give it to), and choose **How many hosts can use it** (10 by default, at most 100) and **Valid for (days)** (30 by default, at most 60, and never longer than your publishing key allows). Under **Only these regions (optional)**, you can pick regions with **Add this region** (the same choices as for an invite, including **Other (type it)**); with none, the host chooses any region.
2. **Make a host code** shows the code, `HOST-XXXX-XXXX-XXXX`, with **Copy** and **Copy the message**: "Want to host <your game> servers? Get IKEMEN Server Host (…), choose 'Host for a game', pick your <your game> game folder and type the host code HOST-…". Send it any way you like. There is no fingerprint to tell: the host's app checks the game's own keys in the game folder.
3. The host sets up their server ([section 7](#7-run-a-regional-server)) and presses **Send my request**. Their request arrives on **Regional hosts** → **Requests**, with a count on the tab and on the **Dashboard**: the operator, server name, region, address, which host code they used, and when it arrived.
4. Click **Check**. The **Approval report** is the one described below for a reply code, with the line "Answers an open host code" (and "In the host code's regions" when you chose regions). Read it, then click **Add to the list**. Or click **Decline**, with an optional reason (up to 200 characters) that the host sees.

A host code only lets people *ask*. A use counts when you add a host, not when they ask; when every use is taken, the code shows **Used up**. **Your host codes** lists each code with **Copy**, your note, its regions, how often it was used (`3 of 10`), when it expires and its status; **Cancel** stops one that reached the wrong people. Requests already sent with a cancelled code stay listed for you to decline, but they no longer take room from other hosts' requests. A request that waits 14 days expires. If the host sends a new request while you read the report (a changed name or address), **Add to the list** says so: click **Check** again to see the new one.

Host codes reach this app through your own server, so **IKEMEN Server Host must be running** to receive requests. In list-only mode your web server needs one more block ([section 8](#8-already-run-a-server-list-only-mode)); a list uploaded to another web host can't take requests, so use invite codes then.

### With an invite code

1. On **Regional hosts**, click **Invite a host**. Choose the **Region** (such as South America, or **Other (type it)** with a **Region id** and **Region name**), keep **Lock the region id** on unless they should choose, add a **Private note (only you see it)** (such as their name), and **Valid for (days)** (14 by default, at most 60).
2. **Make code** shows the **Invite code**, `IKH1-INV-…`, with **Copy** and **Save as file** buttons, and **A message to send with it**: **Copy the message** copies it with the code, ready to paste.
3. **Tell them your key fingerprint another way**: read it to them in a call, or send it in a different app from the code. Their app asks them to type its first 12 characters. This proves the invite came from you: anyone can make an invite that looks like yours, but not one with your fingerprint. The ready-to-paste message leaves the fingerprint out on purpose.
4. Your friend sets up their server ([section 7](#7-run-a-regional-server)) and sends you a **reply code**, `IKH1-REP-…`.
5. On **Regional hosts**, **Add a host from a reply code**: paste the code (or load the file) and click **Check this reply**. IKEMEN Server Host checks it and shows an **Approval report** with one line per check:
   - the reply belongs to your open invite, is for your list and your game's settings, and its server id and name are new in your list;
   - their server answers over HTTPS with a real certificate (this check goes from your computer to theirs, so it is a test from outside);
   - their server's info file is signed by their server's key and shows your game, build, settings and modules, and is recent. These values are **reported by their server**: they show mistakes and old setups, not dishonesty ([section 12](#12-security-checklist));
   - their server key works (no account is ever created);
   - the round trip time, for your information.

   Read the operator name, address and region against what you expect, then click **Add to the list**. The invite is then used up, and your list is published again.

The **Hosts** tab lists **Servers in your list**: region, address, operator, status, **Last check** (your computer checks each one every 10 minutes), **Settings** (whether they match yours), **List copy**, and **Your server seen**: when their server last fetched your list, which also tells you that your own server is reachable from there. **Pause** hides a server from players without removing it, **Resume** lists it again, **Remove** takes it off the list. Each one publishes the list again; **Publish now** publishes it by hand.

Changes to your ranking, ranked rules, build or title reach regional servers by themselves within about 15 minutes. A change of the server modules or of the Nakama version waits for each host's OK, because those run code on their computers.

The **Invites** tab lists your invites. **Revoke** cancels one that was not used yet; a reply to it is then refused.

The **Hosts** tab and the rest of this section are the same for hosts added either way.

## 7. Run a regional server

You received a host code or an invite code from a game's creator. You need the same as a creator ([section 1](#1-what-you-need)): a computer that stays on, a public IPv4 address and a router you can set up, or a VPS.

### With a host code

1. Download and start IKEMEN Server Host ([section 2](#2-download-and-start-ikemen-server-host)) and choose **Host for a game (I have a host code)**.
2. **Your game folder**: pick the game's folder, as the creator's zip unpacks it. On a VPS without the whole game, the game's `data/online/servers.json` file alone is enough. **Host code**: type the code (`HOST-…`; case, spaces and dashes don't matter). Click **Check this code**. The app reads the game's own server list address and keys from the folder, asks the creator's server for an invite, and checks that it is signed by the game's keys: no fingerprint is needed. If the folder has no server list, the game's zip was made without online lists: ask the creator for an invite code instead. The page then shows **This invite**, as below. If the creator changes the game's settings or server code between your check and the setup, the setup stops and asks you to check the code again, so you only ever run server code you reviewed.
3. Go on as with an invite code, steps 3 to 7. On **Your server**, the **Region** list offers only the regions the creator chose, if they chose any.
4. **Send my request.** Tick the same box as for a reply code (your server's address will be listed for every player of the game), then click **Send my request**. The page says "Sent." and the Dashboard says "Waiting for approval", then "Approved: listed since <date>", or "Declined by the creator: <reason>". If the request can't be sent (the creator's app is not running, or their server can't be reached), the page says why and offers **Make a reply code instead**: send that to the creator as below.

### With an invite code

1. Download and start IKEMEN Server Host ([section 2](#2-download-and-start-ikemen-server-host)) and choose **I have an invite code**.
2. **Your invite.** Paste the **Invite code** (or load the `.ikinvite` file) and type **the first 12 characters of the creator's fingerprint** (`XXXX-XXXX-XXXX`), which they told you another way, then click **Check this code**. If the characters do not match, stop: the code was not made by the person you talked to. Nothing is downloaded before this check. The page then shows **This invite**: the game, its build, the creator, the suggested region, the Nakama version, the **Server code (modules)**, when the invite expires, and the ranking settings and ranked match rules.
   - **Official fork release** modules are the fork's own: the modules built into your copy of IKEMEN Server Host, or those of a stable fork release (`vX.Y.Z`) that is not older than your copy. Your copy checks that itself against the release's signed checksums.
   - **Custom (review below)** modules are code the creator wrote. The page lists the new, changed and removed files, shows each new file whole and each changed file as its differences from this program's own modules, and points at some lines worth a look (network access, the server's whole database, files, settings, names built at run time). Those pointers cannot prove that code is safe: read the code. You must tick **I reviewed the custom server code above and accept to run it** to go on. Accept only from a creator you trust. A fork nightly, test or pre-release build, and a fork release older than your copy, are reviewed the same way, and the page says why.
3. **This computer.** As in [section 3](#3-make-a-server-for-your-game), step 1, with **Can people reach this computer?**.
4. **Programs.** Click **Download what is missing**. The Nakama version is the creator's choice; PostgreSQL and Caddy are this program's own.
5. **Your server.** The **Region id** (fixed when the creator locked it) and **Region name**, the **Server id**, the **Server name players see**, and **Your name (operator)**, which players and the creator see (1 to 32 plain characters, such as "Toni").
6. **Public name (HTTPS)** and **Ports and router**: as for a creator ([section 3](#3-make-a-server-for-your-game), steps 6 and 7, and [section 4](#4-open-the-ports-on-your-router)).
7. **Start the server**: it first downloads the creator's server code and checks it. Then **Start with this computer**.
8. **Reply code.** First, a box to tick: your server's address (and so this connection's public IP address) will be listed for every player of the game, and players' games will contact it to measure ping. Then **Make my reply code** shows **Your reply code**, `IKH1-REP-…`, with **Copy** and **Save as file**. Send it to the creator. The Dashboard says "Waiting for approval" until your server appears in the creator's list, then "Approved: listed since <date>". Your server's **More** page shows the code again (**Reply code**), and so does `ikemen-host reply <server-id>`.

Afterwards:

- Your server follows the creator's ranking, rules, build and title by itself. A new modules bundle, a new Nakama version or a new game id waits for you: the Dashboard says **Update from <creator>** with **Review it**, which opens **Updates** on your server's page, with the same review as above and **Apply the update** (`ikemen-host apply-pending <server-id> [--review]` on the command line, which prints the same review with the code; custom server code also needs `--accept-custom-modules` after you read its review). A change of `ranked_env` that keeps players' replays longer or larger than now waits for you too. Only the update you looked at is applied: if the creator changes it meanwhile, you're asked to look again. A server you stopped stays stopped; the new settings are used when you start it.
- Your server mirrors the creator's list, so players still get it when the creator's server is down.
- Your server's accounts and ladder are its own: players who move between servers start over on each.
- To stop hosting, tell the creator so they remove you, then stop the server. If you stop without telling them, the game skips your server once it stops answering.

## 8. Already run a server? List-only mode

If your game already has a server (the [server kit](server-kit/README.md), `Ikemen_GO -server`, or your own setup) you can keep it and use IKEMEN Server Host only for the keys, the invites, the approvals and the signed list. It then starts no Nakama, PostgreSQL or Caddy of its own and never listens on 443 or 8443, so it can run on the same computer as your server.

1. Choose **I already run a server for my game (list only)**.
2. **This computer**, **Your game folder** and **Game identity** as in [section 3](#3-make-a-server-for-your-game). The game identity must match what your server uses.
3. **Your existing server**: filled in from your game's `data/online/servers.json` (with several servers in it, **Which of the game's servers is yours?**): the **Server id**, **Host**, **Port**, **Server key** (public by design: the game already ships it), **Region id** and **Region name**. Under **Import settings from its Nakama config**, give **Its Nakama config file (nakama.yml)**, from which only the ranking settings and the modules folder are read (its passwords stay where they are), or **Its modules folder**, and the **Nakama version** (or the path to its `nakama` program, to read the version).
4. **Ranking (from your server)**: the ranking is shown, not edited. Change it on your server, then import again.
5. **Your keys**: as in [section 3](#3-make-a-server-for-your-game), step 10.
6. **Where the list is served.** Every publish writes `servers.json` (the signed list), `info.json` and the modules bundle into the **Export folder** (by default `public/export` in the data folder). Your web server must serve that folder at `https://<your name>/.well-known/ikemen/`. With Caddy, add this to your site's block in your Caddyfile, with your export folder's path (the page shows it with the right path, and a **Copy** button):

   ```caddyfile
   handle_path /.well-known/ikemen/* {
   	root * "/home/you/.local/share/ikemen-host/public/export"
   	header Cache-Control "max-age=300"
   	file_server
   }
   ```

   Then reload Caddy. The page checks `https://<your name>/.well-known/ikemen/servers.json` until it shows the newest list. Another web server works the same way. **No Caddy? Upload the files instead**: run `ikemen-host publish --export-dir <folder>` after each change and upload the folder's files to any HTTPS web host (GitHub Pages and the like). Then type the address of the uploaded `servers.json` (such as `https://you.github.io/mygame/servers.json`) in **List address (only if another web host serves the files)** on the **Your existing server** step, before **Your keys**, so your list, your invites and the game's server file name that address.

   **For host codes**, the page shows a second block with a **Copy** button. Add it in the same site, above the first one, then reload Caddy:

   ```caddyfile
   handle /.well-known/ikemen/join/* {
   	reverse_proxy 127.0.0.1:7381
   }
   ```

   It passes hosts' requests to IKEMEN Server Host on the same computer (port 7381, the `inbox_port` in `host.json`). It works only when Caddy runs on the same computer as IKEMEN Server Host and the app keeps running. Use Caddy for this block, or a web server that sets `X-Forwarded-For` to the visitor's address the way Caddy does: the limits on guessing codes count by that address. Uploaded the files to another web host instead? Host codes need your own web server: use invite codes ([section 6](#6-invite-regional-hosts)).
7. **Add multiplayer to your game** and **Make the zip** as in [section 3](#3-make-a-server-for-your-game), steps 11 and 12.

The program then only publishes, checks the regional hosts and serves its page.

## 9. Your keys, in plain words

Every copy of your game carries your **public** keys. It accepts a server list only when it is signed by one of your private keys, so nobody else can add a server to your game, change where it connects, or hide your servers: a forged list is simply refused.

| Key | What it is for | Where it lives |
|---|---|---|
| **Root key** | Your game's master key. Its fingerprint is what regional hosts confirm. It renews the publishing key's permission and changes keys. | Encrypted in the data folder with your passphrase (unless you chose not to keep it on this computer), and in the backup file you downloaded. |
| **Recovery key** | The emergency key: it can replace a lost or stolen root key. Nothing can take its power away. | Only in the file you saved, away from this computer. |
| **Publishing key** | Signs the server list (whenever it changes, and at least once a week) and invites, unattended. It works only with a permission from the root key that lasts at most 120 days. | In the data folder. |
| **Host key** | Every IKEMEN Server Host's own key: it signs a regional host's reply and its server's info file. | In the data folder. |

**Passphrases** are never stored anywhere. Write them down or keep them in a password manager. Without the passphrase, the key file is useless, to you as well.

**Renew every 120 days.** From 30 days before the publishing key's permission ends, the Dashboard reminds you; on **Keys**, click **Renew the publishing key** (`ikemen-host key delegate`). It asks for the root key's passphrase (and its backup file when it is not kept on this computer). **After a new root key** (made with the recovery key, or added with `key add-root`), the zips your players have do not know the new root yet, so every renewal, and **My publishing key was stolen: replace it**, also needs the recovery key: the page then asks for the **Recovery file** and its passphrase (`ikemen-host key delegate --recovery f.ikkey`). This stays so for as long as players may still use zips made before the new root. If it runs out, your list is no longer published: players keep using the last one they have and still see your own server, but a list older than 30 days past its date stops showing the regional servers.

**What to keep, and where.**

- `root.ikkey` (the root key's backup) and its passphrase: somewhere safe, not only on the server computer.
- The recovery file and its passphrase: somewhere else again, offline if you can. Never on the server computer.

**When something goes wrong.**

- **You lost the root key** (the computer died, the file is gone, you forgot the passphrase): the publishing key keeps working until its permission ends. Before then, on **Keys**, open **Use the recovery key…**, choose your **Recovery file** and type its passphrase, tick the keys to revoke, tick **Make a new root key** with a new passphrase, and click **Use the recovery key** (`ikemen-host key recover`): it makes a new root key and a new publishing key, and tells every game to stop trusting the old publishing key. Revoke the lost root key in the same step if anyone else could have its file. Players follow without a new zip.
- **The server computer was broken into** (the publishing key may be stolen): on **Keys**, under **The publishing key was stolen**, click **My publishing key was stolen: replace it** (`ikemen-host key revoke-publishing`); it needs the root key's passphrase (and its backup file if you did not keep it on the computer). IKEMEN Server Host makes a new publishing key and publishes a list, signed by the root key, that tells every game to stop trusting the old one. Then look after the computer itself: anything else on it may be stolen too.
- **The root key was stolen** (the file *and* its passphrase): use the recovery key to revoke the root key and anything the thief added, and to make a new root key. Games trust the recovery key from their first start, so even old copies of your game follow.
- **The recovery key was stolen**: it outranks everything, so the only remedy is a new zip with new keys. This is why it never stays on the computer.
- **Both the root and the recovery key are lost**: the list keeps working until the publishing key's permission ends (at most 120 days). After that you need a new zip with new keys, and players who keep the old zip see only your own server.

**After a recovery or a revocation, wait before changing the list.** The list that carries a key change stays published until your next change to the list (approving, pausing or removing a host, a ranking change) or for 7 days. Only players whose game fetches the list during that time learn about the change. So for 7 days, avoid changing anything that republishes the list; waiting longer gains nothing, because after 7 days the list is published again without the key change. This is a known limit of this version: a player whose game does not go online in that window never learns that the old key was revoked, and a thief holding that key could still show such a player a list of their own (they can neither read nor change anyone's account with it).

**Changing a key on purpose.** `ikemen-host key add-root --out new.ikkey` adds a new root key next to the old one (the page has no button for it); ship it in your next zip. Old zips learn it from the list.

**Another computer, the same keys.** **Import a root key file** on **Keys** (`ikemen-host key import root.ikkey`) brings your root key backup into this computer's data folder.

## 10. Day to day

The links at the top of the page are **Dashboard**, **Set up** (the first page, to run a setup again or add another server), **Regional hosts** and **Keys** (for a creator), **Programs** and **Settings**.

The **Dashboard** shows one card per server: whether the database, Nakama, Caddy and the relay run, how long it has been running, the certificate, and whether the computer is kept awake, with **Start**, **Restart**, **Stop**, **Logs** and **More**. It also reminds you when the publishing key needs renewing, and when you have no recovery key.

**More** opens the server's own page:

- **Overview**: the status, **Start**, **Restart**, **Stop**; **Open the Nakama console** (Nakama's web console, on this computer only, which looks up and bans accounts and deletes messages) and **Copy the console password**; **Back up now** ([section 11](#11-backups));
- **Logs**: **App** (the supervisor's), **Database**, **Nakama**, **Caddy** and **Relay**, live (**Follow new lines**); `ikemen-host logs` also has DuckDNS's (`ddns`) and the program's own (`host`). Passwords, keys and tokens are removed before anything is written;
- **Ranking**: the ranking and ranked rules editors ([Set up your ranking](#set-up-your-ranking));
- **Public name and ports**: **Check again** checks them, including the hairpin check;
- for a regional server, **Reply code** and **Updates**.

**Programs** lists the versions installed, with **Update** (it downloads and checks first; the servers restart afterwards). PostgreSQL is updated only within its major version (17.x); a new major version needs a new database folder and is not offered yet. **Check for a newer IKEMEN Server Host** asks GitHub for a newer version of this program.

**Settings**: **Start with this computer**, **Forward ports automatically (UPnP/NAT-PMP)**, **Keep this computer awake while a server runs**, **Check for a newer IKEMEN Server Host once a week** (off by default), **Port of this page** (a free port from 1024 to 65535, checked when you save; it takes effect after a restart of the app), the **Data folder** it uses, and **Log out of this page**.

**A new release of your game** that cannot play the one before it: change the build, publish, and build and share the new zip. Keep the game id: ratings and leaderboards are kept per game id. This version's Dashboard has no box for the build: click **Set up** at the top of the page, choose **Make a server for my game** again, use the same game id and server id (your keys are kept; the wizard says "Your keys already exist."), change **Build** on **Game identity**, and finish the steps up to **Make the zip**. Regional servers follow the new build by themselves.

**Moderation** of the ranked sets (claims, replays, settling disputes) uses the RPCs in [Moderator RPCs](README.md#moderator-rpcs), called from this computer.

**Moving the server** to another computer: copy the whole data folder while IKEMEN Server Host is stopped ([section 11](#11-backups)), and move the name with it (DuckDNS follows by itself). Players' copies name the server by its name, not its address, so they keep working.

## 11. Backups

**Back up now** (on the Dashboard, click the server's **More**; it is on the **Overview** tab, under **Back up**), or `ikemen-host backup <id>`, stops that server, copies its database and settings into `backups/<id>-<date>.zip` in the data folder, and starts it again. Players are disconnected for a few seconds. This is the backup method of this version: stop, copy the folder. Keep copies on another computer, and try restoring one now and then.

That zip restores the server into the same data folder: stop the server, replace `servers/<id>/pg`, `servers/<id>/server.json` and `servers/<id>/settings.json` with the copies from the zip, and start it. It does not hold the server's passwords (`secrets/`), which the database needs. To keep everything, or to move to another computer, stop IKEMEN Server Host and copy the **whole data folder**, which keeps its permissions on Windows and macOS; on Linux use `tar` (PostgreSQL refuses a database folder that others can read). That copy holds every key and password: keep it as private as the folder itself.

Separately, keep the root key's backup and the recovery file ([section 9](#9-your-keys-in-plain-words)).

## 12. Security checklist

What IKEMEN Server Host does for you:

- **One port open.** Only Caddy (TCP 443 at the router) and, with the relay, UDP 17360 face the internet. Nakama, its console and the database listen on this computer only.
- **The page is yours alone.** The setup page listens on 127.0.0.1 only and refuses other websites and other programs' pages, for every request. Your browser opens a private sign-in file (the one-time token is never on a command line, where other users of the computer could read it); the page then holds a cookie and a secret of its own, and the token is useless afterwards. A token used twice signs out the page it opened and the log says so. On Linux, a browser installed as a snap or flatpak may refuse to open that file (it sits in a hidden folder); then run `ikemen-host open --print` and open the link it prints.
- **The database is the server's alone.** On Linux and macOS PostgreSQL listens on no network port at all, only on a socket in the private data folder; on Windows ikemen-host checks that the database's and Nakama's ports belong to the programs it started. Nakama signs in to the database as an ordinary user that owns the game's database and nothing else; the database's administrator password is ikemen-host's alone. Server code (custom modules included) can change the game's data but cannot run programs or read files on your computer through the database. Servers made by earlier versions are converted at their next start.
- **Keys and passwords** are made at random for each server, written readable by you alone, never put on a command line, in a log, in a code, a list or a zip. A data folder on a drive that cannot keep them private is refused.
- **Signed lists.** Players' games accept only lists signed with your keys, and never a list older than one they already have, so a hijacked name or a hostile mirror can at most hold back updates.
- **Players' accounts are safe from other servers.** On every regional server, a player's game signs in with an ID made for that server alone, so a regional host cannot use what they see to take over the player's accounts elsewhere.
- **Player records are the server's.** The server modules refuse players' own writes to the records they keep (ratings, rankings, lobbies), so nobody can write themselves a rating. (`IKEMEN_STORAGE_GUARD=off` turns that off on a scratch test server; never on a real one.)
- **The server key is public by design**: every copy of the game carries it. The HTTP key is not: Caddy refuses it from the internet.
- **Downloads are checked**: Nakama, PostgreSQL and Caddy against checksums built into the program; the fork's files against the release's signed checksums.
- **Host code requests go through Caddy.** The part of the app that takes hosts' requests listens on this computer only (port 7381) and Caddy passes it the three addresses under `/.well-known/ikemen/join/` and nothing else. It answers only while a host code is open, checks the code before it reads anything else, limits how often one address may ask and guess codes (and how many wrong codes everyone together may try in an hour: after that it refuses all codes until the hour is over), keeps at most 100 waiting requests, and never writes a code into a log. A code is only sent in a request header, never in an address. A request adds nobody: you check and add every host yourself.

What you should know:

- **A regional server's info is self-reported.** Your checks of a regional server (its settings, its modules, its version) read what *their* computer says. They catch mistakes and outdated setups; a host who wants to cheat can report the right values while running something else, for example faking ratings on their own ladder. You cannot control another person's computer. Approve people you trust, and pause or remove a server whose players complain.
- **Regional hosts see their players.** Like any server, a regional server sees the IP addresses, names, chat and matches of the players who use it. The game says who runs each server and asks players before it contacts the servers to find the nearest.
- **A host code is a key to ask, not to enter.** Anyone who has it can send you a request until it is used up, expires or you cancel it; that is all. Give it to the people you mean, check each request, and cancel a code that went further.
- **Custom modules are code.** When you give regional hosts your own server modules, their computers run your code; their app shows them what it can do and asks them first.
- **Anyone can create accounts**, as many as they like, and pick their names. Watch the console, and ban whoever abuses it.
- **The server sees** accounts, names, chat, matchmaking, ranked claims and the ranked sets' replays. It does not see the fights: they are sealed between the two players' games, and when the server relays a fight it passes on what it cannot read.
- **A home server** shows your home's address to its players, and an attack on the server takes your home connection down with it; a VPS avoids both.
- **Keep the data folder private**: it holds every key and password. Keep it out of your game folder and out of any repository; the zip builder refuses to include it.
- **The program is not code-signed.** Download it only from the fork's Releases page, and compare the checksum ([section 2](#2-download-and-start-ikemen-server-host)).

For your players, [Security and privacy](README.md#security-and-privacy) says what the game protects and what it shows to whom; it is worth telling them.

## Set up your ranking

Your server decides how ranked sets change the ratings. Players cannot change it. You pick a preset, then change only what you need. Without settings, the server runs classic Elo and shows the plain ratings. The fields are in [Ranking settings](README.md#ranking-settings).

**With IKEMEN Server Host**, the wizard's **Ranking** step and the **Ranking** tab of a server's page do all of this with a form: four **Ranking style** cards, **What players see** (**Plain rating numbers**, or **Scaled levels** such as "Power level 9,001"), **Ranks** (**No ranks**, **Metal ranks (Bronze to Master)**, or **My own ranks**), **Titles**, **Placement, matching and repeat opponents**, and **Advanced settings** with every field. **Check** shows what the server will log, or what it would refuse. On the server's page, **Save and restart** saves, restarts Nakama and, with **Publish the new settings to my server list (regional hosts follow)** ticked, publishes the list. **Ranked match rules** sets the set length and the rules of every ranked match (rounds, round time, life, game speed, draw games, side switching, the winner keeping their character, auto guard, guard break, dizzy, red life). On the command line: `ikemen-host ranking describe`, `ranking check <file.json>` and `ranking set <server-id> --ranking <file.json> [--rules <rules.json>] [--no-publish]`. To see what a change would do to the leaderboard first, use the preview RPC below.

The four presets, as the value the editor's Advanced view shows (and the `--ranking` file holds):

Classic Elo: the loser of a set loses what the winner gains. This is what a server does with no settings.

```json
{"default":{"preset":"classic_elo"}}
```

Elo with the upset rule, Power levels and a title. A player who beats a much stronger one gains up to 32, but the stronger one loses only 16. Ratings slowly rise over time.

```json
{"default":{"preset":"elo_upset_rule","levels":{"label":"Power level","start":9001,"top":1000000000},"titles":[{"name":"God of Destruction","top":10,"min_wins":100}]}}
```

Glicko-2 with metal tiers. New and returning players move fast. New players play 5 placement sets before they get a tier and a place on the leaderboard. Sets against the same opponent count less after 3 a day.

```json
{"default":{"preset":"glicko2","tiers":{"preset":"metals"}}}
```

Ladder points. Players are ranked by points (here 25 a win and 12 a loss), with metal tiers whose floors hold. Matching still uses a hidden Elo rating, so losing on purpose buys no easier opponents.

```json
{"default":{"preset":"ladder_points","points":{"win":25,"loss":12}}}
```

Other settings for one game of your server:

```json
{"default":{"preset":"classic_elo"},"games":{"event_game":{"preset":"ladder_points"}}}
```

**On a server you run yourself** (the server kit, `Ikemen_GO -server`, or your own Nakama), the same value goes into Nakama's settings as `IKEMEN_RANKING`, in a settings file of its own:

```yaml
runtime:
  env:
    - 'IKEMEN_RANKING={"default":{"preset":"classic_elo"}}'
```

Check it with the game's program, which uses the server modules' own rules and prints what the server will log; fix each `WARNING` line:

```bash
Ikemen_GO -server-check-ranking ranking.yml -server-modules /path/to/the/server/modules
```

Preview it on the running server with its HTTP key (it writes nothing):

```bash
curl "http://127.0.0.1:7350/v2/rpc/ikemen_ranking_preview?http_key=<the HTTP key>&unwrap" \
  -d '{"game": "mygame", "ranking": "{\"default\":{\"preset\":\"glicko2\"}}"}'
```

The answer has the top 20 players now and after, the players in each tier, and warnings about what would need a reset ([Previewing a change](README.md#previewing-a-change)). Nakama reads the settings when it starts; its log then has one line per game, starting `ikemen ranking: default:`.

**Changing the base later.** Some changes alter what the stored numbers mean: the rating system (Elo to Glicko-2, or back), `initial_rating`, `rating_scale`, and turning ladder points on or off. The server never converts stored ratings. If your players already have ratings, reset the game's ranked data together with such a change. IKEMEN Server Host's editor warns that the changes need a ranked data reset and offers **Reset ranked data for <game>**, which asks you to type `RESET <game>` (`ikemen-host ranked-reset <server-id> --game <game> --confirm "RESET <game>"`), stops Nakama, deletes the ranked data and starts it again. On a server you run yourself, stop it, then run this in its database (`psql`), with your game's id in place of `mygame`:

```sql
DELETE FROM storage WHERE collection = 'ikemen_rating' AND key = 'mygame';
DELETE FROM storage WHERE collection = 'ikemen_rating_pairs' AND value->>'game' = 'mygame';
DELETE FROM storage WHERE collection = 'ikemen_ranking_state' AND key = 'mygame';
DELETE FROM leaderboard_record WHERE leaderboard_id = 'ikemen_rating.mygame';
```

Then start the server. Every player starts again at the initial rating. The records of past sets stay, for the moderators. Other changes need no reset: K, the upset rule, levels, tiers, titles, placement, the repeat limit and the matching windows take effect at the next start. One exception: turning on hidden placement (or raising `placement.sets`) does not remove the leaderboard entries players already have. To hide players who are placing again at once, stop the server and run only the last line above (`DELETE FROM leaderboard_record ...`). Each player who is not placing gets their entry back at their next set, or when they next look at their rating.

**Regional servers** take the creator's ranking with the list. A ranking change that needs a reset resets only the creator's server; each regional host decides about their own ladder.

**Old and new games.** Older game builds keep working with these settings: the answers only gain fields, and with `"show_tier_as_title": true` they show tiers as titles. Newer builds on a server with older modules show no tiers and hide HOW RANKING WORKS.

## Commands and headless servers

Every step of the pages has a command, for servers without a screen and for scripts. These go before the command: `--data <folder>` picks the data folder, and `--json` prints machine-readable output. `ikemen-host help` lists every command, and `ikemen-host <command> --help` its options.

```
ikemen-host                    start (or open the page of the one already running)
ikemen-host run [--no-browser] [--background] [--ui-port N]
ikemen-host open [--print]     open the page; --print prints a one-time link instead
ikemen-host quit               stop the running copy and its servers
ikemen-host version            print the version (starts nothing)
ikemen-host install-desktop    Linux: add IKEMEN Server Host to the app menu

ikemen-host setup creator [--answers f.json]
ikemen-host setup creator-external [--answers f.json]        list-only mode
ikemen-host setup join --answers f.json                       with game_folder and host_code in the answers
ikemen-host setup join <code|@file> --fingerprint XXXX-XXXX-XXXX [--answers f.json]

ikemen-host status
ikemen-host start [server-id|all] | stop [server-id|all] | restart [server-id|all]
ikemen-host logs <server-id> <postgres|nakama|caddy|relay|ddns|supervisor|host> [-n 200] [-f]
ikemen-host backup <server-id>
ikemen-host programs list | install [nakama|postgresql|caddy|all] [--version v] | use <program> <path>
ikemen-host ports [--server id] [--upnp on|off] [--check]
ikemen-host autostart on|off|status

ikemen-host ranking describe [--server id] | check <file.json> [--server id]
ikemen-host ranking set <server-id> --ranking f.json [--rules r.json] [--no-publish]
ikemen-host ranked-reset <server-id> --game <game> --confirm "RESET <game>"

ikemen-host hostcode new [--server id] [--note n] [--uses 10] [--days 30] [--region id[:label]]...
ikemen-host hostcode list | cancel <id>
ikemen-host requests list | check <id> | accept <id> [--allow-name] | decline <id> [--reason r]
ikemen-host invite create [--server id] --region r [--label l] [--note n] [--days 14] [--unlocked] [--out f.ikinvite]
ikemen-host invite list | revoke <invite-id>
ikemen-host approve <code|@file> [--yes] [--allow-name]
ikemen-host hosts list | pause|resume|remove <server-id>
ikemen-host publish [--export-dir dir]

ikemen-host reply <server-id> [--consent]          a regional host: print the reply code (again)
ikemen-host request-status <server-id>             a regional host: what the creator answered to your request
ikemen-host apply-pending <server-id> [--review] [--accept-custom-modules]
                                                   a regional host: apply the creator's update that waits for your OK
ikemen-host replace-creator <server-id> <code|@file> --fingerprint <all 16 characters> [--confirm REPLACE]

ikemen-host game inspect|write-profile|write-local-profile|add-menu-items|install-engine|zip --dir <game folder> [...]
ikemen-host modules bundle --out <dir>

ikemen-host key fingerprint | delegate [--days 120] | backup --out root.ikkey | import root.ikkey
ikemen-host key recovery --out f.ikkey | add-root --out new.ikkey | revoke-publishing
ikemen-host key recover --recovery f.ikkey [--revoke key]... [--new-root --out f.ikkey]
```

Commands that need a key's passphrase ask for it in the terminal, or read it from a file: `--passphrase-file` (the root key), `--recovery-passphrase-file` and `--new-passphrase-file`. `--root-file root.ikkey` gives the root key's backup when it is not kept on the computer. Without `--yes`, `approve` shows the report and asks before it adds the host. `hostcode new` prints the code alone on standard output and the message to send on standard error; `--region` may be given several times (with none, any region). `requests check` shows the same report as `approve` and exits with 1 when the host can't be added.

### Answers files

`setup` without `--answers` asks its questions in the terminal. With `--answers`, it reads them from a JSON file, the same answers the pages ask for. Secrets are never written in it: a DuckDNS token or a passphrase goes into a file of its own, which the answers name with a `*_file` field (`token_file`, `passphrase_file`). An answers file that holds a secret itself, or a field this version does not know (a typing mistake would otherwise do nothing), is refused.

A creator, with a DuckDNS name:

```json
{
  "programs": "download",
  "game_dir": "/home/me/Games/MyGame",
  "game": "mygame", "build": "MyGameOnline1", "title": "My Game Online", "creator_name": "Me",
  "server_id": "mygame-us-west", "region": "us-west", "region_label": "NA West",
  "ranking": {"default": {"preset": "elo_upset_rule"}},
  "ranked_rules": {"default": {"best_of": 3}},
  "public": {"kind": "duckdns", "name": "mygame", "token_file": "/home/me/duckdns.token"},
  "relay": true, "upnp": false, "autostart": true,
  "root_key": {"backup_out": "/home/me/mygame-root.ikkey", "passphrase_file": "/home/me/root-pass.txt", "keep_on_disk": true},
  "recovery_key": {"out": "/media/usb/mygame-recovery.ikkey", "passphrase_file": "/home/me/recovery-pass.txt", "saved": true},
  "write_game_profile": true, "add_menu_items": true,
  "zip": {"platforms": ["windows", "linux"]}
}
```

The fields:

| Field | What it holds |
|---|---|
| `programs`, `program_paths` | `download` (the default) installs Nakama, PostgreSQL and Caddy; `existing` uses the programs in `program_paths` (`{"nakama": "<path>", …}`) |
| `wan_ip` | the router's internet address, when it does not tell it itself (optional) |
| `game_dir`, `engine` | the game folder; `engine` starts a new one or updates it: `{"mode": "new"\|"update"\|"plan-update", "tag": "", "platforms": ["windows", …]}` (an empty `tag` is the latest release; `"nightly"` also needs `"nightly_ok": true`) |
| `game`, `build`, `title`, `creator_name`, `server_id`, `region`, `region_label` | the game identity (section 3, step 4) |
| `ranking`, `ranked_rules` | the ranking and the ranked rules, as in [Set up your ranking](#set-up-your-ranking) |
| `public` | `kind`: `duckdns` (the default, with `name`, optional `sub` and `token_file`), `domain` or `vps` (with `host`); `alt_port: true` and `port` for [the alternate port](#the-alternate-port) |
| `relay`, `upnp`, `autostart` | the UDP relay (on by default), automatic forwarding, start with this computer |
| `root_key` | `backup_out` (required: where the backup file goes), `passphrase_file`, `keep_on_disk` (true by default) |
| `recovery_key` | `out` and `passphrase_file`, and `saved: true` once the file is kept away from the computer; or `skip: true` with `skip_understood: true` |
| `write_game_profile`, `add_menu_items`, `write_local_profile` | the game-folder steps (section 3, step 11, and [Hairpin NAT](#hairpin-nat-playing-on-the-servers-own-network)) |
| `zip` | `platforms`, `android_apk`, `out_dir`, `exclude` |
| `existing` | list-only mode: your existing server's `server_id`, `title`, `region`, `region_label`, `public_host`, `public_port`, `server_key`, `game`, `build`, `creator_name`, `nakama_version`, and either `nakama_yaml` (its Nakama settings file, from which only the ranking settings and the modules folder are read) or `ranking`, `ranked_rules` and `modules_dir`; `export_dir`; `list_url` (the `https://` address of `servers.json` when another web host serves the export folder's files; default `https://<public_host>/.well-known/ikemen/servers.json`) |
| `operator`, `server_name`, `accept_custom_modules`, `publish_consent` | a regional host (`setup join`): your name, your server's name, accepting the creator's custom modules, and agreeing to be listed |
| `game_folder`, `host_code` | a regional host with a host code (`setup join --answers`): the game's folder (or its `data/online/servers.json`) and the code, instead of an invite code and `--fingerprint` |
| `ranked_env`, `stun_servers`, `relay_recommended` | rarely needed: extra ranked settings for Nakama (`IKEMEN_RANKED_CLAIM_MINUTES` up to 1440, `IKEMEN_RANKED_REPLAY_DAYS` up to 365, `IKEMEN_RANKED_REPLAY_MAX_BYTES` up to 67108864), the STUN servers the game is told about, and whether the game recommends the relay |
| `ports` | fixed local ports, only for a second server on one computer or for tests: `caddy_https`, `caddy_http`, `nakama_api`, `postgres`, `relay`, `ui` (missing or 0 picks free ones) |

### Test AI for online tests

A game launched with `-netplay-ai <level>` lets the CPU AI play its characters in online tests. On a server, only the accounts you allow may use it, and never in ranked play. Nakama reads two `runtime.env` values: `IKEMEN_TEST_AI_USERS` (comma-separated Nakama user IDs) and `IKEMEN_TEST_AI` (`on` by default, `off`, or `all` for a private test server; any other value turns it off, with a warning in Nakama's log). With neither set, nobody may use it and your server works as before. A test AI shares a lobby only with testers, and meets only testers in Quick Match. The game's refusal screen shows a tester's account ID for them to send you. The details are in [README.md, Test AI (online tests)](README.md#test-ai-online-tests).

IKEMEN Server Host has no setting for these values yet. Run the tests on a scratch Nakama started with `--runtime.env "IKEMEN_TEST_AI_USERS=<id>,<id>"`. Or use `Ikemen_GO -server`, whose profile's own Nakama settings file (`nakama_config`) can hold `runtime.env` lines, or the server kit's Nakama configuration. Nakama needs a restart to read them.

### Tournaments

Your server can also hold tournaments: entrants, seeding that keeps teammates and top players apart, single and double elimination, pools into a bracket, Swiss, check-in and results, run through RPCs with `curl` or a tool of your own. There is no organiser screen in the game yet, and no link to start.gg or Challonge; tournament results never change ratings. A LAN venue or a community can run its own server for its events, which players add in the game's server picker; such a server is unofficial, and any ranking it keeps is its own. Tournaments are on by default; the `runtime.env` value `IKEMEN_TOURNAMENT=off` turns them off, and `IKEMEN_TOURNAMENT=list` with `IKEMEN_TOURNAMENT_ORGANISERS=<id>,<id>` lets only those accounts create them. IKEMEN Server Host has no setting for these values yet. Everything else, with examples, is in [README.md, Tournaments (phase 1)](README.md#tournaments-phase-1).

## The Linux alternative: the server kit

[server-kit/](server-kit/README.md) is the older way to run a server, for Linux only: shell scripts, systemd services, a Caddyfile, a DuckDNS updater, a packager for the zip and a GTK window, around [Nakama Matchmaker](https://github.com/RollinJay/Nakama-Matchmaker)'s `nakama-matchmaker-server`. It stays for those who already run it or prefer its tools; it has no regional servers and no signed list, but a kit server can use them through [list-only mode](#8-already-run-a-server-list-only-mode). Moving a kit server's data into IKEMEN Server Host is not offered yet.

`Ikemen_GO -server-wizard` and `Ikemen_GO -server` ([Optional dedicated-server launcher](README.md#optional-dedicated-server-launcher)) also remain, unchanged.

## Troubleshooting

| What you see | Where to look |
|---|---|
| "The internet reached this computer" stays red | The router's forward of TCP 443 to this computer's port 8443 (or the one the Ports page names); the computer's fixed LAN address; that your name points at your current address; CGNAT or double NAT on the first page; Windows' network profile (Public blocks it); a firewall block rule. Caddy's log on the Dashboard names the error. |
| The program says "Port 7380 is in use by another program." | Another program uses that port. Close it, or start with `ikemen-host run --ui-port <another port>`, or change **Port of this page** in **Settings**. |
| The program says "ikemen-host is already running for <folder>" | One copy runs in the background (Start with this computer). Run `ikemen-host` or `ikemen-host open` to open its page instead. |
| The page says "Your session ended." | The page was opened from an old link. Run `ikemen-host open` (or start the program again) for a new one. |
| "Could not reach the online service" in the game | `https://<name>/healthcheck` from outside your network; the router's forward; the name's address; the profile's `host`, `port` and `ssl`. On the server's own network, see [Hairpin NAT](#hairpin-nat-playing-on-the-servers-own-network). |
| A certificate error in the game | The server computer's clock; Caddy's log (Let's Encrypt limits how often a name gets certificates). |
| Searching forever in Quick Match | Both copies must have the same `game`, `build` and `region`; a lobby refuses a copy of another game or build. |
| "The other player's game is an older version." | One player has an older copy of the game: both need the latest download, and a new `build` keeps versions apart. |
| A regional host's check fails "healthcheck" | Their port forward or their name; ask them to open `https://<their name>/healthcheck` from a phone on mobile data. |
| A regional host's check says the settings or modules differ | Their server has not followed your last change yet (it checks every 15 minutes), or a modules or Nakama change waits for their OK on their Dashboard. |
| "Waiting for approval" never changes (regional host) | The creator has not added your reply yet, or your server cannot fetch their list: check that your computer reaches `https://<creator's name>/healthcheck`. |
| PostgreSQL does not start on Windows | Smart App Control blocks it; or the data folder's path has non-English letters (use `C:\IkemenHost`, made by ikemen-host itself); or the Visual C++ runtime DLLs were not kept next to `ikemen-host.exe`. |
| The Dashboard says the computer could not be kept awake | Linux without a desktop session may refuse; set the system's own sleep settings to never sleep. |
| An old Nakama, PostgreSQL or Caddy keeps running after a crash | The program ends leftovers of its own downloaded programs at the next start. Leftovers of programs you chose with "Use a copy I already have" are only reported, not ended: stop them yourself. |
| "Could not open a connection to the other player, either directly or through the server." | Rare: neither a direct way nor the relay through the server worked within 30 seconds. Both games' logs name each way they tried. |
