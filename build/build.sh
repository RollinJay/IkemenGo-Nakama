#!/usr/bin/env bash

# Exit in case of failure; print function-trap friendly errors
set -o errtrace
set -euo pipefail

# Bash 3.2 (macOS/GitHub runners) does NOT support ${var,,}.
# Use a portable helper instead.
tolower() {
  # no trailing newline
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

# Portable in-place sed (GNU vs BSD sed)
sed_inplace() {
  local expr="$1" file="$2"
  if sed --version >/dev/null 2>&1; then
    # GNU sed
    sed -i "$expr" "$file"
  else
    # BSD/macOS sed
    sed -i '' "$expr" "$file"
  fi
}

# For Android builds:
# - If vendor/ exists, force -mod=vendor so we use the vendored (and patchable) copy.
# - Otherwise, enable -modcacherw so the module cache can be patched (if needed).
ensure_go_flags_android() {
  [[ "${GOOS:-}" != "android" ]] && return 0

  if [[ -f "$REPO_ROOT/vendor/modules.txt" ]]; then
    if [[ " ${GOFLAGS:-} " != *" -mod=vendor "* ]]; then
      export GOFLAGS="${GOFLAGS:-} -mod=vendor"
    fi
  else
    if [[ " ${GOFLAGS:-} " != *" -modcacherw "* ]]; then
      export GOFLAGS="${GOFLAGS:-} -modcacherw"
    fi
  fi
}

## Resolve repo root _first_ so all path defaults are stable no matter where
## the script is invoked from (top dir, build dir, or elsewhere).
REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$REPO_ROOT"

# Pinned upstream revisions (FFMPEG_REV, LIBVPX_REV, SDL2_REV, LIBXMP_REV,
# SCREENPACK_REF/SCREENPACK_REV, GAMECONTROLLERDB_REV) and git_fetch_rev.
# shellcheck source=build/pins.sh
. "$REPO_ROOT/build/pins.sh"

# Fail fast on unsafe repo paths (MSYS2/Cygwin): only allow [A-Za-z0-9._/-]
require_safe_path() {
  case "$OSTYPE" in
	msys|cygwin)
	  if [[ "$REPO_ROOT" =~ [^A-Za-z0-9._/-] ]]; then
		echo "ERROR: Repository path contains characters unsafe for MSYS2/autotools:" >&2
		echo "  $REPO_ROOT" >&2
		echo "Use only letters, digits, '_', '-', '.'" >&2
		echo "Tip: move to something like: C:\dev\Ikemen-GO" >&2
		exit 1
	  fi
	  if ((${#REPO_ROOT} > 220)); then
		echo "WARNING: Very long path (${#REPO_ROOT} chars) may hit Windows MAX_PATH issues." >&2
	  fi
	  ;;
  esac
}

# Int vars
DEBUG_BUILD="${DEBUG_BUILD:-0}"
binName="Default"
targetOS="${1:-}"
currentOS="Unknown"
OUTDIR="bin"         # may be overridden below
LIBDIR="lib"         # runtime libs live here at repo root
BUILDDIR="build"
DELAYLIB_DIR="$BUILDDIR/delaylib"
FFMPEG_SRCDIR="$BUILDDIR/ffmpeg-src"
LIBVPX_SRCDIR="$BUILDDIR/libvpx-src"
SDL2_SRCDIR="$BUILDDIR/sdl2-src"

# MSYS2 install prefix, set by the shell (e.g. /ucrt64)
MSYS_PREFIX="${MINGW_PREFIX:-/ucrt64}"
MSYS_ENV_STAMP="$BUILDDIR/.msys-env"

# Screenpack assets
SCREENPACK_REPO="${SCREENPACK_REPO:-https://github.com/ikemen-engine/Ikemen-GO-Screenpack.git}"
# SCREENPACK_REF is the older name of SCREENPACK_REV and still wins when set.
if [[ -n "${SCREENPACK_REF:-}" ]]; then
	SCREENPACK_REV="$SCREENPACK_REF"
	SCREENPACK_COMMIT="${SCREENPACK_REF_COMMIT:-}"
fi
SCREENPACK_DIR="$REPO_ROOT/$BUILDDIR/screenpack"

# Android APK packaging (ikemen-droid)
BUILD_ANDROID_APK="${BUILD_ANDROID_APK:-1}"  # 1=yes, 0=no
# ANDROID_APK_REPO is the app project: the copy in third_party/ikemen-droid (see its VENDOR.md)
# unless it names another local checkout, or a git URL (with ANDROID_APK_REF).
ANDROID_APK_REPO="${ANDROID_APK_REPO:-$REPO_ROOT/third_party/ikemen-droid}"
ANDROID_APK_REF="${ANDROID_APK_REF:-main}"
ANDROID_APK_DIR="$REPO_ROOT/$BUILDDIR/android-apk/ikemen-droid"
ANDROID_APK_OUT="${ANDROID_APK_OUT:-$REPO_ROOT/bin/ikemen-go.apk}"

# iOS IPA packaging (ikemen-ios)
BUILD_IOS_IPA="${BUILD_IOS_IPA:-1}"  # 1=yes, 0=no
# IOS_WRAPPER_DIR: an existing ikemen-ios checkout, used in place (for opening it in Xcode).
# If unset, IOS_APP_REPO is copied to build/ios-app/ikemen-ios: by default the copy in
# third_party/ikemen-ios (see its VENDOR.md), or another local checkout, or a git URL
# (cloned at IOS_APP_REF).
IOS_APP_REPO="${IOS_APP_REPO:-$REPO_ROOT/third_party/ikemen-ios}"
IOS_APP_REF="${IOS_APP_REF:-main}"
IOS_WRAPPER_DIR="${IOS_WRAPPER_DIR:-}"
IOS_MIN_VERSION="${IOS_MIN_VERSION:-17.0}"
IOS_IPA_OUT="${IOS_IPA_OUT:-$REPO_ROOT/bin/ikemen-go.ipa}"
# CFBundleShortVersionString / CFBundleVersion of the app. Apple requires up to three
# dot-separated integers, so vX.Y.Z tags map to X.Y.Z; other builds keep the wrapper's value.
IOS_APP_VERSION="${IOS_APP_VERSION:-}"

# GAME_FOLDER_CONFIG: a JSON file naming the game folder the Android and iOS apps
# use by default, e.g. {"id": "hdbz", "build": "HDBZNakama2", "folders": ["HDBZNakama2"]}.
# The apps find a game folder by the ikemen-game.json at its root; this narrows
# that down to one game (id), prefers one release (build), and names folders to
# accept without a marker (folders). Android gets it as assets/game-folder.json,
# iOS as the IKEMENGameFolder dictionary in Info.plist. Unset, the apps use the
# one marked folder they find. See third_party/ikemen-droid/VENDOR.md.
GAME_FOLDER_CONFIG="${GAME_FOLDER_CONFIG:-}"
IOS_BUILD_NUMBER="${IOS_BUILD_NUMBER:-}"
MOLTENVK_REV="${MOLTENVK_REV:-v1.4.2}"
# The iOSSimulator target (variOSSimulator) builds the same app for the iOS Simulator
# on Apple silicon, for CI tests (.github/workflows/ios-simulator.yml). It keeps its
# own dependencies, wrapper copy and outputs, so it never mixes with the device build.
IOS_SIMULATOR=0
IOS_SDK="iphoneos"                    # xcrun SDK: iphoneos, or iphonesimulator
IOS_TARGET_SUFFIX=""                  # clang -target suffix: "" or -simulator
IOS_SDL2_SLICE="ios-arm64"            # SDL2.xcframework slice the engine compiles against
IOS_APP_BUILDDIR="ios-app"            # under $BUILDDIR: wrapper copy, frameworks, Xcode output
IOS_SIM_APP_OUT="${IOS_SIM_APP_OUT:-$REPO_ROOT/bin/ios-simulator}"

# FFmpeg config
# FFMPEG_REV, LIBVPX_REV: build/pins.sh
# Always default to build/ffmpeg under the repo root (absolute path).
FFMPEG_PREFIX="${FFMPEG_PREFIX:-$REPO_ROOT/$BUILDDIR/ffmpeg}"
BUILD_FFMPEG="${BUILD_FFMPEG:-auto}"   # auto|yes|no
LIBVPX_PREFIX="${LIBVPX_PREFIX:-$FFMPEG_PREFIX}"
FFMPEG_REBUILT=0

# SDL2 config. Defaults to "no": only release builds need it, to avoid pinning the
# archive to the runner's glibc. Local builds should use system SDL2.
# SDL2_REV: build/pins.sh
SDL2_PREFIX="${SDL2_PREFIX:-$REPO_ROOT/$BUILDDIR/sdl2}"
BUILD_SDL2="${BUILD_SDL2:-no}"   # yes|no

# ---- App metadata (overridden by CI)
APP_VERSION="${APP_VERSION:-nightly}"
APP_BUILDTIME="${APP_BUILDTIME:-$(date '+%Y.%m.%d')}"

# --- Always pause on Windows on exit (covers success and failure) ----------
pause_always_windows() {
	local status="${1:-0}"
	case "$OSTYPE" in
		msys|cygwin)
		# Don't pause in CI environments (prevents hanging GitHub Actions).
		if [[ -n "${CI:-}" || -n "${GITHUB_ACTIONS:-}" ]]; then
			return 0
		fi
		# Choose message by exit status
		local msg
		if [[ "$status" -eq 0 ]]; then
			msg="Build finished successfully. Press any key to close..."
		else
			msg="Build failed (exit $status). Press any key to close..."
		fi
		# If stdin/stdout are terminals, just read a key.
		if [[ -t 0 && -t 1 ]]; then
			printf "%s" "$msg" ; IFS= read -r -n1 _ ; echo
			return 0
		fi
	;;
	esac
}
trap 'st=$?; pause_always_windows "$st"' EXIT

# Ensure Go works (especially under MSYS2 where GOROOT may be required)
ensure_go_env() {
	# Prefer MinGW bin early on PATH in MSYS shells
	case "$OSTYPE" in
		msys|cygwin)
			if [[ ":${PATH}:" != *":${MSYS_PREFIX}/bin:"* ]]; then
				export PATH="${MSYS_PREFIX}/bin:${PATH}"
			fi
			# Set a sensible default GOROOT for MSYS2 trimmed Go if not set
			if [[ -z "${GOROOT:-}" ]] && [[ -d "${MSYS_PREFIX}/lib/go" ]]; then
				export GOROOT="${MSYS_PREFIX}/lib/go"
			fi
		;;
	esac

	# Verify we can run go and it knows its GOROOT
	if ! command -v go >/dev/null 2>&1; then
		echo "ERROR: 'go' not found on PATH. On MSYS2 install 'mingw-w64-ucrt-x86_64-go' and use the UCRT64 shell." >&2
		exit 1
	fi
	if ! go version >/dev/null 2>&1; then
		echo "ERROR: 'go version' failed. On MSYS2 you may need:  export GOROOT=${MSYS_PREFIX}/lib/go" >&2
		echo "Current GOROOT='${GOROOT:-<unset>}' PATH='${PATH}'" >&2
		exit 1
	fi
}

# Dependency preflight (prints actionable commands)
check_deps() {
	local missing=()
	need() { command -v "$1" >/dev/null 2>&1 || missing+=("$1"); }

	case "$OSTYPE" in
		msys|cygwin)
			# MSYS2/UCRT64
			if [[ "${MSYSTEM:-}" == "MINGW64" ]]; then
				echo "WARNING: MINGW64 is deprecated. Use the UCRT64 shell (see BUILDING.md)." >&2
			fi
			need git
			need make
			need pkg-config
			need gcc
			need g++
			need nasm
			need go
			# MSYS2 ships gendef (mingw-w64's tools) for UCRT64 only now; it
			# reads any DLL, so the MINGW64 build can use that one.
			if ! command -v gendef >/dev/null 2>&1 && [[ -x /ucrt64/bin/gendef.exe ]]; then
				export PATH="$PATH:/ucrt64/bin"
			fi
			need gendef
			need dlltool
			if ((${#missing[@]})); then
				echo "Missing package: ${missing[@]}" >&2
				echo "Install from the MSYS2 UCRT64 shell:" >&2
				echo "  pacman -Syu --noconfirm" >&2
				echo "  pacman -S --noconfirm \\" >&2
				echo "    git make diffutils mingw-w64-ucrt-x86_64-pkg-config \\" >&2
				echo "    mingw-w64-ucrt-x86_64-go mingw-w64-ucrt-x86_64-toolchain \\" >&2
				echo "    mingw-w64-ucrt-x86_64-nasm \\" >&2
				echo "    mingw-w64-ucrt-x86_64-tools mingw-w64-ucrt-x86_64-libxmp \\" >&2
				echo "    mingw-w64-ucrt-x86_64-SDL2" >&2
				exit 1
			fi
		;;
		darwin*)
			need git
			need pkg-config
			need clang
			need clang++
			need nasm
			need go
			# yasm not strictly required when using NASM, but list it if missing for parity
			command -v yasm >/dev/null 2>&1 || echo "Note: yasm not found (nasm present). If build fails, try: brew install yasm" >&2
			if ((${#missing[@]})); then
				echo "ERROR: Missing tools: ${missing[*]}" >&2
				echo "Install with Homebrew:" >&2
				echo "  brew update && brew install git go pkg-config nasm libxmp sdl2 molten-vk" >&2
				exit 1
			fi
		;;
		linux*)
			need git
			need pkg-config
			need gcc
			need g++
			need make
			need nasm
			need yasm
			need go
			if ((${#missing[@]})); then
				echo "ERROR: Missing tools: ${missing[*]}" >&2
				echo "Install (Debian/Ubuntu):" >&2
				echo "  sudo apt update && sudo apt install -y git pkg-config make nasm yasm build-essential libxmp-dev libsdl2-dev" >&2
				echo "Go 1.27+ is required; distro 'golang-go' is usually too old. Get it from https://go.dev/dl/" >&2
				exit 1
			fi
		;;
	esac
}

# Ensure SDL2 (via pkg-config) is available
function build_sdl2() {
	if [[ -f "$SDL2_PREFIX/lib/pkgconfig/sdl2.pc" ]]; then
		export PKG_CONFIG_PATH="$SDL2_PREFIX/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
		return 0
	fi

	echo "==> Building SDL2 $SDL2_REV to $SDL2_PREFIX"
	if [[ ! -d "$SDL2_SRCDIR/.git" ]]; then
		git_fetch_rev https://github.com/libsdl-org/SDL.git "$SDL2_REV" "$SDL2_SRCDIR" "$SDL2_COMMIT"
	fi

	local build_dir="$SDL2_SRCDIR/build-$GOOS-${GOARCH:-amd64}"
	rm -rf "$build_dir"
	cmake -S "$SDL2_SRCDIR" -B "$build_dir" -G Ninja \
		-DCMAKE_BUILD_TYPE=Release \
		-DCMAKE_INSTALL_PREFIX="$SDL2_PREFIX" \
		-DCMAKE_INSTALL_LIBDIR=lib \
		-DCMAKE_C_FLAGS="${CFLAGS:-}" \
		-DSDL_SHARED=ON -DSDL_STATIC=OFF -DSDL_TEST=OFF \
		-DSDL_X11=ON -DSDL_WAYLAND=ON -DSDL_ALSA=ON -DSDL_PULSEAUDIO=ON \
		-DSDL_OPENGL=ON -DSDL_OPENGLES=ON -DSDL_VULKAN=ON \
		-DHAVE_STRLCPY=0 -DHAVE_STRLCAT=0 -DHAVE_WCSLCPY=0 -DHAVE_WCSLCAT=0
	cmake --build "$build_dir" --parallel
	cmake --install "$build_dir"

	# Fail loudly rather than shipping an SDL2 with no video/audio backend.
	local pc="${PKG_CONFIG:-pkg-config}"
	export PKG_CONFIG_PATH="$SDL2_PREFIX/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
	if ! $pc --exists sdl2; then
		echo "ERROR: built SDL2 but sdl2.pc is missing in $SDL2_PREFIX" >&2
		exit 1
	fi
	local so
	so="$(ls "$SDL2_PREFIX"/lib/libSDL2-2.0.so.0.* 2>/dev/null | head -1)"
	if [[ -z "$so" ]]; then
		echo "ERROR: built SDL2 but no libSDL2-2.0.so.0.* in $SDL2_PREFIX/lib" >&2
		exit 1
	fi
	for sym in SDL_CreateWindow SDL_OpenAudioDevice SDL_GL_CreateContext; do
		if ! nm -D --defined-only "$so" 2>/dev/null | grep -q " $sym$"; then
			echo "ERROR: built SDL2 is missing $sym (a subsystem failed to configure)" >&2
			exit 1
		fi
	done
	echo "==> SDL2 built: $so"
}

require_sdl2() {
	local pc="${PKG_CONFIG:-pkg-config}"
	if ! $pc --exists sdl2 2>/dev/null; then
	case "$OSTYPE" in
		msys|cygwin)
			echo "ERROR: SDL2 dev package not found. Install: pacman -S mingw-w64-ucrt-x86_64-SDL2" >&2
			;;
		darwin*)
			echo "ERROR: SDL2 not found. Install with Homebrew: brew install sdl2" >&2
			;;
		linux*)
			echo "ERROR: SDL2 dev package not found. Install (Debian/Ubuntu): sudo apt install -y libsdl2-dev" >&2
			;;
		*)
			echo "ERROR: SDL2 dev package not found (pkg-config module 'sdl2')." >&2
			;;
		esac
		exit 1
	fi
}

# Ensure libxmp (via pkg-config) is available
require_libxmp() {
	local pc="${PKG_CONFIG:-pkg-config}"
	if ! $pc --exists libxmp 2>/dev/null; then
	case "$OSTYPE" in
		msys|cygwin)
			echo "ERROR: libxmp dev package not found. Install: pacman -S mingw-w64-ucrt-x86_64-libxmp" >&2
			;;
		darwin*)
			echo "ERROR: libxmp not found. Install with Homebrew: brew install libxmp" >&2
			;;
		linux*)
			echo "ERROR: libxmp dev package not found. Install (Debian/Ubuntu): sudo apt install -y libxmp-dev" >&2
			;;
		*)
			echo "ERROR: libxmp dev package not found (pkg-config module 'libxmp')." >&2
			;;
		esac
		exit 1
	fi
}

# MoltenVK (macOS Vulkan) detection
MVK_DYLIB=""
MVK_LIB_DIR=""
find_moltenvk() {
	local candidates=()
	# Prefer Homebrew paths if available
	if command -v brew >/dev/null 2>&1; then
		local bp; bp="$(brew --prefix 2>/dev/null || true)"
		[[ -n "$bp" ]] && candidates+=("$bp/opt/molten-vk/lib/libMoltenVK.dylib")
		local mp; mp="$(brew --prefix molten-vk 2>/dev/null || true)"
		[[ -n "$mp" ]] && candidates+=("$mp/lib/libMoltenVK.dylib")
	fi
	# Common fallbacks (Apple Silicon / Intel)
	candidates+=("/opt/homebrew/lib/libMoltenVK.dylib" "/usr/local/lib/libMoltenVK.dylib")
	for p in "${candidates[@]}"; do
		if [[ -f "$p" ]]; then
			MVK_DYLIB="$p"
			MVK_LIB_DIR="$(dirname "$p")"
			return 0
		fi
	done
	return 1
}

require_moltenvk() {
	[[ "$GOOS" != "darwin" ]] && return 0
	if find_moltenvk; then
		# Ensure clang can find MoltenVK when CGO links
		if [[ "${CGO_LDFLAGS:-}" != *"-L$MVK_LIB_DIR"* ]]; then
			export CGO_LDFLAGS="${CGO_LDFLAGS:-} -L$MVK_LIB_DIR"
		fi
	else
		echo "ERROR: MoltenVK not found (required for the Vulkan renderer on macOS)." >&2
		echo "Install with Homebrew:" >&2
		echo "  brew install molten-vk" >&2
		exit 1
	fi
}

# Main function.
function main() {
	# Enable CGO.
	export CGO_ENABLED=1

	# Keep glibc symbol versions low on Linux so release binaries and the FFmpeg
	# libs we ship run on distros older than the build host. See the header for why
	# it only remaps __isoc23_* and not everything.
	if [[ "$(tolower "${targetOS}")" != "android" ]] && [[ "$(uname -s)" == "Linux" ]]; then
		local glibc_hdr="$PWD/build/glibc_compat.h"
		if [[ -f "$glibc_hdr" ]]; then
			export CFLAGS="${CFLAGS:-} -include $glibc_hdr"
			export CXXFLAGS="${CXXFLAGS:-} -include $glibc_hdr"
			export CGO_CFLAGS="${CGO_CFLAGS:-} -include $glibc_hdr"
			export CGO_CXXFLAGS="${CGO_CXXFLAGS:-} -include $glibc_hdr"
		fi
	fi

	# Decide output location:
	# - Non-macOS: binary in top-level (.) and runtime libs in ./lib
	# - macOS: app bundle uses bin/ later from Makefile
	# - Android: ALWAYS put outputs in bin/ (so we get bin/libmain.so + bin/libmain.h)
	case "$(tolower "${targetOS}")" in
		android) OUTDIR="bin" ;;
		*)
			case "$OSTYPE" in
				darwin*) OUTDIR="bin" ;;
				*)       OUTDIR="."  ;;
			esac
		;;
	esac
	mkdir -p "$OUTDIR"
	mkdir -p "$LIBDIR"

	# Make sure Go toolchain is usable
	ensure_go_env

	# Make sure required build tools exist
	check_deps

	# Enforce safe path
	require_safe_path

	# Check OS
	checkOS "$targetOS"
	# If a build target has not been specified use the current OS.
	if [[ -z "$targetOS" ]]; then
		targetOS="$currentOS"
	fi
	
	# Build
	case "${targetOS}" in
		[wW][iI][nN]64)
			: "${CC:=x86_64-w64-mingw32-gcc}"
			: "${CXX:=x86_64-w64-mingw32-g++}"
			varWin64
			buildWin
		;;
		[mM][aA][cC][oO][sS][aA][rR][mM])
			varMacOSARM
			build
		;;
		[mM][aA][cC][oO][sS])
			varMacOS
			build
		;;
		[lL][iI][nN][uU][xX][aA][rR][mM])
			varLinuxARM
			build
		;;
		[lL][iI][nN][uU][xX])
			varLinux
			build
		;;
		[aA][nN][dD][rR][oO][iI][dD])
			varAndroid
			build
		;;
		[iI][oO][sS])
			variOS
			build
		;;
		[iI][oO][sS][sS][iI][mM][uU][lL][aA][tT][oO][rR])
			variOSSimulator
			build
		;;
		*)
			echo "Unknown target: ${targetOS}"
			echo "Valid targets: Win64 MacOS MacOSARM Linux LinuxARM Android iOS iOSSimulator"
			exit 1
		;;
	esac
}

# Export Variables
function varWin64() {
	export GOOS=windows
	export GOARCH=amd64
	if [[ "$(tolower "${currentOS}")" != "win64" ]]; then
		export CC=x86_64-w64-mingw32-gcc
		export CXX=x86_64-w64-mingw32-g++
	fi
	binName="Ikemen_GO.exe"
}

function varMacOSARM() {
	export GOOS=darwin
	export GOARCH=arm64
	case "${currentOS}" in
		[mM][aA][cC][oO][sS])
			export CC=clang
			export CXX=clang++
		;;
		*)
			export CC=o64-clang
			export CXX=o64-clang++
		;;
	esac
	binName="Ikemen_GO_MacOSARM"
}
function varMacOS() {
	export GOOS=darwin
	export GOARCH=amd64
	case "${currentOS}" in
		[mM][aA][cC][oO][sS])
			export CC=clang
			export CXX=clang++
		;;
		*)
			export CC=o64-clang
			export CXX=o64-clang++
		;;
	esac
	binName="Ikemen_GO_MacOS"
}
function varLinux() {
	export GOOS=linux
	#export CC=gcc
	#export CXX=g++
	binName="Ikemen_GO_Linux"
}
function varLinuxARM() {
	export GOOS=linux
	export GOARCH=arm64
	binName="Ikemen_GO_LinuxARM"
}
function varAndroid() {
	local host_os="linux" # default to Linux as that's what the runner will be using
	[[ "$OSTYPE" == "darwin"* ]] && host_os="darwin"
	export GOOS=android
	export GOARCH=arm64
	export CGO_ENABLED=1
	# ANDROID_NDK_HOME is an environment variable as its path can be different per platform.
	export TOOLCHAIN="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/${host_os}-x86_64"
	export TARGET="aarch64-linux-android34" # for Android 14
	export CC="$TOOLCHAIN/bin/${TARGET}-clang"
	export CXX="$TOOLCHAIN/bin/${TARGET}-clang++"
	export ANDROID_DEPS_PATH="$REPO_ROOT/build/android-deps"
	# Force pkg-config to ONLY look at the Android libraries
	export PKG_CONFIG_LIBDIR="$ANDROID_DEPS_PATH/lib/pkgconfig"
	unset PKG_CONFIG_SYSROOT_DIR
	# Ensure we don't pick up host libraries by clearing this
	export PKG_CONFIG_PATH=""
	binName="libmain.so"
}
function variOS() {
	if [[ "$OSTYPE" != darwin* ]]; then
		echo "ERROR: the iOS target must be built on macOS with Xcode installed." >&2
		exit 1
	fi
	local sdk="$IOS_SDK"
	local min_ios_version="$IOS_MIN_VERSION"

	export GOOS=ios
	export GOARCH=arm64
	export CGO_ENABLED=1

	export SDKROOT="$(xcrun --sdk "$sdk" --show-sdk-path)"
	export CC="$(xcrun --sdk "$sdk" --find clang)"
	export CXX="$(xcrun --sdk "$sdk" --find clang++)"
	export AR="$(xcrun --sdk "$sdk" --find ar)"
	export RANLIB="$(xcrun --sdk "$sdk" --find ranlib)"
	export STRIP="$(xcrun --sdk "$sdk" --find strip)"

	if [[ "$IOS_SIMULATOR" == "1" ]]; then
		export IOS_DEPS_PATH="$REPO_ROOT/build/ios-sim-deps"
	else
		export IOS_DEPS_PATH="$REPO_ROOT/build/ios-deps"
	fi
	mkdir -p "$IOS_DEPS_PATH/lib/pkgconfig" "$IOS_DEPS_PATH/include"

	# No Vulkan/MoltenVK headers needed here: github.com/Eiton/vulkan bundles its own
	# and resolves MoltenVK via dlsym. MoltenVK is only linked by the Xcode app.
	# The simulator's triple (arm64-apple-iosN-simulator) also marks Go's own objects
	# as simulator ones: Go's linker copies the platform from the cgo objects.
	export IOS_CFLAGS="-I$IOS_DEPS_PATH/include -target arm64-apple-ios${min_ios_version}${IOS_TARGET_SUFFIX} -isysroot $SDKROOT"
	export IOS_LDFLAGS="-target arm64-apple-ios${min_ios_version}${IOS_TARGET_SUFFIX} -isysroot $SDKROOT"

	# Apple targets
	export CGO_CFLAGS="$IOS_CFLAGS"
	export CGO_CXXFLAGS="$IOS_CFLAGS"
	export CGO_LDFLAGS="$IOS_LDFLAGS"

	# Ensure we don't pick up host libraries by clearing this
	export PKG_CONFIG_PATH=""
	export PKG_CONFIG_LIBDIR="$IOS_DEPS_PATH/lib/pkgconfig"
	# Our .pc files already hold absolute paths; a sysroot prefix would break them
	# (build_ffmpeg cleared it, but skips that when FFmpeg is cached).
	export PKG_CONFIG_SYSROOT_DIR=""

	binName="libikemen.a"
}
# The iOS app for the iOS Simulator on Apple silicon (arm64 only), for CI tests:
# everything variOS builds, from the iphonesimulator SDK. The app goes to
# $IOS_SIM_APP_OUT instead of an IPA (build_ios_simulator_app).
function variOSSimulator() {
	IOS_SIMULATOR=1
	IOS_SDK="iphonesimulator"
	IOS_TARGET_SUFFIX="-simulator"
	IOS_SDL2_SLICE="ios-arm64-simulator"
	IOS_APP_BUILDDIR="ios-sim-app"
	variOS
	# bin/libikemen.a and .h stay the device build's.
	OUTDIR="$BUILDDIR/ios-sim-app/bin"
	mkdir -p "$OUTDIR"
}

# --- FFmpeg detection / build ---
function have_ffmpeg_pc() {
	local pc="${PKG_CONFIG:-pkg-config}"
	$pc --exists libavformat libavcodec libavutil libswresample libswscale libavfilter 2>/dev/null
}

function have_libvpx_pc() {
	local pc="${PKG_CONFIG:-pkg-config}"
	$pc --exists vpx 2>/dev/null
}

function ensure_pkg_config_path() {
	if [[ -d "$FFMPEG_PREFIX/lib/pkgconfig" ]]; then
		if [[ "${RUNNER_OS:-}" == "Windows" || "$OSTYPE" == msys || "$OSTYPE" == cygwin ]]; then
			export PKG_CONFIG_PATH="$FFMPEG_PREFIX/lib/pkgconfig:${MSYS_PREFIX}/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
		else
			export PKG_CONFIG_PATH="$FFMPEG_PREFIX/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
		fi
	fi
}

function build_libvpx() {
	local prefix="$LIBVPX_PREFIX"
	if [[ "$GOOS" == "android" ]]; then
		prefix="$ANDROID_DEPS_PATH"
	elif [[ "$GOOS" == "ios" ]]; then
		prefix="$IOS_DEPS_PATH"
	fi

	# A copy from before the VP8 encoder was switched on (Record a Trial's
	# videos) has no vp8cx.h: build it again.
	if [[ -f "$prefix/lib/pkgconfig/vpx.pc" && -f "$prefix/include/vpx/vp8cx.h" ]]; then
		#echo "==> Found local libvpx in $prefix"
		if [[ "$GOOS" != "android" ]]; then
			export PKG_CONFIG_PATH="$prefix/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
		fi
		return 0
	fi

	echo "==> Building libvpx $LIBVPX_REV (VP8/VP9 decoders, VP8 encoder) to $prefix"
	if [[ ! -d "$LIBVPX_SRCDIR/.git" ]]; then
		git_fetch_rev https://github.com/webmproject/libvpx.git "$LIBVPX_REV" "$LIBVPX_SRCDIR" "$LIBVPX_COMMIT"
	fi

	local arch="${GOARCH:-amd64}"
	local target
	case "$GOOS/$arch" in
		windows/amd64) target="x86_64-win64-gcc" ;;
		darwin/amd64) target="x86_64-darwin20-gcc" ;;
		darwin/arm64) target="arm64-darwin20-gcc" ;;
		linux/amd64) target="x86_64-linux-gcc" ;;
		linux/arm64) target="arm64-linux-gcc" ;;
		android/arm64) target="arm64-android-gcc" ;;
		ios/arm64)
			# libvpx has no arm64 simulator target (its arm64-darwin-gcc forces the
			# iphoneos SDK), so the simulator takes the portable C build with our
			# flags. It is slower (no NEON), which a test run does not mind.
			if [[ "$IOS_SIMULATOR" == "1" ]]; then
				target="generic-gnu"
			else
				target="arm64-darwin-gcc"
			fi
			;;
		*)
			echo "ERROR: Unsupported libvpx target: $GOOS/$arch" >&2
			return 1
			;;
	esac

	local build_dir="$LIBVPX_SRCDIR/build-$GOOS-$arch"
	rm -rf "$build_dir"
	mkdir -p "$build_dir"
	pushd "$build_dir" >/dev/null

	local configure_args=(
		"--prefix=$prefix"
		"--target=$target"
		"--enable-pic"
		"--enable-static" "--disable-shared"
		"--disable-examples" "--disable-tools" "--disable-docs" "--disable-unit-tests"
		"--disable-install-bins" "--disable-install-docs"
		# The VP8 encoder makes the game's own .webm videos (videoRecordStart).
		"--enable-vp8-encoder" "--disable-vp9-encoder"
		"--enable-vp8-decoder" "--enable-vp9-decoder"
		"--disable-webm-io"
	)

	if [[ "$GOOS" == "android" ]]; then
		CC="$CC" CXX="$CXX" \
			AR="$TOOLCHAIN/bin/llvm-ar" LD="$CC" STRIP="$TOOLCHAIN/bin/llvm-strip" \
			../configure "${configure_args[@]}"
	elif [[ "$GOOS" == "ios" && "$IOS_SIMULATOR" == "1" ]]; then
		# generic-gnu links its configure checks with $LD, plain ld by default,
		# which knows none of clang's flags: link with clang instead.
		CFLAGS="${IOS_CFLAGS} ${CFLAGS:-}" \
		CXXFLAGS="${IOS_CFLAGS} ${CXXFLAGS:-}" \
		LDFLAGS="${IOS_LDFLAGS} ${LDFLAGS:-}" \
		CC="$CC" \
		CXX="$CXX" \
		LD="$CC" \
		AR="$AR" \
		RANLIB="$RANLIB" \
		STRIP="$STRIP" \
		../configure "${configure_args[@]}"
	elif [[ "$GOOS" == "ios" ]]; then
		CFLAGS="${IOS_CFLAGS} ${CFLAGS:-}" \
		CXXFLAGS="${IOS_CFLAGS} ${CXXFLAGS:-}" \
		LDFLAGS="${IOS_LDFLAGS} ${LDFLAGS:-}" \
		CC="$CC" \
		CXX="$CXX" \
		AR="$AR" \
		RANLIB="$RANLIB" \
		STRIP="$STRIP" \
		../configure "${configure_args[@]}"
	else
		CC="${CC:-cc}" CXX="${CXX:-c++}" ../configure "${configure_args[@]}"
	fi

	make -j"$(getconf _NPROCESSORS_ONLN || echo 2)"
	make install
	popd >/dev/null

	if [[ "$GOOS" != "android" ]]; then
		export PKG_CONFIG_PATH="$prefix/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
	fi
	if ! have_libvpx_pc; then
		echo "ERROR: libvpx pkg-config file is not visible after build." >&2
		return 1
	fi
}

# The engine's video recorder (src/video_record.go) writes WebM: VP8 through
# libvpx, Opus through FFmpeg's own encoder.
function ffmpeg_has_recorder() {
	grep -q '^#define CONFIG_LIBVPX_VP8_ENCODER 1' "$1" &&
		grep -q '^#define CONFIG_OPUS_ENCODER 1' "$1" &&
		grep -q '^#define CONFIG_WEBM_MUXER 1' "$1"
}

function build_ffmpeg() {
	# WebM alpha is stored as a second VP8/VP9 payload. FFmpeg's libvpx
	# wrappers decode that payload; the native vp8/vp9 decoders do not.
	build_libvpx

	local ffmpeg_pc="$FFMPEG_PREFIX/lib/pkgconfig/libavcodec.pc"
	if [[ "$GOOS" == "android" ]]; then
		ffmpeg_pc="$ANDROID_DEPS_PATH/lib/pkgconfig/libavcodec.pc"
	elif [[ "$GOOS" == "ios" ]]; then
		ffmpeg_pc="$IOS_DEPS_PATH/lib/pkgconfig/libavcodec.pc"
	fi
	if [[ -f "$ffmpeg_pc" && -f "$FFMPEG_SRCDIR/config_components.h" ]] &&
		grep -q '^#define CONFIG_LIBVPX_VP8_DECODER 1' "$FFMPEG_SRCDIR/config_components.h" &&
		grep -q '^#define CONFIG_LIBVPX_VP9_DECODER 1' "$FFMPEG_SRCDIR/config_components.h" &&
		ffmpeg_has_recorder "$FFMPEG_SRCDIR/config_components.h"; then
		#echo "==> Alpha-capable FFmpeg already exists in $FFMPEG_PREFIX, skipping rebuild"
		ensure_pkg_config_path
		return 0
	fi
	echo "==> Building minimal FFmpeg to $FFMPEG_PREFIX (sources in $FFMPEG_SRCDIR)"
	mkdir -p "$BUILDDIR"
	rm -rf "$FFMPEG_SRCDIR"
	git_fetch_rev https://github.com/FFmpeg/FFmpeg.git "$FFMPEG_REV" "$FFMPEG_SRCDIR" "$FFMPEG_COMMIT"
	pushd "$FFMPEG_SRCDIR" >/dev/null

	echo "==> Starting configure..."
	if [[ "$GOOS" == "android" ]]; then
		local arch="aarch64"
		local api_level="34"
		local prefix="$ANDROID_DEPS_PATH"
		
		# Path to the specific Android Clang
		local cc_compiler="$TOOLCHAIN/bin/${arch}-linux-android${api_level}-clang"
		local ar_tool="$TOOLCHAIN/bin/llvm-ar"
		local nm_tool="$TOOLCHAIN/bin/llvm-nm"
		local strip_tool="$TOOLCHAIN/bin/llvm-strip"
		
		local configure_args=(
			"--prefix=$prefix"
			"--enable-cross-compile"
			"--target-os=android" "--arch=$arch"
			"--cc=$cc_compiler" "--ar=$ar_tool" "--nm=$nm_tool" "--strip=$strip_tool"
			"--extra-cflags=-fPIC"
			"--extra-ldflags=-Wl,-z,max-page-size=16384"
			"--enable-shared"
			"--install-name-dir=@rpath"
			"--enable-shared" "--disable-static"
			"--disable-gpl" "--disable-nonfree"
			"--disable-debug" "--disable-doc" "--disable-programs" "--disable-everything"
			"--disable-autodetect"
			"--enable-avformat" "--enable-avcodec" "--enable-avutil" "--enable-swresample" "--enable-swscale"
			"--enable-avfilter" "--enable-filter=buffer,buffersink,format,scale,pad,crop"
			"--enable-libvpx"
			"--enable-protocol=file"
			"--enable-demuxer=matroska,webm"
			"--enable-decoder=libvpx_vp8,libvpx_vp9,opus,vorbis"
			"--enable-encoder=libvpx_vp8,opus" "--enable-muxer=webm"
			"--enable-parser=vp8,vp9,opus,vorbis"
			"--enable-jni" "--enable-mediacodec"
			"--pkg-config=$(which pkg-config)"
		)
	elif [[ "$GOOS" == "ios" ]]; then
		local prefix="$IOS_DEPS_PATH"
		export PKG_CONFIG_SYSROOT_DIR=""
		export PKG_CONFIG_PATH="$prefix/lib/pkgconfig:$PKG_CONFIG_PATH"

    	local configure_args=(
			"--prefix=$prefix"
			"--enable-cross-compile"
			"--target-os=darwin"
			"--arch=arm64"
			"--cc=$CC"
			"--cxx=$CXX"
			"--ar=$AR"
			"--ranlib=$RANLIB"
			"--strip=$STRIP"

        	"--extra-cflags=$IOS_CFLAGS -I$prefix/include"
			"--extra-ldflags=$IOS_LDFLAGS -L$prefix/lib"

        	"--pkg-config=$(command -v pkg-config)"
			"--pkg-config-flags=--static"

        	"--enable-static" "--disable-shared"
			"--disable-gpl" "--disable-nonfree"
			"--disable-debug" "--disable-doc" "--disable-programs" "--disable-everything"
			"--disable-autodetect"
        	"--enable-avformat" "--enable-avcodec" "--enable-avutil" "--enable-swresample" "--enable-swscale"
			"--enable-avfilter" "--enable-filter=buffer,buffersink,format,scale,pad,crop"
			"--enable-libvpx"
			"--enable-protocol=file"
			"--enable-demuxer=matroska,webm"
			"--enable-decoder=libvpx_vp8,libvpx_vp9,opus,vorbis"
			"--enable-encoder=libvpx_vp8,opus" "--enable-muxer=webm"
			"--enable-parser=vp8,vp9,opus,vorbis"
		)
	else
		local configure_args=(
			"--prefix=$FFMPEG_PREFIX"
			"--install-name-dir=@rpath"
			"--enable-shared" "--disable-static"
			"--disable-gpl" "--disable-nonfree"
			"--disable-debug" "--disable-doc" "--disable-programs" "--disable-everything"
			"--disable-autodetect"
			"--enable-avformat" "--enable-avcodec" "--enable-avutil" "--enable-swresample" "--enable-swscale"
			"--enable-avfilter" "--enable-filter=buffer,buffersink,format,scale,pad,crop"
			"--enable-libvpx"
			"--enable-protocol=file"
			"--enable-demuxer=matroska,webm"
			"--enable-decoder=libvpx_vp8,libvpx_vp9,opus,vorbis"
			"--enable-encoder=libvpx_vp8,opus" "--enable-muxer=webm"
			"--enable-parser=vp8,vp9,opus,vorbis"
	)
	fi

	# Creates $FFMPEG_SRCDIR/BUILDINFO.txt with revision, configure args, and compiler info.
	local _cc="${CC:-cc}"
	local _cc_path; _cc_path="$(command -v "$_cc" 2>/dev/null || echo "$_cc")"
	local _cc_ver;  _cc_ver="$("$_cc" --version 2>/dev/null | head -n1 || true)"
	local _rev_sha; _rev_sha="$(git rev-parse HEAD 2>/dev/null || true)"
	{
		echo "Revision: ${FFMPEG_REV}${_rev_sha:+ (commit ${_rev_sha})}"
		echo "libvpx revision: ${LIBVPX_REV}"
		echo -n "Configured with:"
		printf " %s" "${configure_args[@]}"
		echo
		echo "Compiler: ${_cc_path}${_cc_ver:+ — ${_cc_ver}}"
	} > BUILDINFO.txt

	./configure "${configure_args[@]}"

	# By default FFmpeg only warns when an explicitly requested external decoder cannot be built.
	if ! grep -q '^#define CONFIG_LIBVPX_VP8_DECODER 1' config_components.h ||
	   ! grep -q '^#define CONFIG_LIBVPX_VP9_DECODER 1' config_components.h; then
		echo "ERROR: FFmpeg configured without the required libvpx VP8/VP9 decoders." >&2
		echo "libvpx pkg-config flags:" >&2
		"${PKG_CONFIG:-pkg-config}" --cflags --libs vpx >&2 || true
		echo "Relevant FFmpeg configure diagnostics:" >&2
		grep -E \
			'libvpx_vp[89]_decoder|vpx_codec_vp[89]_dx|ERROR|error:' \
			ffbuild/config.log >&2 || true
		popd >/dev/null
		return 1
	fi

	if ! ffmpeg_has_recorder config_components.h; then
		echo "ERROR: FFmpeg configured without the VP8 (libvpx) and Opus encoders or the WebM muxer (videoRecordStart)." >&2
		grep -E 'libvpx_vp8_encoder|vpx_codec_vp8_cx|opus_encoder|webm_muxer|ERROR|error:' ffbuild/config.log >&2 || true
		popd >/dev/null
		return 1
	fi

	echo "==> Configure complete. Starting make..."
	make -j"$(getconf _NPROCESSORS_ONLN || echo 2)"
	echo "==> Build complete. Installing..."
	make install
	FFMPEG_REBUILT=1
	# sanity: show the produced pkg-config files so we can see them in logs
	local pcdir="$FFMPEG_PREFIX/lib/pkgconfig"
	if [[ "$GOOS" == "android" ]]; then
		pcdir="$ANDROID_DEPS_PATH/lib/pkgconfig"
	elif [[ "$GOOS" == "ios" ]]; then
		pcdir="$IOS_DEPS_PATH/lib/pkgconfig"
	fi
	echo "==> FFmpeg pkg-config files installed to: $pcdir"
	ls -l "$pcdir" || true
	popd >/dev/null
}

function build_libxmp_android() {
	# check $BUILDDIR/libxmp-src first so we don't build if sources are already there (e.g. from a previous build or manual clone)
	local src="$BUILDDIR/libxmp-src"
	if [[ -d "$src" ]]; then
		echo "==> LibXMP sources already exist in $src, skipping clone and build (delete that directory to force rebuild)"
		ensure_pkg_config_path
		return 0
	fi
	echo "==> Building LibXMP for Android..."
	git_fetch_rev https://github.com/libxmp/libxmp.git "$LIBXMP_REV" "$src" "$LIBXMP_COMMIT"
	
	mkdir -p "$src/build-android"
	pushd "$src/build-android" >/dev/null
	
	cmake .. \
		-DCMAKE_TOOLCHAIN_FILE="$ANDROID_NDK_HOME/build/cmake/android.toolchain.cmake" \
		-DANDROID_ABI="arm64-v8a" \
		-DANDROID_PLATFORM=android-21 \
		-DCMAKE_INSTALL_PREFIX="$ANDROID_DEPS_PATH" \
		-DBUILD_STATIC=OFF \
		-DBUILD_SHARED=ON \
		-DCMAKE_SHARED_LINKER_FLAGS="-Wl,-z,max-page-size=16384"

	echo "==> Configure complete. Starting make..."
	make -j"$(getconf _NPROCESSORS_ONLN || echo 2)"
	echo "==> Build complete. Installing..."
	make install
	# sanity: show the produced pkg-config files so we can see them in logs
	echo "==> LibXMP files installed to: $ANDROID_DEPS_PATH"
	ls -l "$ANDROID_DEPS_PATH/lib/libxmp.so" || true
	popd >/dev/null
}

function build_sdl2_android() {
	# check $BUILDDIR/sdl2-src first so we don't build if sources are already there (e.g. from a previous build or manual clone)
	local src="$BUILDDIR/sdl2-src"
	if [[ -d "$src/build-android" ]]; then
		echo "==> SDL2 Android build already exists in $src/build-android, skipping clone and build (delete that directory to force rebuild)"
		ensure_pkg_config_path
		return 0
	fi
	echo "==> Building SDL2 for Android..."
	local src="$BUILDDIR/sdl2-src"
	git_fetch_rev https://github.com/libsdl-org/SDL.git "$SDL2_REV" "$src" "$SDL2_COMMIT"
	
	mkdir -p "$src/build-android"
	pushd "$src/build-android" >/dev/null
	
	cmake .. \
		-DCMAKE_TOOLCHAIN_FILE="$ANDROID_NDK_HOME/build/cmake/android.toolchain.cmake" \
		-DANDROID_ABI="arm64-v8a" \
		-DANDROID_PLATFORM=android-21 \
		-DCMAKE_INSTALL_PREFIX="$ANDROID_DEPS_PATH" \
		-DSDL_ANDROID_PACKAGE_NAME=org.ikemen_engine.ikemen_go \
		-DSDL_STATIC=OFF \
		-DSDL_SHARED=ON \
		-DCMAKE_SHARED_LINKER_FLAGS="-Wl,-z,max-page-size=16384"

	echo "==> Configure complete. Starting make..."
	make -j"$(getconf _NPROCESSORS_ONLN || echo 2)"
	echo "==> Build complete. Installing..."
	make install
	# sanity: show the produced pkg-config files so we can see them in logs
	echo "==> SDL2 files installed to: $ANDROID_DEPS_PATH"
	ls -l "$ANDROID_DEPS_PATH/lib/libSDL2.so" || true
	popd >/dev/null
}

function create_dummy_gl_pc() {
	local pc_dir="$ANDROID_DEPS_PATH/lib/pkgconfig"
	mkdir -p "$pc_dir"
	
	local gl_pc="$pc_dir/gl.pc"
	if [[ ! -f "$gl_pc" ]]; then
		echo "==> Creating dummy gl.pc for Android..."
		cat > "$gl_pc" <<EOF
Name: gl
Description: Android GLES fake
Version: 1.0
Libs:
Cflags:
EOF
	fi
}

function create_sdl2_pc() {
    local pc_dir="$IOS_DEPS_PATH/lib/pkgconfig"
    local sdl2_pc="$pc_dir/sdl2.pc"

    local sdl2_framework="$IOS_WRAPPER_DIR/Frameworks/SDL2.xcframework/$IOS_SDL2_SLICE/SDL2.framework"
    local sdl2_headers="$sdl2_framework/Headers"
    local sdl2_include="$IOS_DEPS_PATH/include"

    echo "==> Preparing SDL2 headers for iOS..."

    if [[ ! -d "$sdl2_framework" ]]; then
        echo "ERROR: SDL2 framework not found:"
        echo "       $sdl2_framework"
        return 1
    fi

    if [[ ! -f "$sdl2_headers/SDL.h" ]]; then
        echo "ERROR: SDL2 headers not found:"
        echo "       $sdl2_headers"
        return 1
    fi

    # SDL headers use includes such as:
    #   #include <SDL2/SDL_main.h>
	
    # Therefore the include root must contain:
    #   $IOS_DEPS_PATH/include/SDL2/SDL_main.h
    rm -rf "$sdl2_include/SDL2"
    mkdir -p "$sdl2_include/SDL2"

    cp -R "$sdl2_headers/." "$sdl2_include/SDL2/"

    echo "==> Creating sdl2.pc for iOS..."

    mkdir -p "$pc_dir"

	if [[ ! -f "$sdl2_pc" ]]; then
    	cat > "$sdl2_pc" <<EOF
prefix=$sdl2_framework
includedir=$sdl2_include
frameworkdir=\${prefix}/..

Name: SDL2
Description: SDL2 for iOS
Version: 2.0.0
Libs: -F\${frameworkdir} -framework SDL2
Cflags: -I\${includedir}
EOF
	fi

    echo "==> SDL2 pkg-config file:"
    cat "$sdl2_pc"
}

download_file() {
	local url="$1" out="$2"
	mkdir -p "$(dirname "$out")"
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL "$url" -o "$out"
	elif command -v wget >/dev/null 2>&1; then
		wget -qO "$out" "$url"
	else
		echo "ERROR: Need curl or wget to download: $url" >&2
		return 1
	fi
}

ensure_screenpack() {
	mkdir -p "$(dirname "$SCREENPACK_DIR")"
	if [[ ! -d "$SCREENPACK_DIR/.git" ]]; then
		rm -rf "$SCREENPACK_DIR"
		echo "==> Cloning Elecbyte screenpack: $SCREENPACK_REPO ($SCREENPACK_REV) -> $SCREENPACK_DIR"
	else
		echo "==> Updating Elecbyte screenpack in $SCREENPACK_DIR ($SCREENPACK_REV)"
	fi
	git_fetch_rev "$SCREENPACK_REPO" "$SCREENPACK_REV" "$SCREENPACK_DIR" "$SCREENPACK_COMMIT"
	# Avoid "dubious ownership" on volume mounts
	git config --system --add safe.directory "$SCREENPACK_DIR" >/dev/null 2>&1 || true
}

ensure_mobile_runtime_assets() {
	[[ "$GOOS" != "android" && "$GOOS" != "ios" ]] && return 0

	# The APK/IPA must ship with the same runtime assets as desktop releases.
	# If the engine repo doesn't contain them (CI), pull from the Elecbyte screenpack.
	ensure_screenpack

	# external/gamecontrollerdb.txt (referenced by the wrapper manifests)
	local db="$REPO_ROOT/external/gamecontrollerdb.txt"
	if [[ ! -f "$db" ]]; then
		echo "==> Downloading SDL GameController DB..."
		download_file \
			"https://raw.githubusercontent.com/mdqinc/SDL_GameControllerDB/$GAMECONTROLLERDB_REV/gamecontrollerdb.txt" \
			"$db"
	fi

	# data/system.base.def (referenced by the wrapper manifests)
	local sys="$REPO_ROOT/data/system.base.def"
	if [[ ! -f "$sys" ]]; then
		echo "==> Generating data/system.base.def from src/resources/defaultMotif.ini..."
		mkdir -p "$REPO_ROOT/data"
		cp -a "$REPO_ROOT/src/resources/defaultMotif.ini" "$sys"
	fi
}

function patch_go_sdl2_android() {
	[[ "$GOOS" != "android" ]] && return 0

	# go-sdl2 has (in some versions) a build break on Android:
	# it tries to convert SDL_bool (C enum) to Go bool directly.
	# Fix: compare against SDL_FALSE instead.
	local f=""

	# 1) Prefer vendored copy (writable, deterministic)
	local vendorf="$REPO_ROOT/vendor/github.com/veandco/go-sdl2/sdl/system_android.go"
	if [[ -f "$vendorf" ]]; then
		f="$vendorf"
	else
		# 2) Fallback to module cache (may be read-only unless -modcacherw is used)
		local modver modcache moddir
		modver="$(go list -m -f '{{.Version}}' github.com/veandco/go-sdl2 2>/dev/null || true)"
		[[ -z "$modver" ]] && return 0

		modcache="$(go env GOMODCACHE 2>/dev/null || true)"
		[[ -z "$modcache" ]] && return 0

		moddir="$modcache/github.com/veandco/go-sdl2@${modver}"
		f="$moddir/sdl/system_android.go"
	fi

	[[ -f "$f" ]] || return 0

	if grep -q "return bool(C.SDL_AndroidRequestPermission" "$f"; then
		echo "==> Patching go-sdl2 AndroidRequestPermission() SDL_bool->bool conversion..."

		# sed -i needs write permission to the DIRECTORY (temp file) and the file itself.
		local d; d="$(dirname "$f")"
		if [[ ! -w "$d" ]]; then
			# Try to make it writable (works when cache is just chmod'd read-only)
			chmod u+w "$d" 2>/dev/null || true
		fi
		if [[ ! -w "$d" ]]; then
			echo "ERROR: Cannot patch go-sdl2; directory is not writable:" >&2
			echo "  $d" >&2
			echo "If you want to use vendor/, run 'go mod vendor' and re-run the build." >&2
			echo "Otherwise, fix module cache perms (or build via Docker ./build/build_android.sh)." >&2
			exit 1
		fi

		chmod u+w "$f" 2>/dev/null || true
		sed_inplace \
			's/return bool(C.SDL_AndroidRequestPermission(_permission))/return C.SDL_AndroidRequestPermission(_permission) != C.SDL_FALSE/' \
			"$f"
	fi
}

function prepare_android_deps() {
	[[ "$GOOS" != "android" ]] && return 0
	build_sdl2_android
	build_libxmp_android
	build_ffmpeg
	create_dummy_gl_pc
}

function ensure_android_sdk_for_gradle() {
	[[ "$GOOS" != "android" ]] && return 0

	# Prefer ANDROID_SDK_ROOT, fall back to ANDROID_HOME
	local sdk="${ANDROID_SDK_ROOT:-${ANDROID_HOME:-}}"
	if [[ -z "$sdk" ]]; then
		echo "ERROR: ANDROID_SDK_ROOT/ANDROID_HOME not set; required to build APK via Gradle." >&2
		echo "       In Docker this should be provided by the image. If running locally, install Android SDK cmdline-tools and set ANDROID_SDK_ROOT." >&2
		exit 1
	fi
	export ANDROID_SDK_ROOT="$sdk"
	export ANDROID_HOME="$sdk"

	# Make sure Gradle can find sdkmanager/aapt if needed
	if [[ -x "$sdk/cmdline-tools/latest/bin/sdkmanager" ]]; then
		export PATH="$sdk/cmdline-tools/latest/bin:$sdk/platform-tools:${PATH}"
	fi
}

function sync_android_apk_repo() {
	mkdir -p "$(dirname "$ANDROID_APK_DIR")"

	# Local repo support
	if [[ -d "$ANDROID_APK_REPO" ]]; then
		local src
		src="$(cd "$ANDROID_APK_REPO" && pwd -P)"
		if [[ "$src" != "$ANDROID_APK_DIR" ]]; then
			rm -rf "$ANDROID_APK_DIR"
			echo "==> Using local ikemen-droid checkout: $src -> $ANDROID_APK_DIR"
			cp -a "$src" "$ANDROID_APK_DIR"
		else
			echo "==> Using local ikemen-droid checkout in-place: $ANDROID_APK_DIR"
		fi
		# Avoid "dubious ownership" on volume mounts
		git config --system --add safe.directory "$ANDROID_APK_DIR" >/dev/null 2>&1 || true
		return 0
	fi

	if [[ ! -d "$ANDROID_APK_DIR/.git" ]]; then
		rm -rf "$ANDROID_APK_DIR"
		echo "==> Cloning ikemen-droid: $ANDROID_APK_REPO ($ANDROID_APK_REF) -> $ANDROID_APK_DIR"
		git clone --depth=1 -b "$ANDROID_APK_REF" "$ANDROID_APK_REPO" "$ANDROID_APK_DIR"
	else
		echo "==> Updating ikemen-droid in $ANDROID_APK_DIR ($ANDROID_APK_REF)"
		( cd "$ANDROID_APK_DIR" \
			&& git fetch --depth=1 origin "$ANDROID_APK_REF" \
			&& git checkout -f FETCH_HEAD )
	fi
	# Avoid "dubious ownership" on volume mounts
	git config --system --add safe.directory "$ANDROID_APK_DIR" >/dev/null 2>&1 || true
}

function stage_android_apk_libs() {
	local app_dir="$ANDROID_APK_DIR/app"
	# Clean any pre-existing native libs that Gradle might pick up
	find "$app_dir" -type f \( -name "*.so" -o -name "*.so.*" \) \
		\( -path "*/src/main/jniLibs/*" -o -path "*/jniLibs/*" -o -path "*/libs/*" \) \
		-print -delete 2>/dev/null || true
	local abi_dir="$app_dir/src/main/jniLibs/arm64-v8a"

	mkdir -p "$abi_dir"
	# Clean previous staged libs (but keep the dir)
	rm -f "$abi_dir"/*.so* 2>/dev/null || true

	echo "==> Staging native libs into: $abi_dir"
	# Engine
	cp -av "$REPO_ROOT/bin/libmain.so" "$abi_dir/"
	# Deps (only .so, ignore Windows DLLs)
	cp -av "$REPO_ROOT/lib/"*.so* "$abi_dir/" 2>/dev/null || true
}

# Prints the files under the given folders of <dir>, one path per line, relative
# to <dir>. In a git checkout only tracked files are listed, so build leftovers
# and local files are not picked up; otherwise every file on disk is listed.
function list_tree_files() {
	local dir="$1"
	shift
	if [[ -e "$dir/.git" ]] && git -C "$dir" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
		git -C "$dir" ls-files -z -- "$@" | tr '\0' '\n'
		return 0
	fi
	local sub
	for sub in "$@"; do
		if [[ -d "$dir/$sub" ]]; then
			( cd "$dir" && find "$sub" -type f )
		fi
	done
}

# Prints the files the desktop release ships, one path per line (see "Bring in
# runtime assets" in .github/workflows/releases.yml): the engine's data, font and
# external folders, the screenpack's folders, and the files generated for both
# (by ensure_android_runtime_assets, and LICENSES.txt in CI). ikemen-droid's
# manifest.txt only knows upstream Ikemen GO's files, so without this the fork's
# own scripts, mods, fonts and server list would be left out of the APK.
function android_apk_extra_assets() {
	list_tree_files "$REPO_ROOT" data font external
	if [[ -n "$SCREENPACK_DIR" && -d "$SCREENPACK_DIR" ]]; then
		list_tree_files "$SCREENPACK_DIR" chars data font sound stages video
	fi
	local f
	for f in data/system.base.def external/gamecontrollerdb.txt LICENSES.txt README.md; do
		if [[ -f "$REPO_ROOT/$f" ]]; then
			printf '%s\n' "$f"
		fi
	done
}

# Drops, from the paths read on stdin, those that Android's packaging leaves out
# of an APK by default (its ignoreAssetsPattern
# "!.svn:!.git:!.ds_store:!*.scc:.*:<dir>_*:!CVS:!thumbs.db:!picasa.ini:!*~"):
# any file or folder whose name starts with ".", folders whose name starts with
# "_", names ending in "~" or ".scc", and CVS, thumbs.db and picasa.ini.
function drop_android_ignored_assets() {
	awk '{
		path = $0
		sub(/\/$/, "", path)
		n = split(path, part, "/")
		for (i = 1; i <= n; i++) {
			name = part[i]
			lower = tolower(name)
			if (name ~ /^\./ || name ~ /~$/ || lower ~ /\.scc$/ || lower == "cvs" || lower == "thumbs.db" || lower == "picasa.ini") next
			if ((i < n || $0 ~ /\/$/) && name ~ /^_/) next
		}
		print
	}'
}

# Cleans up manifest lines read on stdin: trims surrounding whitespace (as the
# app does), then drops empty lines, repeated paths and the paths Android's
# packaging leaves out of the APK anyway, keeping the original order.
function normalize_android_manifest() {
	awk '{
		gsub(/^[ \t\r]+|[ \t\r]+$/, "")
		if ($0 == "" || seen[$0]++) next
		print
	}' | drop_android_ignored_assets
}

# Reads asset paths (relative to the APK's assets folder) on stdin and prints the
# files in external/script that <manifest> does not list, plus any subfolder of
# external/script. At every launch ikemen-droid compares each entry of the APK's
# external/script folder with the copy on the device and re-extracts all assets
# on a mismatch, but it only extracts files listed in manifest.txt. An unlisted
# script never reaches the device and a subfolder never compares equal, so either
# one would cause a full re-extraction on every launch. Dotfiles are ignored
# because Android's packaging leaves them out of the APK.
function android_apk_unlisted_scripts() {
	local manifest="$1"
	awk -v manifest="$manifest" '
		BEGIN {
			while ((getline line < manifest) > 0) {
				gsub(/^[ \t\r]+|[ \t\r]+$/, "", line)
				listed[line] = 1
			}
		}
		index($0, "external/script/") == 1 {
			rest = substr($0, length("external/script/") + 1)
			if (rest == "" || rest ~ /^\./) next
			if (index(rest, "/") > 0) {
				sub(/\/.*$/, "/", rest)
				if (!reported[rest]++) print "external/script/" rest
			} else if (!(($0) in listed)) {
				print
			}
		}'
}

# Prints GAME_FOLDER_CONFIG's known fields as compact JSON, or fails if it
# isn't a JSON object of them: id and build strings, folders a list of plain
# folder names.
function game_folder_config_json() {
	python3 - "$GAME_FOLDER_CONFIG" <<'PY'
import json, re, sys
path = sys.argv[1]
try:
    with open(path, encoding="utf-8-sig") as f:
        cfg = json.load(f)
except (OSError, ValueError) as e:
    sys.exit("ERROR: GAME_FOLDER_CONFIG %s: %s" % (path, e))
if not isinstance(cfg, dict):
    sys.exit("ERROR: GAME_FOLDER_CONFIG %s must hold a JSON object" % path)
out = {}
if "id" in cfg:
    if not isinstance(cfg["id"], str) or not re.fullmatch(r"[A-Za-z0-9._-]{1,64}", cfg["id"]):
        sys.exit("ERROR: GAME_FOLDER_CONFIG id must be letters, digits, '.', '_' or '-'")
    out["id"] = cfg["id"]
if "build" in cfg:
    if not isinstance(cfg["build"], str):
        sys.exit("ERROR: GAME_FOLDER_CONFIG build must be a string")
    out["build"] = cfg["build"]
if "folders" in cfg:
    folders = cfg["folders"]
    if not isinstance(folders, list) or not all(
            isinstance(n, str) and n and "/" not in n and "\\" not in n and n not in (".", "..")
            for n in folders):
        sys.exit("ERROR: GAME_FOLDER_CONFIG folders must be a list of folder names")
    out["folders"] = folders
print(json.dumps(out, ensure_ascii=False, separators=(",", ":")))
PY
}

# The Android app's default game folder: assets/game-folder.json (see
# GAME_FOLDER_CONFIG). The app reads it from the APK; it isn't extracted.
function stage_android_game_folder_config() {
	local assets_dir="$1"
	rm -f "$assets_dir/game-folder.json"
	[[ -z "$GAME_FOLDER_CONFIG" ]] && return 0
	local json
	json="$(game_folder_config_json)" || exit 1
	printf '%s\n' "$json" > "$assets_dir/game-folder.json"
	echo "==> Default game folder (assets/game-folder.json): $json"
}

# The iOS app's default game folder: the IKEMENGameFolder dictionary in its
# Info.plist (see GAME_FOLDER_CONFIG). Without GAME_FOLDER_CONFIG, any such key
# is removed; the file is rewritten only when it changes.
function stage_ios_game_folder_config() {
	local plist="$IOS_WRAPPER_DIR/I.K.E.M.E.N-Go/Info.plist"
	local json=""
	if [[ -n "$GAME_FOLDER_CONFIG" ]]; then
		json="$(game_folder_config_json)" || exit 1
		echo "==> Default game folder (Info.plist IKEMENGameFolder): $json"
	fi
	python3 - "$plist" "$json" <<'PY'
import json, plistlib, sys
path, cfg = sys.argv[1], sys.argv[2]
with open(path, "rb") as f:
    pl = plistlib.load(f)
if cfg:
    cfg = json.loads(cfg)
    if pl.get("IKEMENGameFolder") == cfg:
        sys.exit(0)
    pl["IKEMENGameFolder"] = cfg
elif "IKEMENGameFolder" in pl:
    del pl["IKEMENGameFolder"]
else:
    sys.exit(0)
with open(path, "wb") as f:
    plistlib.dump(pl, f)
PY
}

function stage_android_apk_assets() {
	local app_dir="$ANDROID_APK_DIR/app"
	local assets_dir="$app_dir/src/main/assets"
	local manifest="$assets_dir/manifest.txt"

	if [[ ! -f "$manifest" ]]; then
		echo "ERROR: ikemen-droid manifest not found at: $manifest" >&2
		exit 1
	fi

	# Add the files the desktop release ships that the upstream manifest lacks.
	# Merging an already merged manifest (a reused local checkout) changes nothing.
	echo "==> Adding the desktop release's files to $manifest"
	# (echo: the upstream file may lack a final newline)
	{ cat "$manifest"; echo; android_apk_extra_assets; } | normalize_android_manifest > "$manifest.tmp"
	mv "$manifest.tmp" "$manifest"

	# Remove everything except manifest.txt so the APK content matches your engine tree
	find "$assets_dir" -mindepth 1 -maxdepth 1 ! -name "manifest.txt" -exec rm -rf {} + 2>/dev/null || true

	# The app reads manifest.txt one path per line (surrounding whitespace trimmed).
	# A line ending in "/" or naming a folder only makes the app create that folder
	# on the device: files are extracted only when listed one by one. Entries that
	# cannot be staged are left out of the rewritten manifest.
	stage_manifest_assets "$manifest" "$assets_dir" "$manifest.tmp"
	mv "$manifest.tmp" "$manifest"
	stage_android_game_folder_config "$assets_dir"
	echo "==> manifest.txt lists $(wc -l < "$manifest" | tr -d ' ') entries"

	# The engine's own files must all be staged; stop here, before the long Gradle
	# build, rather than in verify_android_apk_assets afterwards.
	local missing
	missing="$(list_tree_files "$REPO_ROOT" data font external | normalize_android_manifest \
		| awk -v manifest="$manifest" 'BEGIN { while ((getline l < manifest) > 0) listed[l] = 1 } !($0 in listed)')"
	if [[ -n "$missing" ]]; then
		echo "ERROR: These engine files could not be staged (missing on disk?):" >&2
		printf '%s\n' "$missing" | sed 's/^/  /' >&2
		exit 1
	fi

	local unlisted=""
	if [[ -d "$assets_dir/external/script" ]]; then
		unlisted="$(cd "$assets_dir" && find external/script -type f | drop_android_ignored_assets | android_apk_unlisted_scripts "$manifest")"
	fi
	if [[ -n "$unlisted" ]]; then
		echo "ERROR: These entries in $assets_dir/external/script are subfolders or not listed in manifest.txt." >&2
		echo "       The app would never extract them and would re-extract all assets on every launch:" >&2
		printf '%s\n' "$unlisted" | sed 's/^/  /' >&2
		exit 1
	fi
}

# Copy every path listed in a wrapper manifest (ikemen-droid / ikemen-ios) into dest_dir.
# Paths are resolved against the engine repo first, then the Elecbyte screenpack clone.
# With kept (ikemen-droid's manifest, one path per line), the paths staged and the
# folder lines ending in "/" are written to kept, and missing paths are dropped from
# it; without (ikemen-ios's manifest, whitespace-separated), missing paths only warn.
function stage_manifest_assets() {
	local manifest="$1" dest_dir="$2" kept="${3:-}"
	local screenpack="$SCREENPACK_DIR"

	echo "==> Staging assets into: $dest_dir (from $manifest)"
	if [[ -n "$kept" ]]; then
		: > "$kept"
	fi

	local p src dst
	while IFS= read -r p; do
		[[ -z "$p" ]] && continue
		src="$REPO_ROOT/$p"
		dst="$dest_dir/$p"

		# If not present in the engine repo, fall back to the Elecbyte screenpack clone.
		if [[ ! -e "$src" && -n "$screenpack" && -e "$screenpack/$p" ]]; then
			src="$screenpack/$p"
		fi

		if [[ -d "$src" ]]; then
			mkdir -p "$dst"
			cp -a "$src/." "$dst/" 2>/dev/null || true
		elif [[ -f "$src" ]]; then
			mkdir -p "$(dirname "$dst")"
			cp -a "$src" "$dst"
		elif [[ "$p" == */ ]]; then
			# Trailing slash = directory the engine expects to exist, even if empty.
			mkdir -p "$dst"
		elif [[ -n "$kept" ]]; then
			# If your tree doesn't include some optional paths from manifest, just warn.
			echo "WARNING: Asset path missing in Ikemen-GO tree, dropped from manifest.txt: $p" >&2
			continue
		else
			echo "WARNING: Asset path missing in Ikemen-GO tree: $p" >&2
		fi
		if [[ -n "$kept" ]]; then
			printf '%s\n' "$p" >> "$kept"
		fi
	done < <(if [[ -n "$kept" ]]; then cat "$manifest"; else tr -s '[:space:]' '\n' < "$manifest"; fi)
	return 0
}

# Checks the built APK: every file the engine tree ships in data, font and
# external must be in the APK's assets and listed in its manifest.txt (the app
# extracts listed files only), every file the manifest lists must be in the APK,
# and external/script must hold listed files only (see android_apk_unlisted_scripts).
function verify_android_apk_assets() {
	local apk="$1"
	if ! command -v unzip >/dev/null 2>&1; then
		echo "ERROR: unzip is required to check the assets in $apk" >&2
		exit 1
	fi

	echo "==> Checking the assets in $apk"
	local tmp
	tmp="$(mktemp -d)"
	# Every entry under assets/ in the APK, without that prefix
	unzip -Z1 "$apk" | sed -n 's|^assets/||p' > "$tmp/apk.txt"
	if ! grep -qx 'manifest.txt' "$tmp/apk.txt"; then
		echo "ERROR: $apk has no assets/manifest.txt" >&2
		rm -rf "$tmp"
		exit 1
	fi
	unzip -p "$apk" assets/manifest.txt > "$tmp/manifest.txt"
	list_tree_files "$REPO_ROOT" data font external | normalize_android_manifest > "$tmp/expected.txt"

	awk -v apk="$tmp/apk.txt" -v manifest="$tmp/manifest.txt" '
		BEGIN {
			while ((getline line < apk) > 0) {
				in_apk[line] = 1
				# Also note every folder above the entry, for manifest lines naming a folder
				while (sub(/\/[^\/]*$/, "", line)) apk_dir[line] = 1
			}
			while ((getline line < manifest) > 0) {
				gsub(/^[ \t\r]+|[ \t\r]+$/, "", line)
				if (line == "") continue
				listed[line] = 1
				if (line !~ /\/$/ && !(line in in_apk) && !(line in apk_dir))
					print "listed in manifest.txt but not in the APK: " line
			}
		}
		{
			if (!($0 in in_apk)) print "missing from the APK: " $0
			if (!($0 in listed)) print "not listed in manifest.txt: " $0
		}' "$tmp/expected.txt" > "$tmp/problems.txt"
	android_apk_unlisted_scripts "$tmp/manifest.txt" < "$tmp/apk.txt" \
		| sed 's|^|subfolder or not listed in manifest.txt (re-extracts on every launch): |' >> "$tmp/problems.txt"

	if [[ -s "$tmp/problems.txt" ]]; then
		echo "ERROR: $apk does not ship the engine's assets correctly:" >&2
		sed 's/^/  /' "$tmp/problems.txt" >&2
		rm -rf "$tmp"
		exit 1
	fi
	local expected_count manifest_count
	expected_count="$(wc -l < "$tmp/expected.txt" | tr -d ' ')"
	manifest_count="$(grep -c . "$tmp/manifest.txt" || true)"
	rm -rf "$tmp"
	echo "==> APK assets OK: all $expected_count engine files from data, font and external are in the APK and in manifest.txt ($manifest_count entries)"
}

function build_android_apk() {
	[[ "$GOOS" != "android" ]] && return 0
	[[ "$BUILD_ANDROID_APK" == "0" ]] && { echo "==> BUILD_ANDROID_APK=0: skipping APK build"; return 0; }

	# Needed by verify_android_apk_assets once the APK is built; fail before the long build.
	if ! command -v unzip >/dev/null 2>&1; then
		echo "ERROR: unzip is required to check the APK's assets after the build. Install it (Debian/Ubuntu: sudo apt install unzip)." >&2
		exit 1
	fi

	ensure_android_sdk_for_gradle
	sync_android_apk_repo
	ensure_mobile_runtime_assets
	stage_android_apk_libs
	stage_android_apk_assets

	echo "==> Checking for stray native libs in apk repo..."
	find "$ANDROID_APK_DIR/app" -type f -name "libmain.so" -print || true

	echo "==> Building APK with Gradle (debug)..."
	pushd "$ANDROID_APK_DIR" >/dev/null

	# Ensure Gradle sees the SDK location
	printf "sdk.dir=%s\n" "${ANDROID_SDK_ROOT}" > local.properties
	chmod +x ./gradlew || true

	./gradlew --no-daemon clean assembleDebug

	local apk_src="$ANDROID_APK_DIR/app/build/outputs/apk/debug/app-debug.apk"
	if [[ ! -f "$apk_src" ]]; then
		echo "ERROR: Gradle finished but APK not found at: $apk_src" >&2
		exit 1
	fi
	mkdir -p "$(dirname "$ANDROID_APK_OUT")"
	cp -av "$apk_src" "$ANDROID_APK_OUT"
	verify_android_apk_assets "$ANDROID_APK_OUT"

	echo "==> APK ready: $ANDROID_APK_OUT"
	popd >/dev/null
}

function prepare_ios_deps() {
	[[ "$GOOS" != "ios" ]] && return 0
	build_libxmp_ios
	build_ffmpeg

    export CGO_CFLAGS="-I$IOS_DEPS_PATH/include ${CGO_CFLAGS:-}"
    export CGO_LDFLAGS="
        -L$IOS_DEPS_PATH/lib
		-Wl,-force_load,$IOS_DEPS_PATH/lib/libvpx.a
        -lxmp
        -lavfilter
        -lswscale
        -lswresample
        -lavformat
        -lavcodec
        -lavutil
        -lvpx
        -lm
        -lz
        -framework AudioToolbox
        -framework AVFoundation
        ${CGO_LDFLAGS:-}
    "
}

function build_libxmp_ios() {
    local src="$BUILDDIR/libxmp-src"
    local build_dir="$src/build-$IOS_SDK"
    local prefix="$IOS_DEPS_PATH"

    if [[ -f "$prefix/lib/libxmp.a" ]]; then
        echo "==> Found existing iOS libxmp in $prefix"
        ensure_pkg_config_path
        return 0
    fi

    if [[ ! -d "$src/.git" ]]; then
        echo "==> Cloning LibXMP $LIBXMP_REV..."
        git_fetch_rev https://github.com/libxmp/libxmp.git "$LIBXMP_REV" "$src" "$LIBXMP_COMMIT"
    else
        echo "==> LibXMP sources already exist in $src"
    fi

    echo "==> Building LibXMP for iOS..."

    rm -rf "$build_dir"
    mkdir -p "$build_dir"
    pushd "$build_dir" >/dev/null

    cmake .. \
        -DCMAKE_SYSTEM_NAME=iOS \
        -DCMAKE_OSX_SYSROOT="$IOS_SDK" \
        -DCMAKE_OSX_ARCHITECTURES=arm64 \
        -DCMAKE_OSX_DEPLOYMENT_TARGET="$IOS_MIN_VERSION" \
        -DCMAKE_C_COMPILER="$CC" \
        -DCMAKE_INSTALL_PREFIX="$prefix" \
        -DBUILD_STATIC=ON \
        -DBUILD_SHARED=OFF \
        -DBUILD_TESTING=OFF \
        -DENABLE_TESTS=OFF

    echo "==> Configure complete. Starting make..."
    cmake --build . --parallel "$(getconf _NPROCESSORS_ONLN || echo 2)"

    echo "==> Build complete. Installing..."
    cmake --install .

    echo "==> LibXMP files installed to: $prefix"
    ls -l "$prefix/lib/libxmp.a" || true

    popd >/dev/null

    ensure_pkg_config_path
}

# Run xcodebuild without the cross-compile environment exported by variOS, so
# Xcode picks its own toolchain and SDK for the target it is building.
function xcodebuild_clean() {
	env -u CC -u CXX -u AR -u RANLIB -u STRIP -u SDKROOT \
		-u CFLAGS -u CXXFLAGS -u LDFLAGS \
		-u PKG_CONFIG_PATH -u PKG_CONFIG_LIBDIR -u PKG_CONFIG_SYSROOT_DIR \
		xcodebuild "$@"
}

# Resolve the ikemen-ios Xcode wrapper. IOS_WRAPPER_DIR (if set) is used in place;
# otherwise IOS_APP_REPO is copied (a local folder, by default third_party/ikemen-ios)
# or cloned at IOS_APP_REF (a git URL) into build/ios-app/ikemen-ios (build/ios-sim-app/ikemen-ios
# for the simulator).
function sync_ios_app_repo() {
	if [[ -n "$IOS_WRAPPER_DIR" ]]; then
		if [[ ! -d "$IOS_WRAPPER_DIR/I.K.E.M.E.N-Go.xcodeproj" ]]; then
			echo "ERROR: IOS_WRAPPER_DIR is not an ikemen-ios checkout: $IOS_WRAPPER_DIR" >&2
			exit 1
		fi
		IOS_WRAPPER_DIR="$(cd "$IOS_WRAPPER_DIR" && pwd -P)"
		echo "==> Using local ikemen-ios checkout in-place: $IOS_WRAPPER_DIR"
		return 0
	fi

	IOS_WRAPPER_DIR="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/ikemen-ios"
	mkdir -p "$(dirname "$IOS_WRAPPER_DIR")"
	if [[ -d "$IOS_APP_REPO" ]]; then
		local src
		src="$(cd "$IOS_APP_REPO" && pwd -P)"
		echo "==> Using local ikemen-ios checkout: $src -> $IOS_WRAPPER_DIR"
		# A fresh copy each build, keeping only the SDL2 and MoltenVK frameworks
		# built or downloaded for an earlier one (ensure_ios_*_framework).
		local kept="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/Frameworks.kept"
		rm -rf "$kept"
		[[ -d "$IOS_WRAPPER_DIR/Frameworks" ]] && mv "$IOS_WRAPPER_DIR/Frameworks" "$kept"
		rm -rf "$IOS_WRAPPER_DIR"
		cp -a "$src" "$IOS_WRAPPER_DIR"
		if [[ -d "$kept" ]]; then
			local fw
			for fw in "$kept"/*.xcframework; do
				[[ -e "$fw" ]] && mv "$fw" "$IOS_WRAPPER_DIR/Frameworks/"
			done
			rm -rf "$kept"
		fi
		return 0
	fi
	if [[ ! -d "$IOS_WRAPPER_DIR/.git" ]]; then
		rm -rf "$IOS_WRAPPER_DIR"
		echo "==> Cloning ikemen-ios: $IOS_APP_REPO ($IOS_APP_REF) -> $IOS_WRAPPER_DIR"
		git clone --depth=1 -b "$IOS_APP_REF" "$IOS_APP_REPO" "$IOS_WRAPPER_DIR"
	else
		echo "==> Updating ikemen-ios in $IOS_WRAPPER_DIR ($IOS_APP_REF)"
		( cd "$IOS_WRAPPER_DIR" \
			&& git fetch --depth=1 origin "$IOS_APP_REF" \
			&& git checkout -f FETCH_HEAD )
	fi
}

# SDL2.xcframework for the wrapper. Built from source ($SDL2_REV) because SDL2
# releases do not ship an iOS binary. Skipped when the wrapper already has one
# with the slice this build needs ($IOS_SDL2_SLICE: the device's, or the simulator's).
function ensure_ios_sdl2_framework() {
	local xcfw="$IOS_WRAPPER_DIR/Frameworks/SDL2.xcframework"
	if [[ -f "$xcfw/$IOS_SDL2_SLICE/SDL2.framework/Headers/SDL.h" ]]; then
		echo "==> Found SDL2.xcframework in $IOS_WRAPPER_DIR/Frameworks"
		return 0
	fi

	if [[ ! -d "$SDL2_SRCDIR/.git" ]]; then
		git_fetch_rev https://github.com/libsdl-org/SDL.git "$SDL2_REV" "$SDL2_SRCDIR" "$SDL2_COMMIT"
	fi

	local archive="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/SDL2-$IOS_SDK.xcarchive"
	rm -rf "$archive"
	if [[ "$IOS_SIMULATOR" == "1" ]]; then
		# arm64 only, like the engine (Apple silicon simulators): slice ios-arm64-simulator.
		echo "==> Building SDL2 $SDL2_REV xcframework for the iOS Simulator"
		xcodebuild_clean archive \
			-project "$SDL2_SRCDIR/Xcode/SDL/SDL.xcodeproj" \
			-scheme Framework-iOS \
			-destination 'generic/platform=iOS Simulator' \
			-archivePath "$archive" \
			ARCHS=arm64 \
			BUILD_LIBRARY_FOR_DISTRIBUTION=YES SKIP_INSTALL=NO \
			IPHONEOS_DEPLOYMENT_TARGET="$IOS_MIN_VERSION" \
			CODE_SIGNING_ALLOWED=NO
	else
		echo "==> Building SDL2 $SDL2_REV xcframework for iOS"
		xcodebuild_clean archive \
			-project "$SDL2_SRCDIR/Xcode/SDL/SDL.xcodeproj" \
			-scheme Framework-iOS \
			-destination 'generic/platform=iOS' \
			-archivePath "$archive" \
			BUILD_LIBRARY_FOR_DISTRIBUTION=YES SKIP_INSTALL=NO \
			IPHONEOS_DEPLOYMENT_TARGET="$IOS_MIN_VERSION" \
			CODE_SIGNING_ALLOWED=NO
	fi

	mkdir -p "$(dirname "$xcfw")"
	rm -rf "$xcfw"
	xcodebuild_clean -create-xcframework \
		-framework "$archive/Products/Library/Frameworks/SDL2.framework" \
		-output "$xcfw"
	if [[ ! -f "$xcfw/$IOS_SDL2_SLICE/SDL2.framework/Headers/SDL.h" ]]; then
		echo "ERROR: SDL2.xcframework has no $IOS_SDL2_SLICE slice: $xcfw" >&2
		ls "$xcfw" >&2 || true
		exit 1
	fi
}

# MoltenVK.xcframework (dynamic) for the wrapper, from the pinned Khronos release.
# MoltenVK-ios.tar holds the device slice only; the simulator takes the
# xcframework from MoltenVK-all.tar, which has the simulator slice too.
function ensure_ios_moltenvk_framework() {
	local xcfw="$IOS_WRAPPER_DIR/Frameworks/MoltenVK.xcframework"
	local package="ios"
	if [[ "$IOS_SIMULATOR" == "1" ]]; then
		package="all"
		if compgen -G "$xcfw/ios-*-simulator/MoltenVK.framework" >/dev/null; then
			echo "==> Found MoltenVK.xcframework (with a simulator slice) in $IOS_WRAPPER_DIR/Frameworks"
			return 0
		fi
	elif [[ -d "$xcfw/ios-arm64/MoltenVK.framework" ]]; then
		echo "==> Found MoltenVK.xcframework in $IOS_WRAPPER_DIR/Frameworks"
		return 0
	fi

	echo "==> Downloading MoltenVK $MOLTENVK_REV (MoltenVK-$package.tar)"
	local work="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/moltenvk"
	rm -rf "$work"
	mkdir -p "$work"
	download_file \
		"https://github.com/KhronosGroup/MoltenVK/releases/download/$MOLTENVK_REV/MoltenVK-$package.tar" \
		"$work/MoltenVK-$package.tar"
	if [[ "$package" == "all" ]]; then
		# Only the dynamic xcframework: the whole archive is about 180 MB.
		tar -xf "$work/MoltenVK-$package.tar" -C "$work" MoltenVK/MoltenVK/dynamic/MoltenVK.xcframework
	else
		tar -xf "$work/MoltenVK-$package.tar" -C "$work"
	fi

	mkdir -p "$(dirname "$xcfw")"
	rm -rf "$xcfw"
	cp -R "$work/MoltenVK/MoltenVK/dynamic/MoltenVK.xcframework" "$xcfw"
	rm -rf "$work"
	if [[ "$IOS_SIMULATOR" == "1" ]] && ! compgen -G "$xcfw/ios-*-simulator/MoltenVK.framework" >/dev/null; then
		echo "ERROR: MoltenVK.xcframework has no iOS Simulator slice: $xcfw" >&2
		ls "$xcfw" >&2 || true
		exit 1
	fi
}

# Adds to ikemen-ios's manifest.txt the files the desktop release ships that it
# lacks. Like ikemen-droid's, it only knows upstream Ikemen GO's files, so the
# fork's own scripts (online.lua, lobby.lua, ...), mods, fonts and server list
# would be left out of DefaultAssets.zip, and main.lua stops at
# require('external.script.online'). The app installs everything in the zip, so
# the zip only has to hold them. Merging an already merged manifest (a wrapper
# used in place through IOS_WRAPPER_DIR) changes nothing.
function add_ios_extra_assets() {
	local manifest="$1"
	echo "==> Adding the desktop release's files to $manifest"
	# (echo: the upstream file may lack a final newline)
	{ cat "$manifest"; echo; android_apk_extra_assets; } | awk '{
		gsub(/^[ \t\r]+|[ \t\r]+$/, "")
		if ($0 == "" || seen[$0]++) next
		print
	}' > "$manifest.tmp"
	mv "$manifest.tmp" "$manifest"
}

# Stops the build when an engine file from data, font or external did not make it
# into the staged DefaultAssets folder.
function check_ios_default_assets() {
	local assets_dir="$1" missing
	missing="$(list_tree_files "$REPO_ROOT" data font external | while IFS= read -r p; do
		[[ -z "$p" || -f "$assets_dir/$p" ]] || printf '%s\n' "$p"
	done)"
	if [[ -n "$missing" ]]; then
		echo "ERROR: These engine files are missing from DefaultAssets.zip:" >&2
		printf '%s\n' "$missing" | sed 's/^/  /' >&2
		exit 1
	fi
	echo "==> DefaultAssets: all $(list_tree_files "$REPO_ROOT" data font external | grep -c .) engine files from data, font and external staged"
}

# DefaultAssets.zip in the wrapper: manifest.txt plus every path it lists, all
# at the zip root. The staged files stay in $IOS_WRAPPER_DIR/DefaultAssets.
function stage_ios_default_assets() {
	ensure_mobile_runtime_assets

	local assets_dir="$IOS_WRAPPER_DIR/DefaultAssets"
	local manifest="$assets_dir/manifest.txt"
	if [[ ! -f "$manifest" ]]; then
		echo "ERROR: ikemen-ios manifest not found at: $manifest" >&2
		exit 1
	fi
	add_ios_extra_assets "$manifest"
	find "$assets_dir" -mindepth 1 -maxdepth 1 ! -name "manifest.txt" -exec rm -rf {} + 2>/dev/null || true
	stage_manifest_assets "$manifest" "$assets_dir"
	check_ios_default_assets "$assets_dir"
	rm -f "$IOS_WRAPPER_DIR/DefaultAssets.zip"
	( cd "$assets_dir" && zip -qr -X "$IOS_WRAPPER_DIR/DefaultAssets.zip" . )
	stage_ios_game_folder_config
}

# Package the wrapper into an unsigned IPA. Users sign it themselves when
# sideloading (Apple requires a per-user signature outside the App Store).
function build_ios_ipa() {
	[[ "$GOOS" != "ios" ]] && return 0
	[[ "$BUILD_IOS_IPA" == "0" ]] && { echo "==> BUILD_IOS_IPA=0: skipping IPA build"; return 0; }

	stage_ios_default_assets

	local out="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/out"
	rm -rf "$out"

	local version_args=()
	local app_version="$IOS_APP_VERSION"
	if [[ -z "$app_version" && "$APP_VERSION" =~ ^v([0-9]+\.[0-9]+\.[0-9]+) ]]; then
		app_version="${BASH_REMATCH[1]}"
	fi
	[[ -n "$app_version" ]] && version_args+=("MARKETING_VERSION=$app_version")
	[[ -n "$IOS_BUILD_NUMBER" ]] && version_args+=("CURRENT_PROJECT_VERSION=$IOS_BUILD_NUMBER")

	echo "==> Building IPA with xcodebuild (unsigned)..."
	xcodebuild_clean archive \
		-project "$IOS_WRAPPER_DIR/I.K.E.M.E.N-Go.xcodeproj" \
		-scheme I.K.E.M.E.N-Go \
		-configuration Release \
		-destination 'generic/platform=iOS' \
		-derivedDataPath "$out/DerivedData" \
		-archivePath "$out/ikemen.xcarchive" \
		IPHONEOS_DEPLOYMENT_TARGET="$IOS_MIN_VERSION" \
		${version_args[@]+"${version_args[@]}"} \
		CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO CODE_SIGN_IDENTITY="" DEVELOPMENT_TEAM=""

	local app="$out/ikemen.xcarchive/Products/Applications/I.K.E.M.E.N-Go.app"
	if [[ ! -d "$app" ]]; then
		echo "ERROR: xcodebuild finished but app not found at: $app" >&2
		exit 1
	fi
	mkdir -p "$out/ipa/Payload" "$(dirname "$IOS_IPA_OUT")"
	cp -R "$app" "$out/ipa/Payload/"
	rm -f "$IOS_IPA_OUT"
	( cd "$out/ipa" && zip -qry "$IOS_IPA_OUT" Payload )
	echo "==> IPA ready: $IOS_IPA_OUT"
}

# Build the wrapper for the iOS Simulator (arm64), unsigned, into
# $IOS_SIM_APP_OUT/I.K.E.M.E.N-Go.app, for `xcrun simctl install`. Release
# configuration like the IPA; the app's test hooks exist in simulator builds
# only (TARGET_OS_SIMULATOR), so they never reach a device.
function build_ios_simulator_app() {
	stage_ios_default_assets

	local out="$REPO_ROOT/$BUILDDIR/$IOS_APP_BUILDDIR/out"
	rm -rf "$out"

	echo "==> Building the iOS Simulator app with xcodebuild (unsigned)..."
	xcodebuild_clean build \
		-project "$IOS_WRAPPER_DIR/I.K.E.M.E.N-Go.xcodeproj" \
		-scheme I.K.E.M.E.N-Go \
		-configuration Release \
		-sdk iphonesimulator \
		-destination 'generic/platform=iOS Simulator' \
		-derivedDataPath "$out/DerivedData" \
		ARCHS=arm64 ONLY_ACTIVE_ARCH=NO \
		IPHONEOS_DEPLOYMENT_TARGET="$IOS_MIN_VERSION" \
		CODE_SIGNING_ALLOWED=NO CODE_SIGNING_REQUIRED=NO CODE_SIGN_IDENTITY="" DEVELOPMENT_TEAM=""

	local app="$out/DerivedData/Build/Products/Release-iphonesimulator/I.K.E.M.E.N-Go.app"
	if [[ ! -d "$app" ]]; then
		echo "ERROR: xcodebuild finished but app not found at: $app" >&2
		exit 1
	fi
	rm -rf "$IOS_SIM_APP_OUT"
	mkdir -p "$IOS_SIM_APP_OUT"
	cp -R "$app" "$IOS_SIM_APP_OUT/"
	echo "==> iOS Simulator app ready: $IOS_SIM_APP_OUT/I.K.E.M.E.N-Go.app"
}

function maybe_build_ffmpeg() {
	case "$BUILD_FFMPEG" in
		yes)
			echo "==> BUILD_FFMPEG=yes: forcing local FFmpeg build"
			build_ffmpeg
			ensure_pkg_config_path   # prepend our $FFMPEG_PREFIX so pkg-config prefers it
			return 0
		;;
	no)
		ensure_pkg_config_path
		if have_ffmpeg_pc; then
			echo "==> Using system FFmpeg (BUILD_FFMPEG=no)."
			echo "WARNING: WebM alpha requires FFmpeg to select the libvpx VP8/VP9 decoder." >&2
			echo "         Use BUILD_FFMPEG=yes if the system build selects the native decoder." >&2
			return 0
		fi
		echo "ERROR: FFmpeg dev libraries not found (pkg-config)."
		echo "       Install distro dev packages (e.g. libavformat-dev etc.),"
		echo "       or re-run with BUILD_FFMPEG=yes to build a minimal copy locally."
		exit 1
		;;
	auto|*)
		# Auto mode uses our libvpx-only FFmpeg build to preserve WebM alpha; BUILD_FFMPEG=no opts into system FFmpeg.
		#echo "==> Ensuring an alpha-capable local FFmpeg build."
		build_ffmpeg
		ensure_pkg_config_path
		if ! have_ffmpeg_pc; then
			echo "ERROR: FFmpeg pkg-config files still not visible after build."
			exit 1
		fi
		;;
	esac
}

# Rebuild cached Windows libs if the MSYS2 shell changed
function invalidate_msys_env_cache() {
	local current="${MSYSTEM:-UCRT64}" previous=""
	if [[ -f "$MSYS_ENV_STAMP" ]]; then
		previous="$(<"$MSYS_ENV_STAMP")"
	elif [[ -d "$FFMPEG_PREFIX/bin" || -d "$DELAYLIB_DIR" ]]; then
		# Old caches without a stamp came from MINGW64
		previous="MINGW64"
	fi
	if [[ -n "$previous" && "$previous" != "$current" ]]; then
		echo "==> MSYS2 shell changed ($previous -> $current), rebuilding cached libs"
		if [[ "$FFMPEG_PREFIX" == "$REPO_ROOT/$BUILDDIR/ffmpeg" ]]; then
			rm -rf "$FFMPEG_PREFIX" "$FFMPEG_SRCDIR" "$LIBVPX_SRCDIR"
		else
			echo "WARNING: rebuild FFMPEG_PREFIX=$FFMPEG_PREFIX for $current." >&2
		fi
		rm -rf "$DELAYLIB_DIR"
		rm -f "$LIBDIR"/*.dll
	fi
	mkdir -p "$BUILDDIR"
	echo "$current" > "$MSYS_ENV_STAMP"
}

# Generate delay-load import libraries for MinGW (Windows)
function create_delay_import_libs_windows() {
	[[ "$GOOS" != "windows" ]] && return 0
	#check $DELAYLIB_DIR first so we don't regenerate if already done (e.g. from a previous build)
	if compgen -G "$DELAYLIB_DIR/*.dll.a" > /dev/null 2>/dev/null; then
		echo "==> Delay-load import libs already exist in $DELAYLIB_DIR, skipping generation (delete that directory to force regeneration)"
		return 0
	fi
	mkdir -p "$DELAYLIB_DIR"
	shopt -s nullglob
	local d base name libname
	for d in "$FFMPEG_PREFIX"/bin/*.dll "$MSYS_PREFIX"/bin/libxmp*.dll "$MSYS_PREFIX"/bin/libwinpthread-1.dll "$MSYS_PREFIX"/bin/SDL2*.dll; do
		[[ -f "$d" ]] || continue
		base="$(basename "$d")"          # e.g. libxmp-4.dll
		name="${base%.dll}"              # libxmp-4
		libname="${name%%-*}"            # libxmp
		libname="${libname#lib}"         # xmp
		( cd "$DELAYLIB_DIR" && gendef "$d" >/dev/null )
		dlltool --dllname "$base" --def "$DELAYLIB_DIR/${name}.def" --output-delaylib "$DELAYLIB_DIR/lib${libname}.dll.a"
		rm -f "$DELAYLIB_DIR/${name}.def"
	done
	shopt -u nullglob
}

# --- Build functions ---
function build() {
	if [[ "$GOOS" == "android" ]]; then
		ensure_go_flags_android
		prepare_android_deps
		patch_go_sdl2_android
		# MANUALLY define flags for Android to avoid pkg-config errors
		export CGO_CFLAGS="-I$ANDROID_DEPS_PATH/include -I$ANDROID_DEPS_PATH/include/SDL2 ${CGO_CFLAGS:-}"
		local deps_libs="-L$ANDROID_DEPS_PATH/lib -lSDL2 -lxmp -lavformat -lavcodec -lavutil -lswscale -lswresample -lavfilter"
		# Link against Android system libraries (GLES, OpenSLES, log)
		export CGO_LDFLAGS="${deps_libs} ${CGO_LDFLAGS:-} -lGLESv2 -lOpenSLES -llog -Wl,-z,max-page-size=16384"
	elif [[ "$GOOS" == "ios" ]]; then
		# MANUALLY define flags for iOS to avoid pkg-config errors
		# The wrapper supplies SDL2 (headers for cgo) and SDLWindowFix.h, so it must exist first.
		sync_ios_app_repo
		ensure_ios_sdl2_framework
		ensure_ios_moltenvk_framework
		prepare_ios_deps
		create_sdl2_pc
		export CGO_CFLAGS="-DSDL_MAIN_HANDLED -I${IOS_WRAPPER_DIR}/Frameworks/SDL2.xcframework/${IOS_SDL2_SLICE}/SDL2.framework/Headers -I${IOS_WRAPPER_DIR}/I.K.E.M.E.N-Go ${CGO_CFLAGS:-}"
	else
		maybe_build_ffmpeg
		export PKG_CONFIG="${PKG_CONFIG:-pkg-config}"
		# Ensure libxmp is present
		require_libxmp
		# Build SDL2 ourselves only when asked (release builds); else use the system one.
		if [[ "$BUILD_SDL2" == "yes" && "$GOOS" == "linux" ]]; then
			build_sdl2
		fi
		# Ensure SDL2 is present
		require_sdl2
		# Pull dependency flags from pkg-config (FFmpeg + libxmp + SDL2)
		export CGO_CFLAGS="$($PKG_CONFIG --cflags libavformat libavcodec libavutil libswscale libswresample libavfilter libxmp sdl2) ${CGO_CFLAGS:-}"
		local deps_libs
		deps_libs="$($PKG_CONFIG --libs libavformat libavcodec libavutil libswscale libswresample libavfilter libxmp sdl2)"
		# RPATH for local libs on *nix; macOS adds rpath to bundle/exec path
		if [[ "$GOOS" == "linux" ]]; then
			export CGO_LDFLAGS="${deps_libs} -lpthread -lm -ldl -lz -Wl,-rpath,\$ORIGIN -Wl,-rpath,\$ORIGIN/lib ${CGO_LDFLAGS:-}"
		elif [[ "$GOOS" == "darwin" ]]; then
			export CGO_LDFLAGS="${deps_libs} ${CGO_LDFLAGS:-} -Wl,-rpath,@executable_path/../lib -Wl,-rpath,@executable_path/../Frameworks"
		fi		
	fi

	# On macOS we require MoltenVK for the Vulkan renderer
	require_moltenvk

	echo "==> Building Go binary (this may take a while)..."

	# Android has slightly different steps.
	if [[ "$GOOS" == "android" ]]; then
		go build -buildmode=c-shared -trimpath -v -tags=android,gles2 \
		-ldflags="-s -w -X 'main.Version=${APP_VERSION}' -X 'main.BuildTime=${APP_BUILDTIME}' -X 'runtime.godebugDefault=asyncpreemptoff=1,sigaltstack=0'" \
		-o "$OUTDIR/$binName" ./src
	elif [[ "$GOOS" == "ios" ]]; then
		go build -buildmode=c-archive -trimpath -v -tags=ios \
		-ldflags="-s -w -X 'main.Version=${APP_VERSION}' -X 'main.BuildTime=${APP_BUILDTIME}'" \
		-o "$OUTDIR/$binName" ./src
	else
		go build -trimpath -v \
		-ldflags "-s -w -X 'main.Version=${APP_VERSION}' -X 'main.BuildTime=${APP_BUILDTIME}'" \
		-o "$OUTDIR/$binName" ./src
	fi

	# bundle libs
	if [[ "$GOOS" != "ios" ]]; then
		bundle_shared_libs
		fix_macos_dylib_paths
	else
		# Fix iOS header
		headerName="${binName%.a}.h"
		sed_inplace 's/#include "SDL.h"/#include <SDL2\/SDL.h>/g' "$OUTDIR/$headerName"

		# Copy the headers and libs to the wrapper dir
		cp "$IOS_DEPS_PATH/lib"/*.a "$IOS_WRAPPER_DIR/"
		cp "$OUTDIR/$headerName" "$IOS_WRAPPER_DIR/"
		cp "$OUTDIR/$binName" "$IOS_WRAPPER_DIR/"
		echo "==> Copied libs to wrapper dir: $IOS_WRAPPER_DIR/"
		if [[ "$IOS_SIMULATOR" == "1" ]]; then
			build_ios_simulator_app
		else
			build_ios_ipa
		fi
	fi

	# For Android, optionally build the APK via ikemen-droid
	build_android_apk

	echo "==> Build successful"
	echo "    Binary: $OUTDIR/$binName"
	[[ -d "$LIBDIR" ]] && echo "    Runtime libs (if any): $LIBDIR/"
}

function buildWin() {
	invalidate_msys_env_cache
	stage_windows_resources
	maybe_build_ffmpeg
	export PKG_CONFIG="${PKG_CONFIG:-pkg-config}"
	# Ensure libxmp is present
	require_libxmp
	# Ensure SDL2 is present
	require_sdl2
	# Pull dependency flags from pkg-config (FFmpeg + libxmp + SDL2)
	export CGO_CFLAGS="$($PKG_CONFIG --cflags libavformat libavcodec libavutil libswscale libswresample libavfilter libxmp sdl2) ${CGO_CFLAGS:-}"
	local deps_libs
	deps_libs="$($PKG_CONFIG --libs libavformat libavcodec libavutil libswscale libswresample libavfilter libxmp sdl2)"
	create_delay_import_libs_windows
	# Prefer our delay-libs first so -lavcodec resolves delay-load flavor
	export CGO_LDFLAGS="-L$PWD/$DELAYLIB_DIR ${deps_libs} ${CGO_LDFLAGS:-}"

	echo "==> Building Go binary (this may take a while)..."
	if [[ "${DEBUG_BUILD:-}" -eq 1 ]]; then
		# Console subsystem: keep a terminal for logs/panics while debugging
		go build -trimpath -v \
		  -ldflags "-s -w -X 'main.Version=${APP_VERSION}' -X 'main.BuildTime=${APP_BUILDTIME}'" \
		  -o "$OUTDIR/$binName" ./src
	else
		# GUI subsystem: hides console window
		go build -trimpath -v \
		  -ldflags "-H windowsgui -s -w -X 'main.Version=${APP_VERSION}' -X 'main.BuildTime=${APP_BUILDTIME}'" \
		  -o "$OUTDIR/$binName" ./src
	fi

	# bundle libs
	bundle_shared_libs
	check_windows_sdl_runtime

	# Clean embedded resource object
	rm -f src/rsrc_windows.syso 2>/dev/null || true

	echo "==> Build successful (Windows)"
	echo "    Binary: $OUTDIR/$binName"
	[[ -d "$LIBDIR" ]] && echo "    Runtime DLLs: $LIBDIR/"
}

# MSYS2's SDL2 package is sdl2-compat: its SDL2.dll is a shim that loads SDL3.dll at
# runtime and crashes without it. The link step can't catch that, so check here.
function check_windows_sdl_runtime() {
	local sdl2="$LIBDIR/SDL2.dll"
	if [[ ! -f "$sdl2" ]]; then
		echo "ERROR: $sdl2 was not bundled" >&2
		exit 1
	fi
	grep -aq "sdl2-compat" "$sdl2" || return 0
	# lib/ is reused between local builds, so it may predate the SDL3 bundling.
	if ! compgen -G "$LIBDIR/SDL3*.dll" > /dev/null; then
		cp -av "$MSYS_PREFIX"/bin/SDL3*.dll "$LIBDIR/" 2>/dev/null || true
	fi
	if ! compgen -G "$LIBDIR/SDL3*.dll" > /dev/null; then
		echo "ERROR: $sdl2 is sdl2-compat and needs SDL3.dll, which was not found in $MSYS_PREFIX/bin." >&2
		echo "Install it from the MSYS2 UCRT64 shell: pacman -S mingw-w64-ucrt-x86_64-sdl3" >&2
		exit 1
	fi
	# Bundle SDL3's own MSYS2 imports (e.g. libiconv). System DLLs aren't in $MSYS_PREFIX/bin.
	local sdl3 dep
	for sdl3 in "$LIBDIR"/SDL3*.dll; do
		for dep in $(objdump -p "$sdl3" | awk '/DLL Name:/ {print $3}'); do
			if [[ -f "$MSYS_PREFIX/bin/$dep" && ! -f "$LIBDIR/$dep" ]]; then
				cp -av "$MSYS_PREFIX/bin/$dep" "$LIBDIR/"
			fi
		done
	done
	echo "==> SDL2.dll is sdl2-compat; bundled $(cd "$LIBDIR" && ls SDL3*.dll | tr '\n' ' ')"
}

# Convert an arbitrary tag (e.g. "v1.2.3", "1.2", "nightly") to a valid
# SxS version "A.B.C.D" (all numeric, 0-65535). Unknowns -> 0.0.0.0
sanitize_sxs_version() {
	local in="$1" s out parts i p
	# strip leading "v" or "V"
	s="${in#v}"; s="${s#V}"
	# keep digits and dots only
	if [[ ! "$s" =~ ^[0-9.]+$ ]]; then
		echo "0.0.0.0"; return
	fi
	IFS='.' read -r -a parts <<<"$s"
	# pad / clamp to 4 parts
	for ((i=${#parts[@]}; i<4; i++)); do parts+=("0"); done
	# coerce empty/non-numeric to 0, clamp to 0..65535
	out=()
	for p in "${parts[@]:0:4}"; do
		[[ "$p" =~ ^[0-9]+$ ]] || p=0
		(( p<0 )) && p=0
		(( p>65535 )) && p=65535
		out+=("$p")
	done
	echo "${out[0]}.${out[1]}.${out[2]}.${out[3]}"
}

# Compile Windows resources and generate a fresh RC + manifest with version/date.
function stage_windows_resources() {
	[[ "$GOOS" != "windows" ]] && return 0

	mkdir -p src build/winres

	# Prepare numeric SxS version & components for VERSIONINFO
	local SXS_VERSION
	SXS_VERSION="$(sanitize_sxs_version "$APP_VERSION")"
	IFS='.' read -r VMAJ VMIN VPAT VREV <<<"$SXS_VERSION"
	# assembly name and arch
	local ASM_NAME="Ikemen_GO"
	local ASM_ARCH
	if [[ "$GOARCH" == "amd64" ]]; then ASM_ARCH="amd64"; else ASM_ARCH="x86"; fi

	# Optionally generate a minimal application manifest (or none)
	cat > build/winres/Ikemen_GO.exe.manifest <<EOF
<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity type="win32" name="${ASM_NAME}" version="${SXS_VERSION}" processorArchitecture="${ASM_ARCH}"/>
  <dependency>
	<dependentAssembly>
	  <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls"
		version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
	</dependentAssembly>
  </dependency>
</assembly>
EOF

COPY_START_YEAR="${COPY_START_YEAR:-2016}"
BUILD_YEAR="${APP_BUILDTIME%%-*}"
APP_COPYRIGHT="${APP_COPYRIGHT:-(c) ${COPY_START_YEAR}-${BUILD_YEAR} Ikemen GO team (MIT)}"

	# Generate a RC
	cat > build/winres/Ikemen_GO.rc <<EOF
#include <windows.h>
#include <winver.h>
1 ICON "Ikemen_Cylia_V2.ico"
1 RT_MANIFEST "Ikemen_GO.exe.manifest"

VS_VERSION_INFO VERSIONINFO
 FILEVERSION ${VMAJ},${VMIN},${VPAT},${VREV}
 PRODUCTVERSION ${VMAJ},${VMIN},${VPAT},${VREV}
 FILEFLAGSMASK 0x3fL
 FILEFLAGS 0x0L
 FILEOS 0x4L
 FILETYPE 0x1L
 FILESUBTYPE 0x0L
BEGIN
	BLOCK "StringFileInfo"
	BEGIN
		BLOCK "040904B0"
		BEGIN
			VALUE "CompanyName", "Ikemen GO\\0"
			VALUE "FileDescription", "Ikemen GO\\0"
			VALUE "FileVersion", "${SXS_VERSION}\\0"
			VALUE "ProductName", "Ikemen GO\\0"
			VALUE "ProductVersion", "${SXS_VERSION}\\0"
			VALUE "OriginalFilename", "Ikemen_GO.exe\\0"
			VALUE "InternalName", "Ikemen_GO\\0"
			VALUE "BuildDate", "${APP_BUILDTIME}\\0"
			VALUE "LegalCopyright", "${APP_COPYRIGHT}\\0"
		END
	END
	BLOCK "VarFileInfo"
	BEGIN
		VALUE "Translation", 0x0409, 1200
	END
END
EOF

	# Compile RC -> COFF object that Go will auto-link (.syso in package dir)

	local wr="${WINDRES:-x86_64-w64-mingw32-windres}"
	local targetflag="--target=pe-x86-64"
	command -v "$wr" >/dev/null 2>&1 || wr="windres"
	echo "==> Embedding Windows resources (icon + manifest) with $wr..."
	"$wr" $targetflag \
	  -I build/winres -I external/icons \
	  -i build/winres/Ikemen_GO.rc \
	  -O coff -o src/rsrc_windows.syso
}

# Copy FFmpeg shared libs next to produced binary for easy runtime
function bundle_shared_libs() {
	local dest_lib="$LIBDIR"
	if [[ "$FFMPEG_REBUILT" != "1" ]] && compgen -G "$dest_lib/*" > /dev/null 2>&1; then
		return 0
	fi
	mkdir -p "$dest_lib"
    #echo "==> Refreshing bundled runtime libraries in $dest_lib"
	if [[ -d "$FFMPEG_PREFIX/bin" ]]; then
		# Windows
		cp -afv "$FFMPEG_PREFIX"/bin/*.dll "$dest_lib/" 2>/dev/null || true
		# MSYS2 runtime dep
		for d in \
			"$MSYS_PREFIX"/bin/libwinpthread-1.dll \
			"$MSYS_PREFIX"/bin/libgcc_s_seh-1.dll \
			"$MSYS_PREFIX"/bin/libstdc++-6.dll \
			"$MSYS_PREFIX"/bin/libxmp*.dll \
			"$MSYS_PREFIX"/bin/SDL2*.dll \
			"$MSYS_PREFIX"/bin/SDL3*.dll ; do
			cp -av "$d" "$dest_lib/" 2>/dev/null || true
		done
	elif [[ -d "$FFMPEG_PREFIX/lib" && "$GOOS" != "android" ]]; then
		# Linux & macOS
        cp -afv "$FFMPEG_PREFIX"/lib/lib*.so* "$dest_lib/" 2>/dev/null || true
        cp -afv "$FFMPEG_PREFIX"/lib/lib*.dylib "$dest_lib/" 2>/dev/null || true
	fi
	# Bundle MoltenVK on macOS
	if [[ "$GOOS" == "darwin" ]]; then
		local mvk="${MVK_DYLIB:-}"
		if [[ -z "$mvk" ]]; then
			for d in \
				"/opt/homebrew/lib/libMoltenVK.dylib" \
				"/usr/local/lib/libMoltenVK.dylib"; do
				[[ -f "$d" ]] && { mvk="$d"; break; }
			done
		fi
		[[ -n "$mvk" ]] && cp -Lfv "$mvk" "$dest_lib/" 2>/dev/null || true
	fi
	# Android specific bundling
	if [[ "$GOOS" == "android" ]]; then
		echo "==> Bundling Android dependencies from $ANDROID_DEPS_PATH..."
		cp -av "$ANDROID_DEPS_PATH"/lib/*.so* "$dest_lib/" 2>/dev/null || true
	fi
	# Always try to bundle libxmp and SDL for portable runtime on Linux/macOS.
	# (Windows and Android were handled above.)
	if [[ "$GOOS" != "windows" && "$GOOS" != "android" ]]; then
		# Prefer pkg-config to locate the correct lib directory.
		local pc libdir libdir_sdl2 libdir_sdl3
		pc="${PKG_CONFIG:-pkg-config}"
		libdir="$($pc --variable=libdir libxmp 2>/dev/null || true)"
		if [[ -n "$libdir" && -d "$libdir" ]]; then
			cp -av "${libdir}"/libxmp*.so*   "$dest_lib/" 2>/dev/null || true
			cp -Lfv "${libdir}"/libxmp*.dylib "$dest_lib/" 2>/dev/null || true
		fi
		libdir_sdl2="$($pc --variable=libdir sdl2 2>/dev/null || true)"
		if [[ -n "$libdir_sdl2" && -d "$libdir_sdl2" ]]; then
			cp -av "${libdir_sdl2}"/libSDL2*.so*   "$dest_lib/" 2>/dev/null || true
			cp -Lfv "${libdir_sdl2}"/libSDL2*.dylib "$dest_lib/" 2>/dev/null || true
		fi
		# Homebrew's SDL2 compatibility library loads SDL3 at runtime.
		libdir_sdl3="$($pc --variable=libdir sdl3 2>/dev/null || true)"
		if [[ -n "$libdir_sdl3" && -d "$libdir_sdl3" ]]; then
			cp -Lfv "${libdir_sdl3}"/libSDL3*.dylib "$dest_lib/" 2>/dev/null || true
		fi
	fi
}

# Use bundled libraries instead of Homebrew paths in the macOS binary.
function fix_macos_dylib_paths() {
	[[ "$GOOS" != "darwin" ]] && return 0

	local binary="$OUTDIR/$binName"
	local dependency dependencies filename changed=0
	dependencies="$(otool -L "$binary" | awk 'NR > 1 { sub(/^[[:space:]]+/, ""); sub(/ \(compatibility version.*$/, ""); print }')"
	while IFS= read -r dependency; do
		filename="${dependency##*/}"
		if [[ -n "$dependency" && "$dependency" != @* && -e "$LIBDIR/$filename" ]]; then
			install_name_tool -change "$dependency" "@rpath/$filename" "$binary"
			changed=1
		fi
	done <<< "$dependencies"

	# install_name_tool invalidates the ad-hoc signature required on Apple Silicon.
	if ((changed)); then
		codesign --force --sign - "$binary"
	fi
}

# Determine the target OS.
function checkOS() {
	case "$OSTYPE" in
		darwin*)
			currentOS="MacOS"
		;;
		linux*)
			currentOS="Linux"
		;;
		msys|cygwin)
			# 32-bit Windows is not supported
			currentOS="Win64"
		;;
		*)
			if [[ -z "${1:-}" ]]; then
				echo "Unknown system \"${OSTYPE}\".";
				exit 1
			fi
		;;
	esac
}

if [ ! -f ./go.mod ]; then
	echo "Missing go.mod. Run:  go mod init <module> && go mod download"
	exit 1
fi

main "$@"
