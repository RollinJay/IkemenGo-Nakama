// Package forkrel resolves the fork's own release assets (game zips, modules bundles, the
// DuckDNS Caddy builds) through the release's SHA256SUMS.txt and its Ed25519 signature
// SHA256SUMS.txt.sig, made by the fork CI's release key (spec §3.8). A release whose sums are
// unsigned or do not match is refused, so a changed GitHub release alone cannot swap binaries.
package forkrel

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// DefaultRepo is the fork whose releases ikemen-host downloads.
const DefaultRepo = "RollinJay/IkemenGo-Nakama"

// ReleaseKeyText is the fork's release signing key (fingerprint 6BUG-RADI-EGC3-2ZBB). Its
// private seed is only the repository secret IKEMEN_RELEASE_SIGNING_KEY, which the release
// workflow hands to nakama/host/tools/signsums.
const ReleaseKeyText = "ed25519:0frIaNe0OVOAumfZHOXNXyA6VYNkF-P3yErIDAy7NM4"

// ReleaseKeys are the public keys of the fork CI's release signing key(s). A release whose
// SHA256SUMS.txt.sig is signed by none of them counts as unsigned, and Fetch refuses it
// ("unsigned release"). To rotate the key, add the new one here first, ship that ikemen-host,
// then change the secret; remove the old key only once no release in use is signed by it.
var ReleaseKeys = []ed25519.PublicKey{mustKey(ReleaseKeyText)}

func mustKey(s string) ed25519.PublicKey {
	k, err := hostproto.ParsePublicKey(s)
	if err != nil {
		panic("forkrel: built-in release key: " + err.Error())
	}
	return k
}

// File names inside a release.
const (
	SumsFile = "SHA256SUMS.txt"
	SigFile  = "SHA256SUMS.txt.sig"
)

var (
	// ErrUnsigned means the release has no signature, or none by a built-in release key.
	ErrUnsigned = errors.New("forkrel: unsigned release")
	// ErrMismatch means the signature is valid but does not cover this release's sums.
	ErrMismatch = errors.New("forkrel: release signature does not match its files")
)

// Endpoints; variables so tests can point them at local servers.
var (
	downloadBase = "https://github.com"
	apiBase      = "https://api.github.com"
)

// Sums is a verified release.
type Sums struct {
	Repo, Tag, Commit string
	Files             map[string]string // name -> sha256 hex
	ModulesDigest     string
}

// sumsPayload is the KindReleaseSums payload (§3.8).
type sumsPayload struct {
	V             int    `json:"v"`
	Repo          string `json:"repo"`
	Tag           string `json:"tag"`
	Commit        string `json:"commit"`
	SumsSHA256    string `json:"sums_sha256"`
	ModulesDigest string `json:"modules_digest"`
}

var (
	repoRE   = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
	tagRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	digestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// SignSums returns the SHA256SUMS.txt.sig contents for a release: a KindReleaseSums envelope
// signed with key. The release workflow's signing step calls it.
func SignSums(key ed25519.PrivateKey, repo, tag, commit string, sumsTxt []byte, modulesDigest string) ([]byte, error) {
	if !repoRE.MatchString(repo) || !tagRE.MatchString(tag) || !commitRE.MatchString(commit) {
		return nil, errors.New("forkrel: bad repo, tag or commit")
	}
	if modulesDigest != "" && !digestRE.MatchString(modulesDigest) {
		return nil, errors.New("forkrel: bad modules digest")
	}
	if _, err := ParseSums(sumsTxt); err != nil {
		return nil, err
	}
	h := sha256.Sum256(sumsTxt)
	payload, err := json.Marshal(sumsPayload{V: 1, Repo: repo, Tag: tag, Commit: commit,
		SumsSHA256: hex.EncodeToString(h[:]), ModulesDigest: modulesDigest})
	if err != nil {
		return nil, err
	}
	env, err := hostproto.Sign(hostproto.KindReleaseSums, payload, key)
	if err != nil {
		return nil, err
	}
	return hostproto.MarshalEnvelope(env), nil
}

// ParseSums parses `sha256sum` output ("<hex>  <name>" or "<hex> *<name>" per line).
func ParseSums(b []byte) (map[string]string, error) {
	files := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			continue
		}
		sum, name, ok := strings.Cut(line, " ")
		if !ok || len(sum) != 64 || strings.ToLower(sum) != sum {
			return nil, fmt.Errorf("forkrel: %s line %d is malformed", SumsFile, n)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("forkrel: %s line %d is malformed", SumsFile, n)
		}
		name = strings.TrimPrefix(strings.TrimPrefix(name, " "), "*")
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return nil, fmt.Errorf("forkrel: %s line %d has a bad file name", SumsFile, n)
		}
		if _, dup := files[name]; dup {
			return nil, fmt.Errorf("forkrel: %s lists %s twice", SumsFile, name)
		}
		files[name] = sum
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("forkrel: %w", err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("forkrel: %s is empty", SumsFile)
	}
	return files, nil
}

// AssetURL returns the download URL of a release file.
func AssetURL(repo, tag, name string) string {
	return downloadBase + "/" + repo + "/releases/download/" + url.PathEscape(tag) + "/" + url.PathEscape(name)
}

// Fetch downloads SHA256SUMS.txt and SHA256SUMS.txt.sig of repo's release tag and returns the
// sums only when the signature verifies with a built-in release key and covers exactly this
// repo, tag and SHA256SUMS.txt. An unsigned release wraps ErrUnsigned, a mismatch ErrMismatch.
// c nil means a plain client (GitHub's download URLs redirect to its file host).
func Fetch(ctx context.Context, c *http.Client, repo, tag string) (Sums, error) {
	if !repoRE.MatchString(repo) || !tagRE.MatchString(tag) {
		return Sums{}, fmt.Errorf("forkrel: bad repo %q or tag %q", repo, tag)
	}
	if len(ReleaseKeys) == 0 {
		return Sums{}, fmt.Errorf("%w (this build has no release key)", ErrUnsigned)
	}
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	sumsTxt, err := get(ctx, c, AssetURL(repo, tag, SumsFile), 1<<20)
	if err != nil {
		return Sums{}, err
	}
	sig, err := get(ctx, c, AssetURL(repo, tag, SigFile), 64<<10)
	if errors.Is(err, errNotFound) {
		return Sums{}, fmt.Errorf("%w: %s %s has no %s", ErrUnsigned, repo, tag, SigFile)
	}
	if err != nil {
		return Sums{}, err
	}
	return VerifySums(ReleaseKeys, repo, tag, sumsTxt, sig)
}

// VerifySums checks a release's SHA256SUMS.txt.sig against its SHA256SUMS.txt exactly as
// Fetch does, with keys in place of ReleaseKeys: the signature must verify with one of keys
// and name this repo and tag and the sha256 of exactly these sums. The release signer
// (tools/signsums) checks every signature it makes through it.
func VerifySums(keys []ed25519.PublicKey, repo, tag string, sumsTxt, sig []byte) (Sums, error) {
	if len(keys) == 0 {
		return Sums{}, fmt.Errorf("%w (no release key to check with)", ErrUnsigned)
	}
	env, err := hostproto.UnmarshalEnvelope(sig)
	if err != nil {
		return Sums{}, fmt.Errorf("%w: %v", ErrUnsigned, err)
	}
	raw, _, err := env.Verify(hostproto.KindReleaseSums, keys)
	if err != nil {
		return Sums{}, fmt.Errorf("%w: %v", ErrUnsigned, err)
	}
	var p sumsPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Sums{}, fmt.Errorf("%w: %v", ErrMismatch, err)
	}
	h := sha256.Sum256(sumsTxt)
	switch {
	case p.V != 1:
		return Sums{}, fmt.Errorf("%w: payload version %d", ErrMismatch, p.V)
	case !strings.EqualFold(p.Repo, repo) || p.Tag != tag:
		return Sums{}, fmt.Errorf("%w: signed for %s %s", ErrMismatch, p.Repo, p.Tag)
	case p.SumsSHA256 != hex.EncodeToString(h[:]):
		return Sums{}, fmt.Errorf("%w: %s was changed after signing", ErrMismatch, SumsFile)
	case !commitRE.MatchString(p.Commit):
		return Sums{}, fmt.Errorf("%w: bad commit", ErrMismatch)
	case p.ModulesDigest != "" && !digestRE.MatchString(p.ModulesDigest):
		return Sums{}, fmt.Errorf("%w: bad modules digest", ErrMismatch)
	}
	files, err := ParseSums(sumsTxt)
	if err != nil {
		return Sums{}, err
	}
	return Sums{Repo: repo, Tag: tag, Commit: p.Commit, Files: files, ModulesDigest: p.ModulesDigest}, nil
}

var errNotFound = errors.New("forkrel: not found")

// errNoNetworkInTests refuses GitHub through the real network inside `go test` binaries, now
// that a release key is built in and Official/Fetch would otherwise reach api.github.com from
// tests that only meant to check a custom modules digest. Tests serve fake releases through
// their own client transport or the endpoint variables; IKEMEN_HOST_NET_TEST=1 allows the real
// network.
var errNoNetworkInTests = errors.New("forkrel: GitHub is not contacted from tests (IKEMEN_HOST_NET_TEST=1 allows it)")

func realNetworkRefused(c *http.Client, u string) bool {
	if !testing.Testing() || os.Getenv("IKEMEN_HOST_NET_TEST") == "1" || c.Transport != nil {
		return false
	}
	return strings.HasPrefix(u, "https://github.com/") || strings.HasPrefix(u, "https://api.github.com/")
}

func get(ctx context.Context, c *http.Client, u string, limit int64) ([]byte, error) {
	if realNetworkRefused(c, u) {
		return nil, errNoNetworkInTests
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, safehttp.RedactURL(err)
	}
	req.Header.Set("User-Agent", "ikemen-host")
	if strings.HasPrefix(u, apiBase) {
		req.Header.Set("Accept", "application/vnd.github+json")
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, safehttp.RedactURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("forkrel: %s: %s", safehttp.StripQueries(u), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, safehttp.RedactURL(err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("forkrel: %s is too large", safehttp.StripQueries(u))
	}
	return b, nil
}

// TagFromURL returns the release tag in a GitHub release download URL
// (https://github.com/<owner>/<repo>/releases/download/<tag>/<file>), or "".
func TagFromURL(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(p.Path, "/"), "/")
	if len(parts) == 6 && parts[2] == "releases" && parts[3] == "download" && tagRE.MatchString(parts[4]) {
		return parts[4]
	}
	return ""
}

// maxOfficialTries bounds the releases Official looks at.
const maxOfficialTries = 12

var stableTagRE = regexp.MustCompile(`^v([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})$`)

// StableTag reports whether tag names a stable release (vX.Y.Z): not nightly, ci-test,
// branch-* or a pre-release such as v1.2.0-rc.1. The tag is part of the signed sums, so a
// release cannot claim another one's tag.
func StableTag(tag string) bool { return stableTagRE.MatchString(tag) }

func tagVersion(tag string) ([3]int, bool) {
	m := stableTagRE.FindStringSubmatch(tag)
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	return v, true
}

// olderTag reports whether stable tag a is older than stable tag b.
func olderTag(a, b string) bool {
	va, oka := tagVersion(a)
	vb, okb := tagVersion(b)
	if !oka || !okb {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] < vb[i]
		}
	}
	return false
}

var appVersionRE = regexp.MustCompile(`^([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})(?:-[0-9A-Za-z.-]+)?$`)

// MinRelease is the oldest fork release whose modules count as official for an app of
// version appVersion (publicinfo.AppVersion): the release the app is built from ("1.4.0" and
// "1.4.0-rc.2" give "v1.4.0"), so a creator cannot roll a volunteer back to older modules
// with known bugs. A development or nightly build ("dev", "nightly+1a2b3c4d") has no floor.
func MinRelease(appVersion string) string {
	m := appVersionRE.FindStringSubmatch(appVersion)
	if m == nil {
		return ""
	}
	return "v" + m[1] + "." + m[2] + "." + m[3]
}

// Match is what Official found for a modules digest.
type Match struct {
	// OK: the digest is official: the app's embedded modules (Tag ""), or the modules of the
	// signed stable release Tag, no older than the minimum.
	OK  bool
	Tag string
	// Refused, when OK is false, says why a signed fork release that holds the digest (Tag)
	// does not count: a pre-release or test build, or older than the minimum. Such modules
	// are reviewed like custom ones.
	Refused string
}

// Official reports whether modulesDigest is an official fork modules set: the digest of the
// modules built into this app (embedded), or the modules digest in the signed sums of a stable
// fork release (StableTag) that is not older than minTag (MinRelease; "" means no minimum).
// tagHints (the bundle's release hint, TagFromURL of its URL) are tried first, then the latest
// stable releases. A nightly, ci-test, branch or other pre-release build, or an older release,
// is never official, even when a hint names it: its Match says so in Refused. Network or
// signature failures give OK false.
func Official(ctx context.Context, c *http.Client, modulesDigest, embedded, minTag string, tagHints ...string) Match {
	if !digestRE.MatchString(modulesDigest) {
		return Match{}
	}
	if modulesDigest == embedded {
		return Match{OK: true}
	}
	if len(ReleaseKeys) == 0 {
		return Match{}
	}
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	var refused Match
	seen := map[string]bool{}
	try := func(t string) (Match, bool) {
		if t == "" || seen[t] || !tagRE.MatchString(t) || len(seen) >= maxOfficialTries {
			return Match{}, false
		}
		seen[t] = true
		s, err := Fetch(ctx, c, DefaultRepo, t)
		if err != nil || s.ModulesDigest != modulesDigest {
			return Match{}, false
		}
		switch {
		case !StableTag(t):
			return Match{Tag: t, Refused: "the fork's signed build " + t + " is a pre-release or test build, not a stable release"}, false
		case minTag != "" && olderTag(t, minTag):
			return Match{Tag: t, Refused: "the fork's signed release " + t + " is older than this app's own modules (" + minTag + ")"}, false
		}
		return Match{OK: true, Tag: t}, true
	}
	for _, t := range tagHints {
		m, ok := try(t)
		if ok {
			return m
		}
		if refused.Tag == "" {
			refused = m
		}
	}
	tags, err := latestTags(ctx, c, DefaultRepo)
	if err != nil {
		return refused
	}
	for _, t := range tags {
		m, ok := try(t)
		if ok {
			return m
		}
		if refused.Tag == "" {
			refused = m
		}
	}
	return refused
}

// latestTags lists the newest published, non-pre-release tags of repo.
func latestTags(ctx context.Context, c *http.Client, repo string) ([]string, error) {
	b, err := get(ctx, c, apiBase+"/repos/"+repo+"/releases?per_page=20", 1<<20)
	if err != nil {
		return nil, err
	}
	var rels []struct {
		TagName    string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(b, &rels); err != nil {
		return nil, fmt.Errorf("forkrel: releases: %w", err)
	}
	var tags []string
	for _, r := range rels {
		if !r.Draft && !r.Prerelease && StableTag(r.TagName) {
			tags = append(tags, r.TagName)
		}
	}
	return tags, nil
}
