# Running servers for your game with IKEMEN Server Host

This guide is for a developer who ships a game built on this fork and wants its players to play online, and for the people who help them by running a server in another region. By the end, your players sign in to your server at a name such as `mygame.example.org` over HTTPS, find each other in Quick Match and lobbies, and play; servers that friends run in other regions appear in the game's server menu, and each player's game picks the nearest one by itself.

**IKEMEN Server Host** (`ikemen-host`) is one program for Windows, macOS and Linux that does all of it. It downloads and runs [Nakama](https://heroiclabs.com/nakama/) (the game server), PostgreSQL (its database) and [Caddy](https://caddyserver.com/) (HTTPS with a free Let's Encrypt certificate), and it guides you through every step in your web browser: the public name, the router, the game's server profile, the zip you share. It needs no administrator rights.

The server keeps the accounts, online names, matchmaking, lobbies, chat, ratings and the ranked sets' records. It does not run the fights: the two players' games connect to each other (see [The connection ladder](README.md#the-connection-ladder)), and when no direct connection works, the fight runs through the server over the connection the game already has.

**Regions.** Players far from your server can ask a friend to run one near them. Each regional server is a full, separate server with your game's exact settings: its own accounts and its own ladder. You approve every regional host, and your game downloads a list of approved servers that only you can sign. The game side of this (the server menu, the automatic choice, what players are asked) is in [Regional servers: the signed server list](README.md#regional-servers-the-signed-server-list).

Contents:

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

Download the file for your computer from the fork's [Releases page](https://github.com/RollinJay/IkemenGo-Nakama/releases): `ikemen-host-<version>-<os>-<arch>`, where `<os>` is `windows`, `macos` or `linux` and `<arch>` is `amd64` (Intel and AMD) or `arm64` (Apple silicon, Windows on Arm, Raspberry Pi). Choose a tagged release; `nightly` (files named `ikemen-host-dev-…`) changes every day.

Every release lists the SHA-256 of each file in `SHA256SUMS.txt`, and `SHA256SUMS.txt.sig` signs that list with the fork's release key. IKEMEN Server Host itself checks that signature before it uses any game file from the fork. To check the file you downloaded against `SHA256SUMS.txt`: on Windows, run `Get-FileHash <file>` in PowerShell and compare the hash with the file's line; on Linux, `sha256sum <file>`; on macOS, see below.

The program is not code-signed, so Windows and macOS warn the first time. The steps below get past the warning; they are the same for every unsigned program.

When it starts, IKEMEN Server Host opens a page in your browser at `http://127.0.0.1:7380`. The page is only reachable from this computer. Closing the browser changes nothing; run `ikemen-host` again (or double-click it) to open the page again.

### Windows

1. Unzip the file into a folder of its own. Keep the DLL files next to `ikemen-host.exe`: PostgreSQL needs them on PCs without the Microsoft Visual C++ runtime.
2. Double-click `ikemen-host.exe`.
3. **"Windows protected your PC"** (SmartScreen): click **More info**, then **Run anyway**. Windows asks this once per downloaded version.
4. A console window opens and says "Keep this window open while your server runs, or turn on Start with Windows." Leave it open, or turn on **Start with this computer** later ([section 5](#5-keep-the-server-online)); then the background copy, `ikemen-host-bg.exe`, runs with no window.

**Smart App Control.** On a Windows 11 PC where Smart App Control is on, Windows blocks unsigned programs with no way to allow them, and that includes Nakama and PostgreSQL. The first page of the wizard reads its state and says so. Smart App Control can be turned off in Windows Security → App & browser control → Smart App Control; read Windows' note there first, since on some Windows versions it cannot simply be turned back on. A VPS is the other way.

**A user name with letters outside English** (`C:\Users\Jürgen`): PostgreSQL may fail in such a folder. The wizard says so and offers `C:\IkemenHost` as the data folder instead.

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

**On a computer without a screen** (a VPS or a home server you reach by SSH), start it without a browser and open the page through an SSH tunnel from your own computer:

```bash
ikemen-host run --no-browser
```

```bash
ssh -L 7380:127.0.0.1:7380 you@your-server
```

Then run `ikemen-host open --print` on the server and open the address it prints in your own browser. Every step also has a command ([Commands and headless servers](#commands-and-headless-servers)).

### The data folder

Everything IKEMEN Server Host makes (the programs it downloads, the databases, the keys, the logs) goes into one data folder:

| OS | Data folder |
|---|---|
| Windows | `%LOCALAPPDATA%\ikemen-host` |
| macOS | `~/Library/Application Support/ikemen-host` |
| Linux | `~/.local/share/ikemen-host` (or `$XDG_DATA_HOME/ikemen-host`) |

The wizard's first page lets you choose another one, and `--data <folder>` names one on the command line. The folder must be on a drive that keeps file permissions: a USB stick or SD card formatted FAT32 or exFAT is refused, because the keys and passwords in it must be readable by you alone. Never put it inside your game folder.

## 3. Make a server for your game

On the first page, choose **Make a server for my game**. The wizard saves after every step, so closing the browser loses nothing. Each step has a short "Why" and a **Check** that shows a green or red line.

1. **This computer.** The OS, the free space, the data folder, and **Can people reach this computer?**: IKEMEN Server Host asks your router for its public address (a read-only question; nothing is changed) and warns about CGNAT or double NAT before you download anything. If the router does not answer, copy the "WAN IP" or "Internet IP" from the router's status page into the field, or carry on.
2. **Programs.** Nakama, PostgreSQL and Caddy, with their size, source and license. **Download all** fetches them and checks each against the checksum built into the program. **Use a copy I already have…** uses programs you already have instead.
3. **Your game folder.**
   - **I already have a game folder**: the wizard looks at it and says what it found (the engine, its server profile, the screenpack's online menu items).
   - **Start a new game folder from the fork**: it downloads the fork's release zips you tick, checked against the release's signed checksums.
   - **Update the engine files from the fork**: it lists the files it would replace, backs them up to the data folder, and replaces them after you confirm.
4. **Game identity.**
   - **Game id** (lowercase letters, digits and `_`): your game's name for ratings and leaderboards. Keep it for the game's whole life: changing it starts every rating over.
   - **Build**: only copies of the same build are matched or join the same lobby. Change it whenever two versions could not play each other: new characters, stages or screenpack, `save/config.ini`'s `[Common]` section, the scripts, or the engine.
   - **Title** players see, your server's **region** (US West, Europe, South America…) and the **server id** (`<game>-<region>`).
5. **Ranking.** How ranked sets change ratings, the levels and ranks players see, titles, and the rules of every ranked match ([Set up your ranking](#set-up-your-ranking)). You can change all of this later.
6. **Public name.**
   - **Free DuckDNS name** (the default): sign in at duckdns.org, create a name, copy your token into the page. **Check** updates DuckDNS and shows the address it saw. The token stays in the data folder and is only ever sent to DuckDNS.
   - **My own domain**: add an `A` record for the name pointing at your public IPv4 address; the page shows that address when the router told it.
   - **A rented server (VPS)**: the same as your own domain; the next page then shows the VPS firewall steps instead of the router's.
   - **My internet provider blocks incoming port 443**: see [The alternate port](#the-alternate-port).
7. **Ports and router.** What to forward and how ([section 4](#4-open-the-ports-on-your-router)). The **UDP relay** toggle is on by default: it helps players whose connections can't reach each other directly, and needs one more forward.
8. **Start the server.** A live checklist: the database, Nakama, Caddy, and then **The internet reached this computer**, which turns green when Let's Encrypt has reached your computer through the router and issued the certificate. Until then the page shows what to check. The last line, **Players on your own network can reach it**, is explained in [Hairpin NAT](#hairpin-nat-playing-on-the-servers-own-network).
9. **Start with this computer** ([section 5](#5-keep-the-server-online)).
10. **Add multiplayer to your game.**
    - (a) **Root key**: your game's master key. Choose a passphrase of 12 characters or more and **download the backup file** (`root.ikkey`). The page shows the key's **fingerprint**, such as `K7QX-M2PA-5DFE-WJ3R`.
    - (b) **Recovery key**: a second key for emergencies, in a file of its own with its own passphrase. Save it **somewhere other than this computer** (a USB stick in a drawer, a password manager). This computer then forgets it.
    - (c) **Publishing key**: signs your server list whenever it changes (and at least once a week), without asking you for a passphrase. The root key allows it for 120 days at a time.
    - (d) and (e): IKEMEN Server Host publishes your first server list and writes your game's `data/online/servers.json`: your server, plus the list's address and your public keys, so every copy of the game checks that a list really comes from you. The old file is kept as `servers.json.bak-<date>`.
    - (f) **Screenpack check**: the online menu items your screenpack names (QUICK MATCH (ONLINE), RANKED MATCH (ONLINE), ONLINE LOBBIES, ONLINE RANKINGS, and ONLINE SERVER for the server menu). **Add the missing items** adds them to the screenpack's online submenu, before its Back item, after a backup. See [Screenpack integration](README.md#screenpack-integration).

    [Section 9](#9-your-keys-in-plain-words) explains the keys.
11. **Make the zip.** IKEMEN Server Host builds the zips you share, one per OS (and Android, when you give it the fork's APK), in the data folder's `dist/`. It leaves out everything that belongs to your own PC (your own sign-in `save/nakama_device_id`, logs, replays, caches) and refuses to build a zip that would contain a key, a password or the data folder.

Then the **Dashboard** opens ([section 10](#10-day-to-day)).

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
- the certificate then comes through DuckDNS (a DNS check), with the fork's build of Caddy that has the DuckDNS plugin;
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
- The firewall rules point at fixed paths in the data folder (`programs\caddy\caddy.exe`, `bin\ikemen-host*.exe`), so updates neither ask again nor leave old rules behind.
- **macOS**: the firewall is off by default; when on, it asks to allow incoming connections for `caddy` and `ikemen-host`.
- **Linux**: with `ufw` or `firewalld` on, the Ports page shows the commands to run, such as `sudo ufw allow 8443/tcp` and `sudo ufw allow 17360/udp`.

## 5. Keep the server online

**Start with this computer.** The toggle on the wizard's last steps and the Dashboard's Settings starts IKEMEN Server Host in the background when you log in. It first copies the program into the data folder's `bin/`, so you can delete the downloaded copy. No administrator rights are needed:

- **Windows**: a Task Scheduler task at your logon (or, on PCs that forbid it, a "Run" entry), with the no-window `ikemen-host-bg.exe`. It starts when you log in, not at boot; for a boot start, set Windows to log you in automatically.
- **macOS**: a LaunchAgent at your login.
- **Linux**: a systemd user service. It runs without a login once lingering is on (`loginctl enable-linger $USER`, which the app tries and shows); without systemd, an autostart entry that needs a desktop login.

When it starts in the background, open the page with `ikemen-host` (or `ikemen-host open`) from a terminal or by double-clicking the program.

**Keeping the computer awake.** Windows and macOS put a PC to sleep after a while by default, and a sleeping PC is an offline server. While a server runs, IKEMEN Server Host keeps the computer from sleeping by itself (the screen may still turn off); the Dashboard says "Kept awake" or why it could not. Closing a laptop's lid or choosing Sleep still stops the server. A setting turns this off.

## 6. Invite regional hosts

A regional host is a friend who runs a server for your game near players in another region. You stay in charge: nobody is listed until you approve them, and you can pause or remove them at any time.

1. On **Regional hosts**, click **Invite a host**. Suggest a region (such as `sa`, "South America"), keep **Lock the region id** on unless they should choose, add a private note only you see (such as their name), and how long the invite stays valid (14 days by default, at most 60).
2. **Make code** shows an invite code, `IKH1-INV-…`, with Copy and Save-as-file buttons, and a ready-to-paste message for your friend.
3. **Tell them your key fingerprint another way**: read it to them in a call, or send it in a different app from the code. Their app asks them to type its first 12 characters. This proves the invite came from you: anyone can make an invite that looks like yours, but not one with your fingerprint. The ready-to-paste message leaves the fingerprint out on purpose.
4. Your friend sets up their server ([section 7](#7-run-a-regional-server)) and sends you a **reply code**, `IKH1-REP-…`.
5. On **Regional hosts**, **Add a host from a reply code**. IKEMEN Server Host checks it and shows one line per check:
   - the reply belongs to your open invite, is for your list and your game's settings, and its server id and name are new in your list;
   - their server answers over HTTPS with a real certificate (this check goes from your computer to theirs, so it is a test from outside);
   - their server's info file is signed by their server's key and shows your game, build, settings and modules, and is recent. These values are **reported by their server**: they show mistakes and old setups, not dishonesty ([section 12](#12-security-checklist));
   - their server key works (no account is ever created);
   - the round trip time, for your information.

   Read the operator name, address and region against what you expect, then click **Add to the list**. The invite is then used up, and your list is published again.

The **Hosts** table shows every listed server: region, address, operator, status, when your computer last checked it (every 10 minutes), whether its settings match yours, and "seen from <region>": when their server last fetched your list, which also tells you that your own server is reachable from there. **Pause** hides a server from players without removing it, **Resume** lists it again, **Remove** takes it off the list. Each one publishes the list again.

Changes to your ranking, ranked rules, build or title reach regional servers by themselves within about 15 minutes (their hosts can turn that off). A change of the server modules or of the Nakama version waits for each host's OK, because those run code on their computers.

You can revoke an invite that was not used yet; a reply to it is then refused.

## 7. Run a regional server

You received an invite code from a game's creator. You need the same as a creator ([section 1](#1-what-you-need)): a computer that stays on, a public IPv4 address and a router you can set up, or a VPS.

1. Download and start IKEMEN Server Host ([section 2](#2-download-and-start-ikemen-server-host)) and choose **I have an invite code**.
2. **Paste the code** (or load the `.ikinvite` file) and **type the first 12 characters of the creator's fingerprint**, which they told you another way. If the characters do not match, stop: the code was not made by the person you talked to. Nothing is downloaded before this check.
3. The page then shows the game, its title and build, the creator, the region they suggest, the ranking and ranked rules, and the server modules. **Official modules** are the fork's own (your copy of IKEMEN Server Host checks that itself). **Custom modules** are code the creator wrote: the page lists the files that differ from the fork's and what they can do (reach other computers, change the database, read the server's settings), and you must accept them to go on. Accept only from a creator you trust.
4. It checks whether people can reach your computer (as in [section 3](#3-make-a-server-for-your-game), step 1), then downloads the programs. The Nakama version is the creator's choice; PostgreSQL and Caddy are this program's own.
5. **Your server**: the region (fixed when the creator locked it), the server id, and your **operator name**, which players and the creator see (1 to 32 plain characters).
6. **Public name** and **Ports**: as for a creator ([section 3](#3-make-a-server-for-your-game), steps 6 and 7, and [section 4](#4-open-the-ports-on-your-router)).
7. **Start**, and **Start with this computer**.
8. **Reply code.** First, a consent box: your server's name (and so your connection's public IP address) will be listed for every player of the game, and players' games will contact it to measure the distance. After you tick it, the page shows your reply code, `IKH1-REP-…`. Send it to the creator. The Dashboard says "Waiting for approval" until your server appears in the creator's list, then "Listed since <date>".

Afterwards:

- Your server follows the creator's ranking, rules, build and title by itself (Dashboard → Settings turns that off). A new modules bundle, a new Nakama version or a new game id waits for you: the Dashboard says **Update from <creator> needs your OK**, with the same review as above.
- Your server mirrors the creator's list, so players still get it when the creator's server is down.
- Your server's accounts and ladder are its own: players who move between servers start over on each.
- To stop hosting, tell the creator so they remove you, then stop the server. If you stop without telling them, the game skips your server once it stops answering.

## 8. Already run a server? List-only mode

If your game already has a server (the [server kit](server-kit/README.md), `Ikemen_GO -server`, or your own setup) you can keep it and use IKEMEN Server Host only for the keys, the invites, the approvals and the signed list. It then starts no Nakama, PostgreSQL or Caddy of its own and never listens on 443 or 8443, so it can run on the same computer as your server.

1. Choose **I already run a server for my game (list only)**.
2. **Game folder** and **Game identity** as in [section 3](#3-make-a-server-for-your-game).
3. **Your existing servers**: one row per server your game already uses, filled in from its `data/online/servers.json`. **Import settings from its Nakama config** reads your server's Nakama settings file for its ranking, ranked rules and modules. The ranking is shown, not edited: change it on your server, then import again.
4. **Keys**: as in [section 3](#3-make-a-server-for-your-game), step 10.
5. **Where the list is served.** Every publish writes `servers.json` (the signed list), `info.json` and the modules bundle into an export folder (by default `public/export` in the data folder). Your web server must serve that folder at `https://<your name>/.well-known/ikemen/`. With Caddy, add this to your server's site block, with your export folder's path; the page shows it with the right path:

   ```caddyfile
   handle_path /.well-known/ikemen/* {
   	root * "/home/you/.local/share/ikemen-host/public/export"
   	header Cache-Control "max-age=300"
   	file_server
   }
   ```

   Then reload Caddy. The page checks `https://<your name>/.well-known/ikemen/servers.json` until it shows the newest list. Another web server works the same way; for a static host (GitHub Pages and the like), copy the folder after each publish (`ikemen-host publish --export-dir <folder>`).
6. **Write the game profile** and **Make the zip** as in [section 3](#3-make-a-server-for-your-game).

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

**Renew every 120 days.** From 30 days before the publishing key's permission ends, the Dashboard reminds you to **Renew** (`ikemen-host key delegate`); it asks for the root key's passphrase. If it runs out, your list is no longer published: players keep using the last one they have and still see your own server, but a list older than 30 days past its date stops showing the regional servers.

**What to keep, and where.**

- `root.ikkey` (the root key's backup) and its passphrase: somewhere safe, not only on the server computer.
- The recovery file and its passphrase: somewhere else again, offline if you can. Never on the server computer.

**When something goes wrong.**

- **You lost the root key** (the computer died, the file is gone, you forgot the passphrase): the publishing key keeps working until its permission ends. Before then, on **Keys**, choose **Use the recovery key…**: it makes a new root key and a new publishing key, and tells every game to stop trusting the old publishing key. Revoke the lost root key in the same step if anyone else could have its file. Players follow without a new zip.
- **The server computer was broken into** (the publishing key may be stolen): on **Keys**, revoke the publishing key with the root key (its passphrase, or its backup file if you did not keep it on the computer). IKEMEN Server Host makes a new publishing key and publishes a list, signed by the root key, that tells every game to stop trusting the old one. Then look after the computer itself: anything else on it may be stolen too.
- **The root key was stolen** (the file *and* its passphrase): use the recovery key to revoke the root key and anything the thief added, and to make a new root key. Games trust the recovery key from their first start, so even old copies of your game follow.
- **The recovery key was stolen**: it outranks everything, so the only remedy is a new zip with new keys. This is why it never stays on the computer.
- **Both the root and the recovery key are lost**: the list keeps working until the publishing key's permission ends (at most 120 days). After that you need a new zip with new keys, and players who keep the old zip see only your own server.

**After a recovery or a revocation, wait before changing the list.** The list that carries a key change stays published until your next change to the list (approving, pausing or removing a host, a ranking change) or for 7 days. Only players whose game fetches the list during that time learn about the change. So for at least a few days, preferably the whole 7, avoid changing anything that republishes the list. This is a known limit of this version: a player whose game does not go online in that window never learns that the old key was revoked, and a thief holding that key could still show such a player a list of their own (they can neither read nor change anyone's account with it).

**Changing a key on purpose.** **Add a root key** on Keys adds a new root key next to the old one; ship it in your next zip. Old zips learn it from the list.

## 10. Day to day

The **Dashboard** shows one card per server:

- whether PostgreSQL, Nakama, Caddy and the relay run, the certificate's expiry, and how long it has been up; **Start**, **Stop**, **Restart**;
- **Logs**: the supervisor's, PostgreSQL's, Nakama's, Caddy's and the relay's, live. Passwords, keys and tokens are blotted out before anything is written;
- **Ranking** and **Ranked rules** editors ([Set up your ranking](#set-up-your-ranking));
- **Public name / ports**: checks them again, including the hairpin check;
- **Nakama console**: Nakama's web console (on this computer only) looks up and bans accounts and deletes messages; the button copies its password;
- **Programs**: the versions installed and **Update**. PostgreSQL is updated only within its major version (17.x); a new major version needs a new database and is not offered yet;
- **Back up** ([section 11](#11-backups)), **Awake** ([section 5](#5-keep-the-server-online)), **Keys** ([section 9](#9-your-keys-in-plain-words));
- **Settings**: start with this computer, the page's port, automatic forwarding, the data folder.

**A new release of your game** that cannot play the one before it: change the build (Dashboard → Settings, or the game identity), publish, and build and share the new zip. Keep the game id: ratings and leaderboards are kept per game id. Regional servers follow the new build by themselves.

**Moderation** of the ranked sets (claims, replays, settling disputes) uses the RPCs in [Moderator RPCs](README.md#moderator-rpcs), called from this computer.

**Moving the server** to another computer: copy the whole data folder while IKEMEN Server Host is stopped ([section 11](#11-backups)), and move the name with it (DuckDNS follows by itself). Players' copies name the server by its name, not its address, so they keep working.

## 11. Backups

**Back up** on a server's card (or `ikemen-host backup <id>`) stops that server, copies its database and settings into `backups/<id>-<date>.zip` in the data folder, and starts it again. Players are disconnected for a few seconds. This is the backup method of this version: stop, copy the folder. Keep copies on another computer, and try restoring one now and then.

That zip restores the server into the same data folder: stop the server, replace `servers/<id>/pg`, `servers/<id>/server.json` and `servers/<id>/settings.json` with the copies from the zip, and start it. It does not hold the server's passwords (`secrets/`), which the database needs. To keep everything, or to move to another computer, stop IKEMEN Server Host and copy the **whole data folder**, which keeps its permissions on Windows and macOS; on Linux use `tar` (PostgreSQL refuses a database folder that others can read). That copy holds every key and password: keep it as private as the folder itself.

Separately, keep the root key's backup and the recovery file ([section 9](#9-your-keys-in-plain-words)).

## 12. Security checklist

What IKEMEN Server Host does for you:

- **One port open.** Only Caddy (TCP 443 at the router) and, with the relay, UDP 17360 face the internet. Nakama, its console and the database listen on this computer only.
- **The page is yours alone.** The setup page listens on 127.0.0.1 only and refuses other websites and other programs' pages; it opens with a one-time link and a cookie, and the link is useless afterwards.
- **Keys and passwords** are made at random for each server, written readable by you alone, never put on a command line, in a log, in a code, a list or a zip. A data folder on a drive that cannot keep them private is refused.
- **Signed lists.** Players' games accept only lists signed with your keys, and never a list older than one they already have, so a hijacked name or a hostile mirror can at most hold back updates.
- **Players' accounts are safe from other servers.** On every regional server, a player's game signs in with an ID made for that server alone, so a regional host cannot use what they see to take over the player's accounts elsewhere.
- **Player records are the server's.** The server modules refuse players' own writes to the records they keep (ratings, rankings, lobbies), so nobody can write themselves a rating. (`IKEMEN_STORAGE_GUARD=off` turns that off on a scratch test server; never on a real one.)
- **The server key is public by design**: every copy of the game carries it. The HTTP key is not: Caddy refuses it from the internet.
- **Downloads are checked**: Nakama, PostgreSQL and Caddy against checksums built into the program; the fork's files against the release's signed checksums.

What you should know:

- **A regional server's info is self-reported.** Your checks of a regional server (its settings, its modules, its version) read what *their* computer says. They catch mistakes and outdated setups; a host who wants to cheat can report the right values while running something else, for example faking ratings on their own ladder. You cannot control another person's computer. Approve people you trust, and pause or remove a server whose players complain.
- **Regional hosts see their players.** Like any server, a regional server sees the IP addresses, names, chat and matches of the players who use it. The game says who runs each server and asks players before it contacts the servers to find the nearest.
- **Custom modules are code.** When you give regional hosts your own server modules, their computers run your code; their app shows them what it can do and asks them first.
- **Anyone can create accounts**, as many as they like, and pick their names. Watch the console, and ban whoever abuses it.
- **The server sees** accounts, names, chat, matchmaking, ranked claims and the ranked sets' replays. It does not see the fights: they are sealed between the two players' games, and when the server relays a fight it passes on what it cannot read.
- **A home server** shows your home's address to its players, and an attack on the server takes your home connection down with it; a VPS avoids both.
- **Keep the data folder private**: it holds every key and password. Keep it out of your game folder and out of any repository; the zip builder refuses to include it.
- **The program is not code-signed.** Download it only from the fork's Releases page, and compare the checksum ([section 2](#2-download-and-start-ikemen-server-host)).

For your players, [Security and privacy](README.md#security-and-privacy) says what the game protects and what it shows to whom; it is worth telling them.

## Set up your ranking

Your server decides how ranked sets change the ratings. Players cannot change it. You pick a preset, then change only what you need. Without settings, the server runs classic Elo and shows the plain ratings. The fields are in [Ranking settings](README.md#ranking-settings).

**With IKEMEN Server Host**, the wizard's Ranking step and the Dashboard's **Ranking** editor do all of this with a form: four preset cards, **What players see** (plain numbers, or levels such as "Power level 9,001"), ranks (none, metal tiers, or your own), titles, placement, matching, the repeat limit, and **Advanced** with every field and its range. **Check** shows what the server will log; **Preview** asks the running server what its leaderboard would look like (it writes nothing); **Save** saves, publishes the list so regional servers follow, and restarts Nakama. **Ranked rules** sets the set length and the rules of every ranked match (rounds, time, life, game speed, draw games, side switching, auto guard, guard break, dizzy, red life). On the command line: `ikemen-host ranking describe`, `ranking check <file.json>` and `ranking set <id> --ranking <file.json> --rules <rules.json>`.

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

**Changing the base later.** Some changes alter what the stored numbers mean: the rating system (Elo to Glicko-2, or back), `initial_rating`, `rating_scale`, and turning ladder points on or off. The server never converts stored ratings. If your players already have ratings, reset the game's ranked data together with such a change. IKEMEN Server Host's editor warns in red and offers **Reset ranked data for <game>** (`ikemen-host ranked-reset <id> --game <game> --confirm "RESET <game>"`), which stops Nakama, deletes the ranked data and starts it again. On a server you run yourself, stop it, then run this in its database (`psql`), with your game's id in place of `mygame`:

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

Every step of the pages has a command, for servers without a screen and for scripts. `--data <folder>` picks the data folder and `--json` prints machine-readable output; `ikemen-host help` lists every command and its options.

```
ikemen-host                          start (or open the page of the one already running)
ikemen-host run [--no-browser] [--background] [--ui-port N]
ikemen-host open [--print]           open the page; --print prints a one-time link instead
ikemen-host setup creator --answers answers.json
ikemen-host setup creator-external --answers answers.json     list-only mode
ikemen-host setup join <code|@file> --fingerprint XXXX-XXXX-XXXX --answers answers.json
ikemen-host status | start [id|all] | stop [id|all] | restart [id|all]
ikemen-host logs <id> <postgres|nakama|caddy|relay|supervisor> [-n 200] [-f]
ikemen-host programs list | install [nakama|postgresql|caddy|all] | use <program> <path>
ikemen-host ranking describe | check <file.json> | set <id> --ranking <f.json> [--rules <r.json>]
ikemen-host ranked-reset <id> --game <game> --confirm "RESET <game>"
ikemen-host ports [--upnp] [--check]
ikemen-host autostart on|off|status
ikemen-host invite create|list|revoke ...
ikemen-host approve <code|@file> [--yes]
ikemen-host hosts list|pause|resume|remove <server-id>
ikemen-host publish [--export-dir <folder>]
ikemen-host reply <server-id>         a regional host: print the reply code again
ikemen-host game inspect|write-profile|write-local-profile|add-menu-items|install-engine|zip --dir <game folder>
ikemen-host key fingerprint | delegate [--days 120] | backup --out root.ikkey | import root.ikkey
ikemen-host key add-root | recover --recovery <file> [--revoke <key>...] [--new-root]
ikemen-host replace-creator <server-id> <code|@file> --fingerprint <all 16 characters>
ikemen-host backup <id>
ikemen-host version
```

An answers file holds the wizard's answers as JSON. Passphrases and tokens are given only as files (`passphrase_file`, `token_file`), never in the answers themselves, and commands that need the root key read its passphrase from the terminal or `--passphrase-file`.

## The Linux alternative: the server kit

[server-kit/](server-kit/README.md) is the older way to run a server, for Linux only: shell scripts, systemd services, a Caddyfile, a DuckDNS updater, a packager for the zip and a GTK window, around [Nakama Matchmaker](https://github.com/RollinJay/Nakama-Matchmaker)'s `nakama-matchmaker-server`. It stays for those who already run it or prefer its tools; it has no regional servers and no signed list, but a kit server can use them through [list-only mode](#8-already-run-a-server-list-only-mode). Moving a kit server's data into IKEMEN Server Host is not offered yet.

`Ikemen_GO -server-wizard` and `Ikemen_GO -server` ([Optional dedicated-server launcher](README.md#optional-dedicated-server-launcher)) also remain, unchanged.

## Troubleshooting

| What you see | Where to look |
|---|---|
| "The internet reached this computer" stays red | The router's forward of TCP 443 to this computer's port 8443 (or the one the Ports page names); the computer's fixed LAN address; that your name points at your current address; CGNAT or double NAT on the first page; Windows' network profile (Public blocks it); a firewall block rule. Caddy's log on the Dashboard names the error. |
| The page says "Port 7380 is in use by another program" | Another program uses that port. Start with `--ui-port <another port>`, or change it in Settings. |
| The program says another copy is running | One copy runs in the background (Start with this computer). Run `ikemen-host` or `ikemen-host open` to open its page instead. |
| "Could not reach the online service" in the game | `https://<name>/healthcheck` from outside your network; the router's forward; the name's address; the profile's `host`, `port` and `ssl`. On the server's own network, see [Hairpin NAT](#hairpin-nat-playing-on-the-servers-own-network). |
| A certificate error in the game | The server computer's clock; Caddy's log (Let's Encrypt limits how often a name gets certificates). |
| Searching forever in Quick Match | Both copies must have the same `game`, `build` and `region`; a lobby refuses a copy of another game or build. |
| "The other player's game is an older version." | One player has an older copy of the game: both need the latest download, and a new `build` keeps versions apart. |
| A regional host's check fails "healthcheck" | Their port forward or their name; ask them to open `https://<their name>/healthcheck` from a phone on mobile data. |
| A regional host's check says the settings or modules differ | Their server has not followed your last change yet (it checks every 15 minutes), or a modules or Nakama change waits for their OK on their Dashboard. |
| "Waiting for approval" never changes (regional host) | The creator has not added your reply yet, or your server cannot fetch their list: check that your computer reaches `https://<creator's name>/healthcheck`. |
| PostgreSQL does not start on Windows | Smart App Control blocks it; or the data folder's path has non-English letters (move it to `C:\IkemenHost`); or the Visual C++ runtime DLLs were not kept next to `ikemen-host.exe`. |
| The Dashboard says the computer could not be kept awake | Linux without a desktop session may refuse; set the system's own sleep settings to never sleep. |
| An old Nakama, PostgreSQL or Caddy keeps running after a crash | The program ends leftovers of its own downloaded programs at the next start. Leftovers of programs you chose with "Use a copy I already have" are only reported, not ended: stop them yourself. |
| "Could not open a connection to the other player, either directly or through the server." | Rare: neither a direct way nor the relay through the server worked within 30 seconds. Both games' logs name each way they tried. |
