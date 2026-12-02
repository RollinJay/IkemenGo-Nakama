#!/usr/bin/env bash
# Offline tests for build/pins.sh (run by checks.yml): pin defaults and
# overrides, revision validation, and git_fetch_rev refusing a checkout that is
# not the pinned commit. Uses a scratch git repository; needs only git.
set -euo pipefail

here="$(cd "$(dirname "$0")" && pwd -P)"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fails=0
pass() { echo "ok   $*"; }
fail() { echo "FAIL $*"; fails=$((fails + 1)); }

# Pins: defaults, and an overridden revision drops the pinned commit.
(
	unset FFMPEG_REV FFMPEG_COMMIT SCREENPACK_REV SCREENPACK_COMMIT
	. "$here/pins.sh"
	[[ "$FFMPEG_COMMIT" =~ ^[0-9a-f]{40}$ ]] && [[ -n "$FFMPEG_REV" ]]
) && pass "defaults set a revision and a commit" || fail "defaults"
(
	export FFMPEG_REV=release/7.1
	unset FFMPEG_COMMIT
	. "$here/pins.sh"
	[[ "$FFMPEG_REV" == release/7.1 && -z "$FFMPEG_COMMIT" ]]
) && pass "an overridden revision has no pinned commit" || fail "override"
(
	unset FFMPEG_REV
	export FFMPEG_COMMIT=0123456789012345678901234567890123456789
	. "$here/pins.sh"
	[[ "$FFMPEG_COMMIT" == 0123456789012345678901234567890123456789 ]]
) && pass "a given commit is kept" || fail "given commit"
# Every pinned commit is a full hash.
(
	. "$here/pins.sh"
	for n in FFMPEG LIBVPX SDL2 LIBXMP SCREENPACK GAMECONTROLLERDB; do
		v="${n}_COMMIT"
		[[ "${!v}" =~ ^[0-9a-f]{40}$ ]] || { echo "${n}_COMMIT is not a full hash"; exit 1; }
	done
) && pass "every pin is a full commit hash" || fail "pin format"

. "$here/pins.sh"
for good in master v1.2.3 release/7.1 n7.1.6 0123456789abcdef0123456789abcdef01234567; do
	valid_git_rev "$good" && pass "valid: $good" || fail "valid: $good"
done
for bad in "" "-b" "--upload-pack=touch x" "a/../b" 'x;id' 'x$(id)' 'a b' "$(printf 'a\nb')"; do
	valid_git_rev "$bad" && fail "invalid accepted: $bad" || pass "invalid rejected: $(printf '%q' "$bad")"
done

# git_fetch_rev against a local repository with two commits and a tag.
export GIT_CONFIG_NOSYSTEM=1 GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
up="$work/upstream"
git init -q "$up"
git -C "$up" config uploadpack.allowAnySHA1InWant true
echo one > "$up/f"
git -C "$up" add f
git -C "$up" commit -qm one
first="$(git -C "$up" rev-parse HEAD)"
git -C "$up" tag v1
echo two > "$up/f"
git -C "$up" commit -qam two
second="$(git -C "$up" rev-parse HEAD)"
branch="$(git -C "$up" symbolic-ref --short HEAD)"

git_fetch_rev "file://$up" v1 "$work/a" "$first" >/dev/null 2>&1 && [[ "$(cat "$work/a/f")" == one ]] \
	&& pass "tag at its pinned commit" || fail "tag at its pinned commit"
git_fetch_rev "file://$up" "$second" "$work/b" "$second" >/dev/null 2>&1 && [[ "$(cat "$work/b/f")" == two ]] \
	&& pass "commit hash" || fail "commit hash"
git_fetch_rev "file://$up" "$branch" "$work/a" "$second" >/dev/null 2>&1 && [[ "$(cat "$work/a/f")" == two ]] \
	&& pass "refetch into an existing checkout" || fail "refetch"
# A moved tag (or a force-pushed branch) no longer matches the pin.
git -C "$up" tag -f v1 "$second" >/dev/null
git_fetch_rev "file://$up" v1 "$work/c" "$first" >/dev/null 2>&1 \
	&& fail "moved tag accepted" || pass "moved tag rejected"
git_fetch_rev "file://$up" "$branch" "$work/d" "$first" >/dev/null 2>&1 \
	&& fail "moved branch accepted" || pass "moved branch rejected"
git_fetch_rev "file://$up" "--upload-pack=touch $work/pwned" "$work/e" >/dev/null 2>&1 \
	&& fail "option-like revision accepted" || pass "option-like revision rejected"
[[ ! -e "$work/pwned" ]] && pass "no command ran" || fail "command ran"
git_fetch_rev "file://$up" "$branch" "$work/f" >/dev/null 2>&1 \
	&& pass "no commit given: any revision" || fail "no commit given"

# resolve_branch: only refs/heads/NAME of the repository, never a tag, a pull
# request ref or a commit hash (on GitHub those can name a fork's commit).
git -C "$up" update-ref refs/pull/1/head "$first"
git -C "$up" branch feature/x "$first"
[[ "$(resolve_branch "file://$up" "$branch" 2>/dev/null)" == "$second" ]] \
	&& pass "branch resolves to its head" || fail "branch resolves"
[[ "$(resolve_branch "file://$up" feature/x 2>/dev/null)" == "$first" ]] \
	&& pass "branch with a slash" || fail "branch with a slash"
for bad in v1 pull/1/head refs/pull/1/head "refs/heads/$branch" "$first" "${first:0:12}" nosuch "-x" "a/../b" "x/"; do
	resolve_branch "file://$up" "$bad" >/dev/null 2>&1 \
		&& fail "resolve_branch accepted: $bad" || pass "resolve_branch rejected: $bad"
done

if ((fails)); then
	echo "$fails failure(s)"
	exit 1
fi
echo "all pins tests passed"
