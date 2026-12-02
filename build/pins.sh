# Pinned upstream sources for build/build.sh and .github/workflows/releases.yml.
#
# Everything here ends up in the release files that SHA256SUMS.txt.sig signs,
# so each source is fetched at a fixed revision and the checkout is checked
# against the commit below: a moved tag or a force-pushed branch upstream
# fails the build instead of changing what ships.
#
# Sourced (". build/pins.sh"), never run. Bash 3.2 compatible (macOS runners).
#
# Each <NAME>_REV can still be set in the environment to build another
# revision (a tag, branch or commit). The pinned <NAME>_COMMIT is then not
# applied; set <NAME>_COMMIT as well to have that revision checked too.
#
# To bump a pin: look up the commit with
#   git ls-remote <repo> refs/tags/<tag> 'refs/tags/<tag>^{}'
# (the ^{} line, when there is one, is the commit of an annotated tag), change
# both values and the comment, and run a release build.

# pin_source NAME REV COMMIT: sets NAME_REV and NAME_COMMIT unless NAME_REV is
# already set (then NAME_COMMIT keeps whatever the environment gave, or "").
pin_source() {
	local name="$1" rev="$2" commit="$3" rev_var="${1}_REV" commit_var="${1}_COMMIT"
	local have_rev="${!rev_var:-}" have_commit="${!commit_var:-}"
	if [[ -z "$have_rev" ]]; then
		printf -v "${name}_REV" '%s' "$rev"
		printf -v "${name}_COMMIT" '%s' "${have_commit:-$commit}"
	else
		printf -v "${name}_COMMIT" '%s' "$have_commit"
	fi
}

# FFmpeg n7.1.6 (the head of release/7.1 when pinned).
pin_source FFMPEG n7.1.6 bfc1195a2bc9b3d88cd4d1fddfb23193a6ef08ee
# libvpx v1.15.2.
pin_source LIBVPX v1.15.2 d168454ecd099805c675d4a98c66f4891373302a
# SDL2 release-2.32.10.
pin_source SDL2 release-2.32.10 5d249570393f7a37e037abf22cd6012a4cc56a71
# libxmp master as of 2026-12-02 (after libxmp-4.6.3); Android and iOS build it from source.
pin_source LIBXMP 5c63c2f7809dc6f17342df738a3dde5ca65221c9 5c63c2f7809dc6f17342df738a3dde5ca65221c9
# Ikemen-GO-Screenpack master as of 2026-12-02.
pin_source SCREENPACK e7ac4aa3cf322ef05e80bc0a07d149910c329cc0 e7ac4aa3cf322ef05e80bc0a07d149910c329cc0
# SDL_GameControllerDB master as of 2026-12-02 (only gamecontrollerdb.txt is used).
pin_source GAMECONTROLLERDB e0e7f132d331019eea12ca1a9c4172f15de2fc22 e0e7f132d331019eea12ca1a9c4172f15de2fc22

# valid_git_rev REV: true for a tag, branch or commit name that is safe to pass
# to git and to put in a URL path (no leading "-", no "..", plain characters).
valid_git_rev() {
	[[ "$1" =~ ^[A-Za-z0-9._/-]{1,200}$ ]] && [[ "$1" != -* ]] && [[ "$1" != *..* ]]
}

# resolve_branch URL NAME: prints the commit that branch NAME of URL points
# at. Only refs/heads/NAME counts: not a tag, not a pull request ref
# (refs/pull/N/head) and not a bare commit hash, because on GitHub those can
# name a commit pushed to any fork of URL rather than one its maintainers made.
resolve_branch() {
	local url="$1" name="$2" sha ref
	if ! valid_git_rev "$name" || [[ "$name" == refs/* || "$name" == */ || "$name" == *//* ]]; then
		echo "ERROR: invalid branch name for $url: $name" >&2
		return 1
	fi
	while read -r sha ref; do
		if [[ "$ref" == "refs/heads/$name" && "$sha" =~ ^[0-9a-f]{40}$ ]]; then
			echo "$sha"
			return 0
		fi
	done < <(git ls-remote -- "$url" "refs/heads/$name")
	echo "ERROR: $url has no branch $name" >&2
	return 1
}

# git_fetch_rev URL REV DIR [COMMIT]: makes DIR a checkout of REV (tag, branch
# or full commit hash) of URL, shallow, reusing DIR's repository when it has
# one. With COMMIT, fails unless the checkout is exactly that commit.
git_fetch_rev() {
	local url="$1" rev="$2" dir="$3" want="${4:-}" have
	if ! valid_git_rev "$rev"; then
		echo "ERROR: invalid git revision for $url: $rev" >&2
		return 1
	fi
	if [[ ! -d "$dir/.git" ]]; then
		rm -rf "$dir"
		mkdir -p "$dir"
		git -C "$dir" init -q
		git -C "$dir" remote add origin "$url"
	else
		git -C "$dir" remote set-url origin "$url"
	fi
	git -C "$dir" fetch -q --depth=1 origin "$rev"
	git -C "$dir" checkout -q -f FETCH_HEAD
	if [[ -n "$want" ]]; then
		have="$(git -C "$dir" rev-parse HEAD)"
		if [[ "$have" != "$want" ]]; then
			echo "ERROR: $url $rev is commit $have, but build/pins.sh pins $want." >&2
			echo "The upstream revision moved; check the change and update build/pins.sh." >&2
			return 1
		fi
	fi
}
