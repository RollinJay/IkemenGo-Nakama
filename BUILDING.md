# Building Ikemen GO

Ikemen GO links against **FFmpeg** (background video: VP8/VP9/Opus/Vorbis in WebM/Matroska), **libxmp** (module music: MOD/XM/S3M/IT, etc.), and **SDL2** (windowing, input, and game controller support via go-sdl2).
All three must be available as development packages via **pkg-config** (`libav*`, `libxmp`, and `sdl2`).
`build/build.sh` **auto-detects your OS** and, by default, **auto-builds a decoder-only libvpx and minimal FFmpeg**
(same config as CI). You don't need system FFmpeg dev packages unless you prefer them.

## Go version requirement

Ikemen GO requires **Go 1.27 or newer** (`go.mod` declares `go 1.27.0`; CI builds with 1.27.x).

> **Distro Go packages are usually too old.** Ubuntu 24.04's `golang-go` is 1.22
> and Debian 12's is 1.19. Install an official toolchain from
> <https://go.dev/dl/> (or a channel that tracks upstream, e.g. `snap install go
> --classic`) rather than `apt install golang-go`.

## What the builds require at runtime

See [README.md](./README.md#system-requirements) for the user-facing table.

- **Windows 10 / macOS 13** are Go 1.27's own minimums. `releases.yml` pins the
  macOS deployment target to 13.0 so it does not follow the runner's SDK.
- **Linux glibc 2.35** comes from `libavutil` (`hypot@GLIBC_2.35`).
  `build/glibc_compat.h` remaps glibc 2.38's `__isoc23_*` and `fmod` aliases, and
  release builds set `BUILD_SDL2=yes` so SDL2 is not taken from the runner
  (Ubuntu's needs 2.38). The workflow prints the measured floor of every shipped
  ELF; check the build log rather than assuming.

Local builds use system SDL2 (`BUILD_SDL2` defaults to `no`), so they match your
distro. The floors above apply to the published archives.

---

## Windows (MSYS2 / UCRT64)

### Dependencies
Install MSYS2 from https://www.msys2.org and open **MSYS2 UCRT64**, then:
```bash
pacman -Syu --noconfirm
pacman -S --noconfirm \
  git make diffutils mingw-w64-ucrt-x86_64-pkg-config \
  mingw-w64-ucrt-x86_64-go mingw-w64-ucrt-x86_64-toolchain \
  mingw-w64-ucrt-x86_64-nasm \
  mingw-w64-ucrt-x86_64-tools mingw-w64-ucrt-x86_64-libxmp \
  mingw-w64-ucrt-x86_64-SDL2
```

> On MSYS2 we auto-fix "trimmed" Go by setting `GOROOT=/ucrt64/lib/go` if needed.

> **Coming from MINGW64?** MSYS2 deprecated it and is removing its packages.
> Install the packages above and build from the UCRT64 shell. `build.sh` rebuilds
> its cached libs on the first run.

### Build (Ikemen_GO.exe)

```bash
git clone https://github.com/ikemen-engine/Ikemen-GO.git
cd Ikemen-GO
# build.sh (matches CI default)
./build/build.sh Win64
# or make
make Ikemen_GO.exe
```

32-bit Windows is not supported.

### Run (Windows)

```bash
./Ikemen_GO.exe
```

### Use system FFmpeg instead (optional)

Install `mingw-w64-ucrt-x86_64-ffmpeg`, then:

```bash
BUILD_FFMPEG=no ./build/build.sh Win64
```

---

## Linux

### Dependencies (Debian/Ubuntu)

Install Go 1.27+ from <https://go.dev/dl/> (see "Go version requirement" above),
then the C toolchain and libraries:

```bash
sudo apt update && sudo apt install -y \
  git pkg-config make nasm yasm build-essential \
  libxmp-dev libsdl2-dev
```

### Build x86-64 (Ikemen_GO_Linux)

```bash
git clone https://github.com/ikemen-engine/Ikemen-GO.git
cd Ikemen-GO
# build.sh (matches CI default)
./build/build.sh Linux
# or make
make Ikemen_GO_Linux
```

### Build ARM64 on an ARM host (Ikemen_GO_LinuxARM)

> On an **ARM64 (aarch64) machine**, the same dependencies apply.

```bash
# build.sh
./build/build.sh LinuxARM
# or make
make Ikemen_GO_LinuxARM
```

> Cross-compiling x86→ARM with CGO/FFmpeg requires an ARM cross toolchain and is not covered here.

### Run (Linux)

```bash
./Ikemen_GO_Linux        # x86-64
./Ikemen_GO_LinuxARM     # ARM64
# If you need a GL fallback on some drivers:
MESA_GL_VERSION_OVERRIDE=2.1 ./Ikemen_GO_Linux
```

You can also double-click **`build/Ikemen_GO.command`** on Linux.

### Use system FFmpeg instead (optional)

```bash
sudo apt install -y ffmpeg libavcodec-dev libavformat-dev libavutil-dev libswscale-dev libswresample-dev libavfilter-dev
BUILD_FFMPEG=no ./build/build.sh Linux      # or LinuxARM
```

---

## macOS (Apple Silicon by default; Intel supported)

### Dependencies (Homebrew)

```bash
brew update && brew install git go pkg-config nasm libxmp sdl2 molten-vk
# Optional: brew install yasm
```

### Build (Apple Silicon default)

```bash
git clone https://github.com/ikemen-engine/Ikemen-GO.git
cd Ikemen-GO
# build.sh (matches CI default)
./build/build.sh MacOSARM
# or make
make Ikemen_GO_MacOSARM
```

### Build (Intel)

```bash
./build/build.sh MacOS
# or
make Ikemen_GO_MacOS
```

### App bundle (optional)

```bash
make appbundle BINNAME=bin/Ikemen_GO_MacOSARM   # or BINNAME=bin/Ikemen_GO_MacOS
open I.K.E.M.E.N-Go.app
```

You can also double-click **`build/Ikemen_GO.command`**; it starts the bundle or the binary.

### Run (raw binary)

```bash
./bin/Ikemen_GO_MacOSARM   # Apple Silicon
./bin/Ikemen_GO_MacOS      # Intel
```

### Use system FFmpeg instead (optional)

```bash
brew install ffmpeg
BUILD_FFMPEG=no ./build/build.sh MacOSARM   # or MacOS
```

---

## Android (APK via Docker)

This builds the engine **and** produces a ready-to-install **APK** inside Docker. No Android Studio required.

### Requirements

* Docker (Docker Desktop on Windows/macOS, or Docker Engine on Linux)

### Build (from repo root)

#### Option A: one-liner helper script

```bash
./build/build_android.sh
```

This script wraps the docker compose commands and runs the Android build inside the container.

### Option B: run Docker Compose directly

```bash
docker compose -f build/docker/android/docker-compose.yml build
docker compose -f build/docker/android/docker-compose.yml run --rm android-build
```

### Outputs

After a successful run, these will exist in your repo:

* `bin/ikemen-go.apk` (the APK)
* `bin/libmain.so` and `bin/libmain.h` (engine shared library + header)
* `lib/*.so` (Android runtime dependencies: SDL2, FFmpeg libs, libxmp, etc.)
* `build/android-apk/ikemen-droid` (the copy of the Android wrapper project the APK is built in)

### Configuration knobs (optional)

You can override build metadata:

```bash
APP_VERSION=my-build APP_BUILDTIME=2026.01.13 \
docker compose -f build/docker/android/docker-compose.yml run --rm android-build
```

To skip APK packaging (only build `.so` + deps):

```bash
BUILD_ANDROID_APK=0 docker compose -f build/docker/android/docker-compose.yml run --rm android-build
```

### Customizing the Android wrapper (package name, manifest, icons, etc.)

The APK is built from the `ikemen-droid` wrapper project in `third_party/ikemen-droid` (see its `VENDOR.md` for its source and local changes). The build copies it to `build/android-apk/ikemen-droid` and stages the engine's libraries and the game's assets in that copy, so changes to the wrapper go in `third_party/ikemen-droid`.

`ANDROID_APK_REPO` can name another local checkout instead, or a git URL, with the branch in `ANDROID_APK_REF`. The Docker build passes neither into its container.

### Game folder on Android and iOS

The Android and iOS apps find the game folder on their own when the folder has an `ikemen-game.json` at its root:

```json
{"id": "hdbz", "name": "Hyper DBZ", "build": "HDBZNakama2"}
```

`id` is required (letters, digits, `.`, `_`, `-`); `name` and `build` are optional. The desktop engine ignores the file.

* **Android** asks for *All files access* once (Android 6 to 10: the storage permission), then looks in the storage's root, `Download` and `Documents` (and an SD card's root and `Download`), up to three folders down, so a zip unpacked in `Download` is found too. It uses the folder it chose last if that's still there.
* **iOS** looks in the app's Documents folder, which the Files app shows as *On My iPhone > I.K.E.M.E.N-Go*: the folder itself or a folder up to three below it. A folder picked by hand (a saved bookmark) comes first.
* Exactly one game folder found: the game starts in it, with no folder picker. None, or several it can't tell apart: the folder picker opens, as before. *Select Game Folder* still picks one by hand.

A build can carry a default with `GAME_FOLDER_CONFIG=<file.json>`, e.g. `{"id": "hdbz", "build": "HDBZNakama2", "folders": ["HDBZNakama2"]}`: only folders whose marker has that `id`, those with that `build` first, and `folders` names accepted without a marker (when they have a `data` folder). Android gets it as `assets/game-folder.json`, iOS as `IKEMENGameFolder` in `Info.plist`. Without it any one marked folder will do. When several are found, the one whose `external/script` equals the app's wins.

---

## iOS / iPadOS (IPA, macOS only)

This builds the engine **and** produces an unsigned **IPA** from the
[ikemen-ios](https://github.com/Jesuszilla/ikemen-ios) Xcode wrapper.

### Requirements

* macOS with Xcode 26 or newer
* Go 1.27+ and Homebrew: `brew install pkg-config git nasm`

All other dependencies (FFmpeg, libxmp, SDL2, MoltenVK) are built or downloaded for the device automatically.

### Build (from repo root)

```bash
./build/build.sh iOS
# or
make ios-ipa
```

### Outputs

* `bin/ikemen-go.ipa` (unsigned IPA, see [Running](./README.md#running))
* `bin/libikemen.a` and `bin/libikemen.h` (engine static library + header)
* `build/ios-app/ikemen-ios` (cloned wrapper project, ready to open in Xcode)

To run it straight from Xcode instead, open `build/ios-app/ikemen-ios/I.K.E.M.E.N-Go.xcodeproj`,
choose your team under *Signing & Capabilities*, and press Run with your device connected.

### iOS Simulator build and test

`./build/build.sh iOSSimulator` builds the same app for the iOS Simulator on Apple silicon
(arm64 only): the engine and its libraries from the `iphonesimulator` SDK, SDL2 for the
simulator, and MoltenVK from its `MoltenVK-all.tar` release (the only one with a simulator
slice). It keeps its own `build/ios-sim-deps` and `build/ios-sim-app`, so the device build is
untouched, and leaves `bin/ios-simulator/I.K.E.M.E.N-Go.app` (unsigned, for `xcrun simctl install`).

The **iOS Simulator test** workflow (`.github/workflows/ios-simulator.yml`) builds it on a
`macos-26` runner and runs `build/ios-simulator-test/run.sh` on a simulated iPhone, then iPad.
Each run gives the app a test game folder (on the iPhone the simulator-only `IKEMEN_TEST_GAME_FOLDER` hook
replaces the folder picker; the iPad, `GAME_FOLDER_MODE=auto`, finds it by its `ikemen-game.json` as a
device would), with a test mod and the default screenpack set up like HDBZ
(`[Touch Controls] layout = vewlix`, `panel.top = x, y, z, d`, `panel.bottom = a, b, c, w`,
no D and W buttons, `start.slot = d`, HDBZ's glyph token lists such as
`glyph.m = ^TSTART, ^MENU, ^M`, those tokens in `[Glyphs]` on the default glyphs' sprites,
and `[Select Info] menu.key = m`). The mod presses the screenpack's menu keys to reach
each screen and waits for the screenshot. Where the engine has the select screen's Start
pop-up, it opens it over Arcade's select screen (answering No to the CBR AI's questions) and
leaves by Back to Main Menu; elsewhere it logs `SKIP selectpopup`. In Options > Input
Settings > On-screen Controls (Input Settings itself in an engine without that submenu) it steps On-screen Layout through every value, then with On-screen Buttons All
(all ten buttons) shows Grid and Classic, turns On-screen Sticks on (Classic), sets the
three back to their defaults and opens Edit On-screen Buttons' layout editor.
`check_layout.py` checks every classic and grid layout the app drew against the Android
app's places, and the rules both follow: the attack buttons in columns (LP over LK, MP over
MK, HP over HK, W over D), Start in its `start.slot` button's place (D's, for the HDBZ-like
screenpack), and the analog sticks hidden unless On-screen Sticks is on.

* Start it from the Actions tab or with `gh workflow run ios-simulator.yml --ref <branch>`
  (dispatching needs the workflow on the default branch; until then a push of a branch
  that changes it starts it). Pushes and pull requests touching iOS files start it too.
* The job fails when the app crashes or no title screen comes up within 7 minutes. Steps
  after the title only warn (`STRICT=1` makes them fail too).
* The run's summary lists each device's result. The `ios-simulator-<run number>` artifact
  holds, for `iphone/` and `ipad/`:
  * `screenshots/`: `01-title`, `02-touch-controls`, `03-textbox-keyboard`,
    `03b-select-start-popup` (with the pop-up only), `04-options-onscreen-buttons`, `05-layout-default-vewlix` (the screenpack's), `06-layout-straight`,
    `07-layout-vewlix`, `08-layout-arch`, `09-layout-staggered`, `10-layout-grid`,
    `11-layout-classic`, `11a-all-buttons-grid`, `11b-all-buttons-classic`,
    `11c-sticks-classic`, `12-layout-editor` and `99-last` (`missing-<step>` where a step
    never came);
  * `logs/game-stdout.txt` and `game-stderr.txt` (the engine's own output and the mod's
    `[ios-ci]` lines), `device-log.txt` (the app's `NSLog`), `steps.txt` (the mod's steps),
    `crash-reports/` and the test's `config.ini` and `system_ci.def`;
  * `result.txt`, the run in short.

On a Mac with Xcode the test runs the same way:
`build/ios-simulator-test/run.sh bin/ios-simulator/I.K.E.M.E.N-Go.app build/ios-sim-app/ikemen-ios/DefaultAssets iPhone out/iphone`.

### Customizing the iOS wrapper

Same as Android: fork `ikemen-ios` and point the build to it with `IOS_APP_REPO` and
`IOS_APP_REF`, or set `IOS_WRAPPER_DIR` to use an existing local checkout in place.

---

## Assets required to run (desktop builds)

Place these folders **next to the executable or app bundle**:
`data`, `external`, `font`, and a screenpack (see our Elecbyte screenpack repo).
The release CI bundles these automatically.

---

## Notes & licensing

* The minimal FFmpeg we build matches CI: shared libs (static on iOS, where apps cannot ship their own dylibs); `file` protocol; Matroska/WebM demuxers;
  libvpx VP8/VP9 decoders (including WebM alpha), Opus/Vorbis decoders, and parsers; no FFmpeg CLI tools.
* FFmpeg is used under **LGPL v2.1**; releases attach the corresponding source snapshot.
* libvpx is statically linked into FFmpeg and used under its BSD-style license.
* Ikemen GO sources are MIT; bundled screenpack assets have their own licenses.

---

## Troubleshooting

* **Missing tools**: re-run the dependency commands for your OS/arch.
* **FFmpeg link errors**: use the default `build.sh` (auto-builds FFmpeg), or install system FFmpeg dev packages and run with `BUILD_FFMPEG=no`.
* **libxmp not found**: install libxmp-dev (Linux), libxmp (macOS/Homebrew), or the MSYS2 package mingw-w64-ucrt-x86_64-libxmp on Windows.
* **SDL2 not found / pkg-config errors**: if you see an error mentioning that the sdl2 package is missing from the pkg-config search path, install SDL2 development files.
* **Windows DLLs**: verify `.\lib\*.dll` exists (local build places FFmpeg DLLs there).
* **Linux GL compatibility**: try `MESA_GL_VERSION_OVERRIDE=2.1` for a fallback.
