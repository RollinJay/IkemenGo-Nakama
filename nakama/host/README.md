# IKEMEN Server Host: developer notes

`ikemen-host` runs Nakama, PostgreSQL and Caddy for a game built on this fork, publishes the game's signed list of regional servers, and guides its users through all of it in a local web page. How to use it is in [../hosting.md](../hosting.md); the game side of the signed list is in [../README.md](../README.md#regional-servers-the-signed-server-list). This file is for people who build, test or change it.

It is one pure-Go program (no cgo, no GUI toolkit) for Windows, macOS and Linux on amd64 and arm64. Its web page is plain HTML, JavaScript and CSS embedded in the program, served on 127.0.0.1 only.

## Packages

| Package | What it does |
|---|---|
| `nakama/host` (`main.go`) | the program; also built as `ikemen-host-bg.exe` (`-H windowsgui`) on Windows |
| `internal/api` | the JSON API behind the page: launch token (POSTed by a private launch file, never on a command line), session cookie plus the per-session `X-Ikemen-Session` secret, Origin and Host checks on every `/api/` request, the second-instance hand-off |
| `internal/cli` | the commands, the terminal questions and answers files |
| `internal/ui`, `web/` | the embedded page and the browser opener |
| `internal/store` | the data folder: `host.json`, servers, settings, secrets, keys (`.ikkey` files), ports, test mode |
| `internal/privfile` | files and folders private from creation (0600/0700, a protected DACL on Windows), and their check |
| `internal/download`, `internal/programs` | downloads checked by sha256, safe unpacking, the embedded manifest `programs/downloads.json`, installs and updates, the VC++ runtime check |
| `internal/forkrel` | the fork's releases: `SHA256SUMS.txt` and its signature `SHA256SUMS.txt.sig`, the built-in release keys `ReleaseKeys`, and `Official` (only a stable `vX.Y.Z` release no older than the app's own, or the embedded modules) |
| `internal/safehttp` | the HTTP client for every host named by a code, a list or a reply: address checked at every dial, no redirects, port and size rules |
| `internal/supervisor` | runs PostgreSQL, Nakama, Caddy, the relay and DuckDNS; jobs with backoff; the redacting log pipes; backup and ranked reset |
| `internal/pg`, `internal/nakamarun`, `internal/caddy` | each program's configuration and command lines; PostgreSQL on a Unix socket in `run/pg` (Linux, macOS), its superuser `ikemen_admin` for ikemen-host alone and Nakama's ordinary role `nakama` (`pg.MigrateRoles`) |
| `internal/relay`, `internal/ddns`, `internal/wakelock` | the UDP relay, the DuckDNS updater, keeping the computer awake |
| `internal/autostart`, `internal/firewall`, `internal/netcheck` | start with the computer, firewall advice, LAN and WAN checks, port mapping |
| `internal/creator`, `internal/regional`, `internal/probe`, `internal/publicinfo`, `internal/gamefolder` | invites, approvals and publishing; joining from an invite and following the creator; checks of remote servers; the signed info file and modules bundle; the game folder's profile, menu items, engine files and zips |
| `internal/inbox` | the host code join service: three routes under `/.well-known/ikemen/join/v1/` on 127.0.0.1 (`inbox_port`), behind Caddy; rate limits; a supervisor job (below) |
| `tools/signsums`, `tools/modulesbundle`, `tools/osreaders` | release and CI helpers (below) |

Shared with the engine: `nakama/hostproto` (keys, signed envelopes, codes, the list trust rules; standard library only, so it builds for Android and iOS too), `nakama/rankcheck` (ranking describe and check) and `nakama/modules` (the server modules, embedded as `ikemenmodules.FS`).

Rules the code keeps to: no secret on a command line, in a log line, in a code, a list, a zip or an API answer (the console password only through its copy button); every secret file through `privfile`; every request to a host someone else named through `safehttp`; every string from a code, a list or a reply written into a page with `textContent`, never `innerHTML`.

## Building

With Go 1.27 (`CGO_ENABLED=0` everywhere):

```bash
go build -o ikemen-host ./nakama/host
```

The release build (`.github/workflows/releases.yml`, job `hostapp`) sets the version in two places:

```bash
v=1.2.3
pkg=github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/publicinfo
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-X main.version=$v -X $pkg.AppVersion=$v" -o ikemen-host.exe ./nakama/host
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-X main.version=$v -X $pkg.AppVersion=$v -H windowsgui" -o ikemen-host-bg.exe ./nakama/host
```

`publicinfo.AppVersion` goes into replies and `info.json`, so it must match `^[0-9A-Za-z.+-]{1,32}$`: tagged releases use `x.y.z[-rc.N]`, other builds `<name>+<commit>`. Windows builds are not stripped (`-s -w`), because stripped Go programs are a common antivirus false positive, and get a version resource from `go-winres` when it works.

Release files: `ikemen-host-<version>-<windows|linux|macos>-<amd64|arm64>.zip` (Windows: both programs and the app-local `vcruntime140.dll`, `vcruntime140_1.dll` and `msvcp140.dll` from the runner's Visual Studio, because zonky's PostgreSQL imports them) or `.tar.gz` (the program at the top level; Linux adds `ikemen-host.desktop`). Nightly builds use `dev` as the version in the names, like the game's zips. Each release also has `Ikemen_GO-<version>-nakama-modules.tar.gz` and, for tagged and branch releases, `caddy-duckdns-2.11.9-<goos>-<goarch>` (Caddy built with `github.com/caddy-dns/duckdns` by xcaddy, pinned).

Cross-build check, as `checks.yml` does it:

```bash
for t in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  GOOS=${t%/*} GOARCH=${t#*/} CGO_ENABLED=0 go vet ./nakama/... || break
done
```

## Host codes

A host code (`HOST-XXXX-XXXX-XXXX`, 60 random bits, `hostproto.NewHostCode` / `NormalizeHostCode`) lets a host join with the game folder and the code instead of an invite code and the creator's fingerprint. The creator side:

- `creator/host-codes.json` and `creator/host-requests.json` in the data folder (private files); `internal/creator/hostcodes.go`.
- The join service (`internal/inbox`) listens on `127.0.0.1:<inbox_port>` only. `inbox_port` is in `host.json`: 7381 by default, 17381 in test mode; it must be 1024 or above and is never a production port or another port of `host.json`. It is the supervisor job "inbox", added by `api.EnsureJobs` next to the publisher whenever a creator or list-only creator server exists, so it runs while `ikemen-host run` runs.
- Routes: `GET /.well-known/ikemen/join/v1/invite` and `POST …/request` (the code only in the `Ikemen-Host-Code` header), `GET …/status/<request id>`; everything else is 404. The creator's own Caddy site gets `handle /.well-known/ikemen/join/* { reverse_proxy 127.0.0.1:<inbox_port> }` before the list's `handle_path`; a list-only creator adds the same block by hand (`creator.JoinCaddySnippet`, shown on the page).
- The page: **Regional hosts** → **Host codes** and **Requests** (`web/js/hostcodes.js`), with the `requests` event and `state.creator.host_requests_pending` for the counts.
- Commands:

```
ikemen-host hostcode new [--server id] [--note n] [--uses 10] [--days 30] [--region id[:label]]...
ikemen-host hostcode list | cancel <id>
ikemen-host requests list | check <id> | accept <id> [--allow-name] | decline <id> [--reason r]
```

`--region` takes a region id of the table in `nakama/hostproto/regions.go`: `us-west`, `us-east`, `latam`, `sa`, `eu`, `me`, `af`, `sas`, `sea`, `asia`, `oce`, or another id with its own label (`id:label`).

`hostcode new` prints the code alone on standard output, and the message to send and the details on standard error. `requests check` exits with 1 when the host can't be added. Logs name a code by its id (`hc_…`), never the code.

## Tests

```bash
go test ./nakama/...
```

```bash
IKEMEN_HOST_TEST=1 go test ./nakama/host/...
```

Every test is offline by default: fake routers, fake HTTPS servers with a test CA, in-process listeners on loopback. Tests that touch the real system or the network run only when their variable is set.

**Test mode, `IKEMEN_HOST_TEST=1`.** The mode for every live and integration run, and for trying the program by hand:

- the production ports are refused (80, 443, 7348-7362, 8080, 8443), and the defaults move to the test ports below;
- Caddy uses its internal CA (`tls internal`) instead of Let's Encrypt; remote checks accept loopback addresses, and the program's safe client maps `*.ikemen.test` names and trusts test CAs through `IKEMEN_HOST_TEST_RESOLVE` and `IKEMEN_HOST_TEST_CA` (below);
- the router is never asked (only loopback fake routers), the wake lock only records its calls, autostart writes only into `IKEMEN_HOST_AUTOSTART_DIR`, the firewall and Smart App Control are not read, and DuckDNS is called only at `IKEMEN_HOST_DUCKDNS_URL`.

| Instance | Nakama api / console / grpc / console grpc | PostgreSQL | Caddy https / http | Relay (UDP) | Page | Host codes (join service) |
|---|---|---|---|---|---|---|
| "creator" | 17350 / 17351 / 17349 / 17348 | 54399 | 18443 / 18080 | 17363 | 17380 | 17381 |
| "volunteer" | 17450 / 17451 / 17449 / 17448 | 54398 | 18444 / 18081 | 17463 | 17480 | — |

Host names in tests are `creator.ikemen.test` and `volunteer.ikemen.test`. Always pass `--data <scratch folder>` when you run the program by hand, and never point a test at a real server, router, DNS name or ACME service.

**Variables that turn on more tests:**

| Variable | What it runs |
|---|---|
| `IKEMEN_HOST_LIVE=1` (with `IKEMEN_HOST_TEST=1`) | `TestLiveServer` (`internal/supervisor`): installs the real Nakama, PostgreSQL and Caddy, starts a creator server on the test ports, checks the healthcheck, the local TLS chain, the relay, the storage guard, crash restarts, backup and ranked reset, and stops it again. Skips when the test ports are busy. |
| `IKEMEN_HOST_LIVE=1` (with `IKEMEN_HOST_TEST=1`) | `TestLiveUI` (`internal/api`): builds `ikemen-host`, runs it on UI port 17380, gets a session the way the browser does (the `open --print` link, then the cookie) and sends every request the scripts in `web/js` send: the creator wizard with real programs, the dashboard actions, an invite, a volunteer's join on the same computer, the approval and quit |
| `IKEMEN_HOST_PROGRAMS_CACHE=<folder>` | keeps the program archives (about 60 MB) between runs, named by their sha256; used by every install, tests included |
| `IKEMEN_HOST_NET_TEST=1` | `TestRealDownloads` (`internal/programs`): installs this OS's real programs from the manifest and logs their versions, PostgreSQL's `bin/` and, on Windows, the VC++ runtime DLLs PostgreSQL imports. Without it, `forkrel` refuses to contact GitHub from any test binary (tests serve fake releases through their own client or endpoints) |
| `IKEMEN_HOST_TEST_OS_READERS=1` (with `IKEMEN_HOST_TEST=1`) | lets the firewall and Smart App Control readers read the real system in test mode (`go run ./nakama/host/tools/osreaders -strict` prints what they find) |
| `IKEMEN_HOST_AUTOSTART_DIR=<folder>` | autostart writes its unit, plist, task XML or Run-key file there and calls no system tool (required in test mode) |
| `IKEMEN_HOST_AUTOSTART_MECHANISM=<name>` | forces one autostart mechanism (`systemd`, `xdg-autostart`, `launchd`, `task-scheduler`, `hkcu-run`) |
| `IKEMEN_HOST_AUTOSTART_SYSTEMD_TEST=1` | `TestSystemdUserUnitReal` (Linux): enables and removes a uniquely named user unit that is never started |
| `IKEMEN_HOST_AUTOSTART_TASK_TEST=1` | `TestTaskSchedulerReal` (Windows): registers the generated logon task with `schtasks /Create /XML` under a scratch name, reads it back and deletes it; for a disposable machine (CI) |
| `IKEMEN_HOST_AUTOSTART_REG_TEST=1` | `TestRunKeyReal` (Windows): writes, reads and removes the HKCU Run fallback under a scratch name; `IKEMEN_HOST_AUTOSTART_REG_KEEP=1` leaves it for `wine reg query` |
| `IKEMEN_HOST_WAKELOCK_REAL=1` | `TestRealHold` (Linux, macOS): holds and releases the real wake lock (`systemd-inhibit`, `caffeinate`) |
| `IKEMEN_HOST_DUCKDNS_URL=<url>` | the DuckDNS endpoint in test mode (a fake server); without it, test mode never contacts DuckDNS |
| `IKEMEN_HOST_TEST_RESOLVE=name=addr,…` (test mode) | maps names under `.ikemen.test` to loopback addresses for the program's safe client (`internal/cli/net.go`) |
| `IKEMEN_HOST_TEST_CA=<pem>[:<pem>…]` (test mode) | CA files the safe client trusts (each Caddy's local CA); files that do not exist yet are skipped, so a CA that appears later is picked up |

For example, the live test with a shared download cache:

```bash
IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 IKEMEN_HOST_PROGRAMS_CACHE=$HOME/.cache/ikemen-host-programs \
  go test -count=1 -run TestLiveServer -v ./nakama/host/internal/supervisor
```

The live tests share the first test port set, so run them one package at a time (`go test -p 1 ...`); run in parallel, all but one fail with "port in use" or skip.

Test AI for online tests (`IKEMEN_TEST_AI`, `IKEMEN_TEST_AI_USERS`, see [../README.md](../README.md#test-ai-online-tests)) has no setting in the app: Nakama's `runtime.env` comes only from `nakamarun.Env`, built from the server's fixed settings. Adding one would need `hostproto` settings, the page and `nakamarun`.

The server modules' storage guard refuses players' writes to `ikemen_*` collections. Engine live tests in `src/` that seed ratings through a player's writes need a scratch Nakama started with `--runtime.env IKEMEN_STORAGE_GUARD=off`; they skip otherwise.

The integration test, `TestLive` in `internal/itest` (Linux only, `IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1`), runs the real program as a creator, a volunteer and a list-only creator together, on the test ports above with `*.ikemen.test` names, and checks before and after that nothing listens on or changed the production ports:

```bash
IKEMEN_HOST_TEST=1 IKEMEN_HOST_LIVE=1 go test -count=1 -v -run TestLive ./nakama/host/internal/itest
```

 An engine built with `-tags nakamatest` reads `IKEMEN_NAKAMA_TEST_RESOLVE` and `IKEMEN_NAKAMA_TEST_CA` to reach the test hosts ([../README.md](../README.md#regional-servers-the-signed-server-list)).

**Windows under Wine.** The program and its tests cross-build for Windows (`GOOS=windows go test -c`). Use a fresh `WINEPREFIX` in a scratch folder. Known Wine limits, not code faults: Wine drops the "protected" flag of access lists, so `privfile` and every test that opens a store fail; UDP sockets and `net.Interfaces` fail with `wsaioctl 10045`; `schtasks /Query` answers for any name. Run test binaries from their package folder, since golden tests read `testdata/` relative to it. The real Windows checks run in `host-smoke.yml`.

## CI

- `checks.yml`, job `host`: gofmt, vet, `go test ./nakama/...` plain and in test mode, and vet plus build for the six OS/arch pairs.
- `host-smoke.yml` (on demand, weekly, and on pull requests touching the host, its packages or the modules): on ubuntu-24.04, ubuntu-24.04-arm, windows-2022, windows-11-arm, macos-15 and macos-15-intel, the unit tests (with `src/portmap`), `TestRealDownloads`, `TestLiveServer` and the OS readers; on Windows also the check that every VC++ runtime DLL the real PostgreSQL imports is one the zips ship, the live test in a data folder with a non-ASCII name (recorded, not required) and the real Task Scheduler and Run-key tests; on macOS the real wake lock and loading the LaunchAgent plist under a scratch label; on Linux amd64 the race detector.
- `releases.yml`, jobs `hostapp-vcruntime` and `hostapp`: the release files above, uploaded as the `release-hostapp` artifact so that `SHA256SUMS.txt` covers them; then the `sign` job signs `SHA256SUMS.txt` (see Release signing) and the `release` job publishes it after checking that it covers exactly the files it publishes.

## Release signing

ikemen-host trusts the fork's files (game zips, modules bundles, the DuckDNS Caddy) only through `SHA256SUMS.txt.sig`, a `KindReleaseSums` envelope over the exact `SHA256SUMS.txt` bytes, the repository, the tag, the commit and the modules bundle's digest, signed with a key in `forkrel.ReleaseKeys`.

The fork's release key is built in: `ed25519:0frIaNe0OVOAumfZHOXNXyA6VYNkF-P3yErIDAy7NM4`, fingerprint `6BUG-RADI-EGC3-2ZBB` (`forkrel.ReleaseKeyText`). Its seed lives only in the secret `IKEMEN_RELEASE_SIGNING_KEY` of the GitHub environment `release-signing`.

What gets signed: the nightly built from the default branch (`main`) and the `vX.Y.Z` / `vX.Y.Z-rc.N` releases run from their `release/X.Y` branch. Branch (`branch-*`), `ci-test` and `develop` pre-releases are published unsigned, so ikemen-host never treats them as the fork's own files. In `releases.yml` only the `sign` job reads the key. It runs in the `release-signing` environment with read-only permissions, builds the signer from the run's commit without a cache, and takes only the checksums and the modules bundle from the build jobs. Every third-party action in the workflows is pinned to a commit hash, and the upstream sources that go into the release files are pinned in `build/pins.sh`. A manual run's `screenpackBranch` must name a branch of the upstream Screenpack repository; its head commit is resolved once and bundled by every platform (a commit hash or pull request ref is refused, since on GitHub those can name a commit from any fork).

### Repository settings for release signing

GitHub cannot be configured from the workflow files, so these are done once by a repository admin (Settings is the tab on the repository page):

1. **Create the environment.** Settings → Environments → New environment → name it `release-signing` → Configure environment.
2. **Limit it to the release branches.** Under "Deployment branches and tags", choose "Selected branches and tags" → Add deployment branch or tag rule → Ref type Branch, pattern `main` → Add rule; again with pattern `release/*`. A run from any other branch, including a changed `releases.yml` on a pushed branch, then cannot start the `sign` job and never sees the key.
3. **Optional: require approval.** Tick "Required reviewers" and add yourself (leave "Prevent self-review" unticked if you are the only maintainer) → Save protection rules. Every signed release, the nightly included, then waits on the run page until you click "Review deployments" → Approve and deploy. Leave it off if nightly releases must go out unattended; the branch rule in step 2 still applies.
4. **Move the secret.** In the environment page, under "Environment secrets" → Add environment secret → name `IKEMEN_RELEASE_SIGNING_KEY`, value: the contents of the key file (see below). Then Settings → Secrets and variables → Actions → Repository secrets → delete `IKEMEN_RELEASE_SIGNING_KEY`. A repository secret can be read by every workflow run on every branch, so it must not stay there. While it is still there, every `releases.yml` run shows the warning "Signing key is a repository secret".
5. **Protect the release branches.** Settings → Rules → Rulesets → New ruleset → New branch ruleset, name `release branches`, Enforcement status Active. Under Target branches → Add target → Include default branch, and Add target → Include by pattern `release/**`. Tick "Restrict creations", "Restrict deletions", "Require a pull request before merging" and "Block force pushes" → Create. Add Repository admin to the bypass list if you merge your own pull requests or create release branches yourself. Only reviewed commits then reach the branches the environment admits.
6. **Tighten the publishing token.** The workflows only use `IKEMEN_TOKEN` for publishing releases and for `update-licence.yml`'s push to the default branch (without it they use their own token). If you keep it, replace it with a fine-grained personal access token (your avatar → Settings → Developer settings → Personal access tokens → Fine-grained tokens) limited to this repository, with Contents: Read and write and Discussions: Read and write only, and no Actions or Workflows permission. The linter no longer uses it.
7. **Default token permissions.** Settings → Actions → General → Workflow permissions → "Read repository contents and packages permissions" → Save. Each workflow asks for the write access it needs itself.

Until steps 1 to 4 are done, the first run creates `release-signing` without rules and the `sign` job still reads the repository secret, so releases stay signed, but without the protection.

To make the key (done once for the fork; again only to rotate it):

1. Make the key on a trusted computer:

   ```bash
   go run ./nakama/host/tools/signsums -genkey release-signing.key
   ```

   It writes the 32-byte seed as hex to `release-signing.key` (readable by you only) and prints the public key (`ed25519:…`) and its fingerprint. It never prints the seed.
2. Store the file's contents as the environment secret `IKEMEN_RELEASE_SIGNING_KEY` of `release-signing` (step 4 above), then keep the file offline or delete it.
3. Add the public key to `forkrel.ReleaseKeys` (`internal/forkrel/forkrel.go`), so new builds of ikemen-host trust it.
4. Optionally set the repository variable `IKEMEN_RELEASE_SIGNING_REQUIRED` to `true`: a release then fails instead of going out unsigned when the secret is missing, or when it holds a key that is not in `forkrel.ReleaseKeys`.

The `sign` job runs:

```bash
go run ./nakama/host/tools/signsums -sums SHA256SUMS.txt -out SHA256SUMS.txt.sig \
  -repo owner/name -tag v1.2.3 -commit <sha> -bundle Ikemen_GO-v1.2.3-nakama-modules.tar.gz
```

The key comes only from the environment. Without it (or with `-dry-run`) the tool makes a dry run: it checks the inputs, signs with a throwaway key, verifies that, writes no file and warns that the release is unsigned. Every signature it makes is first checked with `forkrel.VerifySums`, the same check ikemen-host runs on a download, and `TestSignVerifyRoundTrip` / `TestRoundTripThroughForkrel` keep the two in step. It warns when the key it signed with is not in `forkrel.ReleaseKeys` (an error with `-require`). `-modules` takes a modules folder or a bundle instead of `-bundle`. This is the fork's only release signer. To check a published release the way ikemen-host does, with the built-in keys (or `-pub ed25519:…` for another key; `-repo`, `-tag` and `-commit` are checked when given):

```bash
go run ./nakama/host/tools/signsums -verify -sums SHA256SUMS.txt -sig SHA256SUMS.txt.sig
```

`go run ./nakama/host/tools/modulesbundle -modules nakama/modules -out <file>` (the release workflow's step; `ikemen-host modules bundle --out <dir>` builds the same bundle with the same builder, `publicinfo.BuildModulesBundle`) writes the deterministic modules bundle (sorted entries, mode 0644, owner 0, time 0) and prints its sha256 and modules digest. Its digest equals that of the modules embedded in ikemen-host, so volunteers' apps call the release's bundle official.

Rotating the release key: add the new public key to `ReleaseKeys` next to the old one, release, switch the secret, and remove the old key a few releases later. Releases signed only by a removed key count as unsigned for newer ikemen-host builds.
